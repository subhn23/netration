package web

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"netration/internal/dhcp"
	"netration/internal/sites"
	"netration/internal/store"
)

const siteRulesSetting = "site_categories"

var siteRanges = []struct {
	Key, Label string
	days       int // 0 for everything kept
}{{"today", "Today", 1}, {"7d", "7 days", 7}, {"30d", "30 days", 30}, {"all", "All time", 0}}

// recordsSites reports whether the names devices look up are being recorded.
func recordsSites(ctx context.Context, st *store.Store) bool {
	var c dhcp.Config
	saved, err := st.Setting(ctx, dhcpSetting)
	return err == nil && json.Unmarshal([]byte(saved), &c) == nil && c.Enabled && c.LogQueries
}

type share struct {
	Name, Category, Link string
	Lookups              uint64
	Percent              int
	Width                float64
}

// ranked orders totals, largest first, as shares of the whole.
func ranked(totals map[string]uint64, limit int) []share {
	var all, most uint64
	var out []share
	for name, n := range totals {
		all, most = all+n, max(most, n)
		out = append(out, share{Name: name, Lookups: n})
	}
	slices.SortFunc(out, func(a, b share) int {
		return cmp.Or(cmp.Compare(b.Lookups, a.Lookups), strings.Compare(a.Name, b.Name))
	})
	out = out[:min(len(out), limit)]
	for i := range out {
		out[i].Percent = int(out[i].Lookups * 100 / all)
		out[i].Width = max(1, 100*float64(out[i].Lookups)/float64(most))
	}
	return out
}

type userSites struct {
	Name, Link string
	Lookups    uint64
	Kinds      []share
}

func (a *Admin) sitesPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	st := a.Sessions.Store
	chosen := siteRanges[1]
	for _, x := range siteRanges {
		if x.Key == r.URL.Query().Get("range") {
			chosen = x
		}
	}
	var from time.Time
	if chosen.days > 0 {
		from = a.now().AddDate(0, 0, 1-chosen.days)
	}
	var one store.User
	if v := r.URL.Query().Get("user"); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err == nil {
			one, err = st.UserByID(ctx, id)
		}
		if err != nil {
			http.NotFound(w, r)
			return
		}
		// Reading one person's browsing is itself recorded.
		a.record(who(r).name, "viewed the websites of "+one.Username, remoteIP(r))
	}
	rows, err := st.Sites(ctx, one.ID, from)
	if err != nil {
		fail(w, err)
		return
	}
	text, err := st.Setting(ctx, siteRulesSetting)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		fail(w, err)
		return
	}
	rules, err := sites.ParseRules(text)
	if err != nil {
		fail(w, err)
		return
	}
	users, err := st.Users(ctx)
	if err != nil {
		fail(w, err)
		return
	}

	kinds, domains := map[string]uint64{}, map[string]uint64{}
	perUser, perUserTotal := map[int64]map[string]uint64{}, map[int64]uint64{}
	for _, x := range rows {
		kind := sites.Category(x.Domain, rules)
		kinds[kind] += x.Lookups
		domains[x.Domain] += x.Lookups
		if perUser[x.UserID] == nil {
			perUser[x.UserID] = map[string]uint64{}
		}
		perUser[x.UserID][kind] += x.Lookups
		perUserTotal[x.UserID] += x.Lookups
	}
	// Choosing a kind lists only its domains, including ones too rare to make
	// the overall top.
	kind, listed, limit := r.URL.Query().Get("kind"), domains, 100
	if kind != "" {
		listed, limit = map[string]uint64{}, 500
		for d, n := range domains {
			if sites.Category(d, rules) == kind {
				listed[d] = n
			}
		}
	}
	top := ranked(listed, limit)
	for i := range top {
		top[i].Category = sites.Category(top[i].Name, rules)
	}
	groupNames := sites.Categories()
	for _, c := range rules {
		groupNames = append(groupNames, c)
	}
	slices.Sort(groupNames)
	groupNames = slices.Compact(groupNames)
	var people []userSites
	for _, u := range users {
		if n := perUserTotal[u.ID]; n > 0 && one.ID == 0 {
			people = append(people, userSites{u.Username,
				"/admin/sites?range=" + chosen.Key + "&user=" + strconv.FormatInt(u.ID, 10), n, ranked(perUser[u.ID], 3)})
		}
	}
	slices.SortStableFunc(people, func(a, b userSites) int { return cmp.Compare(b.Lookups, a.Lookups) })

	days, trend, err := a.trends(ctx, one.ID)
	if err != nil {
		fail(w, err)
		return
	}
	_, watched, err := a.siteSettings(ctx)
	if err != nil {
		fail(w, err)
		return
	}
	found, err := a.watchedToday(ctx)
	if err != nil {
		fail(w, err)
		return
	}
	type flagged struct {
		Kind  string
		Users []store.User
	}
	var today []flagged
	for _, kind := range watched {
		x := flagged{Kind: kind}
		for _, u := range users {
			if found[kind][u.ID] && (one.ID == 0 || u.ID == one.ID) {
				x.Users = append(x.Users, u)
			}
		}
		if len(x.Users) > 0 {
			today = append(today, x)
		}
	}
	watching := map[string]bool{}
	for _, v := range watched {
		watching[v] = true
	}

	a.page(w, r, "sites.html", "Websites", map[string]any{
		"Days": days, "Trend": trend, "Watching": watching, "Today": today,
		"Ranges": siteRanges, "Range": chosen.Key, "User": one, "Kinds": ranked(kinds, 50),
		"Domains": top, "People": people, "Rules": text, "Categories": strings.Join(sites.Categories(), ", "),
		"Recording": recordsSites(ctx, st), "Kind": kind, "GroupNames": groupNames})
}

// groupSites puts the ticked domains in one category.
func (a *Admin) groupSites(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	err := a.addRules(r)
	if err != nil {
		a.record(who(r).name, "failed: group websites: "+err.Error(), remoteIP(r))
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	a.record(who(r).name, describe(r), remoteIP(r))
	// Back to the list the domains were ticked in.
	back := url.Values{}
	for _, key := range []string{"range", "user", "kind"} {
		if v := r.PostFormValue(key); v != "" {
			back.Set(key, v)
		}
	}
	http.Redirect(w, r, "/admin/sites?"+back.Encode(), http.StatusSeeOther)
}

func (a *Admin) addRules(r *http.Request) error {
	if err := r.ParseForm(); err != nil {
		return err
	}
	// Joining the fields also removes any line breaks.
	category := strings.Join(strings.Fields(r.PostForm.Get("category")), " ")
	if category == "" || len(category) > 40 {
		return errors.New("enter a group name of up to 40 characters")
	}
	chosen := map[string]bool{}
	var added []string
	for _, v := range r.PostForm["domain"] {
		d, ok := sites.Domain(v)
		if !ok {
			return errors.New("that is not a domain")
		}
		if !chosen[d] {
			chosen[d] = true
			added = append(added, d+" "+category)
		}
	}
	if len(added) == 0 {
		return errors.New("tick at least one domain")
	}
	text, err := a.Sessions.Store.Setting(r.Context(), siteRulesSetting)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	// Drop earlier rules for these domains; keep everything else as written.
	var lines []string
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r", ""), "\n") {
		if fields := strings.Fields(line); len(fields) > 0 {
			if d, ok := sites.Domain(fields[0]); ok && chosen[d] {
				continue
			}
			lines = append(lines, line)
		}
	}
	text = strings.Join(append(lines, added...), "\n")
	if _, err := sites.ParseRules(text); err != nil {
		return err
	}
	return a.Sessions.Store.SetSetting(r.Context(), siteRulesSetting, text)
}

func (a *Admin) setSiteRules(r *http.Request) error {
	text := r.PostFormValue("rules")
	if _, err := sites.ParseRules(text); err != nil {
		return err
	}
	return a.Sessions.Store.SetSetting(r.Context(), siteRulesSetting, text)
}
