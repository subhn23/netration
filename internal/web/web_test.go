package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"netration/internal/events"
	"netration/internal/firewall"
	"netration/internal/logs"
	"netration/internal/session"
	"netration/internal/store"
)

type nopFW struct{}

func (nopFW) Allow(context.Context, firewall.Client, bool) error { return nil }
func (nopFW) SetLocal(context.Context, []string) error           { return nil }
func (nopFW) Revoke(context.Context, firewall.Client) error      { return nil }
func (nopFW) Shape(context.Context, firewall.Client, firewall.Limit) error {
	return nil
}
func (nopFW) Counters(context.Context) ([]firewall.Counter, error) { return nil, nil }

func request(h http.Handler, method, path string, form url.Values, headers map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestAdminThenPortal(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	m := &session.Manager{Store: st, FW: nopFW{}}
	admin, signedIn := newAdmin(t, &Admin{Sessions: m})
	portal := (&Portal{Sessions: m, URL: "https://portal.test",
		MACFor: func(string) (string, error) { return "aa:bb:cc:dd:ee:ff", nil }}).Handler()

	if w := request(admin, "GET", "/admin/", nil, nil); w.Header().Get("Location") != "/login" {
		t.Fatalf("not signed in: %d", w.Code)
	}
	cross := map[string]string{"Cookie": signedIn["Cookie"], "Sec-Fetch-Site": "cross-site"}
	group := url.Values{"name": {"staff"}, "quota_gb": {"2"}, "period": {"monthly"}, "devices": {"2"}}
	if w := request(admin, "POST", "/admin/groups", group, cross); w.Code != http.StatusForbidden {
		t.Fatalf("cross-site post: %d", w.Code)
	}
	if w := request(admin, "POST", "/admin/groups", group, signedIn); w.Code != http.StatusSeeOther {
		t.Fatalf("add group: %d %s", w.Code, w.Body)
	}
	groups, _ := st.Groups(context.Background())
	user := url.Values{"username": {"<b>ravi"}, "password": {"long-password"}, "group": {"2"}}
	if len(groups) != 2 || request(admin, "POST", "/admin/users", user, signedIn).Code != http.StatusSeeOther {
		t.Fatal("add user failed")
	}
	for _, path := range []string{"/admin/", "/admin/users", "/admin/groups", "/admin/network", "/admin/admins"} {
		w := request(admin, "GET", path, nil, signedIn)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "</html>") || strings.Contains(w.Body.String(), "<b>ravi") {
			t.Errorf("%s: %d, broken or not escaped", path, w.Code)
		}
	}
	speed := url.Values{"down_mbps": {"2.5"}, "up_mbps": {""}}
	if w := request(admin, "POST", "/admin/users/2/speed", speed, signedIn); w.Code != http.StatusSeeOther {
		t.Fatalf("set speed: %d %s", w.Code, w.Body)
	}
	if u, _ := st.UserByID(context.Background(), 2); u.DownKbps != 2500 || u.UpKbps != 0 {
		t.Errorf("saved speed: %d/%d", u.DownKbps, u.UpKbps)
	}
	if body := request(admin, "GET", "/admin/users/2", nil, signedIn).Body.String(); !strings.Contains(body, `value="2.5"`) {
		t.Error("user page does not show the speed limit")
	}
	if w := request(admin, "POST", "/admin/users/2/speed", url.Values{"down_mbps": {"fast"}}, signedIn); w.Code != http.StatusBadRequest {
		t.Errorf("bad speed: %d", w.Code)
	}
	edit := url.Values{"username": {"admin"}, "group": {"1"}}
	if w := request(admin, "POST", "/admin/users/2/edit", edit, signedIn); w.Code != http.StatusBadRequest {
		t.Errorf("took another user's name: %d", w.Code)
	}
	if err := st.AddUser(context.Background(), "temp", "hash", 1); err != nil {
		t.Fatal(err)
	}
	if w := request(admin, "POST", "/admin/users/3/edit", url.Values{"username": {"meena"}, "group": {"2"}}, signedIn); w.Code != http.StatusSeeOther {
		t.Fatalf("edit: %d %s", w.Code, w.Body)
	}
	if u, _ := st.UserByID(context.Background(), 3); u.Username != "meena" || u.Group.ID != 2 {
		t.Errorf("edited user: %q in group %d", u.Username, u.Group.ID)
	}
	if w := request(admin, "POST", "/admin/users/1/delete", nil, signedIn); w.Code != http.StatusBadRequest {
		t.Errorf("deleted own account: %d", w.Code)
	}
	if w := request(admin, "POST", "/admin/users/3/delete", nil, signedIn); w.Code != http.StatusSeeOther {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	if _, err := st.UserByID(context.Background(), 3); err == nil {
		t.Error("user still there")
	}
	ctx := context.Background()
	if err := st.AddGroup(ctx, store.Group{Name: "old", QuotaBytes: 1e9, Period: "daily", DeviceLimit: 1}); err != nil {
		t.Fatal(err)
	}
	if w := request(admin, "POST", "/admin/groups/3", url.Values{"name": {"staff"}}, signedIn); w.Code != http.StatusBadRequest {
		t.Errorf("took another group's name: %d", w.Code)
	}
	change := url.Values{"name": {"visitors"}, "period": {"weekly"}}
	if w := request(admin, "POST", "/admin/groups/3", change, signedIn); w.Code != http.StatusSeeOther {
		t.Fatalf("edit group: %d %s", w.Code, w.Body)
	}
	all, _ := st.Groups(ctx)
	i := slices.IndexFunc(all, func(g store.Group) bool { return g.ID == 3 })
	if g := all[i]; g.Name != "visitors" || g.Period != "weekly" || g.QuotaBytes != 1e9 || g.DeviceLimit != 1 {
		t.Errorf("edited group: %+v", g)
	}
	if body := request(admin, "GET", "/admin/groups", nil, signedIn).Body.String(); !strings.Contains(body, "Yes, delete visitors") || strings.Contains(body, "Yes, delete staff") {
		t.Error("delete is offered for the wrong groups")
	}
	if w := request(admin, "POST", "/admin/groups/2/delete", nil, signedIn); w.Code != http.StatusBadRequest {
		t.Errorf("deleted a group with users: %d", w.Code)
	}
	if w := request(admin, "POST", "/admin/groups/3/delete", nil, signedIn); w.Code != http.StatusSeeOther {
		t.Fatalf("delete group: %d %s", w.Code, w.Body)
	}
	if left, _ := st.Groups(ctx); len(left) != 2 {
		t.Errorf("%d groups left", len(left))
	}
	for _, path := range []string{"/static/app.js", "/static/app.css", "/static/sutra/src/index.js", "/static/sutra/fonts/IBMPlexSans.ttf"} {
		if w := request(admin, "GET", path, nil, nil); w.Code != http.StatusOK {
			t.Errorf("%s: %d", path, w.Code)
		}
	}

	if w := request(portal, "GET", "/api/captive", nil, nil); !strings.Contains(w.Body.String(), `"captive":true`) {
		t.Errorf("captive before login: %s", w.Body)
	}
	login := url.Values{"username": {"<b>ravi"}, "password": {"long-password"}}
	if w := request(portal, "POST", "/login", login, nil); w.Code != http.StatusSeeOther {
		t.Fatalf("login: %d %s", w.Code, w.Body)
	}
	if body := request(portal, "GET", "/", nil, nil).Body.String(); !strings.Contains(body, "2.00 GB left") {
		t.Errorf("status page: %s", body)
	}
	if w := request(portal, "GET", "/api/captive", nil, nil); !strings.Contains(w.Body.String(), `"captive":false`) {
		t.Errorf("captive after login: %s", w.Body)
	}
}

func TestNetworkPage(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	admin, signedIn := newAdmin(t, &Admin{Sessions: &session.Manager{Store: st, FW: nopFW{}}})
	w := request(admin, "GET", "/admin/network", nil, signedIn)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "</html>") {
		t.Fatalf("network page: %d %s", w.Code, w.Body)
	}
}

func signIn(t *testing.T, h http.Handler, name, password string) map[string]string {
	t.Helper()
	w := request(h, "POST", "/login", url.Values{"username": {name}, "password": {password}}, nil)
	if len(w.Result().Cookies()) != 1 {
		t.Fatalf("admin sign in: %d %s", w.Code, w.Body)
	}
	c := w.Result().Cookies()[0]
	return map[string]string{"Cookie": c.Name + "=" + c.Value}
}

func newAdmin(t *testing.T, a *Admin) (http.Handler, map[string]string) {
	t.Helper()
	if err := a.Bootstrap(context.Background(), "admin-password"); err != nil {
		t.Fatal(err)
	}
	h := a.Handler()
	return h, signIn(t, h, "admin", "admin-password")
}

func TestAdminAccounts(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var recorded []logs.Entry
	logging := &Logging{Store: st, Shipper: &logs.Shipper{}}
	a := &Admin{Sessions: &session.Manager{Store: st, FW: nopFW{}}, Logs: logging}
	if a.Bootstrap(context.Background(), "short") == nil {
		t.Fatal("accepted a short first password")
	}
	h, first := newAdmin(t, a)
	post := func(who map[string]string, path string, form url.Values) int {
		return request(h, "POST", path, form, who).Code
	}
	in := func(who map[string]string) bool {
		return request(h, "GET", "/admin/admins", nil, who).Code == http.StatusOK
	}
	if w := request(h, "POST", "/login", url.Values{"username": {"admin"}, "password": {"wrong"}}, nil); len(w.Result().Cookies()) != 0 {
		t.Fatal("wrong password signed in")
	}
	add := url.Values{"username": {"meena"}, "password": {"second-admin-password"}, "group": {"1"}}
	if post(first, "/admin/admins", add) != http.StatusSeeOther {
		t.Fatal("add admin failed")
	}
	second := signIn(t, h, "meena", "second-admin-password")
	if post(second, "/admin/admins/2/delete", nil) != http.StatusBadRequest {
		t.Error("removed own role")
	}
	if post(second, "/admin/users/2/block", nil) != http.StatusBadRequest {
		t.Error("blocked own account")
	}
	if post(second, "/admin/users/1/password", url.Values{"password": {"eightchr"}}) != http.StatusBadRequest {
		t.Error("gave an administrator a short password")
	}
	if post(second, "/admin/admins/1/delete", nil) != http.StatusSeeOther {
		t.Fatal("remove failed")
	}
	if in(first) {
		t.Error("removed admin still has the console")
	}
	if u, err := st.UserByID(context.Background(), 1); err != nil || u.IsAdmin {
		t.Errorf("the account should stay, without the role: %+v %v", u, err)
	}
	if st.SetAdmin(context.Background(), 2, false) == nil {
		t.Error("removed the last admin")
	}
	// An ordinary user cannot use the console.
	if post(second, "/admin/users", url.Values{"username": {"asha"}, "password": {"long-password"}, "group": {"1"}}) != http.StatusSeeOther {
		t.Fatal("add user failed")
	}
	if w := request(h, "POST", "/login", url.Values{"username": {"asha"}, "password": {"long-password"}}, nil); len(w.Result().Cookies()) != 0 {
		t.Error("an ordinary user got an admin session")
	}
	// A new password ends the console sessions made with the old one.
	if err := a.Sessions.SetPassword(context.Background(), 2, "third-admin-password", ""); err != nil {
		t.Fatal(err)
	}
	if in(second) {
		t.Error("still signed in after a password change")
	}
	second = signIn(t, h, "meena", "third-admin-password")

	// Actions are recorded with who did them, without passwords.
	logging.Shipper.Store = logs.Client{URL: fakeLogServer(t, &recorded)}
	post(second, "/admin/admins", url.Values{"username": {"ravi"}, "password": {"another-long-password"}, "group": {"1"}})
	if err := logging.Shipper.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, e := range recorded {
		if strings.Contains(e.Message, "password=") || strings.Contains(e.Message, "another-long") {
			t.Errorf("password logged: %s", e.Message)
		}
		found = found || (e.Admin == "meena" && strings.Contains(e.Message, "username=ravi"))
	}
	if !found {
		t.Errorf("action not recorded: %+v", recorded)
	}
}

// The console is part of the user site, behind a password sign-in.
func TestConsoleOnUserPage(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	m := &session.Manager{Store: st, FW: nopFW{}}
	a := &Admin{Sessions: m}
	_, local := newAdmin(t, a)
	request(a.Handler(), "POST", "/admin/users", url.Values{"username": {"asha"}, "password": {"long-password"}, "group": {"1"}}, local)
	p := &Portal{Sessions: m, Admin: a, URL: "https://portal.test",
		MACFor: func(string) (string, error) { return "aa:bb:cc:dd:ee:01", nil }}
	h := p.Handler()

	// signIn returns the cookies a browser would hold.
	signIn := func(name, password string) map[string]string {
		w := request(h, "POST", "/login", url.Values{"username": {name}, "password": {password}, "remember": {"on"}}, nil)
		var all []string
		for _, c := range w.Result().Cookies() {
			if c.MaxAge >= 0 {
				all = append(all, c.Name+"="+c.Value)
			}
		}
		return map[string]string{"Cookie": strings.Join(all, "; ")}
	}
	page := func(who map[string]string, path string) string {
		return request(h, "GET", path, nil, who).Body.String()
	}

	user := signIn("asha", "long-password")
	if strings.Contains(page(user, "/"), "Admin Console") {
		t.Error("an ordinary user was offered the console")
	}
	if w := request(h, "GET", "/admin/", nil, user); w.Code != http.StatusSeeOther {
		t.Errorf("an ordinary user reached the console: %d", w.Code)
	}
	if w := request(h, "POST", "/console", url.Values{"password": {"long-password"}}, user); w.Code != http.StatusForbidden {
		t.Errorf("an ordinary user opened the console: %d", w.Code)
	}

	admin := signIn("admin", "admin-password")
	if body := page(admin, "/"); !strings.Contains(body, "Admin Console") {
		t.Error("no console button for the admin")
	}
	for _, path := range []string{"/admin/", "/admin/users", "/admin/users/1"} {
		if w := request(h, "GET", path, nil, admin); w.Code != http.StatusOK {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
	// The month-long sign-in opens it again without a password.
	kept, _, _ := strings.Cut(admin["Cookie"], "; "+adminCookie)
	only := map[string]string{"Cookie": kept}
	if w := request(h, "GET", "/admin/", nil, only); w.Code != http.StatusOK {
		t.Errorf("kept sign-in: %d %s", w.Code, w.Header().Get("Location"))
	}
	stale := map[string]string{"Cookie": kept + "; " + adminCookie + "=ended"}
	if w := request(h, "GET", "/admin/", nil, stale); w.Code != http.StatusOK {
		t.Errorf("kept sign-in with an ended console session: %d", w.Code)
	}
	// A device that is only online, with no sign-in in the browser, is asked.
	if w := request(h, "GET", "/admin/", nil, nil); w.Header().Get("Location") != "/?console=1" {
		t.Errorf("online without a sign-in: %d %s", w.Code, w.Header().Get("Location"))
	}
	if !strings.Contains(page(nil, "/?console=1"), `action="/console"`) {
		t.Error("not asked for the password")
	}
	w := request(h, "POST", "/console", url.Values{"password": {"admin-password"}}, nil)
	var names []string
	for _, c := range w.Result().Cookies() {
		names = append(names, c.Name)
	}
	if w.Header().Get("Location") != "/admin/" || !slices.Contains(names, userCookie) || !slices.Contains(names, adminCookie) {
		t.Errorf("open console: %d %v", w.Code, names)
	}
	other := request(h, "POST", "/login", url.Values{"username": {"asha"}, "password": {"long-password"}}, admin)
	if other.Code != http.StatusSeeOther {
		t.Fatalf("sign in over an admin: %d", other.Code)
	}
	if w := request(h, "GET", "/admin/", nil, admin); w.Code != http.StatusSeeOther {
		t.Error("the console stayed open after someone else signed in")
	}
	admin = signIn("admin", "admin-password")
	request(h, "POST", "/logout", nil, admin)
	if w := request(h, "GET", "/admin/", nil, admin); w.Code != http.StatusSeeOther {
		t.Error("the console stayed open after signing out")
	}
}

// fakeLogServer records what is inserted.
func fakeLogServer(t *testing.T, into *[]logs.Entry) string {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dec := json.NewDecoder(r.Body)
		for dec.More() {
			var e struct{ Msg, Admin, User, Type string }
			if dec.Decode(&e) != nil {
				break
			}
			*into = append(*into, logs.Entry{Message: e.Msg, Admin: e.Admin, User: e.User, Type: e.Type})
		}
	}))
	t.Cleanup(s.Close)
	return s.URL
}

func TestCollectNamesUsers(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	st.AddGroup(ctx, store.Group{Name: "g", QuotaBytes: 1, Period: "daily", DeviceLimit: 1})
	st.AddUser(ctx, "asha", "x", 1)
	start := time.Now().Add(-time.Minute)
	id, err := st.StartSession(ctx, 1, "aa:bb:cc:dd:ee:ff", "10.0.0.2", start)
	if err != nil {
		t.Fatal(err)
	}
	st.EndSession(ctx, id, "logout", start.Add(20*time.Second))

	var recorded []logs.Entry
	pending := []events.Event{
		{Time: start.Add(10 * time.Second), Kind: "conn", Msg: "during", IP: "10.0.0.2"},
		{Time: start.Add(40 * time.Second), Kind: "conn", Msg: "after", IP: "10.0.0.2"},
		{Time: start.Add(40 * time.Second), Kind: "dns", Msg: "lookup", IP: "10.0.0.2"},
	}
	l := &Logging{Store: st, Shipper: &logs.Shipper{Store: logs.Client{URL: fakeLogServer(t, &recorded)}},
		settings: defaultLogSettings(),
		Events: func(context.Context) (events.Batch, error) {
			out := events.Batch{Events: pending}
			pending = nil
			return out, nil
		}}
	if err := l.Collect(ctx); err != nil {
		t.Fatal(err)
	}
	l.Shipper.Flush(ctx)
	if len(recorded) != 2 || recorded[0].User != "asha" || recorded[1].Message != "lookup" || recorded[1].User != "" {
		t.Errorf("%+v", recorded)
	}
}

// A console link without the /admin prefix would land on the user page.
func TestConsoleLinks(t *testing.T) {
	files, err := filepath.Glob("templates/*.html")
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	link := regexp.MustCompile(`(?:href|action)="(/[^"]*)"`)
	for _, f := range files {
		switch filepath.Base(f) {
		case "portal.html", "login.html", "devicelist.html":
			continue // pages outside the console
		}
		body, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range link.FindAllStringSubmatch(string(body), -1) {
			to := m[1]
			if to == "/" || to == "/logout" || to == "/brand.css?v={{.Brand.Version}}" || strings.HasPrefix(to, "/static/") {
				continue
			}
			if !strings.HasPrefix(to, "/admin/") {
				t.Errorf("%s: %s leaves the console", f, to)
			}
		}
	}
}
