package web

import (
	"context"
	"html/template"
	"net/url"
	"time"

	"netration/internal/session"
)

// usageGraph is one user's traffic over time, as shown to the user and to an
// administrator.
type usageGraph struct {
	Base         string // the page it is on, for the range and scope links
	Range        period
	Ranges       []period
	Scope        string // internet or local
	HasLocal     bool
	Columns      []column
	Wide, Narrow template.HTML // the same graph, for large and small screens
	Up, Down     uint64
}

// graphOf builds the graph the query asks for; wide is the large drawing's width.
func graphOf(ctx context.Context, m *session.Manager, userID int64, hasLocal bool, base string, q url.Values, wide float64) (usageGraph, error) {
	g := usageGraph{Base: base, Ranges: periods, Range: periods[1], Scope: "internet", HasLocal: hasLocal}
	for _, x := range periods {
		if x.Key == q.Get("range") {
			g.Range = x
		}
	}
	if hasLocal && q.Get("scope") == "local" {
		g.Scope = "local"
	}
	now := time.Now()
	if m.Location != nil {
		now = now.In(m.Location)
	}
	hours, err := m.Store.UserTraffic(ctx, userID, columns(g.Range, now, nil)[0].Start)
	if err != nil {
		return g, err
	}
	if g.Scope == "local" {
		for i := range hours {
			hours[i].Up, hours[i].Down = hours[i].LocalUp, hours[i].LocalDown
		}
	}
	g.Columns = columns(g.Range, now, hours)
	for _, col := range g.Columns {
		g.Up, g.Down = g.Up+col.Up, g.Down+col.Down
	}
	g.Wide, g.Narrow = trafficChart(g.Columns, wide), trafficChart(g.Columns, 340)
	return g, nil
}
