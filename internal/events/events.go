// Package events collects what only the privileged agent can see, for the web
// process to store.
package events

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/netip"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Event is a DHCP message, a DNS lookup or a new connection.
type Event struct {
	Time  time.Time `json:"time"`
	Kind  string    `json:"kind"` // "dhcp", "dns" or "conn"
	Msg   string    `json:"msg"`
	IP    string    `json:"ip"`
	MAC   string    `json:"mac"`
	Dst   string    `json:"dst"`
	Port  string    `json:"port"`
	Proto string    `json:"proto"`
}

// Batch is what has happened since the last one.
type Batch struct {
	Events    []Event `json:"events"`
	Dropped   int     `json:"dropped"`
	ConnError string  `json:"conn_error"` // why connections are not recorded
}

const (
	capacity = 50_000
	perBatch = 5_000
)

// Buffer holds events until they are collected.
type Buffer struct {
	mu        sync.Mutex
	events    []Event
	dropped   int
	connError string
}

func (b *Buffer) Add(e Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.events) >= capacity {
		b.dropped++
		return
	}
	b.events = append(b.events, e)
}

// Drain removes and returns the oldest events.
func (b *Buffer) Drain() Batch {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := min(len(b.events), perBatch)
	out := Batch{Events: b.events[:n:n], Dropped: b.dropped, ConnError: b.connError}
	b.events, b.dropped = b.events[n:], 0
	return out
}

func (b *Buffer) setConnError(msg string) {
	b.mu.Lock()
	b.connError = msg
	b.mu.Unlock()
}

var (
	prefix  = regexp.MustCompile(`^dnsmasq(-dhcp)?(\[\d+\])?: (.*)$`)
	query   = regexp.MustCompile(`^query\[(\w+)\] (\S+) from (\S+)$`)
	dnsMore = regexp.MustCompile(`^(reply|forwarded|cached|config|/|dnssec|validation)`)
	macText = regexp.MustCompile(`\b([0-9a-f]{2}:){5}[0-9a-f]{2}\b`)
	ipText  = regexp.MustCompile(`\b(\d{1,3}\.){3}\d{1,3}\b`)
)

// DnsmasqLine records what a line of dnsmasq's log says. It reports whether the
// line may also go to the system journal: lookups must not, since the journal
// does not follow the log retention setting.
func (b *Buffer) DnsmasqLine(line string, now time.Time) bool {
	m := prefix.FindStringSubmatch(line)
	if m == nil {
		return true
	}
	text := m[3]
	if m[1] == "-dhcp" {
		if strings.HasPrefix(text, "DHCP") && strings.Contains(text, "(") {
			b.Add(Event{Time: now, Kind: "dhcp", Msg: text, IP: ipText.FindString(text), MAC: macText.FindString(text)})
		}
		return true
	}
	if q := query.FindStringSubmatch(text); q != nil {
		b.Add(Event{Time: now, Kind: "dns", Msg: q[2] + " (" + q[1] + ")", IP: q[3]})
		return false
	}
	return !dnsMore.MatchString(text)
}

// LineWriter passes each complete line written to it to DnsmasqLine, copying
// the allowed ones to out.
func (b *Buffer) LineWriter(out io.Writer) io.Writer { return &lineWriter{b: b, out: out} }

type lineWriter struct {
	mu      sync.Mutex
	b       *Buffer
	out     io.Writer
	partial []byte
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.partial = append(w.partial, p...)
	for {
		i := bytes.IndexByte(w.partial, '\n')
		if i < 0 {
			break
		}
		line := string(w.partial[:i])
		w.partial = w.partial[i+1:]
		if w.b.DnsmasqLine(line, time.Now()) {
			io.WriteString(w.out, line+"\n")
		}
	}
	if len(w.partial) > 4096 {
		w.partial = nil
	}
	return len(p), nil
}

// ParseConnection reads one line of "conntrack -E -e NEW". It keeps only
// connections from a client network to somewhere outside all of them.
func ParseConnection(line string, lans []netip.Prefix, now time.Time) (Event, bool) {
	fields := strings.Fields(line)
	var proto string
	got := map[string]string{}
	for i, f := range fields {
		if f == "[NEW]" && i+1 < len(fields) {
			proto = fields[i+1]
		}
		// The first src, dst and dport describe the client's side.
		if k, v, ok := strings.Cut(f, "="); ok && got[k] == "" {
			got[k] = v
		}
	}
	src, err1 := netip.ParseAddr(got["src"])
	dst, err2 := netip.ParseAddr(got["dst"])
	client := func(a netip.Addr) bool {
		return slices.ContainsFunc(lans, func(p netip.Prefix) bool { return p.Masked().Contains(a) })
	}
	if proto == "" || err1 != nil || err2 != nil || !client(src) ||
		client(dst) || dst.IsMulticast() || !dst.IsGlobalUnicast() {
		return Event{}, false
	}
	msg := proto + " to " + dst.String()
	port := got["dport"]
	if _, err := strconv.Atoi(port); err == nil {
		msg += ":" + port
	} else {
		port = ""
	}
	return Event{Time: now, Kind: "conn", Msg: msg, IP: src.String(), Dst: dst.String(), Port: port, Proto: proto}, true
}

// WatchConnections records new connections until ctx ends. It needs the
// conntrack program and CAP_NET_ADMIN.
func (b *Buffer) WatchConnections(ctx context.Context, lans func() ([]netip.Prefix, error)) {
	for ctx.Err() == nil {
		err := b.watch(ctx, lans)
		if ctx.Err() != nil {
			return
		}
		b.setConnError("connections are not being recorded: " + err.Error())
		slog.Warn("connection records unavailable", "err", err)
		select {
		case <-ctx.Done():
		case <-time.After(10 * time.Second):
		}
	}
}

func (b *Buffer) watch(ctx context.Context, lans func() ([]netip.Prefix, error)) error {
	networks, err := lans()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "conntrack", "-E", "-e", "NEW", "-b", "4194304")
	cmd.SysProcAttr = childAttr()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	if err := cmd.Start(); err != nil {
		return err
	}
	b.setConnError("")
	s := bufio.NewScanner(out)
	for s.Scan() {
		if e, ok := ParseConnection(s.Text(), networks, time.Now()); ok {
			b.Add(e)
		}
	}
	err = cmd.Wait()
	return &exitError{err, strings.TrimSpace(errOut.String())}
}

type exitError struct {
	err    error
	output string
}

func (e *exitError) Error() string {
	msg := "conntrack stopped"
	if e.err != nil {
		msg += ": " + e.err.Error()
	}
	return msg + " " + e.output
}
