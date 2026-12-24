package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"netration/internal/session"
	"netration/internal/store"
)

func TestHealthWatchAndAlerts(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var sent []string
	telegram := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(body))
		sent = append(sent, form.Get("text"))
	}))
	defer telegram.Close()
	down := false
	a := &Admin{Sessions: &session.Manager{Store: st, FW: nopFW{}}, TelegramAPI: telegram.URL, DataDir: t.TempDir(),
		Probe: func(context.Context) error {
			if down {
				return errors.New("down")
			}
			return nil
		}}
	admin, signedIn := newAdmin(t, a)
	get := func(path string) string {
		w := request(admin, "GET", path, nil, signedIn)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "</html>") {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		return w.Body.String()
	}
	post := func(path string, form url.Values) {
		t.Helper()
		if w := request(admin, "POST", path, form, signedIn); w.Code != http.StatusSeeOther {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	post("/admin/alerts", url.Values{"current_password": {"admin-password"}, "telegram_token": {"1:secret-token"}, "telegram_chat": {"42"}})
	if strings.Contains(get("/admin/alerts"), "secret-token") {
		t.Error("the token is shown")
	}
	post("/admin/sites/watch", url.Values{"watch": {"Gambling"}})
	if err := st.CountSites(ctx, []store.SiteLookup{{UserID: 1, Domain: "bet365.com", Time: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	if body := get("/admin/sites"); !strings.Contains(body, "Watched kinds looked up today") {
		t.Error("watched lookup not flagged")
	}
	if !strings.Contains(get("/admin/"), "Gambling") {
		t.Error("watched lookup not on the dashboard")
	}

	var n notifier
	a.watch(ctx, &n)
	if len(sent) != 1 || !strings.Contains(sent[0], "Gambling") || strings.Contains(sent[0], "bet365") {
		t.Fatalf("sent %q", sent)
	}
	a.watch(ctx, &n)
	if len(sent) != 1 {
		t.Fatalf("sent again: %q", sent)
	}
	down = true
	a.watch(ctx, &n)
	if !strings.Contains(get("/admin/health"), "Unreachable") {
		t.Error("health does not show the outage")
	}
	down = false
	a.watch(ctx, &n)
	if last := sent[len(sent)-1]; !strings.Contains(last, "was unreachable") {
		t.Errorf("no report of the outage: %q", sent)
	}
}
