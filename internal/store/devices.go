package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Who blocked a device. A user cannot lift an administrator's block.
const (
	ByUser  = "user"
	ByAdmin = "admin"
)

const userDeviceSchema = `
CREATE TABLE IF NOT EXISTS user_devices (
	user_id INTEGER NOT NULL REFERENCES users(id),
	mac TEXT NOT NULL,
	hostname TEXT NOT NULL DEFAULT '',
	user_agent TEXT NOT NULL DEFAULT '',
	first_seen INTEGER NOT NULL,
	last_seen INTEGER NOT NULL,
	blocked_by TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (user_id, mac)
);
-- Devices known only from sessions recorded before this table existed.
INSERT OR IGNORE INTO user_devices (user_id, mac, first_seen, last_seen)
	SELECT user_id, mac, min(started_at), max(last_seen) FROM sessions GROUP BY user_id, mac;
`

// UserDevice is a device that has been online with a user's account.
type UserDevice struct {
	UserID     int64
	MAC        string
	Hostname   string // from DHCP
	UserAgent  string // from the browser that signed in
	FirstSeen  time.Time
	LastSeen   time.Time
	BlockedBy  string // empty, ByUser or ByAdmin
	Remembered bool   // signs in by itself
	Nickname   string // chosen by the owner or an administrator
}

// SeenDevice records that a device was online. An empty hostname keeps the old one.
func (s *Store) SeenDevice(ctx context.Context, userID int64, mac, hostname string, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO user_devices (user_id, mac, hostname, first_seen, last_seen)
		VALUES (?,?,?,?,?) ON CONFLICT (user_id, mac) DO UPDATE SET last_seen = excluded.last_seen,
		hostname = CASE WHEN excluded.hostname = '' THEN hostname ELSE excluded.hostname END`,
		userID, mac, hostname, now.Unix(), now.Unix())
	return err
}

// SetDeviceAgent records how a known device's browser describes itself.
func (s *Store) SetDeviceAgent(ctx context.Context, userID int64, mac, agent string) error {
	if agent == "" {
		return nil // keep what an earlier visit reported
	}
	if len(agent) > 300 {
		agent = agent[:300]
	}
	_, err := s.db.ExecContext(ctx, `UPDATE user_devices SET user_agent=? WHERE user_id=? AND mac=?`, agent, userID, mac)
	return err
}

// UserDevices lists a user's devices, most recently seen first.
func (s *Store) UserDevices(ctx context.Context, userID int64) ([]UserDevice, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT user_id, mac, hostname, user_agent, first_seen, last_seen, blocked_by, remembered, nickname
		FROM user_devices WHERE user_id=? ORDER BY last_seen DESC, mac`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UserDevice
	for rows.Next() {
		var d UserDevice
		var first, last int64
		if err := rows.Scan(&d.UserID, &d.MAC, &d.Hostname, &d.UserAgent, &first, &last, &d.BlockedBy, &d.Remembered, &d.Nickname); err != nil {
			return nil, err
		}
		d.FirstSeen, d.LastSeen = time.Unix(first, 0), time.Unix(last, 0)
		out = append(out, d)
	}
	return out, rows.Err()
}

// SetNickname names a known device. An empty name goes back to the automatic one.
func (s *Store) SetNickname(ctx context.Context, userID int64, mac, name string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE user_devices SET nickname=? WHERE user_id=? AND mac=?`, name, userID, mac)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(ErrNotFound, err)
	}
	return nil
}

// BlockedBy returns who blocked a user's device, or an empty string.
func (s *Store) BlockedBy(ctx context.Context, userID int64, mac string) (string, error) {
	var by string
	err := s.db.QueryRowContext(ctx, `SELECT blocked_by FROM user_devices WHERE user_id=? AND mac=?`, userID, mac).Scan(&by)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return by, err
}

// SetBlockedBy blocks a known device, or unblocks it when by is empty.
func (s *Store) SetBlockedBy(ctx context.Context, userID int64, mac, by string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE user_devices SET blocked_by=? WHERE user_id=? AND mac=?`, by, userID, mac)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(ErrNotFound, err)
	}
	return nil
}

// Remember keeps a device signed in as this user from now on.
func (s *Store) Remember(ctx context.Context, userID int64, mac string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE user_devices SET remembered=1 WHERE user_id=? AND mac=?`, userID, mac)
	return err
}

// Forget stops remembering one of a user's devices, or all but keep when mac
// is empty.
func (s *Store) Forget(ctx context.Context, userID int64, mac, keep string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE user_devices SET remembered=0
		WHERE user_id=? AND (?='' OR mac=?) AND mac<>?`, userID, mac, mac, keep)
	return err
}

// ForgetOthers stops remembering a device for everyone but this user, for when
// somebody else signs in on it.
func (s *Store) ForgetOthers(ctx context.Context, userID int64, mac string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE user_devices SET remembered=0 WHERE mac=? AND user_id<>?`, mac, userID)
	return err
}

// Remembered maps each remembered device seen since t to its user.
func (s *Store) Remembered(ctx context.Context, t time.Time) (map[string]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT mac, user_id FROM user_devices
		WHERE remembered=1 AND blocked_by='' AND last_seen>=?`, t.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var mac string
		var id int64
		if err := rows.Scan(&mac, &id); err != nil {
			return nil, err
		}
		out[mac] = id
	}
	return out, rows.Err()
}

// SetUserPassword replaces a user's password hash and ends their kept sign-ins.
func (s *Store) SetUserPassword(ctx context.Context, userID int64, passwordHash string) error {
	if err := s.DeleteLogins(ctx, userID, ""); err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE users SET password_hash=? WHERE id=?`, passwordHash, userID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(ErrNotFound, err)
	}
	return nil
}
