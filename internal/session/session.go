// Package session decides who is online. Every change to sessions or the
// firewall goes through Manager, under one lock.
package session

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"netration/internal/auth"
	"netration/internal/dhcp"
	"netration/internal/firewall"
	"netration/internal/logs"
	"netration/internal/quota"
	"netration/internal/store"
)

var (
	ErrCredentials = errors.New("wrong username or password")
	ErrDisabled    = errors.New("your access has been blocked by the administrator")
	ErrExhausted   = errors.New("your data quota for this period is used up")
	ErrDeviceLimit = errors.New("you are signed in on too many devices")
	ErrClosed      = errors.New("the internet is not available to your group at this hour")
)

// dummyHash is verified for unknown users so that response time does not
// reveal which usernames exist.
var dummyHash = sync.OnceValue(func() string {
	h, _ := auth.Hash("not-a-real-password")
	return h
})

type Manager struct {
	Store       *store.Store
	FW          firewall.Firewall
	Location    *time.Location
	IdleTimeout time.Duration
	Now         func() time.Time // overridden in tests
	// Leases lists current DHCP leases, for signing in approved devices. May be nil.
	Leases func(context.Context) ([]dhcp.Lease, error)
	// Record stores a log entry without blocking. May be nil.
	Record func(logs.Entry)
	// DNSFilters sets the domains blocked by each filtering DNS server. May be nil.
	DNSFilters func(ctx context.Context, lists [][]string) error

	filterProblem atomic.Pointer[string]

	mu sync.Mutex
	// shaped is the limit last applied to each session. It starts empty, so
	// limits are applied again after a restart.
	shaped   map[int64]firewall.Limit
	readings map[int64]reading // the last reading of each session
}

func (m *Manager) now() time.Time {
	now := time.Now()
	if m.Now != nil {
		now = m.Now()
	}
	if m.Location != nil {
		now = now.In(m.Location)
	}
	return now
}

func (m *Manager) record(user, message string, c firewall.Client) {
	if m.Record != nil {
		m.Record(logs.Entry{Time: m.now(), Type: logs.Auth, Message: message, User: user, IP: c.IP, MAC: c.MAC})
	}
}

// Status is a user's quota position in the current period. Used, Total and
// Remaining are internet traffic.
type Status struct {
	User                   store.User
	Used, Total, Remaining uint64
	Throttled              bool // out of quota, but allowed to continue slowly
	Closed                 bool // outside the group's internet hours
	Filter                 int  // the filtering DNS server used; 0 for none

	Resets time.Time // when the quotas start afresh

	HasLocal       bool // local networks are configured
	LocalUsed      uint64
	LocalExhausted bool
	LocalThrottled bool
}

// Internet reports whether the user may reach the internet.
func (s Status) Internet() bool { return !s.Closed && (s.Remaining > 0 || s.Throttled) }

// Local reports whether the user may reach the local networks.
func (s Status) Local() bool { return s.HasLocal && (!s.LocalExhausted || s.LocalThrottled) }

// warnAt is the share of a quota, in percent, from which users are warned.
const warnAt = 80

// InternetLow reports that little internet data is left.
func (s Status) InternetLow() bool {
	return s.Remaining > 0 && s.Total > 0 && s.Used*100 >= s.Total*warnAt
}

// LocalLow reports that little local network data is left.
func (s Status) LocalLow() bool {
	limit := s.User.Group.LocalQuotaBytes
	return s.HasLocal && !s.LocalExhausted && limit > 0 && s.LocalUsed*100 >= limit*warnAt
}

// Blocked reports whether the user may not be online at all.
func (s Status) Blocked() bool { return !s.Internet() && !s.Local() }

// limit is the speed limit that applies to a user in this state.
func (s Status) limit() firewall.Limit {
	g := s.User.Group
	l := firewall.Limit{Class: uint32(s.User.ID),
		DownKbps: slower(g.DownKbps, s.User.DownKbps), UpKbps: slower(g.UpKbps, s.User.UpKbps),
		LocalDownKbps: g.LocalDownKbps, LocalUpKbps: g.LocalUpKbps, Filter: s.Filter}
	if s.Throttled {
		l.DownKbps, l.UpKbps = slower(l.DownKbps, g.ThrottleKbps), slower(l.UpKbps, g.ThrottleKbps)
	}
	if s.LocalThrottled {
		l.LocalDownKbps = slower(g.LocalDownKbps, g.ThrottleKbps)
		l.LocalUpKbps = slower(g.LocalUpKbps, g.ThrottleKbps)
	}
	return l
}

// LocalSetting holds the local networks, separated by spaces.
const LocalSetting = "local_networks"

// LocalNetworks returns the destinations that count as local.
func LocalNetworks(ctx context.Context, st *store.Store) ([]string, error) {
	v, err := st.Setting(ctx, LocalSetting)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	return strings.Fields(v), err
}

// slower returns the lower of two rates, where 0 means unlimited.
func slower(a, b uint32) uint32 {
	if a == 0 || (b != 0 && b < a) {
		return b
	}
	return a
}

// shape applies the limit for st to a session, if it is not already in force.
// The caller holds mu.
func (m *Manager) shape(ctx context.Context, id int64, c firewall.Client, st Status) error {
	want := st.limit()
	have, ok := m.shaped[id]
	if ok && have == want {
		return nil
	}
	// A new session with no limit has nothing to set up.
	if ok || want != (firewall.Limit{Class: want.Class}) {
		if err := m.FW.Shape(ctx, c, want); err != nil {
			return err
		}
	}
	if m.shaped == nil {
		m.shaped = map[int64]firewall.Limit{}
	}
	m.shaped[id] = want
	return nil
}

func (m *Manager) Status(ctx context.Context, u store.User) (Status, error) {
	use, err := m.Store.Usage(ctx, u.ID, quota.PeriodStart(u.Group.Period, m.now()))
	if err != nil {
		return Status{}, err
	}
	networks, err := LocalNetworks(ctx, m.Store)
	if err != nil {
		return Status{}, err
	}
	used := use.Up + use.Down
	left := quota.Remaining(u.Group.QuotaBytes, use.Bonus, used)
	local := use.LocalUp + use.LocalDown
	over := u.Group.LocalQuotaBytes > 0 && local >= u.Group.LocalQuotaBytes
	throttle := u.Group.ExhaustAction == store.Throttle && u.Group.ThrottleKbps > 0
	filter, err := m.filterOf(ctx, u.Group)
	if err != nil {
		return Status{}, err
	}
	return Status{
		User: u, Filter: filter, Used: used, Total: u.Group.QuotaBytes + use.Bonus, Remaining: left,
		Throttled: left == 0 && throttle,
		Closed:    u.Group.Hours.Closed(m.now()),
		Resets:    quota.NextReset(u.Group.Period, m.now()),
		HasLocal:  len(networks) > 0, LocalUsed: local, LocalExhausted: over, LocalThrottled: over && throttle,
	}, nil
}

// Login checks the credentials and puts the device online.
func (m *Manager) Login(ctx context.Context, username, password string, c firewall.Client) error {
	c, err := firewall.Normalize(c)
	if err != nil {
		return err
	}
	// Hashing is slow, so it happens before taking the lock.
	u, err := m.Store.UserByName(ctx, username)
	if errors.Is(err, store.ErrNotFound) {
		auth.Verify(dummyHash(), password)
		return ErrCredentials
	} else if err != nil {
		return err
	}
	if !auth.Verify(u.PasswordHash, password) {
		return ErrCredentials
	}

	return m.Connect(ctx, u.ID, c)
}

// Connect puts a device online for a user whose password has been checked.
func (m *Manager) Connect(ctx context.Context, userID int64, c firewall.Client) error {
	c, err := firewall.Normalize(c)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	// Read now: the account may have changed since the password was checked.
	u, err := m.Store.UserByID(ctx, userID)
	if err != nil {
		return err
	}
	if !u.Enabled || u.Expired(m.now()) {
		return ErrDisabled
	}
	by, err := m.Store.BlockedBy(ctx, u.ID, c.MAC)
	if err != nil {
		return err
	}
	if by != "" {
		return ErrDeviceBlocked
	}
	st, err := m.Status(ctx, u)
	if err != nil {
		return err
	}
	if st.Blocked() {
		if st.Closed {
			return ErrClosed
		}
		return ErrExhausted
	}

	active, err := m.Store.ActiveSessions(ctx)
	if err != nil {
		return err
	}
	devices := 0
	var replaced []store.Session
	for _, s := range active {
		switch {
		case s.MAC == c.MAC || s.IP == c.IP:
			replaced = append(replaced, s)
		case s.UserID == u.ID:
			devices++
		}
	}
	if devices >= u.Group.DeviceLimit {
		remembered, err := m.Store.Remembered(ctx, m.now().Add(-RememberFor))
		if err != nil {
			return err
		}
		for _, s := range active {
			if devices >= u.Group.DeviceLimit && s.UserID == u.ID && s.MAC != c.MAC && remembered[s.MAC] == u.ID && m.idle(s) {
				replaced = append(replaced, s)
				devices--
			}
		}
	}
	if devices >= u.Group.DeviceLimit {
		return ErrDeviceLimit
	}
	if err := m.Store.ForgetOthers(ctx, u.ID, c.MAC); err != nil {
		return err
	}
	for _, s := range replaced {
		if err := m.end(ctx, s, "replaced"); err != nil {
			return err
		}
	}
	return m.start(ctx, c, st)
}

// start puts a device online. The caller holds mu and has checked the limits.
func (m *Manager) start(ctx context.Context, c firewall.Client, st Status) error {
	// Clear anything left over so the new session's counters start at zero.
	if err := m.FW.Revoke(ctx, c); err != nil {
		return err
	}
	id, err := m.Store.StartSession(ctx, st.User.ID, c.MAC, c.IP, m.now())
	if err != nil {
		return err
	}
	if err = m.Store.SeenDevice(ctx, st.User.ID, c.MAC, m.hostname(ctx, c.MAC), m.now()); err != nil {
		return errors.Join(err, m.Store.EndSession(ctx, id, "database error", m.now()))
	}
	// The limit goes in first, so the device is never online without it.
	err = m.shape(ctx, id, c, st)
	var internet bool
	if err == nil {
		internet, err = m.internet(ctx, id, st)
	}
	if err == nil {
		err = m.FW.Allow(ctx, c, internet)
	}
	if err != nil {
		return errors.Join(err, m.Store.EndSession(ctx, id, "firewall error", m.now()))
	}
	m.record(st.User.Username, "signed in", c)
	return nil
}

// internet reports whether this session is one that gets internet access: the
// user's oldest sessions do, up to the group's number of internet devices.
func (m *Manager) internet(ctx context.Context, id int64, st Status) (bool, error) {
	limit := st.User.Group.InternetDevices
	if !st.Internet() || limit == 0 {
		return st.Internet(), nil
	}
	active, err := m.Store.ActiveSessions(ctx)
	if err != nil {
		return false, err
	}
	older := 0
	for _, s := range active {
		if s.UserID == st.User.ID && s.ID < id && !m.idle(s) {
			older++
		}
	}
	return older < limit, nil
}

// HasInternet reports whether a session gets internet access.
func (m *Manager) HasInternet(ctx context.Context, id int64, st Status) (bool, error) {
	return m.internet(ctx, id, st)
}

// ApproveDevice lets a device online as a user without signing in at the
// portal. Anyone who copies its MAC address gets the same access.
func (m *Manager) ApproveDevice(ctx context.Context, d store.Device) error {
	c, err := firewall.Normalize(firewall.Client{MAC: d.MAC, IP: "0.0.0.0"})
	if err != nil {
		return err
	}
	d.MAC = c.MAC
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.Store.UserByID(ctx, d.UserID); err != nil {
		return err
	}
	if err := m.endDevice(ctx, d.MAC, "device reassigned"); err != nil {
		return err
	}
	return m.Store.SaveDevice(ctx, d)
}

// RemoveDevice withdraws approval and disconnects the device.
func (m *Manager) RemoveDevice(ctx context.Context, mac string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.Store.DeleteDevice(ctx, mac); err != nil {
		return err
	}
	return m.endDevice(ctx, mac, "approval removed")
}

func (m *Manager) endDevice(ctx context.Context, mac, reason string) error {
	active, err := m.Store.ActiveSessions(ctx)
	if err != nil {
		return err
	}
	for _, s := range active {
		if s.MAC == mac {
			if err := m.end(ctx, s, reason); err != nil {
				return err
			}
		}
	}
	return nil
}

// signInDevices starts sessions for approved devices that hold a lease. It
// never takes over an address or device that already has a session.
func (m *Manager) signInDevices(ctx context.Context, approved map[string]int64, leases []dhcp.Lease) error {
	var errs []error
	for _, l := range leases {
		userID, ok := approved[l.MAC]
		if !ok {
			continue
		}
		c, err := firewall.Normalize(firewall.Client{MAC: l.MAC, IP: l.IP})
		if err != nil {
			errs = append(errs, err)
			continue
		}
		active, err := m.Store.ActiveSessions(ctx)
		if err != nil {
			return err
		}
		devices, taken := 0, false
		for _, s := range active {
			taken = taken || s.MAC == c.MAC || s.IP == c.IP
			if s.UserID == userID {
				devices++
			}
		}
		u, err := m.Store.UserByID(ctx, userID)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		st, err := m.Status(ctx, u)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		by, err := m.Store.BlockedBy(ctx, userID, c.MAC)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !taken && by == "" && u.Enabled && !u.Expired(m.now()) && !st.Blocked() && devices < u.Group.DeviceLimit {
			errs = append(errs, m.start(ctx, c, st))
		}
	}
	return errors.Join(errs...)
}

// SessionFor returns the active session of a device, if any.
func (m *Manager) SessionFor(ctx context.Context, c firewall.Client) (store.Session, bool, error) {
	active, err := m.Store.ActiveSessions(ctx)
	if err != nil {
		return store.Session{}, false, err
	}
	for _, s := range active {
		if s.MAC == c.MAC && s.IP == c.IP {
			return s, true, nil
		}
	}
	return store.Session{}, false, nil
}

// End takes a session offline.
func (m *Manager) End(ctx context.Context, id int64, reason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	active, err := m.Store.ActiveSessions(ctx)
	if err != nil {
		return err
	}
	for _, s := range active {
		if s.ID == id {
			return m.end(ctx, s, reason)
		}
	}
	return nil
}

// SetEnabled enables or disables a user. Disabling also disconnects them.
func (m *Manager) SetEnabled(ctx context.Context, userID int64, enabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.Store.SetUserEnabled(ctx, userID, enabled); err != nil || enabled {
		return err
	}
	if err := errors.Join(m.Store.Forget(ctx, userID, "", ""), m.Store.DeleteLogins(ctx, userID, "")); err != nil {
		return err
	}
	active, err := m.Store.ActiveSessions(ctx)
	if err != nil {
		return err
	}
	for _, s := range active {
		if s.UserID == userID {
			if err := m.end(ctx, s, "blocked by admin"); err != nil {
				return err
			}
		}
	}
	return nil
}

// DeleteUser disconnects a user and removes their account.
func (m *Manager) DeleteUser(ctx context.Context, userID int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.endUser(ctx, userID, "account deleted", func(store.Session) bool { return true }); err != nil {
		return err
	}
	return m.Store.DeleteUser(ctx, userID)
}

// TopUp adds bonus data to the user's current period.
func (m *Manager) TopUp(ctx context.Context, userID int64, bytes uint64) error {
	u, err := m.Store.UserByID(ctx, userID)
	if err != nil {
		return err
	}
	return m.Store.AddBonus(ctx, u.ID, quota.PeriodStart(u.Group.Period, m.now()), bytes)
}

func counterMap(counters []firewall.Counter) map[firewall.Client]firewall.Counter {
	out := make(map[firewall.Client]firewall.Counter, len(counters))
	for _, c := range counters {
		out[c.Client] = c
	}
	return out
}

// account charges the traffic since the last reading to the session's user.
func (m *Manager) account(ctx context.Context, s store.Session, c firewall.Counter) (store.Session, error) {
	u, err := m.Store.UserByID(ctx, s.UserID)
	if err != nil {
		return s, err
	}
	used := store.Bytes{
		Up: quota.Delta(s.LastUp, c.Up), Down: quota.Delta(s.LastDown, c.Down),
		LocalUp: quota.Delta(s.LastLocalUp, c.LocalUp), LocalDown: quota.Delta(s.LastLocalDown, c.LocalDown),
	}
	s.LastUp, s.LastDown, s.LastLocalUp, s.LastLocalDown = c.Up, c.Down, c.LocalUp, c.LocalDown
	if used != (store.Bytes{}) {
		s.LastSeen = m.now()
	}
	m.measure(s.ID, used)
	return s, m.Store.Account(ctx, s, quota.PeriodStart(u.Group.Period, m.now()), used)
}

// end charges the final traffic, then removes the session. The caller holds mu.
func (m *Manager) end(ctx context.Context, s store.Session, reason string) error {
	counters, err := m.FW.Counters(ctx)
	if err != nil {
		return err
	}
	cl := firewall.Client{MAC: s.MAC, IP: s.IP}
	if c, ok := counterMap(counters)[cl]; ok {
		if _, err := m.account(ctx, s, c); err != nil {
			return err
		}
	}
	// Revoke before closing the record: if it fails, the next tick retries.
	if err := m.FW.Revoke(ctx, cl); err != nil {
		return err
	}
	delete(m.shaped, s.ID)
	delete(m.readings, s.ID)
	if err := m.Store.SeenDevice(ctx, s.UserID, s.MAC, "", m.now()); err != nil {
		return err
	}
	if err := m.Store.EndSession(ctx, s.ID, reason, m.now()); err != nil {
		return err
	}
	if forgets[reason] {
		if err := errors.Join(m.Store.Forget(ctx, s.UserID, s.MAC, ""), m.Store.DeleteLogins(ctx, s.UserID, s.MAC)); err != nil {
			return err
		}
	}
	m.record(s.Username, "signed out: "+reason, cl)
	return nil
}

// Tick charges usage, restores firewall entries lost to a restart, removes
// unknown ones, and ends idle, disabled or exhausted sessions.
func (m *Manager) Tick(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	// Repeated each time, so a reloaded firewall gets the list back.
	networks, err := LocalNetworks(ctx, m.Store)
	if err != nil {
		return err
	}
	if err := m.FW.SetLocal(ctx, networks); err != nil {
		return err
	}
	// A failure here must not stop quotas being enforced; it is returned below.
	filterErr := m.setFilters(ctx)
	counters, err := m.FW.Counters(ctx)
	if err != nil {
		return err
	}
	active, err := m.Store.ActiveSessions(ctx)
	if err != nil {
		return err
	}
	seen := counterMap(counters)

	devices, err := m.Store.Devices(ctx)
	if err != nil {
		return err
	}
	approved := map[string]int64{}
	for _, d := range devices {
		approved[d.MAC] = d.UserID
	}
	// Devices to sign in by themselves. An administrator's approval wins.
	remembered, err := m.Store.Remembered(ctx, m.now().Add(-RememberFor))
	if err != nil {
		return err
	}
	signIn := map[string]int64{}
	maps.Copy(signIn, remembered)
	maps.Copy(signIn, approved)
	var errs []error
	var leases []dhcp.Lease
	leasesKnown := false
	if len(signIn) > 0 && m.Leases != nil {
		if leases, err = m.Leases(ctx); err != nil {
			errs = append(errs, err)
		} else {
			leasesKnown = true
		}
	}
	leased := map[firewall.Client]bool{}
	for _, l := range leases {
		leased[firewall.Client{MAC: l.MAC, IP: l.IP}] = true
	}

	var live []store.Session
	present := map[int64]firewall.Counter{} // sessions the firewall still knows
	for _, s := range active {
		cl := firewall.Client{MAC: s.MAC, IP: s.IP}
		c, ok := seen[cl]
		delete(seen, cl)
		if ok {
			present[s.ID] = c
		} else {
			// The firewall was reloaded. Zero the readings; the client is
			// added back below, after its speed limit.
			s.LastUp, s.LastDown, s.LastLocalUp, s.LastLocalDown = 0, 0, 0, 0
			c = firewall.Counter{Client: cl}
			delete(m.shaped, s.ID)
		}
		if s, err = m.account(ctx, s, c); err != nil {
			errs = append(errs, err)
			continue
		}
		live = append(live, s)
	}
	for cl := range seen {
		errs = append(errs, m.FW.Revoke(ctx, cl))
	}
	// Devices in use come before idle ones for the internet places.
	slices.SortStableFunc(live, func(a, b store.Session) int {
		switch {
		case m.idle(a) == m.idle(b):
			return 0
		case m.idle(a):
			return 1
		}
		return -1
	})
	// Check limits only after all of a user's devices have been charged.
	online := map[int64]int{} // sessions kept so far, oldest first, per user
	for _, s := range live {
		u, err := m.Store.UserByID(ctx, s.UserID)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		st, err := m.Status(ctx, u)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		// Approved devices are often quiet, so they stay while their lease
		// lasts instead of timing out.
		owner, ok := approved[s.MAC]
		auto := ok && owner == s.UserID
		by, err := m.Store.BlockedBy(ctx, s.UserID, s.MAC)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		reason := ""
		switch {
		case by != "":
			reason = "device blocked"
		case !u.Enabled:
			reason = "blocked by admin"
		case u.Expired(m.now()):
			reason = "account expired"
		case st.Blocked() && st.Closed:
			reason = "outside internet hours"
		case st.Blocked():
			reason = "quota exhausted"
		case auto && leasesKnown && !leased[firewall.Client{MAC: s.MAC, IP: s.IP}]:
			reason = "lease ended"
		case !auto && m.idle(s) && !(remembered[s.MAC] == s.UserID && leased[firewall.Client{MAC: s.MAC, IP: s.IP}]):
			reason = "idle"
		}
		if reason != "" {
			errs = append(errs, m.end(ctx, s, reason))
			continue
		}
		cl := firewall.Client{MAC: s.MAC, IP: s.IP}
		limit := u.Group.InternetDevices
		want := st.Internet() && (limit == 0 || online[u.ID] < limit)
		online[u.ID]++
		if err := m.shape(ctx, s.ID, cl, st); err != nil {
			errs = append(errs, err)
			continue
		}
		if c, ok := present[s.ID]; !ok || c.Internet != want {
			errs = append(errs, m.FW.Allow(ctx, cl, want))
		}
	}
	errs = append(errs, m.signInDevices(ctx, signIn, leases), filterErr)
	return errors.Join(errs...)
}
