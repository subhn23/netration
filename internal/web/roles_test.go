package web

import (
	"context"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"testing"

	"netration/internal/auth"
	"netration/internal/session"
	"netration/internal/store"
)

func TestAdminRoles(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	a := &Admin{Sessions: &session.Manager{Store: st, FW: nopFW{}}}
	handler, boss := newAdmin(t, a)
	hash, _ := auth.Hash("helper-password")
	for _, name := range []string{"helper", "asha"} {
		if err := st.AddUser(ctx, name, hash, 1); err != nil {
			t.Fatal(err)
		}
	}
	if st.SetAdminRole(ctx, 1, store.RoleViewer) == nil || st.SetAdmin(ctx, 1, false) == nil {
		t.Fatal("limited the only full administrator")
	}
	if err := st.SetAdmin(ctx, 2, true); err != nil {
		t.Fatal(err)
	}
	if st.SetAdmin(ctx, 1, false) != nil || st.SetAdmin(ctx, 1, true) != nil {
		t.Fatal("two full administrators: one may be removed")
	}
	if w := request(handler, "POST", "/admin/admins/2/role", url.Values{"role": {"helpdesk"}}, boss); w.Code != http.StatusSeeOther {
		t.Fatalf("set role: %d %s", w.Code, w.Body)
	}
	if st.SetAdmin(ctx, 1, false) == nil || st.DeleteUser(ctx, 1) == nil {
		t.Fatal("removed the last full administrator while a helpdesk one remains")
	}
	helper := signIn(t, handler, "helper", "helper-password")
	check := func(role, method, path string, allowed bool) {
		t.Helper()
		if err := st.SetAdminRole(ctx, 2, role); err != nil {
			t.Fatal(err)
		}
		w := request(handler, method, path, url.Values{"gb": {"1"}}, helper)
		if (w.Code != http.StatusForbidden) != allowed {
			t.Errorf("%s %s %s: %d", role, method, path, w.Code)
		}
	}
	asha := "/admin/users/" + strconv.Itoa(3)
	for _, role := range []string{store.RoleHelpdesk, store.RoleViewer} {
		for _, path := range []string{"/admin/", "/admin/users", asha, "/admin/groups"} {
			check(role, "GET", path, true)
		}
		for _, path := range []string{"/admin/sites", "/admin/logs", "/admin/backups", "/admin/admins", "/admin/network"} {
			check(role, "GET", path, false)
		}
		for _, path := range []string{"/admin/groups", asha + "/delete", "/admin/admins", "/admin/backups/download",
			"/admin/users/1/password", "/admin/users/1/block"} {
			check(role, "POST", path, false)
		}
	}
	check(store.RoleHelpdesk, "POST", asha+"/topup", true)
	check(store.RoleViewer, "POST", asha+"/topup", false)
}
