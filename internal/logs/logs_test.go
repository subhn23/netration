package logs

import (
	"context"
	"net"
	"net/http"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestQueryQuotesInput(t *testing.T) {
	q := Filter{User: `a" or *`, Text: "x) | delete"}.Query()
	for _, want := range []string{`user:="a\" or *"`, `_msg:~"(?i)x\\) \\| delete"`, "limit 500"} {
		if !strings.Contains(q, want) {
			t.Errorf("missing %s in %s", want, q)
		}
	}
}

// Runs against a real server when one is installed.
func TestAgainstVictoriaLogs(t *testing.T) {
	bin, err := exec.LookPath("victoria-logs")
	if err != nil {
		t.Skip("victoria-logs is not installed")
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	server := &Server{Binary: bin, Dir: t.TempDir(), Listen: addr}
	if err := server.Configure(Retention{Days: 7, MaxGB: 1}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { server.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	c := Client{"http://" + addr}
	flush := func() {
		t.Helper()
		res, err := http.Post(c.URL+"/internal/force_flush", "", nil)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
	}
	now := time.Now()
	entries := []Entry{
		{Time: now.Add(-time.Minute), Type: Auth, Message: `signed in "quoted"`, User: "asha", IP: "10.0.0.2", MAC: "aa:bb:cc:dd:ee:ff"},
		{Time: now, Type: Conn, Message: "tcp to 192.0.2.2:443", User: "asha", IP: "10.0.0.2", Dst: "192.0.2.2", Port: "443"},
		{Time: now, Type: Auth, Message: "sign-in failed", User: `x" OR *`},
	}
	for i := 0; ; i++ {
		if err = c.Insert(ctx, entries); err == nil {
			break
		} else if i > 100 {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	flush()

	for name, tc := range map[string]struct {
		f    Filter
		want int
	}{
		"all":           {Filter{}, 3},
		"type":          {Filter{Type: Auth}, 2},
		"user":          {Filter{User: "asha"}, 2},
		"hostile user":  {Filter{User: `x" OR *`}, 1},
		"destination":   {Filter{Address: "192.0.2.2"}, 1},
		"mac":           {Filter{Address: "AA:BB:CC:DD:EE:FF"}, 1},
		"text":          {Filter{Text: "SIGNED IN"}, 1},
		"text is exact": {Filter{Text: ".*"}, 0},
		"time":          {Filter{From: now.Add(-10 * time.Second)}, 2},
		"limit":         {Filter{Limit: 1}, 1},
	} {
		got, err := c.Search(ctx, tc.f)
		if err != nil || len(got) != tc.want {
			t.Errorf("%s: %d entries, want %d (%v)", name, len(got), tc.want, err)
		}
	}
	got, err := c.Search(ctx, Filter{Type: Auth, User: "asha"})
	if err != nil || len(got) != 1 || got[0].Message != `signed in "quoted"` || got[0].Time.IsZero() {
		t.Errorf("round trip: %+v %v", got, err)
	}

	// Changing the retention restarts the server and keeps the data.
	if err := server.Configure(Retention{Days: 30, MaxGB: 2}); err != nil {
		t.Fatal(err)
	}
	for i := 0; ; i++ {
		time.Sleep(200 * time.Millisecond)
		if got, err = c.Search(ctx, Filter{}); err == nil && len(got) == 3 {
			break
		} else if i > 50 {
			t.Fatalf("after restart: %d entries, %v", len(got), err)
		}
	}
}
