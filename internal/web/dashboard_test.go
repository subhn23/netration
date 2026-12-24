package web

import (
	"strings"
	"testing"
	"time"

	"netration/internal/store"
)

func TestColumns(t *testing.T) {
	ist := time.FixedZone("IST", 5*3600+1800)
	now := time.Date(2026, 12, 24, 14, 45, 0, 0, ist)
	hours := []store.Traffic{
		{Hour: now.Add(-40 * time.Minute), Bytes: store.Bytes{Down: 5}},
		{Hour: now.Add(-26 * time.Hour), Bytes: store.Bytes{Down: 7}},
		{Hour: time.Date(2026, 12, 23, 23, 30, 0, 0, ist), Bytes: store.Bytes{Up: 3}},
	}
	day := columns(periods[0], now, hours)
	var total uint64
	for _, c := range day {
		total += c.Down + c.Up
	}
	if len(day) != 24 || total != 8 || day[23].Label != "14:00" || day[23].Start.Minute() != 0 {
		t.Errorf("24h: %d columns, %d bytes", len(day), total)
	}
	week := columns(periods[1], now, hours)
	if len(week) != 7 || week[6].Label != "24 Dec" || week[6].Down != 5 || week[5].Down != 7 || week[5].Up != 3 {
		t.Errorf("7d: %+v", week)
	}
}

func TestChartAndBars(t *testing.T) {
	svg := string(trafficChart([]column{{Label: "a"}, {Label: "b", Down: 1_500_000, Up: 300_000}}, 800))
	if !strings.Contains(svg, "2.0 MB") || niceMax(2_200_000) != 2_500_000 || strings.Count(svg, `<rect class="down"`) != 1 || strings.Contains(svg, "NaN") {
		t.Errorf("chart: %s", svg)
	}
	rows := barRows(map[string]uint64{"a": 10, "b": 40, "c": 0}, 5)
	if len(rows) != 2 || rows[0].Name != "b" || rows[0].Width != 100 || rows[1].Width != 25 {
		t.Errorf("bars: %+v", rows)
	}
}
