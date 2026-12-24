package web

import (
	"context"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"netration/internal/events"
	"netration/internal/logs"
	"netration/internal/session"
	"netration/internal/store"
)

func TestWebsites(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	admin, signedIn := newAdmin(t, &Admin{Sessions: &session.Manager{Store: st, FW: nopFW{}}})
	now := time.Now()
	if _, err := st.StartSession(ctx, 1, "aa:bb:cc:dd:ee:ff", "10.0.0.2", now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	batch := []events.Event{}
	for _, msg := range []string{"www.youtube.com (A)", "youtube.com (A)", "youtube.com (AAAA)", "odd-site.com (A)",
		"2.0.0.10.in-addr.arpa (PTR)"} {
		batch = append(batch, events.Event{Time: now, Kind: "dns", Msg: msg, IP: "10.0.0.2"})
	}
	// Nobody is signed in at this address.
	batch = append(batch, events.Event{Time: now, Kind: "dns", Msg: "stranger.com (A)", IP: "10.0.0.9"})
	logging := &Logging{Store: st, Shipper: &logs.Shipper{}, Events: func(context.Context) (events.Batch, error) {
		out := events.Batch{Events: batch}
		batch = nil
		return out, nil
	}}
	if err := logging.Collect(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := st.Sites(ctx, 0, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]uint64{}
	for _, x := range got {
		counts[x.Domain] = x.Lookups
	}
	if len(counts) != 2 || counts["youtube.com"] != 2 || counts["odd-site.com"] != 1 {
		t.Fatalf("counted: %v", counts)
	}

	page := func(path string) string {
		w := request(admin, "GET", path, nil, signedIn)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "</html>") {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		return w.Body.String()
	}
	if body := page("/admin/sites"); !strings.Contains(body, "Video and streaming") || !strings.Contains(body, "66%") ||
		!strings.Contains(body, "user=1") {
		t.Error("totals page is missing figures")
	}
	rules := url.Values{"rules": {"odd-site.com Games"}}
	if w := request(admin, "POST", "/admin/sites/categories", rules, signedIn); w.Code != http.StatusSeeOther {
		t.Fatalf("save rules: %d %s", w.Code, w.Body)
	}
	if body := page("/admin/sites?user=1&range=today"); !strings.Contains(body, "Games") {
		t.Error("custom category not used")
	}
	group := url.Values{"domain": {"odd-site.com", "youtube.com"}, "category": {"Staff  tools\nx.com Adult"}, "range": {"today"}, "kind": {"Games"}}
	w := request(admin, "POST", "/admin/sites/group", group, signedIn)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/admin/sites?kind=Games&range=today" {
		t.Fatalf("group: %d %s %s", w.Code, w.Header().Get("Location"), w.Body)
	}
	// The line break must not have made a second rule; the old one is replaced.
	text, _ := st.Setting(ctx, siteRulesSetting)
	if text != "odd-site.com Staff tools x.com Adult\nyoutube.com Staff tools x.com Adult" {
		t.Errorf("rules: %q", text)
	}
	if w := request(admin, "POST", "/admin/sites/group", url.Values{"category": {"Games"}}, signedIn); w.Code != http.StatusBadRequest {
		t.Errorf("grouped nothing: %d", w.Code)
	}
	if body := page("/admin/sites?kind=Staff+tools+x.com+Adult"); !strings.Contains(body, `value="youtube.com"`) {
		t.Error("group does not list its domains")
	}
	if body := page("/admin/sites?kind=Other"); strings.Contains(body, `value="youtube.com"`) {
		t.Error("grouped domain still under Other")
	}
	if err := st.PurgeSites(ctx, now.AddDate(0, 0, 1)); err != nil {
		t.Fatal(err)
	}
	if left, _ := st.Sites(ctx, 0, time.Time{}); len(left) != 0 {
		t.Error("old totals not removed")
	}
}
