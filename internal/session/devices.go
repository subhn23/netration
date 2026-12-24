package session

import (
	"context"
	"errors"
	"time"

	"netration/internal/auth"
	"netration/internal/store"
)

var (
	ErrDeviceBlocked = errors.New("this device has been blocked on your account")
	ErrAdminBlock    = errors.New("an administrator blocked this device, so only an administrator can unblock it")
)

// Authenticate checks a password without putting any device online.
func (m *Manager) Authenticate(ctx context.Context, username, password string) (store.User, error) {
	u, err := m.Store.UserByName(ctx, username)
	if errors.Is(err, store.ErrNotFound) {
		auth.Verify(dummyHash(), password)
		return store.User{}, ErrCredentials
	} else if err != nil {
		return store.User{}, err
	}
	if !auth.Verify(u.PasswordHash, password) {
		return store.User{}, ErrCredentials
	}
	if !u.Enabled || u.Expired(m.now()) {
		return store.User{}, ErrDisabled
	}
	return u, nil
}

// hostname is the name the device gave the DHCP server, if known.
func (m *Manager) hostname(ctx context.Context, mac string) string {
	if m.Leases == nil {
		return ""
	}
	// A missing name is not worth failing a sign-in for.
	leases, err := m.Leases(ctx)
	if err != nil {
		return ""
	}
	for _, l := range leases {
		if l.MAC == mac {
			return l.Hostname
		}
	}
	return ""
}

// BlockDevice stops one device from using a user's account, and takes it
// offline. An administrator's block is never replaced by the user's own.
func (m *Manager) BlockDevice(ctx context.Context, userID int64, mac, by string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, err := m.Store.BlockedBy(ctx, userID, mac)
	if err != nil || current == store.ByAdmin {
		return err
	}
	if err := m.Store.SetBlockedBy(ctx, userID, mac, by); err != nil {
		return err
	}
	// Unblocking later must not sign it in by itself.
	if err := errors.Join(m.Store.Forget(ctx, userID, mac, ""), m.Store.DeleteLogins(ctx, userID, mac)); err != nil {
		return err
	}
	active, err := m.Store.ActiveSessions(ctx)
	if err != nil {
		return err
	}
	for _, s := range active {
		if s.UserID == userID && s.MAC == mac {
			if err := m.end(ctx, s, "device blocked"); err != nil {
				return err
			}
		}
	}
	return nil
}

// UnblockDevice lifts a block. by says who is asking.
func (m *Manager) UnblockDevice(ctx context.Context, userID int64, mac, by string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, err := m.Store.BlockedBy(ctx, userID, mac)
	if err != nil {
		return err
	}
	if current == store.ByAdmin && by != store.ByAdmin {
		return ErrAdminBlock
	}
	return m.Store.SetBlockedBy(ctx, userID, mac, "")
}

// RememberFor is how long an unused device stays remembered.
const RememberFor = 30 * 24 * time.Hour

// Remember keeps a device signed in as this user: it reconnects by itself and
// is not signed out for being idle while it keeps its address. Anyone who
// copies its MAC address gets the same access.
func (m *Manager) Remember(ctx context.Context, userID int64, mac string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Store.Remember(ctx, userID, mac)
}

// idle reports whether a session has had no traffic for the idle timeout.
func (m *Manager) idle(s store.Session) bool {
	return m.IdleTimeout > 0 && m.now().Sub(s.LastSeen) >= m.IdleTimeout
}

// forgets lists why a session ends on purpose, so that the device must not be
// signed in again by itself.
var forgets = map[string]bool{"logout": true, "disconnected by admin": true, "signed out by user": true,
	"device blocked": true, "blocked by admin": true, "password changed": true,
	"account expired": true}

// SignOutDevice takes one of a user's devices offline and forgets it.
func (m *Manager) SignOutDevice(ctx context.Context, userID int64, mac string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if mac == "" {
		return store.ErrNotFound
	}
	if err := errors.Join(m.Store.Forget(ctx, userID, mac, ""), m.Store.DeleteLogins(ctx, userID, mac)); err != nil {
		return err
	}
	return m.endUser(ctx, userID, "signed out by user", func(s store.Session) bool { return s.MAC == mac })
}

// SetPassword changes a user's password, and signs out and forgets all their
// devices except keep, which may be empty.
func (m *Manager) SetPassword(ctx context.Context, userID int64, password, keep string) error {
	hash, err := auth.Hash(password)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.Store.SetUserPassword(ctx, userID, hash); err != nil {
		return err
	}
	if err := m.Store.Forget(ctx, userID, "", keep); err != nil {
		return err
	}
	return m.endUser(ctx, userID, "password changed", func(s store.Session) bool { return s.MAC != keep })
}

// endUser ends the user's sessions that match. The caller holds mu.
func (m *Manager) endUser(ctx context.Context, userID int64, reason string, match func(store.Session) bool) error {
	active, err := m.Store.ActiveSessions(ctx)
	if err != nil {
		return err
	}
	for _, s := range active {
		if s.UserID == userID && match(s) {
			if err := m.end(ctx, s, reason); err != nil {
				return err
			}
		}
	}
	return nil
}
