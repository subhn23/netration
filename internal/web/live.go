package web

import (
	"cmp"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"netration/internal/auth"
	"netration/internal/firewall"
	"netration/internal/store"
)

func speedText(bits uint64) string {
	if bits >= 1e6 {
		return fmt.Sprintf("%.1f Mbps", float64(bits)/1e6)
	}
	return fmt.Sprintf("%.0f kbps", float64(bits)/1e3)
}

type liveRow struct {
	UserID                       int64
	Name, IP, MAC                string
	Down, Up, LocalDown, LocalUp string
	total                        uint64
}

func (a *Admin) livePage(w http.ResponseWriter, r *http.Request) {
	sessions, err := a.Sessions.Store.ActiveSessions(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	rates := a.Sessions.Rates()
	var rows []liveRow
	var down, up uint64
	for _, s := range sessions {
		x := rates[s.ID]
		down, up = down+x.Down, up+x.Up
		rows = append(rows, liveRow{s.UserID, s.Username, s.IP, s.MAC, speedText(x.Down), speedText(x.Up),
			speedText(x.LocalDown), speedText(x.LocalUp), x.Down + x.Up + x.LocalDown + x.LocalUp})
	}
	slices.SortStableFunc(rows, func(x, y liveRow) int { return cmp.Compare(y.total, x.total) })
	a.page(w, r, "live.html", "Live", map[string]any{"Refresh": 5, "Rows": rows,
		"Down": speedText(down), "Up": speedText(up)})
}

type reportRow struct {
	Name, Group string
	store.Bytes
}

func (a *Admin) reportsPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	now := a.now()
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	if v := r.URL.Query().Get("month"); v != "" {
		t, err := time.ParseInLocation("2006-01", v, now.Location())
		if err != nil {
			http.Error(w, "choose a month", http.StatusBadRequest)
			return
		}
		month = t
	}
	used, err := a.Sessions.Store.TrafficBetween(ctx, month, month.AddDate(0, 1, 0))
	if err != nil {
		fail(w, err)
		return
	}
	users, err := a.Sessions.Store.Users(ctx)
	if err != nil {
		fail(w, err)
		return
	}
	var rows []reportRow
	groups := map[string]store.Bytes{}
	for _, u := range users {
		b, ok := used[u.ID]
		if !ok {
			continue
		}
		rows = append(rows, reportRow{u.Username, u.Group.Name, b})
		g := groups[u.Group.Name]
		groups[u.Group.Name] = store.Bytes{Up: g.Up + b.Up, Down: g.Down + b.Down,
			LocalUp: g.LocalUp + b.LocalUp, LocalDown: g.LocalDown + b.LocalDown}
	}
	slices.SortStableFunc(rows, func(x, y reportRow) int { return cmp.Compare(y.Up+y.Down, x.Up+x.Down) })
	name := month.Format("2006-01")
	if r.URL.Query().Get("format") == "csv" {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="netration-usage-`+name+`.csv"`)
		out := csv.NewWriter(w)
		out.Write([]string{"user", "group", "internet_down_bytes", "internet_up_bytes", "local_down_bytes", "local_up_bytes"})
		n := func(v uint64) string { return strconv.FormatUint(v, 10) }
		for _, x := range rows {
			out.Write([]string{cell(x.Name), cell(x.Group), n(x.Down), n(x.Up), n(x.LocalDown), n(x.LocalUp)})
		}
		out.Flush()
		return
	}
	a.page(w, r, "reports.html", "Reports", map[string]any{"Month": name, "Label": month.Format("January 2006"),
		"Users": rows, "Groups": groups})
}

// maxImport keeps one upload within the time a request may take.
const maxImport = 200

// importUsers adds accounts from lines of username,password,group. The form
// field is named so that describe leaves it out of the log.
func (a *Admin) importUsers(r *http.Request) error {
	ctx := r.Context()
	groups, err := a.Sessions.Store.Groups(ctx)
	if err != nil {
		return err
	}
	users, err := a.Sessions.Store.Users(ctx)
	if err != nil {
		return err
	}
	byName, taken := map[string]int64{}, map[string]bool{}
	for _, g := range groups {
		byName[strings.ToLower(g.Name)] = g.ID
	}
	for _, u := range users {
		taken[strings.ToLower(u.Username)] = true
	}
	in := csv.NewReader(strings.NewReader(r.PostFormValue("password_list")))
	in.FieldsPerRecord, in.TrimLeadingSpace = 3, true
	type row struct {
		name, password string
		group          int64
	}
	var rows []row
	for line := 1; ; line++ {
		fields, err := in.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("entry %d: write username,password,group", line)
		}
		name := strings.TrimSpace(fields[0])
		if line == 1 && strings.EqualFold(name, "username") {
			continue
		}
		group, ok := byName[strings.ToLower(strings.TrimSpace(fields[2]))]
		switch {
		case name == "" || len(name) > 50:
			return fmt.Errorf("entry %d: the username is empty or too long", line)
		case taken[strings.ToLower(name)]:
			return fmt.Errorf("entry %d: %s already exists", line, name)
		case len(fields[1]) < auth.MinPasswordLen:
			return fmt.Errorf("entry %d: the password needs at least %d characters", line, auth.MinPasswordLen)
		case !ok:
			return fmt.Errorf("entry %d: there is no such group", line)
		}
		taken[strings.ToLower(name)] = true
		if rows = append(rows, row{name, fields[1], group}); len(rows) > maxImport {
			return fmt.Errorf("add at most %d users at a time", maxImport)
		}
	}
	if len(rows) == 0 {
		return errors.New("there is nobody to add")
	}
	if len(users)+len(rows) > firewall.MaxClass {
		return errors.New("user limit reached")
	}
	// Everything is checked first, so that either all are added or none.
	list := make([]store.NewUser, len(rows))
	for i, x := range rows {
		hash, err := auth.Hash(x.password)
		if err != nil {
			return err
		}
		list[i] = store.NewUser{Username: x.name, PasswordHash: hash, GroupID: x.group}
	}
	return a.Sessions.Store.AddUsers(ctx, list)
}
