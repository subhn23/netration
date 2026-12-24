package web

import (
	"context"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"netration/internal/session"
	"netration/internal/store"
)

func TestVouchersAndHours(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	m := &session.Manager{Store: st, FW: nopFW{}}
	admin, signedIn := newAdmin(t, &Admin{Sessions: m})
	group := url.Values{"name": {"guests"}, "quota_gb": {"1"}, "period": {"daily"}, "devices": {"1"},
		"day": {"0", "6"}, "hours_from": {"09:30"}, "hours_to": {"17:00"}}
	if w := request(admin, "POST", "/admin/groups", group, signedIn); w.Code != http.StatusSeeOther {
		t.Fatalf("add group: %d %s", w.Code, w.Body)
	}
	body := request(admin, "GET", "/admin/groups", nil, signedIn).Body.String()
	if !strings.Contains(body, `value="09:30"`) || !strings.Contains(body, `value="6" checked`) {
		t.Error("hours not shown")
	}
	form := url.Values{"count": {"2"}, "hours": {"5"}, "group": {"1"}}
	if w := request(admin, "POST", "/admin/vouchers", form, signedIn); w.Code != http.StatusBadRequest {
		t.Errorf("voucher in the administrators group: %d", w.Code)
	}
	form.Set("group", "2")
	w := request(admin, "POST", "/admin/vouchers", form, signedIn)
	found := regexp.MustCompile(`<td class="mono">(guest-\w+)</td><td class="mono">(\w{10})</td>`).FindAllStringSubmatch(w.Body.String(), -1)
	if w.Code != http.StatusOK || len(found) != 2 {
		t.Fatalf("vouchers: %d %d", w.Code, len(found))
	}
	u, err := m.Authenticate(ctx, found[0][1], found[0][2])
	if err != nil || u.Expires.IsZero() {
		t.Fatalf("voucher does not sign in: %v", err)
	}
	if body := request(admin, "GET", "/admin/vouchers", nil, signedIn).Body.String(); strings.Contains(body, found[0][2]) {
		t.Error("password shown again")
	}
}
