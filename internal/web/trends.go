package web

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"netration/internal/sites"
	"netration/internal/store"
)

const siteWatchSetting = "site_watch" // one category name per line

const trendDays = 7

func (a *Admin) siteSettings(ctx context.Context) (rules map[string]string, watched []string, err error) {
	read := func(key string) (string, error) {
		v, err := a.Sessions.Store.Setting(ctx, key)
		if errors.Is(err, store.ErrNotFound) {
			err = nil
		}
		return v, err
	}
	text, err := read(siteRulesSetting)
	if err != nil {
		return nil, nil, err
	}
	if rules, err = sites.ParseRules(text); err != nil {
		return nil, nil, err
	}
	text, err = read(siteWatchSetting)
	if text != "" {
		watched = strings.Split(text, "\n")
	}
	return rules, watched, err
}

type trendRow struct {
	Name    string
	Counts  []uint64 // oldest day first
	Watched bool
}

// trends is lookups per category over the last week, busiest first.
func (a *Admin) trends(ctx context.Context, userID int64) (days []string, out []trendRow, err error) {
	rules, watched, err := a.siteSettings(ctx)
	if err != nil {
		return nil, nil, err
	}
	now := a.now()
	index := map[string]int{}
	for i := range trendDays {
		day := now.AddDate(0, 0, i+1-trendDays)
		index[day.Format(time.DateOnly)] = i
		days = append(days, day.Format("2 Jan"))
	}
	list, err := a.Sessions.Store.SiteDays(ctx, now.AddDate(0, 0, 1-trendDays))
	if err != nil {
		return nil, nil, err
	}
	rows := map[string][]uint64{}
	for _, x := range list {
		i, ok := index[x.Day]
		if !ok || (userID != 0 && x.UserID != userID) {
			continue
		}
		kind := sites.Category(x.Domain, rules)
		if rows[kind] == nil {
			rows[kind] = make([]uint64, trendDays)
		}
		rows[kind][i] += x.Lookups
	}
	sum := func(v []uint64) (n uint64) {
		for _, x := range v {
			n += x
		}
		return n
	}
	for name, counts := range rows {
		out = append(out, trendRow{name, counts, slices.Contains(watched, name)})
	}
	slices.SortFunc(out, func(x, y trendRow) int {
		if d := int(sum(y.Counts)) - int(sum(x.Counts)); d != 0 {
			return d
		}
		return strings.Compare(x.Name, y.Name)
	})
	return days, out, nil
}

// watchedToday maps each watched category looked up today to the users who did.
func (a *Admin) watchedToday(ctx context.Context) (map[string]map[int64]bool, error) {
	rules, watched, err := a.siteSettings(ctx)
	if err != nil || len(watched) == 0 {
		return nil, err
	}
	list, err := a.Sessions.Store.SiteDays(ctx, a.now())
	if err != nil {
		return nil, err
	}
	out := map[string]map[int64]bool{}
	for _, x := range list {
		if kind := sites.Category(x.Domain, rules); slices.Contains(watched, kind) {
			if out[kind] == nil {
				out[kind] = map[int64]bool{}
			}
			out[kind][x.UserID] = true
		}
	}
	return out, nil
}

// watchAlerts words today's watched lookups without naming anyone, so that they
// can be sent off the server.
func (a *Admin) watchAlerts(ctx context.Context) []string {
	found, err := a.watchedToday(ctx)
	if err != nil {
		return []string{"Watched websites cannot be checked: " + err.Error()}
	}
	var out []string
	for kind := range found {
		out = append(out, "Watched kind of website looked up on "+a.now().Format("2 January")+": "+kind+".")
	}
	slices.Sort(out)
	return out
}

func (a *Admin) setWatch(r *http.Request) error {
	if err := r.ParseForm(); err != nil {
		return err
	}
	var names []string
	for _, v := range r.PostForm["watch"] {
		if v = strings.Join(strings.Fields(v), " "); v != "" && len(v) <= 40 {
			names = append(names, v)
		}
	}
	slices.Sort(names)
	return a.Sessions.Store.SetSetting(r.Context(), siteWatchSetting, strings.Join(slices.Compact(names), "\n"))
}
