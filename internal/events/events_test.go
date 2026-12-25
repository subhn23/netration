package events

import (
	"bytes"
	"net/netip"
	"testing"
	"time"
)

func TestParseConnection(t *testing.T) {
	lans := []netip.Prefix{netip.MustParsePrefix("10.20.0.1/22"), netip.MustParsePrefix("10.30.0.1/24")}
	line := "    [NEW] tcp      6 120 SYN_SENT src=10.20.0.2 dst=192.0.2.2 sport=40000 dport=443 [UNREPLIED] src=192.0.2.2 dst=192.0.2.1 sport=443 dport=40000"
	e, ok := ParseConnection(line, lans, time.Now())
	if !ok || e.IP != "10.20.0.2" || e.Dst != "192.0.2.2" || e.Port != "443" || e.Msg != "tcp to 192.0.2.2:443" {
		t.Fatalf("%v %+v", ok, e)
	}
	if e, ok := ParseConnection("[NEW] tcp 6 src=10.30.0.9 dst=192.0.2.2 sport=5 dport=80", lans, time.Now()); !ok || e.IP != "10.30.0.9" {
		t.Errorf("second network: %v %+v", ok, e)
	}
	for _, other := range []string{
		"[NEW] tcp 6 src=10.20.0.2 dst=10.30.0.9 sport=5 dport=443",           // between client networks
		"[NEW] udp 17 30 src=10.20.0.2 dst=10.20.0.1 sport=5 dport=53",        // to the gateway
		"[NEW] udp 17 30 src=10.20.0.2 dst=255.255.255.255 sport=68 dport=67", // broadcast
		"[NEW] tcp 6 src=192.168.5.15 dst=1.1.1.1 sport=5 dport=443",          // not a client
		"garbage",
	} {
		if _, ok := ParseConnection(other, lans, time.Now()); ok {
			t.Errorf("kept %q", other)
		}
	}
}

func TestDnsmasqLines(t *testing.T) {
	var b Buffer
	var journal bytes.Buffer
	w := b.LineWriter(&journal)
	w.Write([]byte("dnsmasq[7]: query[A] example.com from 10.20.0.2\ndnsmasq[7]: reply example.com is 1.2.3.4\ndnsmasq-dhcp[7]: DHCPACK(lan0) 10.20.0.5 aa:bb:cc:dd:ee:ff phone\n"))
	w.Write([]byte("dnsmasq[7]: started, "))
	w.Write([]byte("version 2.91\n"))
	got := b.Drain().Events
	if len(got) != 2 || got[0].Kind != "dns" || got[0].IP != "10.20.0.2" || got[1].MAC != "aa:bb:cc:dd:ee:ff" || got[1].IP != "10.20.0.5" {
		t.Fatalf("%+v", got)
	}
	if bytes.Contains(journal.Bytes(), []byte("example.com")) {
		t.Errorf("a lookup reached the journal: %s", journal.String())
	}
	if !bytes.Contains(journal.Bytes(), []byte("DHCPACK")) || !bytes.Contains(journal.Bytes(), []byte("started, version")) {
		t.Errorf("lost other lines: %s", journal.String())
	}
}
