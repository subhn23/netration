// Package web serves the captive portal and the admin screen.
package web

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"netration/internal/auth"
	"netration/internal/dhcp"
	"netration/internal/firewall"
	"netration/internal/logs"
	"netration/internal/quota"
	"netration/internal/session"
	"netration/internal/store"
)

//go:embed templates/*.html
var files embed.FS

//go:embed static
var static embed.FS

var templates = template.Must(template.New("").Funcs(template.FuncMap{
	"mbps": func(kbps uint32) string {
		if kbps == 0 {
			return ""
		}
		return strconv.FormatFloat(float64(kbps)/1000, 'f', -1, 64)
	},
	"size":    bytesText,
	"gbvalue": gbValue,
	"icon":    func(name string) template.HTML { return icon(name, "") },
	"title": func(data any, title string) map[string]any {
		out := map[string]any{"Title": title}
		switch d := data.(type) {
		case map[string]any:
			out["Brand"], out["Error"] = d["Brand"], d["Error"]
		}
		return out
	},
	"btnicon": func(name string) template.HTML { return icon(name, ` slot="icon"`) },
	"gb":      func(b uint64) string { return fmt.Sprintf("%.2f GB", float64(b)/quota.GB) },
}).ParseFS(files, "templates/*.html"))

func render(w http.ResponseWriter, code int, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; font-src 'self'; img-src 'self' data: blob:; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	w.WriteHeader(code)
	if err := templates.ExecuteTemplate(w, name, data); err != nil {
		slog.Error("render", "template", name, "err", err)
	}
}

func fail(w http.ResponseWriter, err error) {
	slog.Error("request failed", "err", err)
	http.Error(w, "Something went wrong. Try again.", http.StatusInternalServerError)
}

// clip bounds text that a stranger chose before it is logged.
func clip(s string) string {
	if len(s) > 100 {
		s = s[:100]
	}
	return strings.ToValidUTF8(s, "")
}

// limiter allows a fixed number of sign-in attempts per address per minute.
type limiter struct {
	mu     sync.Mutex
	window time.Time
	count  map[string]int
}

func (l *limiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if time.Since(l.window) >= time.Minute {
		l.window, l.count = time.Now(), map[string]int{}
	}
	l.count[key]++
	return l.count[key] <= 10
}

// Portal is the site that users on the client network see.
type Portal struct {
	Sessions *session.Manager
	// MACFor returns the hardware address of a client on the LAN.
	MACFor func(ip string) (string, error)
	// URL is the portal's public address, such as https://portal.example.org.
	URL    string
	Record func(logs.Entry) // may be nil

	// Admin, if set, is served under /admin/ to users with the role.
	Admin *Admin

	limit limiter
	users adminAuth // users signed in to manage their devices
}

func (p *Portal) client(r *http.Request) (firewall.Client, error) {
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return firewall.Client{}, err
	}
	mac, err := p.MACFor(ip)
	if err != nil {
		return firewall.Client{}, err
	}
	return firewall.Normalize(firewall.Client{MAC: mac, IP: ip})
}

// captive answers the captive portal API of RFC 8908.
func (p *Portal) captive(w http.ResponseWriter, r *http.Request) {
	c, err := p.client(r)
	if err != nil {
		http.Error(w, "unknown client", http.StatusForbidden)
		return
	}
	_, online, err := p.Sessions.SessionFor(r.Context(), c)
	if err != nil {
		fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/captive+json")
	w.Header().Set("Cache-Control", "private, no-store")
	json.NewEncoder(w).Encode(map[string]any{"captive": !online, "user-portal-url": p.URL + "/"})
}

// Handler serves the portal itself.
func (p *Portal) Handler() http.Handler {
	mux := http.NewServeMux()
	brandRoutes(mux, p.Sessions.Store)
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { p.show(w, r, http.StatusOK, "") })
	mux.HandleFunc("POST /login", p.login)
	mux.HandleFunc("POST /logout", p.logout)
	mux.HandleFunc("GET /api/captive", p.captive)
	// Devices used to have a page of their own.
	mux.Handle("GET /devices", http.RedirectHandler("/", http.StatusSeeOther))
	mux.HandleFunc("POST /connect", p.connect)
	mux.HandleFunc("POST /devices/block", p.deviceAction(true))
	mux.HandleFunc("POST /devices/unblock", p.deviceAction(false))
	mux.HandleFunc("POST /devices/signout", p.signOutDevice)
	mux.HandleFunc("POST /devices/password", p.changePassword)
	if p.Admin != nil {
		mux.Handle("/admin/", p.resumeConsole(http.StripPrefix("/admin", p.Admin.console(p.Admin.pages(), "/?console=1"))))
		mux.HandleFunc("POST /console", p.openConsole)
	}
	// Any other address, such as an operating system's connectivity check.
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, p.URL+"/", http.StatusFound)
	})
	return http.NewCrossOriginProtection().Handler(mux)
}

// Redirector serves the plain HTTP port that unsigned clients are sent to.
func (p *Portal) Redirector() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, p.URL+"/", http.StatusFound)
	})
}

// Admin is the management screen.
type Admin struct {
	Sessions  *session.Manager
	Logs      *Logging // may be nil
	auth      adminAuth
	DHCP      DHCP // may be nil
	PortalURL string
}

// DHCP is how the admin screen controls the DHCP server.
type DHCP interface {
	Apply(ctx context.Context, c dhcp.Config) error
	Status(ctx context.Context) (dhcp.Status, error)
}

const dhcpSetting = "dhcp"

func (a *Admin) network(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	config := dhcp.Config{Enabled: true, LeaseHours: 8}
	saved, err := a.Sessions.Store.Setting(ctx, dhcpSetting)
	switch {
	case err == nil:
		err = json.Unmarshal([]byte(saved), &config)
	case errors.Is(err, store.ErrNotFound):
		err = nil
	}
	if err != nil {
		fail(w, err)
		return
	}
	users, err := a.Sessions.Store.Users(ctx)
	if err != nil {
		fail(w, err)
		return
	}
	devices, err := a.Sessions.Store.Devices(ctx)
	if err != nil {
		fail(w, err)
		return
	}
	var status dhcp.Status
	if a.DHCP != nil {
		// Show the page even if the agent is down, so the problem is visible.
		if status, err = a.DHCP.Status(ctx); err != nil {
			status.Error = err.Error()
		}
	}
	var choices [][2]string
	for _, u := range users {
		choices = append(choices, [2]string{strconv.FormatInt(u.ID, 10), u.Username})
	}
	local, err := session.LocalNetworks(ctx, a.Sessions.Store)
	if err != nil {
		fail(w, err)
		return
	}
	a.page(w, r, "network.html", "Network", map[string]any{
		"Local":  strings.Join(local, "\n"),
		"Config": config, "Status": status, "UserOptions": options(choices), "Devices": devices})
}

func (a *Admin) setDHCP(r *http.Request) error {
	if a.DHCP == nil {
		return errors.New("DHCP is not available")
	}
	hours, err := strconv.Atoi(r.PostFormValue("lease_hours"))
	if err != nil {
		return errors.New("enter the lease time in hours")
	}
	c := dhcp.Config{
		Enabled:    r.PostFormValue("enabled") != "",
		RangeStart: strings.TrimSpace(r.PostFormValue("range_start")),
		RangeEnd:   strings.TrimSpace(r.PostFormValue("range_end")),
		LeaseHours: hours,
		LogQueries: r.PostFormValue("log_queries") != "",
		PortalURL:  a.PortalURL,
	}
	// Save only what the server accepted.
	if err := a.DHCP.Apply(r.Context(), c); err != nil {
		return err
	}
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return a.Sessions.Store.SetSetting(r.Context(), dhcpSetting, string(data))
}

func (a *Admin) setLocal(r *http.Request) error {
	list := strings.FieldsFunc(r.PostFormValue("networks"), func(c rune) bool {
		return c == ',' || c == ' ' || c == '\n' || c == '\r' || c == '\t'
	})
	networks, err := firewall.ParseNetworks(list)
	if err != nil {
		return err
	}
	// The firewall picks this up at the next usage check.
	return a.Sessions.Store.SetSetting(r.Context(), session.LocalSetting, strings.Join(networks, " "))
}

func (a *Admin) approveDevice(r *http.Request) error {
	user, err := strconv.ParseInt(r.PostFormValue("user"), 10, 64)
	if err != nil {
		return errors.New("choose the account the device belongs to")
	}
	return a.Sessions.ApproveDevice(r.Context(), store.Device{
		MAC: strings.TrimSpace(r.PostFormValue("mac")), UserID: user,
		Label: strings.TrimSpace(r.PostFormValue("label"))})
}

func (a *Admin) removeDevice(r *http.Request) error {
	return a.Sessions.RemoveDevice(r.Context(), r.PostFormValue("mac"))
}

type userRow struct {
	session.Status
	Online int
}

func (a *Admin) usersPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	groups, err := a.Sessions.Store.Groups(ctx)
	if err != nil {
		fail(w, err)
		return
	}
	users, err := a.Sessions.Store.Users(ctx)
	if err != nil {
		fail(w, err)
		return
	}
	sessions, err := a.Sessions.Store.ActiveSessions(ctx)
	if err != nil {
		fail(w, err)
		return
	}
	online := map[int64]int{}
	for _, s := range sessions {
		online[s.UserID]++
	}
	local, err := session.LocalNetworks(ctx, a.Sessions.Store)
	if err != nil {
		fail(w, err)
		return
	}
	rows := make([]userRow, 0, len(users))
	for _, u := range users {
		st, err := a.Sessions.Status(ctx, u)
		if err != nil {
			fail(w, err)
			return
		}
		rows = append(rows, userRow{st, online[u.ID]})
	}
	var choices [][2]string
	for _, g := range groups {
		choices = append(choices, [2]string{strconv.FormatInt(g.ID, 10), g.Name})
	}
	a.page(w, r, "users.html", "Users", map[string]any{
		"Groups": groups, "GroupOptions": options(choices), "Users": rows, "Sessions": sessions, "HasLocal": len(local) > 0})
}

func (a *Admin) groupsPage(w http.ResponseWriter, r *http.Request) {
	groups, err := a.Sessions.Store.Groups(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	local, err := session.LocalNetworks(r.Context(), a.Sessions.Store)
	if err != nil {
		fail(w, err)
		return
	}
	a.page(w, r, "groups.html", "Groups", map[string]any{"Groups": groups, "HasLocal": len(local) > 0})
}

// options encodes value and label pairs for a Sutra select.
func options(pairs [][2]string) string {
	list := []map[string]string{}
	for _, p := range pairs {
		list = append(list, map[string]string{"value": p[0], "label": p[1]})
	}
	data, _ := json.Marshal(list)
	return string(data)
}

// page renders an admin screen inside the common layout.
func (a *Admin) page(w http.ResponseWriter, r *http.Request, name, title string, data map[string]any) {
	render(w, http.StatusOK, name, map[string]any{"Title": title, "Admin": who(r).name, "Data": data,
		"Brand": loadBrand(r.Context(), a.Sessions.Store)})
}

// gigabytes parses a positive amount in GB.
func gigabytes(s string) (uint64, error) {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(v) || v <= 0 || v > 1e6 {
		return 0, errors.New("enter an amount in GB greater than 0")
	}
	return uint64(v * quota.GB), nil
}

// gbValue is a quota as typed into a form. Zero, meaning unlimited, is empty.
func gbValue(b uint64) string {
	if b == 0 {
		return ""
	}
	return strconv.FormatFloat(float64(b)/quota.GB, 'f', -1, 64)
}

// kbps parses a speed in Mbps. Empty means unlimited.
func kbps(s string) (uint32, error) {
	if s = strings.TrimSpace(s); s == "" {
		return 0, nil
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || v < 0 || v > 100_000 || (v > 0 && v < 0.064) {
		return 0, errors.New("enter a speed of at least 0.064 Mbps, or leave it empty for unlimited")
	}
	return uint32(v * 1000), nil
}

func rules(r *http.Request) (store.Rules, error) {
	out := store.Rules{ExhaustAction: r.PostFormValue("action")}
	if out.ExhaustAction == "" {
		out.ExhaustAction = store.Block
	}
	var errDown, errUp, errSlow, errLocalDown, errLocalUp, errLocalQuota, errDevices error
	out.LocalDownKbps, errLocalDown = kbps(r.PostFormValue("local_down_mbps"))
	out.LocalUpKbps, errLocalUp = kbps(r.PostFormValue("local_up_mbps"))
	// Empty means unlimited for both.
	if v := strings.TrimSpace(r.PostFormValue("local_quota_gb")); v != "" {
		out.LocalQuotaBytes, errLocalQuota = gigabytes(v)
	}
	if v := strings.TrimSpace(r.PostFormValue("internet_devices")); v != "" {
		out.InternetDevices, errDevices = strconv.Atoi(v)
		if errDevices != nil || out.InternetDevices < 0 {
			errDevices = errors.New("enter a number of internet devices, or leave it empty for all")
		}
	}
	out.DownKbps, errDown = kbps(r.PostFormValue("down_mbps"))
	out.UpKbps, errUp = kbps(r.PostFormValue("up_mbps"))
	out.ThrottleKbps, errSlow = kbps(r.PostFormValue("throttle_mbps"))
	if err := errors.Join(errDown, errUp, errSlow, errLocalDown, errLocalUp, errLocalQuota, errDevices); err != nil {
		return out, err
	}
	switch {
	case out.ExhaustAction != store.Block && out.ExhaustAction != store.Throttle:
		return out, errors.New("choose block or slow down")
	case out.ExhaustAction == store.Throttle && out.ThrottleKbps == 0:
		return out, errors.New("enter the reduced speed to use when the quota runs out")
	}
	return out, nil
}

func (a *Admin) setRules(r *http.Request) error {
	group, err := id(r)
	if err != nil {
		return err
	}
	x, err := rules(r)
	if err != nil {
		return err
	}
	// The internet quota and devices keep their value if left out.
	groups, err := a.Sessions.Store.Groups(r.Context())
	if err != nil {
		return err
	}
	for _, g := range groups {
		if g.ID != group {
			continue
		}
		quotaBytes, devices := g.QuotaBytes, g.DeviceLimit
		if v := r.PostFormValue("quota_gb"); v != "" {
			// The page shows the current value rounded, so only save a change.
			if v != gbValue(g.QuotaBytes) {
				if quotaBytes, err = gigabytes(v); err != nil {
					return err
				}
			}
		}
		if v := r.PostFormValue("devices"); v != "" {
			if devices, err = strconv.Atoi(v); err != nil || devices < 1 {
				return errors.New("enter at least 1 device")
			}
		}
		if err := a.Sessions.Store.SetGroupAllowance(r.Context(), group, quotaBytes, devices); err != nil {
			return err
		}
		return a.Sessions.Store.SetGroupRules(r.Context(), group, x)
	}
	return store.ErrNotFound
}

func (a *Admin) addGroup(r *http.Request) error {
	g := store.Group{Name: strings.TrimSpace(r.PostFormValue("name")), Period: r.PostFormValue("period")}
	var err error
	if g.QuotaBytes, err = gigabytes(r.PostFormValue("quota_gb")); err != nil {
		return err
	}
	g.DeviceLimit, err = strconv.Atoi(r.PostFormValue("devices"))
	if err != nil || g.DeviceLimit < 1 || g.Name == "" || !quota.ValidPeriod(g.Period) {
		return errors.New("enter a name, a period and at least 1 device")
	}
	if g.Rules, err = rules(r); err != nil {
		return err
	}
	return a.Sessions.Store.AddGroup(r.Context(), g)
}

func (a *Admin) addUser(r *http.Request) error {
	name := strings.TrimSpace(r.PostFormValue("username"))
	group, err := strconv.ParseInt(r.PostFormValue("group"), 10, 64)
	if err != nil || name == "" {
		return errors.New("enter a username and choose a group")
	}
	// The user's ID is also their traffic class number.
	users, err := a.Sessions.Store.Users(r.Context())
	if err != nil {
		return err
	}
	if len(users) >= firewall.MaxClass {
		return errors.New("user limit reached")
	}
	hash, err := auth.Hash(r.PostFormValue("password"))
	if err != nil {
		return err
	}
	return a.Sessions.Store.AddUser(r.Context(), name, hash, group)
}

func id(r *http.Request) (int64, error) { return strconv.ParseInt(r.PathValue("id"), 10, 64) }

func (a *Admin) topUp(r *http.Request) error {
	user, err := id(r)
	if err != nil {
		return err
	}
	bytes, err := gigabytes(r.PostFormValue("gb"))
	if err != nil {
		return err
	}
	return a.Sessions.TopUp(r.Context(), user, bytes)
}

func (a *Admin) enable(enabled bool) func(*http.Request) error {
	return func(r *http.Request) error {
		user, err := id(r)
		if err != nil {
			return err
		}
		if !enabled && user == who(r).id {
			return errors.New("you cannot block your own account")
		}
		return a.Sessions.SetEnabled(r.Context(), user, enabled)
	}
}

func (a *Admin) disconnect(r *http.Request) error {
	sid, err := id(r)
	if err != nil {
		return err
	}
	return a.Sessions.End(r.Context(), sid, "disconnected by admin")
}
