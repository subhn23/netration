package web

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"netration/internal/events"
	"netration/internal/logs"
	"netration/internal/sites"
	"netration/internal/store"
)

// LogSettings is what an administrator chooses about logging.
type LogSettings struct {
	logs.Retention
	Connections   bool
	SyslogSources []string // device addresses whose syslog is accepted
}

func defaultLogSettings() LogSettings {
	return LogSettings{Retention: logs.Retention{Days: 180, MaxGB: 20}, Connections: true}
}

const logSetting = "logging"

// Logging gathers events and stores them.
type Logging struct {
	Store   *store.Store
	Shipper *logs.Shipper
	Server  *logs.Server // nil if the log server is run separately
	// Events returns what the agent has seen since the last call.
	Events   func(context.Context) (events.Batch, error)
	Location *time.Location // may be nil

	mu       sync.Mutex
	settings LogSettings
	warning  string
}

// Record queues an entry.
func (l *Logging) Record(e logs.Entry) { l.Shipper.Add(e) }

// Load applies the saved settings.
func (l *Logging) Load(ctx context.Context) error {
	s := defaultLogSettings()
	saved, err := l.Store.Setting(ctx, logSetting)
	if err == nil {
		err = json.Unmarshal([]byte(saved), &s)
	} else if errors.Is(err, store.ErrNotFound) {
		err = nil
	}
	if err != nil {
		return err
	}
	return l.apply(s)
}

func (l *Logging) apply(s LogSettings) error {
	if err := s.Retention.Validate(); err != nil {
		return err
	}
	if l.Server != nil {
		if err := l.Server.Configure(s.Retention); err != nil {
			return err
		}
	}
	l.mu.Lock()
	l.settings = s
	l.mu.Unlock()
	return nil
}

// Settings returns the settings in force.
func (l *Logging) Settings() LogSettings {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.settings
}

// Collect stores what the agent has seen, naming the user of each address.
func (l *Logging) Collect(ctx context.Context) error {
	for {
		batch, err := l.Events(ctx)
		if err != nil {
			return err
		}
		l.mu.Lock()
		l.warning = batch.ConnError
		l.mu.Unlock()
		if batch.Dropped > 0 {
			slog.Warn("events were lost because they arrived too fast", "count", batch.Dropped)
		}
		if len(batch.Events) == 0 {
			return nil
		}
		oldest := batch.Events[0].Time
		for _, e := range batch.Events {
			if e.Time.Before(oldest) {
				oldest = e.Time
			}
		}
		const slack = 2 * time.Second // session times are whole seconds
		spans, err := l.Store.SpansSince(ctx, oldest.Add(-slack))
		if err != nil {
			return err
		}
		byIP := map[string][]store.Span{}
		for _, s := range spans {
			byIP[s.IP] = append(byIP[s.IP], s)
		}
		connections := l.Settings().Connections
		userIDs := map[string]int64{}
		users, err := l.Store.Users(ctx)
		if err != nil {
			return err
		}
		for _, u := range users {
			userIDs[u.Username] = u.ID
		}
		var lookups []store.SiteLookup
		for _, e := range batch.Events {
			entry := logs.Entry{Time: e.Time, Type: e.Kind, Message: e.Msg, IP: e.IP, MAC: e.MAC,
				Dst: e.Dst, Port: e.Port, Proto: e.Proto}
			// The latest matching session wins.
			for _, s := range byIP[e.IP] {
				if !e.Time.Before(s.Started.Add(-slack)) && (s.Ended.IsZero() || !e.Time.After(s.Ended.Add(slack))) {
					entry.User = s.Username
					if entry.MAC == "" {
						entry.MAC = s.MAC
					}
				}
			}
			// A connection with no user came from a device that is not signed in.
			if e.Kind == logs.Conn && (!connections || entry.User == "") {
				continue
			}
			l.Record(entry)
			if id, ok := userIDs[entry.User]; ok && e.Kind == logs.DNS {
				// A device asks for several record types; count the address one.
				if name, isAddress := strings.CutSuffix(e.Msg, " (A)"); isAddress {
					if domain, ok := sites.Domain(name); ok {
						lookups = append(lookups, store.SiteLookup{UserID: id, Domain: domain, Time: l.local(e.Time)})
					}
				}
			}
		}
		if err := l.Store.CountSites(ctx, lookups); err != nil {
			return err
		}
	}
}

// local is t in the site's time zone, which decides the day it counts for.
func (l *Logging) local(t time.Time) time.Time {
	if l.Location != nil {
		return t.In(l.Location)
	}
	return t
}

// Syslog stores messages from the listed devices until ctx ends. Syslog over
// UDP has no authentication, so a sender's address can be forged.
func (l *Logging) Syslog(ctx context.Context, conn net.PacketConn) {
	go func() {
		<-ctx.Done()
		conn.Close()
	}()
	buf := make([]byte, 8192)
	window, count := time.Now(), 0
	for {
		n, addr, err := conn.ReadFrom(buf)
		if err != nil {
			if ctx.Err() == nil {
				slog.Error("syslog listener stopped", "err", err)
			}
			return
		}
		ip, err := netip.ParseAddrPort(addr.String())
		if err != nil {
			continue
		}
		source := ip.Addr().Unmap().String()
		allowed := false
		for _, s := range l.Settings().SyslogSources {
			allowed = allowed || s == source
		}
		if time.Since(window) >= time.Second {
			window, count = time.Now(), 0
		}
		if count++; !allowed || count > 500 {
			continue
		}
		msg := strings.TrimSpace(strings.ToValidUTF8(string(buf[:n]), "?"))
		l.Record(logs.Entry{Type: logs.Syslog, Message: msg, IP: source})
	}
}

// Run collects events every second and removes old session history daily.
func (l *Logging) Run(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var purged time.Time
	failing := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		err := l.Collect(ctx)
		if err != nil && !failing && ctx.Err() == nil {
			slog.Warn("could not collect events from the agent", "err", err)
		}
		failing = err != nil
		if time.Since(purged) > 24*time.Hour {
			if err := l.Store.PurgeSessions(ctx, time.Now().AddDate(0, 0, -l.Settings().Days)); err != nil {
				slog.Warn("could not remove old sessions", "err", err)
			}
			if err := l.Store.PurgeSites(ctx, l.local(time.Now().AddDate(0, 0, -l.Settings().Days))); err != nil {
				slog.Warn("could not remove old site totals", "err", err)
			}
			purged = time.Now()
		}
	}
}

// problems lists why logs may be incomplete.
func (l *Logging) problems() []string {
	var out []string
	if l.Server != nil && l.Server.Error() != "" {
		out = append(out, l.Server.Error())
	}
	waiting, dropped, lastErr := l.Shipper.State()
	if lastErr != "" {
		out = append(out, strconv.Itoa(waiting)+" entries are waiting to be stored: "+lastErr)
	}
	if dropped > 0 {
		out = append(out, strconv.Itoa(dropped)+" entries were lost while the log server was unavailable")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.warning != "" && l.settings.Connections {
		out = append(out, l.warning)
	}
	return out
}

const exportLimit = 100_000

// cell stops spreadsheet programs from running a value as a formula.
func cell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

func (a *Admin) logsPage(w http.ResponseWriter, r *http.Request) {
	if a.Logs == nil {
		http.Error(w, "logging is not available", http.StatusNotFound)
		return
	}
	zone := a.Sessions.Location
	if zone == nil {
		zone = time.UTC
	}
	q := r.URL.Query()
	kind := q.Get("type")
	if kind == "all" {
		kind = ""
	}
	f := logs.Filter{Type: kind, User: strings.TrimSpace(q.Get("user")),
		Address: strings.TrimSpace(q.Get("address")), Text: strings.TrimSpace(q.Get("text"))}
	var problems []string
	// Dates come from the range picker as "2026-12-01/2026-12-24".
	if first, last, ok := strings.Cut(q.Get("dates"), "/"); ok {
		for _, bound := range []struct {
			day, clock, otherwise string
			into                  *time.Time
			add                   time.Duration
		}{{first, q.Get("from_time"), "00:00", &f.From, 0}, {last, q.Get("to_time"), "23:59", &f.To, time.Minute - time.Nanosecond}} {
			clock := strings.TrimSpace(bound.clock)
			if clock == "" {
				clock = bound.otherwise
			}
			t, err := time.ParseInLocation("2006-01-02 15:04", bound.day+" "+clock, zone)
			if err != nil {
				problems = append(problems, "Enter times as HH:MM, such as 09:30.")
				break
			}
			*bound.into = t.Add(bound.add)
		}
	}
	export := q.Get("format") == "csv"
	if export {
		f.Limit = exportLimit
	}
	// Reading other people's records is itself recorded.
	if r.URL.RawQuery != "" {
		verb := "searched logs "
		if export {
			verb = "exported logs "
		}
		a.record(who(r).name, verb+clip(r.URL.RawQuery), remoteIP(r))
	}
	// Send what is queued. It becomes searchable a few seconds later.
	a.Logs.Shipper.Flush(r.Context())
	entries, err := a.Logs.Shipper.Store.Search(r.Context(), f)
	if err != nil {
		if export {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		problems = append(problems, err.Error())
	}
	for i := range entries {
		entries[i].Time = entries[i].Time.In(zone)
	}
	if export {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="netration-logs.csv"`)
		out := csv.NewWriter(w)
		out.Write([]string{"time", "type", "user", "admin", "ip", "mac", "destination", "port", "protocol", "message"})
		for _, e := range entries {
			out.Write([]string{e.Time.Format(time.RFC3339), e.Type, cell(e.User), cell(e.Admin), e.IP, e.MAC,
				e.Dst, e.Port, e.Proto, cell(e.Message)})
		}
		out.Flush()
		return
	}
	q.Set("format", "csv")
	s := a.Logs.Settings()
	types := [][2]string{{"all", "All types"}}
	for _, t := range logs.Types {
		types = append(types, [2]string{t, t})
	}
	a.page(w, r, "logs.html", "Logs", map[string]any{
		"Query": r.URL.Query(), "Export": "/admin/logs?" + q.Encode(), "TypeOptions": options(types), "Entries": entries,
		"Settings": s, "Sources": strings.Join(s.SyslogSources, ", "),
		"Problems": append(problems, a.Logs.problems()...)})
}

func (a *Admin) setLogging(r *http.Request) error {
	if a.Logs == nil {
		return errors.New("logging is not available")
	}
	var s LogSettings
	var errDays, errGB error
	s.Days, errDays = strconv.Atoi(r.PostFormValue("days"))
	s.MaxGB, errGB = strconv.Atoi(r.PostFormValue("max_gb"))
	if errDays != nil || errGB != nil {
		return errors.New("enter whole numbers for the days and size")
	}
	s.Connections = r.PostFormValue("connections") != ""
	for _, part := range strings.FieldsFunc(r.PostFormValue("syslog_sources"), func(c rune) bool { return c == ',' || c == ' ' }) {
		ip, err := netip.ParseAddr(part)
		if err != nil {
			return errors.New("syslog devices must be IP addresses")
		}
		s.SyslogSources = append(s.SyslogSources, ip.String())
	}
	if err := a.Logs.apply(s); err != nil {
		return err
	}
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return a.Logs.Store.SetSetting(r.Context(), logSetting, string(data))
}
