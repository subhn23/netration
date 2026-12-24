package web

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"netration/internal/backup"
	"netration/internal/session"
	"netration/internal/store"
)

func TestBackups(t *testing.T) {
	ctx := context.Background()
	db := filepath.Join(t.TempDir(), "test.db")
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	// Admin actions are also written to the program's log, so read them there.
	var recorded bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&recorded, nil)))
	defer slog.SetDefault(before)
	a := &Admin{Sessions: &session.Manager{Store: st, FW: nopFW{}},
		Backup: &backup.Runner{Store: st, DB: db}}
	admin, signedIn := newAdmin(t, a)
	post := func(path string, form url.Values) (int, string, string) {
		w := request(admin, "POST", "/admin/backups/"+path, form, signedIn)
		return w.Code, w.Body.String(), w.Header().Get("Content-Disposition")
	}
	page := func() string { return request(admin, "GET", "/admin/backups", nil, signedIn).Body.String() }

	if code, _, _ := post("download", nil); code != http.StatusBadRequest {
		t.Errorf("downloaded without a key: %d", code)
	}
	if code, _, _ := post("key", url.Values{"current_password": {"wrong"}}); code != http.StatusBadRequest {
		t.Errorf("key without the password: %d", code)
	}
	pw := url.Values{"current_password": {"admin-password"}}
	code, body, disposition := post("key", pw)
	if code != http.StatusOK || !strings.Contains(body, "AGE-SECRET-KEY-") || !strings.HasPrefix(disposition, "attachment") {
		t.Fatalf("key: %d %s", code, body)
	}
	if strings.Contains(page(), "AGE-SECRET-KEY-") {
		t.Error("the private key is shown again")
	}
	if code, _, _ := post("key", pw); code != http.StatusBadRequest {
		t.Errorf("replaced the key without being asked to: %d", code)
	}
	if code, body, _ := post("download", nil); code != http.StatusOK || !strings.HasPrefix(body, "-----BEGIN AGE ENCRYPTED FILE-----") {
		t.Errorf("download: %d", code)
	}

	config := url.Values{"current_password": {"admin-password"}, "config": {"[cloud]\ntype = dropbox\ntoken = very-secret-token\n"}}
	if code, body, _ := post("destinations", config); code != http.StatusSeeOther {
		t.Fatalf("save destination: %d %s", code, body)
	}
	if body := page(); !strings.Contains(body, "cloud") || strings.Contains(body, "very-secret-token") {
		t.Error("destination missing, or its token is shown")
	}
	// Neither tokens nor passwords may reach the audit log.
	if log := recorded.String(); !strings.Contains(log, "saved backup destinations cloud") ||
		strings.Contains(log, "very-secret-token") || strings.Contains(log, "admin-password") {
		t.Errorf("audit log: %s", log)
	}
	remove := url.Values{"current_password": {"admin-password"}, "name": {"cloud"}}
	if code, body, _ := post("destinations/remove", remove); code != http.StatusSeeOther {
		t.Fatalf("remove: %d %s", code, body)
	}
	if list, _ := a.Backup.Destinations(ctx); len(list) != 0 {
		t.Error("destination still there")
	}
}
