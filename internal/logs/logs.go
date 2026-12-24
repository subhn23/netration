// Package logs stores and searches log entries in VictoriaLogs.
package logs

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Entry types.
const (
	Auth   = "auth"   // sign in, sign out, failures, quota cut-offs
	Admin  = "admin"  // what administrators did, including log searches
	DHCP   = "dhcp"   // addresses given out
	DNS    = "dns"    // names looked up
	Conn   = "conn"   // connections made
	Syslog = "syslog" // messages from network devices
)

// Types lists every entry type, for the search form.
var Types = []string{Auth, Admin, DHCP, DNS, Conn, Syslog}

// Entry is one log record. Empty fields are not stored.
type Entry struct {
	Time    time.Time
	Type    string
	Message string
	User    string
	Admin   string
	MAC     string
	IP      string
	Dst     string
	Port    string
	Proto   string
}

type record struct {
	Time    string `json:"time,omitempty"`
	Stored  string `json:"_time,omitempty"`
	Type    string `json:"type"`
	Msg     string `json:"msg,omitempty"`
	StoredM string `json:"_msg,omitempty"`
	User    string `json:"user,omitempty"`
	Admin   string `json:"admin,omitempty"`
	MAC     string `json:"mac,omitempty"`
	IP      string `json:"ip,omitempty"`
	Dst     string `json:"dst,omitempty"`
	Port    string `json:"port,omitempty"`
	Proto   string `json:"proto,omitempty"`
}

// Filter selects entries. Empty fields match everything.
type Filter struct {
	Type, User, Address, Text string // Address is an IP or MAC address
	From, To                  time.Time
	Limit                     int
}

// Query returns the LogsQL for f. Every value is quoted.
func (f Filter) Query() string {
	var parts []string
	if f.Type != "" {
		parts = append(parts, "type:="+strconv.Quote(f.Type))
	}
	if f.User != "" {
		parts = append(parts, "user:="+strconv.Quote(f.User))
	}
	if f.Address != "" {
		v := strconv.Quote(strings.ToLower(f.Address))
		parts = append(parts, fmt.Sprintf("(ip:=%[1]s OR mac:=%[1]s OR dst:=%[1]s)", v))
	}
	if f.Text != "" {
		parts = append(parts, "_msg:~"+strconv.Quote("(?i)"+regexp.QuoteMeta(f.Text)))
	}
	if len(parts) == 0 {
		parts = []string{"*"}
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 500
	}
	return strings.Join(parts, " ") + fmt.Sprintf(" | sort by (_time) desc limit %d", limit)
}

// Client talks to a VictoriaLogs server, such as http://127.0.0.1:9428.
type Client struct{ URL string }

var httpClient = &http.Client{Timeout: 25 * time.Second}

func do(req *http.Request) (*http.Response, error) {
	res, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("log server: %w", err)
	}
	if res.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 1024))
		res.Body.Close()
		return nil, fmt.Errorf("log server: %s: %s", res.Status, bytes.TrimSpace(msg))
	}
	return res, nil
}

// Insert stores entries.
func (c Client) Insert(ctx context.Context, entries []Entry) error {
	var body bytes.Buffer
	enc := json.NewEncoder(&body)
	for _, e := range entries {
		msg := e.Message
		if msg == "" {
			msg = "-"
		}
		if err := enc.Encode(record{Time: e.Time.UTC().Format(time.RFC3339Nano), Type: e.Type, Msg: msg,
			User: e.User, Admin: e.Admin, MAC: e.MAC, IP: e.IP, Dst: e.Dst, Port: e.Port, Proto: e.Proto}); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, "POST",
		c.URL+"/insert/jsonline?_time_field=time&_msg_field=msg&_stream_fields=type", &body)
	if err != nil {
		return err
	}
	res, err := do(req)
	if err != nil {
		return err
	}
	return res.Body.Close()
}

// Search returns matching entries, newest first.
func (c Client) Search(ctx context.Context, f Filter) ([]Entry, error) {
	form := url.Values{"query": {f.Query()}}
	if !f.From.IsZero() {
		form.Set("start", f.From.UTC().Format(time.RFC3339Nano))
	}
	if !f.To.IsZero() {
		form.Set("end", f.To.UTC().Format(time.RFC3339Nano))
	}
	req, err := http.NewRequestWithContext(ctx, "POST", c.URL+"/select/logsql/query", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var out []Entry
	s := bufio.NewScanner(res.Body)
	s.Buffer(make([]byte, 64*1024), 1<<20)
	for s.Scan() {
		var r record
		if err := json.Unmarshal(s.Bytes(), &r); err != nil {
			return nil, fmt.Errorf("log server: %w", err)
		}
		at, _ := time.Parse(time.RFC3339Nano, r.Stored)
		out = append(out, Entry{Time: at, Type: r.Type, Message: r.StoredM, User: r.User, Admin: r.Admin,
			MAC: r.MAC, IP: r.IP, Dst: r.Dst, Port: r.Port, Proto: r.Proto})
	}
	return out, s.Err()
}
