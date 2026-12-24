package web

import (
	"context"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// diskLow is the free space below which an administrator is warned.
const diskLow = 2_000_000_000

// link is what is known about the internet connection.
type link struct {
	mu      sync.Mutex
	checked time.Time
	up      bool
	since   time.Time // of the current state
}

// reachInternet connects to either of two well-known public resolvers.
func reachInternet(ctx context.Context) error {
	var d net.Dialer
	var err error
	for _, addr := range []string{"1.1.1.1:443", "8.8.8.8:443"} {
		ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		var c net.Conn
		c, err = d.DialContext(ctx, "tcp", addr)
		cancel()
		if err == nil {
			return c.Close()
		}
	}
	return err
}

// checkLink looks at the internet connection and returns how long it had been
// down if it has just come back.
func (a *Admin) checkLink(ctx context.Context) time.Duration {
	probe := a.Probe
	if probe == nil {
		probe = reachInternet
	}
	up, now := probe(ctx) == nil, time.Now()
	a.internet.mu.Lock()
	defer a.internet.mu.Unlock()
	var outage time.Duration
	if a.internet.checked.IsZero() || up != a.internet.up {
		if up && !a.internet.checked.IsZero() {
			outage = now.Sub(a.internet.since)
		}
		a.internet.since = now
	}
	a.internet.checked, a.internet.up = now, up
	return outage
}

// free is the space left on the disk holding dir.
func free(dir string) (uint64, bool) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(dir, &s); err != nil {
		return 0, false
	}
	return uint64(s.Bavail) * uint64(s.Bsize), true
}

func dirSize(dir string) (total uint64) {
	filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if info, err := d.Info(); err == nil {
				total += uint64(info.Size())
			}
		}
		return nil
	})
	return total
}

// healthProblems are warnings about the server itself.
func (a *Admin) healthProblems() []string {
	var out []string
	if a.Sessions.FilterProblem() != "" {
		out = append(out, "Websites are not being blocked. See the Health page.")
	}
	a.internet.mu.Lock()
	down := !a.internet.checked.IsZero() && !a.internet.up
	a.internet.mu.Unlock()
	if down {
		out = append(out, "The server cannot reach the internet.")
	}
	if a.DataDir != "" {
		if n, ok := free(a.DataDir); ok && n < diskLow {
			out = append(out, "The server's disk is nearly full.")
		}
	}
	return out
}

type check struct {
	Name, Value string
	Bad         bool
}

func (a *Admin) healthPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var checks []check
	add := func(name, value string, bad bool) { checks = append(checks, check{name, value, bad}) }

	a.internet.mu.Lock()
	switch {
	case a.internet.checked.IsZero():
		add("Internet", "Not checked yet", false)
	case a.internet.up:
		add("Internet", "Reachable since "+a.internet.since.In(a.now().Location()).Format("02 Jan 15:04"), false)
	default:
		add("Internet", "Unreachable since "+a.internet.since.In(a.now().Location()).Format("02 Jan 15:04"), true)
	}
	a.internet.mu.Unlock()

	if a.DHCP != nil {
		st, err := a.DHCP.Status(ctx)
		switch {
		case err != nil:
			add("Firewall service", "Not answering", true)
		case st.Error != "":
			add("Firewall service", "Running", false)
			add("DHCP", st.Error, true)
		case !st.Running:
			add("Firewall service", "Running", false)
			add("DHCP", "Not running", true)
		default:
			add("Firewall service", "Running", false)
			add("DHCP", "Running", false)
		}
	}
	if p := a.Sessions.FilterProblem(); p != "" {
		add("Website blocking", p, true)
	}
	if a.DataDir != "" {
		if n, ok := free(a.DataDir); ok {
			add("Free disk space", bytesText(n), n < diskLow)
		}
		add("Logs on disk", bytesText(dirSize(filepath.Join(a.DataDir, "logs"))), false)
	}
	if a.Backup != nil {
		if info, err := os.Stat(a.Backup.DB); err == nil {
			add("Database", bytesText(uint64(info.Size())), false)
		}
		list, err := a.Backup.Destinations(ctx)
		status, errStatus := a.Backup.Statuses(ctx)
		if err == nil && errStatus == nil {
			if len(list) == 0 {
				add("Off-server backup", "No destination set", true)
			}
			for _, d := range list {
				s := status[d.Name]
				value := "Never sent"
				if !s.Succeeded.IsZero() {
					value = "Last sent " + s.Succeeded.In(a.now().Location()).Format("02 Jan 15:04")
				}
				if s.Error != "" {
					value += " · last try failed"
				}
				add("Backup to "+d.Name, value, s.Error != "")
			}
		}
	}
	problems := a.healthProblems()
	if a.Logs != nil {
		problems = append(problems, a.Logs.problems()...)
	}
	a.page(w, r, "health.html", "Health", map[string]any{"Checks": checks, "Problems": problems})
}
