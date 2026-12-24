package web

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"netration/internal/quota"
	"netration/internal/session"
	"netration/internal/store"
)

// mailServer accepts mail without TLS and remembers each message.
func mailServer(t *testing.T) (host, port string, received func() []string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	var mu sync.Mutex
	var messages []string
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			in := bufio.NewScanner(c)
			fmt.Fprint(c, "220 test\r\n")
			for in.Scan() {
				switch verb := strings.ToUpper(in.Text()); {
				case verb == "DATA":
					fmt.Fprint(c, "354 go on\r\n")
					var m strings.Builder
					for in.Scan() && in.Text() != "." {
						m.WriteString(in.Text() + "\n")
					}
					mu.Lock()
					messages = append(messages, m.String())
					mu.Unlock()
					fmt.Fprint(c, "250 ok\r\n")
				case verb == "QUIT":
					fmt.Fprint(c, "221 bye\r\n")
				default:
					fmt.Fprint(c, "250 ok\r\n")
				}
			}
			c.Close()
		}
	}()
	host, port, _ = net.SplitHostPort(l.Addr().String())
	return host, port, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), messages...)
	}
}

func TestQuotaWarningsDeviceNamesAndBlockLists(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	m := &session.Manager{Store: st, FW: nopFW{}}
	a := &Admin{Sessions: m}
	admin, signedIn := newAdmin(t, a)
	ok := func(path string, form url.Values) {
		t.Helper()
		if w := request(admin, "POST", path, form, signedIn); w.Code != 303 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
	}

	group := url.Values{"name": {"staff"}, "quota_gb": {"1"}, "period": {"monthly"}, "devices": {"2"}, "block": {"Gambling", "Adult"}}
	ok("/admin/groups", group)
	groups, _ := st.Groups(ctx)
	staff := groups[len(groups)-1]
	if staff.Blocked != "Adult\nGambling" {
		t.Errorf("block list: %q", staff.Blocked)
	}
	if body := request(admin, "GET", "/admin/groups", nil, signedIn).Body.String(); !strings.Contains(body, `value="Gambling" checked`) {
		t.Error("the block list is not shown")
	}

	ok("/admin/users", url.Values{"username": {"asha"}, "password": {"long-password-1"}, "group": {fmt.Sprint(staff.ID)}})
	asha, _ := st.UserByName(ctx, "asha")
	page := fmt.Sprintf("/admin/users/%d", asha.ID)
	edit := url.Values{"username": {"asha"}, "group": {fmt.Sprint(staff.ID)}, "email": {"not an address"}}
	if w := request(admin, "POST", page+"/edit", edit, signedIn); w.Code != 400 || !strings.HasPrefix(w.Body.String(), "Enter a valid email") {
		t.Errorf("bad address: %d %s", w.Code, w.Body)
	}
	edit.Set("email", "asha@example.org")
	ok(page+"/edit", edit)

	if err := st.SeenDevice(ctx, asha.ID, "aa:bb:cc:dd:ee:01", "android-0123456789abcdef", time.Now()); err != nil {
		t.Fatal(err)
	}
	ok(page+"/devices/rename", url.Values{"mac": {"aa:bb:cc:dd:ee:01"}, "name": {"Asha's phone"}})
	if body := request(admin, "GET", page, nil, signedIn).Body.String(); !strings.Contains(body, "Asha&#39;s phone") {
		t.Error("the chosen name is not shown")
	}
	long := url.Values{"mac": {"aa:bb:cc:dd:ee:01"}, "name": {strings.Repeat("x", 41)}}
	if w := request(admin, "POST", page+"/devices/rename", long, signedIn); w.Code != 400 {
		t.Errorf("long name: %d", w.Code)
	}

	host, port, received := mailServer(t)
	config := Alerts{SMTPHost: host, SMTPPort: port, From: "netration@example.org"}
	use := func(bytes uint64) {
		t.Helper()
		sessions, _ := st.ActiveSessions(ctx)
		if len(sessions) == 0 {
			if _, err := st.StartSession(ctx, asha.ID, "aa:bb:cc:dd:ee:01", "10.0.0.5", a.now()); err != nil {
				t.Fatal(err)
			}
			sessions, _ = st.ActiveSessions(ctx)
		}
		status, _ := m.Status(ctx, asha)
		period := periodOf(status.User, a.now())
		if err := st.Account(ctx, sessions[0], period, store.Bytes{Down: bytes}); err != nil {
			t.Fatal(err)
		}
	}
	asha, _ = st.UserByID(ctx, asha.ID)
	for _, step := range []struct {
		add  uint64
		mail int
		says string
	}{
		{500e6, 0, ""},
		{350e6, 1, "80%"},
		{10e6, 1, "80%"}, // once for each level
		{100e6, 2, "95%"},
		{100e6, 3, "used all"},
	} {
		use(step.add)
		a.warnUsers(ctx, config)
		a.warnUsers(ctx, config)
		got := received()
		if len(got) != step.mail || (step.mail > 0 && !strings.Contains(got[len(got)-1], step.says)) {
			t.Fatalf("after %d more bytes: %d messages %q", step.add, len(got), got)
		}
	}
}

func periodOf(u store.User, now time.Time) string { return quota.PeriodStart(u.Group.Period, now) }
