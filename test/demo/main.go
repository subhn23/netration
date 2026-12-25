// Command demo runs the real screens with made-up data and a pretend firewall,
// to look at the interface on a machine without Linux. It listens on this
// computer only and changes nothing on the network.
//
//	go run ./test/demo
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"netration/internal/auth"
	"netration/internal/backup"
	"netration/internal/dhcp"
	"netration/internal/events"
	"netration/internal/firewall"
	"netration/internal/logs"
	"netration/internal/quota"
	"netration/internal/session"
	"netration/internal/store"
	"netration/internal/web"
)

const (
	adminAddr  = "127.0.0.1:9190"
	portalAddr = "127.0.0.1:8543"
	logAddr    = "127.0.0.1:9528"
	password   = "demo-password-only"
)

// network pretends to be the firewall, the DHCP server and the agent.
type network struct {
	mu      sync.Mutex
	clients map[firewall.Client]firewall.Counter
	pending []events.Event
}

func (n *network) Allow(_ context.Context, c firewall.Client, internet bool) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	x := n.clients[c]
	x.Client, x.Internet = c, internet
	if !internet {
		x.Up, x.Down = 0, 0
	}
	n.clients[c] = x
	return nil
}

func (n *network) SetLocal(context.Context, []string) error { return nil }

func (n *network) Revoke(_ context.Context, c firewall.Client) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	delete(n.clients, c)
	return nil
}

func (n *network) Shape(context.Context, firewall.Client, firewall.Limit) error { return nil }

// Counters adds some made-up traffic each time.
func (n *network) Counters(context.Context) ([]firewall.Counter, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	var out []firewall.Counter
	for key, c := range n.clients {
		if c.Internet {
			c.Down += rand.Uint64N(2_000_000)
			c.Up += rand.Uint64N(200_000)
		}
		c.LocalDown += rand.Uint64N(5_000_000)
		c.LocalUp += rand.Uint64N(500_000)
		n.clients[key] = c
		out = append(out, c)
		if rand.IntN(3) == 0 {
			dst := fmt.Sprintf("198.51.100.%d", 1+rand.IntN(200))
			n.pending = append(n.pending, events.Event{Time: time.Now(), Kind: "conn", IP: c.IP,
				Msg: "tcp to " + dst + ":443", Dst: dst, Port: "443", Proto: "tcp"})
		}
	}
	return out, nil
}

func (n *network) Events(context.Context) (events.Batch, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := events.Batch{Events: n.pending}
	n.pending = nil
	return out, nil
}

var leases = []dhcp.Lease{
	{MAC: "02:00:00:00:00:11", IP: "10.20.0.11", Hostname: "asha-phone"},
	{MAC: "02:00:00:00:00:12", IP: "10.20.0.12", Hostname: "ravi-laptop"},
	{MAC: "02:00:00:00:00:20", IP: "10.20.0.20", Hostname: "office-printer"},
}

func (n *network) Apply(context.Context, dhcp.Config) error { return nil }

func (n *network) Status(context.Context) (dhcp.Status, error) {
	return dhcp.Status{Running: true, Leases: leases,
		Networks: []dhcp.Network{{Interface: "lan0", Gateway: netip.MustParsePrefix("10.20.0.1/22")}}}, nil
}

func seed(ctx context.Context, st *store.Store) error {
	groups := []store.Group{
		{Name: "Staff", QuotaBytes: 50e9, Period: "monthly", DeviceLimit: 3, Rules: store.Rules{DownKbps: 20000, UpKbps: 10000, InternetDevices: 1, LocalDownKbps: 100000}},
		{Name: "Guests", QuotaBytes: 2e9, Period: "daily", DeviceLimit: 1,
			Rules: store.Rules{DownKbps: 4000, UpKbps: 2000, ExhaustAction: store.Throttle, ThrottleKbps: 512,
				LocalQuotaBytes: 10e9}},
		{Name: "Devices", QuotaBytes: 5e9, Period: "monthly", DeviceLimit: 5},
	}
	for _, g := range groups {
		if err := st.AddGroup(ctx, g); err != nil {
			return err
		}
	}
	hash, err := auth.Hash(password)
	if err != nil {
		return err
	}
	all, err := st.Groups(ctx)
	if err != nil {
		return err
	}
	ids := map[string]int64{}
	for _, g := range all {
		ids[g.Name] = g.ID
	}
	for _, u := range [][2]string{{"asha", "Staff"}, {"ravi", "Staff"}, {"guest1", "Guests"}, {"printers", "Devices"}} {
		if err := st.AddUser(ctx, u[0], hash, ids[u[1]]); err != nil {
			return err
		}
	}
	return nil
}

// history fills the last 30 days with made-up traffic, busier in office hours.
func history(ctx context.Context, st *store.Store) error {
	users, err := st.Users(ctx)
	if err != nil {
		return err
	}
	now := time.Now()
	for back := 30 * 24; back > 0; back-- {
		at := now.Add(-time.Duration(back) * time.Hour)
		busy := uint64(1)
		if h := at.Hour(); h >= 9 && h < 19 {
			busy = 8
		}
		for i, u := range users {
			weight := uint64(len(users) - i)
			down := rand.Uint64N(3_000_000) * busy * weight
			local := rand.Uint64N(6_000_000) * busy * uint64(1+i)
			s := store.Session{UserID: u.ID, LastSeen: at}
			if err := st.Account(ctx, s, quota.PeriodStart(u.Group.Period, at),
				store.Bytes{Up: down / 7, Down: down, LocalUp: local / 9, LocalDown: local}); err != nil {
				return err
			}
		}
	}
	return nil
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	dir, err := os.MkdirTemp("", "netration-demo-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	st, err := store.Open(dir + "/demo.db")
	if err != nil {
		return err
	}
	defer st.Close()
	if err := seed(ctx, st); err != nil {
		return err
	}

	if err := history(ctx, st); err != nil {
		return err
	}

	if err := st.SetSetting(ctx, "dhcp",
		`{"enabled":true,"range_start":"10.20.0.10","range_end":"10.20.3.250","lease_hours":8,"log_queries":true}`); err != nil {
		return err
	}

	if err := st.SetSetting(ctx, session.LocalSetting, "192.168.1.0/24"); err != nil {
		return err
	}

	// Made-up lookups for the Websites page.
	var lookups []store.SiteLookup
	people, err := st.Users(ctx)
	if err != nil {
		return err
	}
	for _, u := range people {
		for _, domain := range []string{"google.com", "youtube.com", "whatsapp.net", "instagram.com", "github.com",
			"wikipedia.org", "amazon.in", "gstatic.com", "example.org"} {
			for range rand.IntN(40) {
				lookups = append(lookups, store.SiteLookup{UserID: u.ID, Domain: domain, Time: time.Now()})
			}
		}
	}
	if err := st.CountSites(ctx, lookups); err != nil {
		return err
	}

	// Devices asha used earlier, to fill the device list.
	if u, err := st.UserByName(ctx, "asha"); err != nil {
		return err
	} else {
		for _, d := range []struct {
			mac, host, agent string
			ago              time.Duration
		}{
			{"02:00:00:00:00:11", "asha-phone", "Mozilla/5.0 (iPhone; CPU iPhone OS 18_2 like Mac OS X) Version/18.2 Mobile/15E148 Safari/604.1", time.Hour},
			{"3c:22:fb:00:00:31", "asha-laptop", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/130.0 Safari/537.36 Edg/130.0", 20 * time.Hour},
			{"da:a1:19:00:00:47", "", "Mozilla/5.0 (Linux; Android 14; SM-X700) Chrome/130.0 Safari/537.36", 72 * time.Hour},
		} {
			if err := st.SeenDevice(ctx, u.ID, d.mac, d.host, time.Now().Add(-d.ago)); err != nil {
				return err
			}
			if err := st.SetDeviceAgent(ctx, u.ID, d.mac, d.agent); err != nil {
				return err
			}
		}
	}

	// One blocked account, to show what blocking looks like.
	if u, err := st.UserByName(ctx, "guest1"); err != nil {
		return err
	} else if err := st.SetUserEnabled(ctx, u.ID, false); err != nil {
		return err
	}

	net := &network{clients: map[firewall.Client]firewall.Counter{}}
	vl := &logs.Server{Binary: "victoria-logs", Dir: dir + "/logs", Listen: logAddr}
	logging := &web.Logging{Store: st, Server: vl, Events: net.Events, Location: time.Local,
		Shipper: &logs.Shipper{Store: logs.Client{URL: "http://" + logAddr}}}
	if err := logging.Load(ctx); err != nil {
		return err
	}
	sessions := &session.Manager{Store: st, FW: net, Location: time.Local, Record: logging.Record,
		Leases: func(context.Context) ([]dhcp.Lease, error) { return leases, nil }}
	admin := &web.Admin{Sessions: sessions, DHCP: net, PortalURL: "http://" + portalAddr, Logs: logging,
		Backup: &backup.Runner{Store: st, DB: dir + "/demo.db"}, DataDir: dir}
	if err := admin.Bootstrap(ctx, password); err != nil {
		return err
	}
	// The portal treats whoever opens it as one sample device.
	portal := &web.Portal{Sessions: sessions, URL: "http://" + portalAddr, Record: logging.Record,
		MACFor: func(string) (string, error) { return "02:00:00:00:00:99", nil }}

	portal.Admin = admin

	var wg sync.WaitGroup
	// Stop the workers before waiting, or an early error would hang here.
	defer func() {
		stop()
		wg.Wait()
	}()
	for _, f := range []func(context.Context){vl.Run, logging.Shipper.Run, logging.Run, admin.Watch} {
		wg.Go(func() { f(ctx) })
	}
	for i, user := range []string{"asha", "ravi"} {
		c := firewall.Client{MAC: leases[i].MAC, IP: leases[i].IP}
		if err := sessions.Login(ctx, user, password, c); err != nil {
			return err
		}
	}
	wg.Go(func() {
		for ctx.Err() == nil {
			if err := sessions.Tick(ctx); err != nil && ctx.Err() == nil {
				log.Print(err)
			}
			select {
			case <-ctx.Done():
			case <-time.After(3 * time.Second):
			}
		}
	})

	errs := make(chan error, 2)
	for addr, h := range map[string]http.Handler{adminAddr: admin.Handler(), portalAddr: portal.Handler()} {
		server := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 5 * time.Second}
		go func() { errs <- server.ListenAndServe() }()
		defer server.Close()
	}
	log.Printf("admin  http://%s  (admin / %s)", adminAddr, password)
	log.Printf("portal http://%s  (asha, ravi or guest1 / %s)", portalAddr, password)
	select {
	case <-ctx.Done():
		return nil
	case err := <-errs:
		stop()
		return errors.Join(err)
	}
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
