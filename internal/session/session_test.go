package session

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"netration/internal/auth"
	"netration/internal/dhcp"
	"netration/internal/firewall"
	"netration/internal/store"
)

type fakeFW map[firewall.Client]firewall.Counter

// limits records what was last shaped for each client.
var limits = map[firewall.Client]firewall.Limit{}

func (f fakeFW) Shape(_ context.Context, c firewall.Client, l firewall.Limit) error {
	limits[c] = l
	return nil
}

func (f fakeFW) Allow(_ context.Context, c firewall.Client, internet bool) error {
	x, ok := f[c]
	if !ok {
		x = firewall.Counter{Client: c}
	}
	if x.Internet = internet; !internet {
		x.Up, x.Down = 0, 0
	}
	f[c] = x
	return nil
}
func (f fakeFW) SetLocal(context.Context, []string) error          { return nil }
func (f fakeFW) Revoke(_ context.Context, c firewall.Client) error { delete(f, c); return nil }
func (f fakeFW) Counters(context.Context) ([]firewall.Counter, error) {
	var out []firewall.Counter
	for _, c := range f {
		out = append(out, c)
	}
	return out, nil
}
func (f fakeFW) use(c firewall.Client, up, down uint64) {
	x := f[c]
	x.Client, x.Up, x.Down = c, up, down
	f[c] = x
}
func (f fakeFW) useLocal(c firewall.Client, up, down uint64) {
	x := f[c]
	x.Client, x.LocalUp, x.LocalDown = c, up, down
	f[c] = x
}

var (
	phone  = firewall.Client{MAC: "aa:aa:aa:aa:aa:01", IP: "10.0.0.1"}
	laptop = firewall.Client{MAC: "aa:aa:aa:aa:aa:02", IP: "10.0.0.2"}
	tablet = firewall.Client{MAC: "aa:aa:aa:aa:aa:03", IP: "10.0.0.3"}
)

const password = "correct-horse"

func setup(t *testing.T) (*Manager, fakeFW, store.User) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.AddGroup(ctx, store.Group{Name: "staff", QuotaBytes: 1000, Period: "daily", DeviceLimit: 2}); err != nil {
		t.Fatal(err)
	}
	groups, _ := st.Groups(ctx)
	hash, _ := auth.Hash(password)
	if err := st.AddUser(ctx, "asha", hash, groups[0].ID); err != nil {
		t.Fatal(err)
	}
	u, _ := st.UserByName(ctx, "asha")
	fw := fakeFW{}
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	m := &Manager{Store: st, FW: fw, Location: time.UTC, IdleTimeout: time.Hour, Now: func() time.Time { return now }}
	return m, fw, u
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func used(t *testing.T, m *Manager, u store.User) uint64 {
	t.Helper()
	st, err := m.Status(context.Background(), u)
	check(t, err)
	return st.Used
}

func TestLoginRejections(t *testing.T) {
	m, fw, u := setup(t)
	ctx := context.Background()
	if err := m.Login(ctx, "asha", "wrong-password", phone); !errors.Is(err, ErrCredentials) {
		t.Errorf("bad password: %v", err)
	}
	if err := m.Login(ctx, "nobody", password, phone); !errors.Is(err, ErrCredentials) {
		t.Errorf("unknown user: %v", err)
	}
	check(t, m.Login(ctx, "asha", password, phone))
	check(t, m.Login(ctx, "asha", password, laptop))
	if err := m.Login(ctx, "asha", password, tablet); !errors.Is(err, ErrDeviceLimit) {
		t.Errorf("third device: %v", err)
	}
	check(t, m.Login(ctx, "asha", password, phone)) // signing in again is not a new device
	check(t, m.SetEnabled(ctx, u.ID, false))
	if len(fw) != 0 {
		t.Errorf("disabled user still allowed: %v", fw)
	}
	if err := m.Login(ctx, "asha", password, phone); !errors.Is(err, ErrDisabled) {
		t.Errorf("disabled: %v", err)
	}
}

func TestQuotaSharedAcrossDevicesAndTopUp(t *testing.T) {
	m, fw, u := setup(t)
	ctx := context.Background()
	check(t, m.Login(ctx, "asha", password, phone))
	check(t, m.Login(ctx, "asha", password, laptop))

	fw.use(phone, 100, 300)
	check(t, m.Tick(ctx))
	check(t, m.Tick(ctx)) // the same reading is not charged twice
	if got := used(t, m, u); got != 400 {
		t.Fatalf("used %d, want 400", got)
	}
	fw.use(laptop, 50, 550)
	check(t, m.Tick(ctx))
	if len(fw) != 0 {
		t.Fatalf("exhausted user still allowed: %v", fw)
	}
	if err := m.Login(ctx, "asha", password, phone); !errors.Is(err, ErrExhausted) {
		t.Fatalf("login when exhausted: %v", err)
	}
	check(t, m.TopUp(ctx, u.ID, 500))
	check(t, m.Login(ctx, "asha", password, phone))
}

func TestFirewallReloadAndOrphans(t *testing.T) {
	m, fw, u := setup(t)
	ctx := context.Background()
	check(t, m.Login(ctx, "asha", password, phone))
	fw.use(phone, 0, 200)
	check(t, m.Tick(ctx))

	delete(fw, phone) // reload wipes the sets
	fw.use(tablet, 1, 1)
	check(t, m.Tick(ctx))
	if _, ok := fw[phone]; !ok {
		t.Error("session not restored")
	}
	if _, ok := fw[tablet]; ok {
		t.Error("unknown client not removed")
	}
	fw.use(phone, 0, 300) // above the old reading: all of it is new
	check(t, m.Tick(ctx))
	if got := used(t, m, u); got != 500 {
		t.Errorf("used %d, want 500", got)
	}
}

func TestFinalUsageAndIdle(t *testing.T) {
	m, fw, u := setup(t)
	ctx := context.Background()
	check(t, m.Login(ctx, "asha", password, phone))
	fw.use(phone, 10, 20)
	s, ok, err := m.SessionFor(ctx, phone)
	check(t, err)
	if !ok {
		t.Fatal("no session")
	}
	check(t, m.End(ctx, s.ID, "logout"))
	if got := used(t, m, u); got != 30 {
		t.Errorf("final traffic lost: used %d", got)
	}

	check(t, m.Login(ctx, "asha", password, phone))
	later := m.now().Add(2 * time.Hour)
	m.Now = func() time.Time { return later }
	check(t, m.Tick(ctx))
	if len(fw) != 0 {
		t.Error("idle session still allowed")
	}
}

func TestSpeedLimitAndThrottle(t *testing.T) {
	m, fw, u := setup(t)
	ctx := context.Background()
	clear(limits)
	check(t, m.Store.SetGroupRules(ctx, u.Group.ID, store.Rules{
		DownKbps: 8000, ExhaustAction: store.Throttle, ThrottleKbps: 500}))
	check(t, m.Login(ctx, "asha", password, phone))
	normal := firewall.Limit{Class: uint32(u.ID), DownKbps: 8000}
	if limits[phone] != normal {
		t.Fatalf("at login: %+v", limits[phone])
	}

	fw.use(phone, 0, 1500)
	check(t, m.Tick(ctx))
	slow := firewall.Limit{Class: uint32(u.ID), DownKbps: 500, UpKbps: 500}
	if _, online := fw[phone]; !online || limits[phone] != slow {
		t.Fatalf("exhausted: online=%v limit=%+v", online, limits[phone])
	}
	check(t, m.Login(ctx, "asha", password, laptop)) // may still sign in, slowly
	if limits[laptop] != slow {
		t.Errorf("second device: %+v", limits[laptop])
	}

	check(t, m.TopUp(ctx, u.ID, 5000))
	check(t, m.Tick(ctx))
	if limits[phone] != normal || limits[laptop] != normal {
		t.Errorf("after top up: %+v %+v", limits[phone], limits[laptop])
	}

	clear(limits)
	delete(fw, phone) // a reload must bring the limit back too
	check(t, m.Tick(ctx))
	if limits[phone] != normal {
		t.Errorf("after reload: %+v", limits[phone])
	}
}

func TestApprovedDevices(t *testing.T) {
	m, fw, u := setup(t)
	ctx := context.Background()
	leases := []dhcp.Lease{{MAC: tablet.MAC, IP: tablet.IP}}
	m.Leases = func(context.Context) ([]dhcp.Lease, error) { return leases, nil }

	check(t, m.Tick(ctx))
	if len(fw) != 0 {
		t.Fatal("unapproved device put online")
	}
	check(t, m.ApproveDevice(ctx, store.Device{MAC: tablet.MAC, UserID: u.ID, Label: "printer"}))
	check(t, m.Tick(ctx))
	if _, ok := fw[tablet]; !ok {
		t.Fatal("approved device not online")
	}
	later := m.now().Add(2 * time.Hour)
	m.Now = func() time.Time { return later }
	check(t, m.Tick(ctx))
	if _, ok := fw[tablet]; !ok {
		t.Error("quiet approved device timed out")
	}

	leases[0].IP = "10.0.0.9" // a new address moves the session
	check(t, m.Tick(ctx))
	moved := firewall.Client{MAC: tablet.MAC, IP: "10.0.0.9"}
	if _, ok := fw[moved]; !ok || len(fw) != 1 {
		t.Errorf("after address change: %v", fw)
	}
	check(t, m.RemoveDevice(ctx, tablet.MAC))
	check(t, m.Tick(ctx))
	if len(fw) != 0 {
		t.Errorf("removed device still online: %v", fw)
	}
}

// localSetup adds a local network and gives the group separate local limits.
func localSetup(t *testing.T, r store.Rules) (*Manager, fakeFW, store.User) {
	t.Helper()
	ctx := context.Background()
	m, fw, u := setup(t)
	check(t, m.Store.SetSetting(ctx, LocalSetting, "192.168.1.0/24"))
	check(t, m.Store.SetGroupRules(ctx, u.Group.ID, r))
	u, err := m.Store.UserByID(ctx, u.ID)
	check(t, err)
	return m, fw, u
}

func TestLocalTrafficIsCountedApart(t *testing.T) {
	ctx := context.Background()
	m, fw, u := localSetup(t, store.Rules{LocalQuotaBytes: 5000, ExhaustAction: store.Block})
	check(t, m.Login(ctx, "asha", password, phone))
	fw.useLocal(phone, 100, 1900)
	fw.use(phone, 10, 20)
	check(t, m.Tick(ctx))
	st, err := m.Status(ctx, u)
	check(t, err)
	if st.Used != 30 || st.LocalUsed != 2000 {
		t.Fatalf("internet %d, local %d", st.Used, st.LocalUsed)
	}

	// Out of internet quota: still online, local network only.
	fw.use(phone, 0, 2000)
	check(t, m.Tick(ctx))
	if c, ok := fw[phone]; !ok || c.Internet {
		t.Fatalf("want local only, got %+v (online %v)", c, ok)
	}
	// Signing in again is allowed for the local network.
	check(t, m.Login(ctx, "asha", password, laptop))
	if fw[laptop].Internet {
		t.Fatal("a new device got internet with no internet quota")
	}
	// A top up brings the internet back without signing in again.
	check(t, m.TopUp(ctx, u.ID, 10_000))
	check(t, m.Tick(ctx))
	if !fw[phone].Internet {
		t.Fatal("internet did not return after a top up")
	}
	// Both quotas gone: signed out.
	check(t, m.Store.SetGroupAllowance(ctx, u.Group.ID, 1, 2))
	check(t, m.TopUp(ctx, u.ID, 0))
	fw.use(phone, 0, 50_000)
	fw.useLocal(phone, 100, 9000)
	check(t, m.Tick(ctx))
	if len(fw) != 0 {
		t.Fatalf("still online with no quota: %+v", fw)
	}
}

func TestInternetDeviceLimit(t *testing.T) {
	ctx := context.Background()
	m, fw, _ := localSetup(t, store.Rules{InternetDevices: 1, ExhaustAction: store.Block})
	check(t, m.Login(ctx, "asha", password, phone))
	check(t, m.Login(ctx, "asha", password, laptop))
	if !fw[phone].Internet || fw[laptop].Internet {
		t.Fatalf("want internet on the first device only: %+v", fw)
	}
	check(t, m.Tick(ctx))
	if !fw[phone].Internet || fw[laptop].Internet {
		t.Fatalf("after a tick: %+v", fw)
	}
	// When the first device leaves, the next one takes its place.
	s, ok, err := m.SessionFor(ctx, phone)
	check(t, err)
	if !ok {
		t.Fatal("phone has no session")
	}
	check(t, m.End(ctx, s.ID, "test"))
	check(t, m.Tick(ctx))
	if !fw[laptop].Internet {
		t.Fatal("the second device did not get internet")
	}
}

func TestBlockDevice(t *testing.T) {
	ctx := context.Background()
	m, fw, u := setup(t)
	check(t, m.Login(ctx, "asha", password, phone))
	check(t, m.Login(ctx, "asha", password, laptop))
	check(t, m.BlockDevice(ctx, u.ID, phone.MAC, store.ByUser))
	if _, online := fw[phone]; online || len(fw) != 1 {
		t.Fatalf("only the blocked device should be offline: %+v", fw)
	}
	if err := m.Login(ctx, "asha", password, phone); !errors.Is(err, ErrDeviceBlocked) {
		t.Fatalf("blocked device signed in: %v", err)
	}
	check(t, m.UnblockDevice(ctx, u.ID, phone.MAC, store.ByUser))
	check(t, m.Login(ctx, "asha", password, phone))

	// The user can neither lift nor take over an administrator's block.
	check(t, m.BlockDevice(ctx, u.ID, phone.MAC, store.ByAdmin))
	check(t, m.BlockDevice(ctx, u.ID, phone.MAC, store.ByUser))
	if err := m.UnblockDevice(ctx, u.ID, phone.MAC, store.ByUser); !errors.Is(err, ErrAdminBlock) {
		t.Fatalf("user lifted an admin block: %v", err)
	}
	check(t, m.UnblockDevice(ctx, u.ID, phone.MAC, store.ByAdmin))
	// A device the account has never used cannot be blocked.
	if err := m.BlockDevice(ctx, u.ID, tablet.MAC, store.ByUser); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown device: %v", err)
	}
}

// remembering sets up a manager whose DHCP server lists the given devices.
func remembering(t *testing.T, leased ...firewall.Client) (*Manager, fakeFW, store.User, *time.Time) {
	t.Helper()
	m, fw, u := setup(t)
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	m.Now = func() time.Time { return now }
	m.Leases = func(context.Context) ([]dhcp.Lease, error) {
		var out []dhcp.Lease
		for _, c := range leased {
			out = append(out, dhcp.Lease{MAC: c.MAC, IP: c.IP})
		}
		return out, nil
	}
	return m, fw, u, &now
}

func TestRememberedDevice(t *testing.T) {
	ctx := context.Background()
	m, fw, u, now := remembering(t, phone)
	check(t, m.Login(ctx, "asha", password, phone))
	check(t, m.Remember(ctx, u.ID, phone.MAC))
	*now = now.Add(3 * time.Hour)
	check(t, m.Tick(ctx))
	if _, on := fw[phone]; !on {
		t.Fatal("a remembered device was signed out for being idle")
	}
	// A restart or a quota cut-off does not forget it; signing out does.
	s, _, err := m.SessionFor(ctx, phone)
	check(t, err)
	check(t, m.End(ctx, s.ID, "quota exhausted"))
	check(t, m.Tick(ctx))
	if _, on := fw[phone]; !on {
		t.Fatal("did not reconnect by itself")
	}
	s, _, err = m.SessionFor(ctx, phone)
	check(t, err)
	check(t, m.End(ctx, s.ID, "logout"))
	check(t, m.Tick(ctx))
	if len(fw) != 0 {
		t.Fatal("reconnected after signing out")
	}
	// Unused for too long, it is forgotten.
	check(t, m.Login(ctx, "asha", password, phone))
	check(t, m.Remember(ctx, u.ID, phone.MAC))
	s, _, err = m.SessionFor(ctx, phone)
	check(t, err)
	check(t, m.End(ctx, s.ID, "quota exhausted"))
	*now = now.Add(RememberFor + time.Hour)
	check(t, m.Tick(ctx))
	if len(fw) != 0 {
		t.Fatal("still remembered after a month unused")
	}
}

func TestIdleRememberedDeviceGivesUpItsPlace(t *testing.T) {
	ctx := context.Background()
	m, fw, u, now := remembering(t, phone, laptop)
	check(t, m.Login(ctx, "asha", password, phone))
	check(t, m.Remember(ctx, u.ID, phone.MAC))
	check(t, m.Login(ctx, "asha", password, laptop))
	check(t, m.Remember(ctx, u.ID, laptop.MAC))
	if err := m.Login(ctx, "asha", password, tablet); !errors.Is(err, ErrDeviceLimit) {
		t.Fatalf("over the limit while both are in use: %v", err)
	}
	*now = now.Add(2 * time.Hour)
	fw.use(laptop, 10, 10)
	check(t, m.Tick(ctx))
	check(t, m.Login(ctx, "asha", password, tablet))
	if _, on := fw[phone]; on || len(fw) != 2 {
		t.Fatalf("the idle phone should have made room: %+v", fw)
	}
}

func TestSetPassword(t *testing.T) {
	ctx := context.Background()
	m, fw, u, _ := remembering(t, phone, laptop)
	for _, c := range []firewall.Client{phone, laptop} {
		check(t, m.Login(ctx, "asha", password, c))
		check(t, m.Remember(ctx, u.ID, c.MAC))
	}
	if m.SetPassword(ctx, u.ID, "short", "") == nil {
		t.Fatal("accepted a short password")
	}
	check(t, m.SetPassword(ctx, u.ID, "a-new-password", phone.MAC))
	check(t, m.Tick(ctx))
	if _, on := fw[phone]; !on || len(fw) != 1 {
		t.Fatalf("only the device that changed it should stay: %+v", fw)
	}
	if err := m.Login(ctx, "asha", password, laptop); !errors.Is(err, ErrCredentials) {
		t.Fatalf("old password: %v", err)
	}
}

func TestUserSpeedLimit(t *testing.T) {
	m, _, u := setup(t)
	ctx := context.Background()
	if err := m.Store.SetGroupRules(ctx, u.Group.ID, store.Rules{DownKbps: 8000, ExhaustAction: store.Throttle, ThrottleKbps: 500}); err != nil {
		t.Fatal(err)
	}
	if err := m.Login(ctx, "asha", password, phone); err != nil {
		t.Fatal(err)
	}
	check := func(down, up uint32) {
		t.Helper()
		if err := m.Tick(ctx); err != nil {
			t.Fatal(err)
		}
		if l := limits[phone]; l.DownKbps != down || l.UpKbps != up || l.LocalDownKbps != 0 || l.LocalUpKbps != 0 {
			t.Fatalf("limit = %+v, want down %d up %d", l, down, up)
		}
	}
	set := func(down, up uint32) {
		t.Helper()
		if err := m.Store.SetUserSpeed(ctx, u.ID, down, up); err != nil {
			t.Fatal(err)
		}
	}
	set(2000, 1000)
	check(2000, 1000)
	set(20000, 0) // cannot exceed the group
	check(8000, 0)
	set(0, 0)
	check(8000, 0)
	set(300, 1000)
	u, err := m.Store.UserByID(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := (Status{User: u, Throttled: true}).limit(); got.DownKbps != 300 || got.UpKbps != 500 {
		t.Fatalf("out of quota: %+v", got)
	}
	if err := m.Store.SetUserSpeed(ctx, 999, 1, 1); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown user: %v", err)
	}
}

func TestDeleteUser(t *testing.T) {
	m, fw, u := setup(t)
	ctx := context.Background()
	if err := m.Login(ctx, "asha", password, phone); err != nil {
		t.Fatal(err)
	}
	// Give every table that refers to the user something to hold.
	fw.use(phone, 10, 10)
	if err := errors.Join(m.Tick(ctx), m.TopUp(ctx, u.ID, 5),
		m.Store.SaveDevice(ctx, store.Device{MAC: laptop.MAC, UserID: u.ID}),
		m.Store.CreateLogin(ctx, u.ID, phone.MAC, "token", time.Now(), time.Now().Add(time.Hour)),
		m.Store.CountSites(ctx, []store.SiteLookup{{UserID: u.ID, Domain: "example.com", Time: time.Now()}})); err != nil {
		t.Fatal(err)
	}
	if err := m.DeleteUser(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := fw[phone]; ok {
		t.Error("still online")
	}
	if _, err := m.Store.UserByID(ctx, u.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("user still there: %v", err)
	}
	if err := m.Tick(ctx); err != nil {
		t.Fatal(err)
	}
}
