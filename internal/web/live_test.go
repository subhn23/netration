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

func TestLiveReportsAndImport(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	admin, signedIn := newAdmin(t, &Admin{Sessions: &session.Manager{Store: st, FW: nopFW{}}})
	post := func(list string) int {
		return request(admin, "POST", "/admin/users/import", url.Values{"password_list": {list}}, signedIn).Code
	}
	for _, bad := range []string{"", "a,short,Administrators", "a,long-password,nosuch", "admin,long-password,Administrators",
		"a,long-password,Administrators\nA,long-password,Administrators", "a,long-password"} {
		if code := post(bad); code != http.StatusBadRequest {
			t.Errorf("imported %q: %d", bad, code)
		}
	}
	if users, _ := st.Users(ctx); len(users) != 1 {
		t.Fatalf("a refused list added users: %d", len(users))
	}
	if code := post("username,password,group\nmeena,long-password,administrators\n=evil,long-password,Administrators"); code != http.StatusSeeOther {
		t.Fatalf("import: %d", code)
	}
	if err := st.Account(ctx, store.Session{UserID: 2, LastSeen: time.Now()}, "2026-12-01", store.Bytes{Down: 1234}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.StartSession(ctx, 2, "aa:aa:aa:aa:aa:01", "10.0.0.1", time.Now()); err != nil {
		t.Fatal(err)
	}
	get := func(path string) string {
		w := request(admin, "GET", path, nil, signedIn)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		return w.Body.String()
	}
	if !strings.Contains(get("/admin/live"), "10.0.0.1") || !strings.Contains(get("/admin/users/2"), "Online now") {
		t.Error("session not shown")
	}
	if body := get("/admin/users?q=mee"); !strings.Contains(body, `/admin/users/2/topup`) || strings.Contains(body, `/admin/users/1/topup`) {
		t.Error("search did not filter")
	}
	get("/admin/reports")
	if body := get("/admin/reports?format=csv"); !strings.Contains(body, "meena,Administrators,1234,0,0,0") {
		t.Errorf("report: %s", body)
	}
}
