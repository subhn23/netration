package web

import (
	"context"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"netration/internal/logs"
	"netration/internal/session"
	"netration/internal/store"
)

func bytesText(b uint64) string {
	switch {
	case b >= 1e9:
		return fmt.Sprintf("%.2f GB", float64(b)/1e9)
	case b >= 1e6:
		return fmt.Sprintf("%.1f MB", float64(b)/1e6)
	default:
		return fmt.Sprintf("%.0f kB", float64(b)/1e3)
	}
}

type period struct {
	Key, Label string
	count      int
	step       time.Duration // zero means one calendar day
}

var periods = []period{
	{"24h", "24 hours", 24, time.Hour},
	{"7d", "7 days", 7, 0},
	{"30d", "30 days", 30, 0},
}

type column struct {
	Start    time.Time
	Label    string
	Up, Down uint64
}

// columns groups hourly traffic into the chart's columns, ending with now.
func columns(p period, now time.Time, hours []store.Traffic) []column {
	out := make([]column, p.count)
	y, m, d := now.Date()
	for i := range out {
		back := p.count - 1 - i
		if p.step > 0 {
			out[i].Start = time.Date(y, m, d, now.Hour(), 0, 0, 0, now.Location()).Add(-time.Duration(back) * p.step)
			out[i].Label = out[i].Start.Format("15:00")
		} else {
			out[i].Start = time.Date(y, m, d-back, 0, 0, 0, 0, now.Location())
			out[i].Label = out[i].Start.Format("2 Jan")
		}
	}
	for _, h := range hours {
		for i := len(out) - 1; i >= 0; i-- {
			if !h.Hour.Before(out[i].Start) {
				out[i].Up += h.Up
				out[i].Down += h.Down
				break
			}
		}
	}
	return out
}

// niceMax rounds up to 1, 2 or 5 times a power of ten.
func niceMax(v uint64) float64 {
	if v == 0 {
		return 1e6
	}
	base := math.Pow(10, math.Floor(math.Log10(float64(v))))
	for _, m := range []float64{1, 2, 2.5, 5, 10} {
		if m*base >= float64(v) {
			return m * base
		}
	}
	return 10 * base
}

// trafficChart draws stacked columns. Every value in it is made by this
// program from numbers and times, so it is safe as markup.
func trafficChart(cols []column, width float64) template.HTML {
	const height, left, bottom, top = 240.0, 64.0, 24.0, 8.0
	var peak uint64
	for _, c := range cols {
		peak = max(peak, c.Up+c.Down)
	}
	scale := niceMax(peak)
	plot := height - bottom - top
	slot := (width - left) / float64(len(cols))
	bar := math.Min(slot*0.7, 36)

	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="chart" viewBox="0 0 %g %g" role="img" aria-label="Data used over time; the figures are in the table below">`, width, height)
	for _, f := range []float64{0, 0.5, 1} {
		y := top + plot*(1-f)
		fmt.Fprintf(&b, `<line class="grid-line" x1="%g" x2="%g" y1="%.1f" y2="%.1f"/><text x="%g" y="%.1f" text-anchor="end">%s</text>`,
			left, width, y, y, left-8, y+4, bytesText(uint64(scale*f)))
	}
	// Fewer labels on a narrow graph, so that they do not run together.
	labelEvery := max(1, int(math.Ceil(float64(len(cols))/math.Floor(width/80))))
	for i, c := range cols {
		x := left + float64(i)*slot
		fmt.Fprintf(&b, `<g class="column"><title>%s: %s down, %s up</title><rect class="hit" x="%.1f" y="%g" width="%.1f" height="%g"/>`,
			c.Label, bytesText(c.Down), bytesText(c.Up), x, top, slot, plot)
		base := top + plot
		for _, seg := range []struct {
			class string
			v     uint64
		}{{"down", c.Down}, {"up", c.Up}} {
			h := plot * float64(seg.v) / scale
			if h <= 0 {
				continue
			}
			// A 2px gap separates the two segments.
			gap := 0.0
			if seg.class == "up" && c.Down > 0 {
				gap = 2
			}
			fmt.Fprintf(&b, `<rect class="%s" x="%.1f" y="%.1f" width="%.1f" height="%.1f"/>`,
				seg.class, x+(slot-bar)/2, base-h-gap, bar, h)
			base -= h + gap
		}
		b.WriteString(`</g>`)
		if (len(cols)-1-i)%labelEvery == 0 {
			fmt.Fprintf(&b, `<text x="%.1f" y="%g" text-anchor="middle">%s</text>`, x+slot/2, height-8, c.Label)
		}
	}
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

type barRow struct {
	Name  string
	Bytes uint64
	Width float64 // percent of the largest
	Link  string  // may be empty
}

func barRows(totals map[string]uint64, limit int) []barRow {
	var out []barRow
	for name, v := range totals {
		if v > 0 {
			out = append(out, barRow{Name: name, Bytes: v})
		}
	}
	slices.SortFunc(out, func(a, b barRow) int {
		if a.Bytes != b.Bytes {
			if a.Bytes > b.Bytes {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	out = out[:min(len(out), limit)]
	for i := range out {
		out[i].Width = max(1, 100*float64(out[i].Bytes)/float64(out[0].Bytes))
	}
	return out
}

type attention struct {
	User, Kind, State, Tone string
	Link                    string
	Percent                 int
}

func (a *Admin) now() time.Time {
	if a.Sessions.Location != nil {
		return time.Now().In(a.Sessions.Location)
	}
	return time.Now()
}

func (a *Admin) alerts(ctx context.Context) []string {
	var out []string
	if a.DHCP != nil {
		st, err := a.DHCP.Status(ctx)
		switch {
		case err != nil:
			out = append(out, "The firewall service is not answering. Quotas are not being enforced.")
		case st.Error != "":
			out = append(out, "DHCP: "+st.Error)
		case !st.Running:
			out = append(out, "DHCP is not running. New devices cannot get an address.")
		}
	}
	if a.Logs != nil {
		out = append(out, a.Logs.problems()...)
	}
	out = append(out, a.healthProblems()...)
	return append(out, a.backupProblems(ctx)...)
}

// visibleAlerts are the dashboard warnings for this administrator.
func (a *Admin) visibleAlerts(r *http.Request) []string {
	out := a.alerts(r.Context())
	// What people browse is for full administrators only.
	if who(r).role == store.RoleFull {
		out = append(out, a.watchAlerts(r.Context())...)
	}
	return out
}

func (a *Admin) dashboard(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	p := periods[0]
	for _, x := range periods {
		if x.Key == r.URL.Query().Get("range") {
			p = x
		}
	}
	now := a.now()
	st := a.Sessions.Store
	local, err := session.LocalNetworks(ctx, st)
	if err != nil {
		fail(w, err)
		return
	}
	// The graphs show internet or local network traffic, never the two added.
	scope := "internet"
	if len(local) > 0 && r.URL.Query().Get("scope") == "local" {
		scope = "local"
	}
	pick := func(b store.Bytes) (up, down uint64) {
		if scope == "local" {
			return b.LocalUp, b.LocalDown
		}
		return b.Up, b.Down
	}
	first := columns(p, now, nil)[0].Start
	hours, err := st.TrafficSince(ctx, first)
	if err != nil {
		fail(w, err)
		return
	}
	for i := range hours {
		hours[i].Up, hours[i].Down = pick(hours[i].Bytes)
	}
	cols := columns(p, now, hours)
	var up, down uint64
	for _, c := range cols {
		up, down = up+c.Up, down+c.Down
	}
	y, m, d := now.Date()
	todayHours, err := st.TrafficSince(ctx, time.Date(y, m, d, 0, 0, 0, 0, now.Location()))
	if err != nil {
		fail(w, err)
		return
	}
	var today, todayLocal uint64
	for _, h := range todayHours {
		today += h.Up + h.Down
		todayLocal += h.LocalUp + h.LocalDown
	}

	users, err := st.Users(ctx)
	if err != nil {
		fail(w, err)
		return
	}
	sessions, err := st.ActiveSessions(ctx)
	if err != nil {
		fail(w, err)
		return
	}
	online := map[int64]bool{}
	for _, s := range sessions {
		online[s.UserID] = true
	}
	perUser, err := st.UserTrafficSince(ctx, first)
	if err != nil {
		fail(w, err)
		return
	}
	byUser, byGroup := map[string]uint64{}, map[string]uint64{}
	links := map[string]string{}
	var watch []attention
	for _, u := range users {
		up, down := pick(perUser[u.ID])
		links[u.Username] = "/admin/users/" + strconv.FormatInt(u.ID, 10)
		byUser[u.Username] += up + down
		byGroup[u.Group.Name] += up + down
		status, err := a.Sessions.Status(ctx, u)
		if err != nil {
			fail(w, err)
			return
		}
		near := func(kind string, used, total uint64, slowed bool) {
			if total == 0 || used*100 < total*80 {
				return
			}
			x := attention{Link: links[u.Username], User: u.Username, Kind: kind, Percent: int(min(100, used*100/total)), State: "Near limit", Tone: "warning"}
			if slowed {
				x.State = "Slowed"
			} else if used >= total {
				x.State, x.Tone = "Blocked", "error"
			}
			watch = append(watch, x)
		}
		near("Internet", status.Used, status.Total, status.Throttled)
		if status.HasLocal {
			near("Local", status.LocalUsed, u.Group.LocalQuotaBytes, status.LocalThrottled)
		}
	}

	var recent []logs.Entry
	if a.Logs != nil {
		a.Logs.Shipper.Flush(ctx)
		// A missing log server is reported as an alert, not an error page.
		recent, _ = a.Logs.Shipper.Store.Search(ctx, logs.Filter{Type: logs.Auth, From: now.Add(-24 * time.Hour), Limit: 8})
		for i := range recent {
			recent[i].Time = recent[i].Time.In(now.Location())
		}
	}

	top := barRows(byUser, 6)
	for i := range top {
		top[i].Link = links[top[i].Name]
	}

	a.page(w, r, "dashboard.html", "Dashboard", map[string]any{
		"Refresh": 30, "Range": p, "Ranges": periods, "Columns": cols, "Chart": trafficChart(cols, 800),
		"Up": up, "Down": down, "Today": today, "TodayLocal": todayLocal,
		"Scope": scope, "HasLocal": len(local) > 0,
		"Devices": len(sessions), "Online": len(online), "Users": len(users),
		"Top": top, "Groups": barRows(byGroup, 8),
		"Watch": watch, "Recent": recent, "Alerts": a.visibleAlerts(r)})
}
