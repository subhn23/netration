// Command netration runs the quota gateway.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata"

	"netration/internal/agent"
	"netration/internal/backup"
	"netration/internal/dhcp"
	"netration/internal/events"
	"netration/internal/firewall"
	"netration/internal/logs"
	"netration/internal/session"
	"netration/internal/store"
	"netration/internal/web"
)

const usage = `usage: netration <command> [flags]

  agent   apply the firewall and serve commands (needs root)
  web     run the portal, admin screen and quota engine
  backup  copy the database to a new file (safe while running)
  restore replace the database with a backup (stop netration-web first)

Run "netration <command> -h" for flags.`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	var err error
	switch os.Args[1] {
	case "agent":
		err = runAgent(ctx, os.Args[2:])
	case "web":
		err = runWeb(ctx, os.Args[2:])
	case "backup":
		err = runBackup(ctx, os.Args[2:])
	case "restore":
		err = runRestore(ctx, os.Args[2:])
	default:
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		slog.Error("netration stopped", "err", err)
		os.Exit(1)
	}
}

const defaultDB = "/var/lib/netration/netration.db"

func runBackup(ctx context.Context, args []string) error {
	f := flag.NewFlagSet("backup", flag.ExitOnError)
	db := f.String("db", defaultDB, "database file")
	dir := f.String("dir", ".", "directory for the backup")
	keep := f.Int("keep", 0, "delete all but this many of the newest backups in -dir (0 keeps all)")
	f.Parse(args)
	// Opening a missing database would create it.
	if _, err := os.Stat(*db); err != nil {
		return err
	}
	st, err := store.Open(*db)
	if err != nil {
		return err
	}
	defer st.Close()
	runner := &backup.Runner{Store: st, DB: *db}
	public, err := runner.PublicKey(ctx)
	if err != nil {
		return err
	}
	// Until there is a key, backups are plain copies that stay on this machine.
	ext := ".db"
	if public != "" {
		ext = ".age"
	}
	out := filepath.Join(*dir, backup.Name(time.Now(), ext))
	if public == "" {
		err = store.Backup(ctx, *db, out)
	} else {
		err = writeEncrypted(ctx, *db, public, out)
	}
	if err != nil {
		return err
	}
	fmt.Println(out)
	if err := prune(*dir, *keep); err != nil {
		return err
	}
	if public == "" {
		return nil
	}
	return runner.Upload(ctx, out)
}

func writeEncrypted(ctx context.Context, db, public, out string) error {
	f, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err := errors.Join(backup.Encrypt(ctx, db, public, f), f.Close()); err != nil {
		os.Remove(out)
		return err
	}
	return nil
}

// prune deletes all but the newest keep backups in dir. 0 keeps all.
func prune(dir string, keep int) error {
	if keep < 1 {
		return nil
	}
	old, err := filepath.Glob(filepath.Join(dir, "netration-????????-??????.*"))
	if err != nil {
		return err
	}
	old = slices.DeleteFunc(old, func(name string) bool {
		ext := filepath.Ext(name)
		return ext != ".db" && ext != ".age"
	})
	slices.Sort(old) // the names sort by date
	for ; len(old) > keep; old = old[1:] {
		if err := os.Remove(old[0]); err != nil {
			return err
		}
	}
	return nil
}

func runRestore(ctx context.Context, args []string) error {
	f := flag.NewFlagSet("restore", flag.ExitOnError)
	db := f.String("db", defaultDB, "database file to replace")
	key := f.String("key", "", "key file, for an encrypted backup")
	f.Parse(args)
	if f.NArg() != 1 {
		return errors.New("usage: netration restore [-db file] [-key key-file] backup-file")
	}
	from := f.Arg(0)
	encrypted, err := backup.Encrypted(from)
	if err != nil {
		return err
	}
	if encrypted {
		if *key == "" {
			return errors.New("this backup is encrypted: give the key file with -key")
		}
		dir, err := os.MkdirTemp("", "netration-restore-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		plain := filepath.Join(dir, "backup.db")
		if err := backup.Decrypt(from, *key, plain); err != nil {
			return err
		}
		from = plain
	}
	kept, err := store.Restore(ctx, from, *db)
	if err != nil {
		return err
	}
	fmt.Println("restored; everyone has to sign in again")
	if kept != "" {
		fmt.Println("the previous database is at", kept)
	}
	return nil
}

func port(addr string) (int, error) {
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(p)
}

func runAgent(ctx context.Context, args []string) error {
	f := flag.NewFlagSet("agent", flag.ExitOnError)
	lan := f.String("lan", "lan0", "interfaces facing users, separated by commas (VLAN interfaces too)")
	wan := f.String("wan", "wan0", "interface facing the internet")
	nat := f.Bool("nat", true, "hide client addresses behind the WAN address; -nat=false needs routes to the client networks on the edge router")
	socket := f.String("socket", "/run/netration/agent.sock", "control socket")
	socketGroup := f.Int("socket-gid", -1, "group allowed to use the socket (the web process's group)")
	redirect := f.String("redirect", ":8080", "the web process's -redirect address")
	portalAddr := f.String("portal", ":8443", "the web process's -portal address")
	stateDir := f.String("state-dir", "/var/lib/netration-agent", "directory for the DHCP configuration and leases")
	syslogAddr := f.String("syslog", ":5514", "the web process's -syslog address")
	f.Parse(args)

	cfg := firewall.Config{LANs: interfaces(*lan), WAN: *wan, NoNAT: !*nat}
	var err error
	if cfg.PortalPort, err = port(*redirect); err != nil {
		return err
	}
	https, err := port(*portalAddr)
	if err != nil {
		return err
	}
	cfg.LANPorts = []int{https}
	if *syslogAddr != "" {
		if cfg.SyslogPort, err = port(*syslogAddr); err != nil {
			return err
		}
	}

	nft := firewall.NFT{Config: cfg}
	if err := nft.Apply(ctx); err != nil {
		return err
	}
	if others, err := nft.OtherForwardDrops(ctx); err != nil {
		slog.Warn("could not check for other firewalls", "err", err)
	} else if len(others) > 0 {
		slog.Warn("another firewall drops forwarded traffic and may block signed-in users (is Docker installed?)", "chains", others)
	}
	// The rules stay loaded when the agent exits, so the gateway stays closed.
	if err := os.WriteFile("/proc/sys/net/ipv4/ip_forward", []byte("1"), 0o644); err != nil {
		slog.Warn("could not enable IPv4 forwarding; set net.ipv4.ip_forward=1", "err", err)
	}

	if err := os.Remove(*socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	old := syscall.Umask(0o117) // socket is created as 0660
	l, err := net.Listen("unix", *socket)
	syscall.Umask(old)
	if err != nil {
		return err
	}
	if *socketGroup >= 0 {
		if err := os.Chown(*socket, -1, *socketGroup); err != nil {
			return err
		}
	}
	// dnsmasq drops to an unprivileged user and must be able to reach its files.
	if err := os.MkdirAll(*stateDir, 0o755); err != nil {
		return err
	}
	buffer := &events.Buffer{}
	supervisor := &dhcp.Supervisor{LANs: cfg.LANs, Dir: *stateDir, Log: buffer.LineWriter(os.Stderr)}
	go buffer.WatchConnections(ctx, supervisor.Subnets)
	supervised := make(chan struct{})
	go func() {
		defer close(supervised)
		supervisor.Run(ctx)
	}()
	slog.Info("agent ready", "lan", *lan, "wan", *wan, "nat", *nat, "socket", *socket)
	err = serve(ctx, server{agent.Handler(nft, supervisor, buffer), func(s *http.Server) error { return s.Serve(l) }, ""})
	if ctx.Err() != nil {
		<-supervised
	}
	return err
}

type server struct {
	handler http.Handler
	listen  func(*http.Server) error
	addr    string
}

// serve runs the servers until one fails or ctx is cancelled.
func serve(ctx context.Context, servers ...server) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	errs := make(chan error, len(servers))
	var running []*http.Server
	for _, s := range servers {
		hs := &http.Server{Addr: s.addr, Handler: s.handler,
			ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second,
			WriteTimeout: 30 * time.Second, IdleTimeout: time.Minute}
		running = append(running, hs)
		go func() { errs <- s.listen(hs) }()
	}
	var err error
	select {
	case err = <-errs:
	case <-ctx.Done():
	}
	shutdown, done := context.WithTimeout(context.Background(), 5*time.Second)
	defer done()
	for _, hs := range running {
		hs.Shutdown(shutdown)
	}
	return err
}

// interfaces splits the -lan flag. The agent validates the names.
func interfaces(list string) []string {
	return strings.FieldsFunc(list, func(c rune) bool { return c == ',' || c == ' ' })
}

// arpLookup finds a LAN client's MAC address in the kernel's neighbour table.
func arpLookup(path string, devices []string) func(string) (string, error) {
	return func(ip string) (string, error) {
		file, err := os.Open(path)
		if err != nil {
			return "", err
		}
		defer file.Close()
		return findMAC(file, devices, ip)
	}
}

// findMAC reads the format of /proc/net/arp.
func findMAC(r io.Reader, devices []string, ip string) (string, error) {
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		// IP address, HW type, Flags, HW address, Mask, Device
		col := strings.Fields(scanner.Text())
		if len(col) == 6 && col[0] == ip && slices.Contains(devices, col[5]) && col[2] != "0x0" {
			return col[3], nil
		}
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	return "", fmt.Errorf("%s is not on %s", ip, strings.Join(devices, " or "))
}

func runWeb(ctx context.Context, args []string) error {
	f := flag.NewFlagSet("web", flag.ExitOnError)
	db := f.String("db", defaultDB, "database file")
	socket := f.String("socket", "/run/netration/agent.sock", "agent control socket")
	lan := f.String("lan", "lan0", "interfaces facing users, as given to the agent")
	url := f.String("url", "", "public address of the portal, such as https://portal.example.org:8443")
	portalAddr := f.String("portal", ":8443", "portal listen address")
	redirect := f.String("redirect", ":8080", "listen address for redirected HTTP")
	adminAddr := f.String("admin", "127.0.0.1:9090", "admin listen address")
	cert := f.String("cert", "", "portal TLS certificate")
	key := f.String("key", "", "portal TLS key")
	insecure := f.Bool("insecure-http", false, "serve the portal without TLS (testing only: passwords are readable on the Wi-Fi)")
	zone := f.String("timezone", "Asia/Kolkata", "time zone for quota periods")
	idle := f.Duration("idle-timeout", 30*time.Minute, "sign out devices with no traffic for this long (0 to disable)")
	interval := f.Duration("interval", 5*time.Second, "how often usage is read")
	syslogAddr := f.String("syslog", ":5514", "UDP address for syslog from network devices (empty to disable)")
	logServer := f.String("log-server", "victoria-logs", "VictoriaLogs program to run")
	logDir := f.String("log-dir", "/var/lib/netration/logs", "where logs are stored")
	logAddr := f.String("log-listen", "127.0.0.1:9428", "address the log server listens on")
	f.Parse(args)

	if *url == "" {
		return errors.New("-url is required")
	}
	if !*insecure && (*cert == "" || *key == "") {
		return errors.New("-cert and -key are required (or -insecure-http for testing)")
	}
	if *interval < time.Second {
		return errors.New("-interval must be at least 1s")
	}
	location, err := time.LoadLocation(*zone)
	if err != nil {
		return err
	}
	st, err := store.Open(*db)
	if err != nil {
		return err
	}
	defer st.Close()

	client := agent.NewClient(*socket)
	sessions := &session.Manager{Store: st, FW: client, Location: location, IdleTimeout: *idle,
		Leases: func(ctx context.Context) ([]dhcp.Lease, error) {
			status, err := client.Status(ctx)
			return status.Leases, err
		}}
	portal := &web.Portal{Sessions: sessions, URL: strings.TrimRight(*url, "/"), MACFor: arpLookup("/proc/net/arp", interfaces(*lan))}
	vl := &logs.Server{Binary: *logServer, Dir: *logDir, Listen: *logAddr}
	logging := &web.Logging{Store: st, Shipper: &logs.Shipper{Store: logs.Client{URL: "http://" + *logAddr}},
		Server: vl, Events: client.Events, Location: location}
	if err := logging.Load(ctx); err != nil {
		return err
	}
	sessions.Record, portal.Record = logging.Record, logging.Record
	sessions.DNSFilters = client.SetFilters
	admin := &web.Admin{Sessions: sessions, DHCP: client, PortalURL: portal.URL, Logs: logging,
		Backup: &backup.Runner{Store: st, DB: *db}, DataDir: filepath.Dir(*db)}
	// The password is only used to create the first account.
	if err := admin.Bootstrap(ctx, os.Getenv("NETRATION_ADMIN_PASSWORD")); err != nil {
		return err
	}

	// Administrators reach the console from the user page. The -admin address
	// serves it too, for first setup and recovery.
	portal.Admin = admin

	var background sync.WaitGroup
	start := func(f func(context.Context)) {
		background.Add(1)
		go func() {
			defer background.Done()
			f(ctx)
		}()
	}
	// The log server outlives the shipper, which sends what is left on exit.
	serverCtx, stopServer := context.WithCancel(context.Background())
	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		vl.Run(serverCtx)
	}()
	defer func() {
		stopServer()
		<-serverDone
	}()
	start(logging.Shipper.Run)
	start(logging.Run)
	if *syslogAddr != "" {
		conn, err := net.ListenPacket("udp", *syslogAddr)
		if err != nil {
			return err
		}
		start(func(ctx context.Context) { logging.Syslog(ctx, conn) })
	}

	start(admin.Watch)

	ticked := make(chan struct{})
	go func() {
		defer close(ticked)
		t := time.NewTicker(*interval)
		defer t.Stop()
		for {
			if err := sessions.Tick(ctx); err != nil && ctx.Err() == nil {
				slog.Error("usage check failed; quotas are not being enforced", "err", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()

	listenPortal := func(s *http.Server) error {
		if *insecure {
			return s.ListenAndServe()
		}
		return s.ListenAndServeTLS(*cert, *key)
	}
	plain := func(s *http.Server) error { return s.ListenAndServe() }
	slog.Info("web ready", "portal", *portalAddr, "admin", *adminAddr)
	err = serve(ctx,
		server{portal.Handler(), listenPortal, *portalAddr},
		server{portal.Redirector(), plain, *redirect},
		server{admin.Handler(), plain, *adminAddr},
	)
	if ctx.Err() != nil {
		<-ticked
		background.Wait()
	}
	return err
}
