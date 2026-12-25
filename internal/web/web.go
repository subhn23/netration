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
	"net/mail"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"netration/internal/auth"
	"netration/internal/backup"
	"netration/internal/dhcp"
	"netration/internal/firewall"
	"netration/internal/logs"
	"netration/internal/quota"
	"netration/internal/session"
	"netration/internal/sites"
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
	"speed":   speedText,
	"blocks":  func(list, kind string) bool { return slices.Contains(strings.Split(list, "\n"), kind) },
	"lines":   func(s string) []string { return strings.Split(s, "\n") },
	"clock":   func(m uint16) string { return fmt.Sprintf("%02d:%02d", m/60, m%60) },
	"week":    func() []string { return []string{"Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"} },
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
	if page, ok := data.(map[string]any); ok {
		if message, ok := page["Error"].(string); ok {
			page["Error"] = sentence(message)
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; font-src 'self'; img-src 'self' data: blob:; connect-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	w.WriteHeader(code)
	if err := templates.ExecuteTemplate(w, name, data); err != nil {
		slog.Error("render", "template", name, "err", err)
	}
}

func fail(w http.ResponseWriter, err error) {
	slog.Error("request failed", "err", err)
	http.Error(w, "Something went wrong. Try again.", http.StatusInternalServerError)
}

// sentence starts a message with a capital, as errors are written without one.
func sentence(message string) string {
	first, size := utf8.DecodeRuneInString(message)
	if size == 0 {
		return ""
	}
	return string(unicode.ToUpper(first)) + message[size:]
}

// reject answers a request that was not carried out.
func reject(w http.ResponseWriter, err error, code int) {
	http.Error(w, sentence(err.Error()), code)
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
	mux.HandleFunc("POST /devices/rename", p.renameDevice)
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
	DHCP      DHCP           // may be nil
	Backup    *backup.Runner // may be nil
	uploading atomic.Bool

	DataDir     string                      // where the database and logs are; may be empty
	Probe       func(context.Context) error // tests the internet link; may be nil
	TelegramAPI string                      // overridden in tests
	internet    link
	PortalURL   string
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
		"Ranges": rangeRows(config, status.Networks), "Config": config, "Status": status, "UserOptions": options(choices), "Devices": devices})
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
		LeaseHours: hours,
		LogQueries: r.PostFormValue("log_queries") != "",
		PortalURL:  a.PortalURL,
	}
	// One pair of fields for each client network; a blank pair means no DHCP.
	starts, ends := r.PostForm["range_start"], r.PostForm["range_end"]
	if len(starts) != len(ends) {
		return errors.New("enter the first and last address of the range")
	}
	var ranges []dhcp.Range
	for i := range starts {
		x := dhcp.Range{Start: strings.TrimSpace(starts[i]), End: strings.TrimSpace(ends[i])}
		if x != (dhcp.Range{}) {
			ranges = append(ranges, x)
		}
	}
	if len(ranges) > 0 {
		c.RangeStart, c.RangeEnd, c.More = ranges[0].Start, ranges[0].End, ranges[1:]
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

type rangeRow struct{ Network, Start, End string }

// rangeRows pairs each client network with its configured range. Ranges that
// fit no network are still shown, so saving does not silently drop them.
func rangeRows(c dhcp.Config, networks []dhcp.Network) []rangeRow {
	rest := slices.Clone(c.Ranges())
	var rows []rangeRow
	for _, n := range networks {
		row := rangeRow{Network: n.Interface}
		if n.Gateway.IsValid() {
			row.Network += ", " + n.Gateway.String()
			if i := slices.IndexFunc(rest, func(x dhcp.Range) bool {
				start, err := netip.ParseAddr(x.Start)
				return err == nil && n.Gateway.Masked().Contains(start)
			}); i >= 0 {
				row.Start, row.End = rest[i].Start, rest[i].End
				rest = slices.Delete(rest, i, i+1)
			}
		}
		rows = append(rows, row)
	}
	for _, x := range rest {
		// With one network, show it in that network's fields.
		if i := slices.IndexFunc(rows, func(r rangeRow) bool { return r.Start == "" && r.End == "" }); i >= 0 && len(networks) == 1 {
			rows[i].Start, rows[i].End = x.Start, x.End
		} else {
			rows = append(rows, rangeRow{Start: x.Start, End: x.End})
		}
	}
	if len(rows) == 0 {
		rows = []rangeRow{{}}
	}
	// One network needs no label.
	if len(rows) == 1 {
		rows[0].Network = ""
	}
	return rows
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
	admins := map[int64]bool{}
	for _, u := range users {
		admins[u.ID] = u.IsAdmin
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
	search := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	only := r.URL.Query().Get("group")
	rows := make([]userRow, 0, len(users))
	for _, u := range users {
		if !strings.Contains(strings.ToLower(u.Username), search) || (only != "" && only != u.Group.Name) {
			continue
		}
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
		"Groups": groups, "GroupOptions": options(choices), "Users": rows, "Search": search, "Only": only, "Sessions": sessions, "IsAdmin": admins, "HasLocal": len(local) > 0})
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
	users, err := a.Sessions.Store.Users(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	members := map[int64]int{}
	for _, u := range users {
		members[u.Group.ID]++
	}
	text, err := a.Sessions.Store.Setting(r.Context(), sites.RulesSetting)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		fail(w, err)
		return
	}
	custom, err := sites.ParseRules(text)
	if err != nil {
		fail(w, err)
		return
	}
	kinds := sites.Blockable(custom)
	// A kind still blocked stays listed, so that saving does not drop it.
	for _, g := range groups {
		for k := range strings.SplitSeq(g.Blocked, "\n") {
			if k != "" && !slices.Contains(kinds, k) {
				kinds = append(kinds, k)
			}
		}
	}
	a.page(w, r, "groups.html", "Groups", map[string]any{"Kinds": kinds, "Problem": a.Sessions.FilterProblem(), "Groups": groups, "Members": members, "HasLocal": len(local) > 0})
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
	if data == nil {
		data = map[string]any{}
	}
	// Forms a role may not use are left out; permit enforces it.
	full, write := who(r).role == store.RoleFull, who(r).role != store.RoleViewer
	// Only a full administrator may change an administrator's account.
	if protected, _ := data["Protected"].(bool); protected && !full {
		write = false
	}
	data["Full"], data["Write"] = full, write
	render(w, http.StatusOK, name, map[string]any{"Title": title, "Admin": who(r).name, "Data": data, "Full": full, "Write": write,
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
	var kinds []string
	for _, k := range r.PostForm["block"] {
		if k == "" || len(k) > 40 || strings.ContainsAny(k, "\r\n") {
			return out, errors.New("choose kinds of website from the list")
		}
		kinds = append(kinds, k)
	}
	slices.Sort(kinds)
	out.Blocked = strings.Join(slices.Compact(kinds), "\n")
	var errHours error
	if out.Hours, errHours = hours(r); errHours != nil {
		return out, errHours
	}
	switch {
	case out.ExhaustAction != store.Block && out.ExhaustAction != store.Throttle:
		return out, errors.New("choose block or slow down")
	case out.ExhaustAction == store.Throttle && out.ThrottleKbps == 0:
		return out, errors.New("enter the reduced speed to use when the quota runs out")
	}
	return out, nil
}

// hours reads a group's internet hours from its form. No day ticked means no
// limit.
func hours(r *http.Request) (store.Hours, error) {
	var h store.Hours
	for _, v := range r.PostForm["day"] {
		d, err := strconv.Atoi(v)
		if err != nil || d < 0 || d > 6 {
			return h, errors.New("choose days of the week")
		}
		h.Days |= 1 << d
	}
	if h.Days == 0 {
		return h, nil
	}
	for _, x := range []struct {
		name string
		into *uint16
	}{{"hours_from", &h.From}, {"hours_to", &h.To}} {
		v := r.PostFormValue(x.name)
		if v == "" {
			continue
		}
		t, err := time.Parse("15:04", v)
		if err != nil {
			return h, errors.New("enter times as HH:MM")
		}
		*x.into = uint16(t.Hour()*60 + t.Minute())
	}
	return h, nil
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
		// So do the name and reset period.
		name, period := strings.TrimSpace(r.PostFormValue("name")), r.PostFormValue("period")
		if name == "" {
			name = g.Name
		}
		if period == "" {
			period = g.Period
		}
		if err := roomForFilter(groups, group, x.Blocked); err != nil {
			return err
		}
		if len(name) > 50 || !quota.ValidPeriod(period) {
			return errors.New("enter a shorter name and choose a reset period")
		}
		if err := a.Sessions.Store.UpdateGroup(r.Context(), group, name, period); err != nil {
			return err
		}
		if err := a.Sessions.Store.SetGroupAllowance(r.Context(), group, quotaBytes, devices); err != nil {
			return err
		}
		return a.Sessions.Store.SetGroupRules(r.Context(), group, x)
	}
	return store.ErrNotFound
}

// roomForFilter checks that giving a group this block list would not need more
// DNS servers than there can be.
func roomForFilter(groups []store.Group, group int64, blocked string) error {
	others := slices.DeleteFunc(slices.Clone(groups), func(g store.Group) bool { return g.ID == group })
	others = append(others, store.Group{Rules: store.Rules{Blocked: blocked}})
	if len(session.BlockedSets(others)) > firewall.MaxFilters {
		return fmt.Errorf("at most %d different block lists: give some groups the same one", firewall.MaxFilters)
	}
	return nil
}

func (a *Admin) deleteGroup(r *http.Request) error {
	group, err := id(r)
	if err != nil {
		return err
	}
	groups, err := a.Sessions.Store.Groups(r.Context())
	if err != nil {
		return err
	}
	i := slices.IndexFunc(groups, func(g store.Group) bool { return g.ID == group })
	if i < 0 {
		return store.ErrNotFound
	}
	if err := a.Sessions.Store.DeleteGroup(r.Context(), group); err != nil {
		return err
	}
	a.record(who(r).name, "deleted group "+groups[i].Name, remoteIP(r))
	return nil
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
	groups, err := a.Sessions.Store.Groups(r.Context())
	if err != nil {
		return err
	}
	if err := roomForFilter(groups, 0, g.Blocked); err != nil {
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
	password := r.PostFormValue("password")
	if err := auth.Check(password, name, auth.MinPasswordLen); err != nil {
		return err
	}
	hash, err := auth.Hash(password)
	if err != nil {
		return err
	}
	return a.Sessions.Store.AddUser(r.Context(), name, hash, group)
}

// editUser renames a user or moves them to another group. Their limits follow at
// the next usage check.
func (a *Admin) editUser(r *http.Request) error {
	ctx := r.Context()
	user, err := id(r)
	if err != nil {
		return err
	}
	name := strings.TrimSpace(r.PostFormValue("username"))
	group, err := strconv.ParseInt(r.PostFormValue("group"), 10, 64)
	if err != nil || name == "" || len(name) > 50 {
		return errors.New("enter a username and choose a group")
	}
	old, err := a.Sessions.Store.UserByID(ctx, user)
	if err != nil {
		return err
	}
	email := strings.TrimSpace(r.PostFormValue("email"))
	if email != "" {
		parsed, err := mail.ParseAddress(email)
		if err != nil || len(parsed.Address) > 254 {
			return errors.New("enter a valid email address, or leave it empty")
		}
		email = parsed.Address
	}
	if err := a.Sessions.Store.UpdateUser(ctx, user, name, group); err != nil {
		return err
	}
	// A form without the field leaves the address alone.
	if _, sent := r.PostForm["email"]; sent {
		if err := a.Sessions.Store.SetUserEmail(ctx, user, email); err != nil {
			return err
		}
	}
	if old.Username != name {
		a.record(who(r).name, "renamed user "+old.Username+" to "+name, remoteIP(r))
	}
	return nil
}

func (a *Admin) deleteUser(r *http.Request) error {
	user, err := id(r)
	if err != nil {
		return err
	}
	if user == who(r).id {
		return errors.New("you cannot delete your own account")
	}
	u, err := a.Sessions.Store.UserByID(r.Context(), user)
	if err != nil {
		return err
	}
	if err := a.Sessions.DeleteUser(r.Context(), user); err != nil {
		return err
	}
	// The number in the address means nothing once the account is gone.
	a.record(who(r).name, "deleted user "+u.Username, remoteIP(r))
	return nil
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

// setSpeed limits one user's internet speed. Sessions pick it up at the next
// usage check.
func (a *Admin) setSpeed(r *http.Request) error {
	user, err := id(r)
	if err != nil {
		return err
	}
	down, errDown := kbps(r.PostFormValue("down_mbps"))
	up, errUp := kbps(r.PostFormValue("up_mbps"))
	if err := errors.Join(errDown, errUp); err != nil {
		return err
	}
	return a.Sessions.Store.SetUserSpeed(r.Context(), user, down, up)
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
