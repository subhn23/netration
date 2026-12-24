package web

import (
	"context"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"netration/internal/session"
	"netration/internal/store"
)

func TestParseAgent(t *testing.T) {
	for ua, want := range map[string]deviceInfo{
		"Mozilla/5.0 (iPhone; CPU iPhone OS 18_2 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.2 Mobile/15E148 Safari/604.1": {"Phone", "iOS 18.2", "Safari", "iPhone"},
		"Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0 Mobile Safari/537.36":                             {"Phone", "Android 10", "Chrome", ""},
		"Mozilla/5.0 (Linux; Android 14; SM-X700 Build/UP1A) AppleWebKit/537.36 Chrome/130.0 Safari/537.36":                                       {"Tablet", "Android 14", "Chrome", "SM-X700"},
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/130.0 Safari/537.36 Edg/130.0":                                       {"Computer", "Windows 10 or 11", "Edge", ""},
		"": {},
	} {
		if got := parseAgent(ua); got != want {
			t.Errorf("%q: %+v, want %+v", ua, got, want)
		}
	}
}

func TestDevicePages(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	m := &session.Manager{Store: st, FW: nopFW{}}
	admin, signedIn := newAdmin(t, &Admin{Sessions: m})
	mac := "aa:bb:cc:dd:ee:01"
	inner := (&Portal{Sessions: m, URL: "https://portal.test",
		MACFor: func(string) (string, error) { return mac, nil }}).Handler()
	// Each simulated device has its own address.
	portal := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = "10.0.0." + mac[len(mac)-1:] + ":5000"
		inner.ServeHTTP(w, r)
	})
	request(admin, "POST", "/admin/groups", url.Values{"name": {"staff"}, "quota_gb": {"2"}, "period": {"monthly"}, "devices": {"1"}}, signedIn)
	for _, name := range []string{"asha", "ravi"} {
		request(admin, "POST", "/admin/users", url.Values{"username": {name}, "password": {"long-password"}, "group": {"2"}}, signedIn)
	}

	login := url.Values{"username": {"asha"}, "password": {"long-password"}}
	w := request(portal, "POST", "/login", login, map[string]string{"User-Agent": "Mozilla/5.0 (Windows NT 10.0) Firefox/130"})
	cookies := w.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("no user cookie: %d %s", w.Code, w.Body)
	}
	asha := map[string]string{"Cookie": cookies[0].Name + "=" + cookies[0].Value}
	first := mac

	body := request(portal, "GET", "/", nil, asha).Body.String()
	for _, want := range []string{first, "Windows 10 or 11", "Firefox", "This device", "My internet use", `class="chart"`} {
		if !strings.Contains(body, want) {
			t.Errorf("own devices page lacks %q", want)
		}
	}
	// Being online is enough to see the devices.
	if page := request(portal, "GET", "/", nil, nil).Body.String(); !strings.Contains(page, first) || strings.Contains(page, "Enter your password") {
		t.Error("an online device should see its user's devices without a password")
	}
	if body := request(admin, "GET", "/admin/users/2", nil, signedIn).Body.String(); !strings.Contains(body, first) {
		t.Error("admin page lacks the device")
	}

	// At the device limit, a second device can still sign in to the list.
	mac = "aa:bb:cc:dd:ee:02"
	w = request(portal, "POST", "/login", login, nil)
	if w.Code != 403 || len(w.Result().Cookies()) != 1 {
		t.Fatalf("device limit: %d, %d cookies", w.Code, len(w.Result().Cookies()))
	}

	// Ravi cannot touch Asha's device.
	mac = "aa:bb:cc:dd:ee:03"
	w = request(portal, "POST", "/login", url.Values{"username": {"ravi"}, "password": {"long-password"}}, nil)
	ravi := map[string]string{"Cookie": w.Result().Cookies()[0].Name + "=" + w.Result().Cookies()[0].Value}
	if w := request(portal, "POST", "/devices/block", url.Values{"mac": {first}}, ravi); w.Code != 404 {
		t.Errorf("another user's device: %d", w.Code)
	}
	mac = "aa:bb:cc:dd:ee:02"

	// The administrator blocks it; the owner cannot lift that.
	if w := request(admin, "POST", "/admin/users/2/devices/block", url.Values{"mac": {first}}, signedIn); w.Header().Get("Location") != "/admin/users/2" {
		t.Fatalf("admin block: %d %q", w.Code, w.Header().Get("Location"))
	}
	if w := request(portal, "POST", "/devices/unblock", url.Values{"mac": {first}}, asha); w.Code != 403 {
		t.Errorf("user unblock of admin block: %d", w.Code)
	}
	// From the blocked device itself the list is closed.
	mac = first
	if w := request(portal, "GET", "/", nil, asha); w.Code != 403 || strings.Contains(w.Body.String(), "Operating system") {
		t.Errorf("blocked device still manages the account: %d", w.Code)
	}
	if by, _ := st.BlockedBy(ctx, 2, first); by != store.ByAdmin {
		t.Errorf("blocked by %q", by)
	}
}

func TestPasswordChangeAndReset(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	m := &session.Manager{Store: st, FW: nopFW{}}
	admin, signedIn := newAdmin(t, &Admin{Sessions: m})
	mac := "aa:bb:cc:dd:ee:01"
	portal := (&Portal{Sessions: m, URL: "https://portal.test",
		MACFor: func(string) (string, error) { return mac, nil }}).Handler()
	request(admin, "POST", "/admin/groups", url.Values{"name": {"staff"}, "quota_gb": {"2"}, "period": {"monthly"}, "devices": {"1"}}, signedIn)
	request(admin, "POST", "/admin/users", url.Values{"username": {"asha"}, "password": {"first-password"}, "group": {"2"}}, signedIn)

	w := request(portal, "POST", "/login", url.Values{"username": {"asha"}, "password": {"first-password"}, "remember": {"on"}}, nil)
	old := map[string]string{"Cookie": w.Result().Cookies()[0].Name + "=" + w.Result().Cookies()[0].Value}
	if body := request(portal, "GET", "/", nil, nil).Body.String(); !strings.Contains(body, "stays signed in") || !strings.Contains(body, "Starts again on") {
		t.Errorf("status page: %s", body)
	}

	change := func(current, password, repeat string) (int, []string) {
		w := request(portal, "POST", "/devices/password", url.Values{
			"current_password": {current}, "password": {password}, "repeat_password": {repeat}}, old)
		var cookies []string
		for _, c := range w.Result().Cookies() {
			cookies = append(cookies, c.Name+"="+c.Value)
		}
		return w.Code, cookies
	}
	for _, bad := range [][3]string{{"wrong", "second-password", "second-password"},
		{"first-password", "short", "short"}, {"first-password", "second-password", "different-one"}} {
		if code, _ := change(bad[0], bad[1], bad[2]); code == 303 {
			t.Errorf("accepted %q", bad)
		}
	}
	code, cookies := change("first-password", "second-password", "second-password")
	if code != 303 || len(cookies) != 1 {
		t.Fatalf("change: %d", code)
	}
	fresh := map[string]string{"Cookie": cookies[0]}
	open := func(who map[string]string) bool {
		// From a device that is not online, only the sign-in can show them.
		was := mac
		mac = "aa:bb:cc:dd:ee:09"
		defer func() { mac = was }()
		return strings.Contains(request(portal, "GET", "/", nil, who).Body.String(), "Change my password")
	}
	if open(old) || !open(fresh) {
		t.Fatal("the old sign-in should end and the new one should work")
	}

	// An administrator's reset signs the user out and never logs the password.
	if w := request(admin, "POST", "/admin/users/2/password", url.Values{"password": {"third-password"}}, signedIn); w.Code != 303 {
		t.Fatalf("reset: %d %s", w.Code, w.Body)
	}
	if open(fresh) {
		t.Fatal("still signed in after a reset")
	}
	if active, _ := st.ActiveSessions(t.Context()); len(active) != 0 {
		t.Fatalf("still online after a reset: %+v", active)
	}
}

func TestKeptSignInRotates(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	m := &session.Manager{Store: st, FW: nopFW{}, Now: func() time.Time { return now }}
	admin, signedIn := newAdmin(t, &Admin{Sessions: m})
	mac := "aa:bb:cc:dd:ee:01"
	newPortal := func() http.Handler {
		return (&Portal{Sessions: m, URL: "https://portal.test",
			MACFor: func(string) (string, error) { return mac, nil }}).Handler()
	}
	portal := newPortal()
	request(admin, "POST", "/admin/groups", url.Values{"name": {"staff"}, "quota_gb": {"2"}, "period": {"monthly"}, "devices": {"2"}}, signedIn)
	request(admin, "POST", "/admin/users", url.Values{"username": {"asha"}, "password": {"long-password"}, "group": {"2"}}, signedIn)
	login := url.Values{"username": {"asha"}, "password": {"long-password"}, "remember": {"on"}}

	// visit reports whether the devices show, and the token after the visit.
	visit := func(token string) (bool, string) {
		// From a device that is not online, only the token can show the devices.
		was := mac
		mac = "aa:bb:cc:dd:ee:09"
		defer func() { mac = was }()
		w := request(portal, "GET", "/", nil, map[string]string{"Cookie": userCookie + "=" + token})
		for _, c := range w.Result().Cookies() {
			token = c.Value
		}
		return strings.Contains(w.Body.String(), "Change my password"), token
	}
	signIn := func() string {
		cookie := request(portal, "POST", "/login", login, nil).Result().Cookies()[0]
		if cookie.MaxAge != int(keptFor/time.Second) || !cookie.HttpOnly {
			t.Fatalf("cookie: %+v", cookie)
		}
		return cookie.Value
	}

	first := signIn()
	if ok, same := visit(first); !ok || same != first {
		t.Fatal("a fresh token should work and stay")
	}
	portal = newPortal() // as after a restart
	now = now.Add(2 * time.Hour)
	ok, second := visit(first)
	if !ok || second == first {
		t.Fatal("the token was not replaced")
	}
	// The old one is tolerated for a moment, then ends the sign-in for both.
	if ok, _ := visit(first); !ok {
		t.Fatal("no grace for a request already on its way")
	}
	now = now.Add(2 * time.Minute)
	if ok, _ := visit(first); ok {
		t.Fatal("a replaced token was accepted")
	}
	if ok, _ := visit(second); ok {
		t.Fatal("the sign-in survived a copied token")
	}

	// Each use within 30 days extends it; longer unused and it ends.
	token := signIn()
	for range 3 {
		now = now.Add(20 * 24 * time.Hour)
		if ok, token = visit(token); !ok {
			t.Fatal("a used sign-in expired")
		}
	}
	now = now.Add(31 * 24 * time.Hour)
	if ok, _ = visit(token); ok {
		t.Fatal("still signed in after a month unused")
	}

	// Blocking the device and signing out both end it.
	token = signIn()
	if err := m.BlockDevice(ctx, 2, mac, store.ByAdmin); err != nil {
		t.Fatal(err)
	}
	if err := m.UnblockDevice(ctx, 2, mac, store.ByAdmin); err != nil {
		t.Fatal(err)
	}
	if ok, _ = visit(token); ok {
		t.Fatal("still signed in after the device was blocked")
	}
	token = signIn()
	request(portal, "POST", "/logout", nil, map[string]string{"Cookie": userCookie + "=" + token})
	if ok, _ = visit(token); ok {
		t.Fatal("still signed in after signing out")
	}
}

func TestAdminSeesGraphAndUnblocksUserBlock(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	m := &session.Manager{Store: st, FW: nopFW{}}
	admin, signedIn := newAdmin(t, &Admin{Sessions: m})
	mac := "aa:bb:cc:dd:ee:01"
	portal := (&Portal{Sessions: m, URL: "https://portal.test",
		MACFor: func(string) (string, error) { return mac, nil }}).Handler()
	request(admin, "POST", "/admin/groups", url.Values{"name": {"staff"}, "quota_gb": {"2"}, "period": {"monthly"}, "devices": {"2"}}, signedIn)
	request(admin, "POST", "/admin/users", url.Values{"username": {"asha"}, "password": {"long-password"}, "group": {"2"}}, signedIn)
	login := url.Values{"username": {"asha"}, "password": {"long-password"}}
	request(portal, "POST", "/login", login, nil)

	if w := request(portal, "POST", "/devices/block", url.Values{"mac": {mac}}, nil); w.Code != 303 {
		t.Fatalf("user block: %d %s", w.Code, w.Body)
	}
	body := request(admin, "GET", "/admin/users/2?range=24h", nil, signedIn).Body.String()
	for _, want := range []string{"Blocked by user", "devices/unblock", `class="chart"`, "/admin/users/2?range=30d"} {
		if !strings.Contains(body, want) {
			t.Errorf("admin's user page lacks %q", want)
		}
	}
	if w := request(admin, "POST", "/admin/users/2/devices/unblock", url.Values{"mac": {mac}}, signedIn); w.Code != 303 {
		t.Fatalf("admin unblock: %d %s", w.Code, w.Body)
	}
	if w := request(portal, "POST", "/login", login, nil); w.Code != 303 {
		t.Errorf("the device cannot sign in after being unblocked: %d", w.Code)
	}
}
