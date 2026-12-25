package firewall

import (
	"strings"
	"testing"
)

func TestNormalizeRejectsInjection(t *testing.T) {
	bad := []Client{
		{MAC: "aa:bb:cc:dd:ee:ff }; flush ruleset", IP: "10.0.0.2"},
		{MAC: "aa:bb:cc:dd:ee:ff", IP: "10.0.0.2 }"},
		{MAC: "aa:bb:cc:dd:ee:ff", IP: "fe80::1"},
	}
	for _, c := range bad {
		if _, err := Normalize(c); err == nil {
			t.Errorf("accepted %+v", c)
		}
	}
	got, err := Normalize(Client{MAC: "AA-BB-CC-DD-EE-FF", IP: "10.0.0.2"})
	if err != nil || got.MAC != "aa:bb:cc:dd:ee:ff" {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestRulesetValidatesConfig(t *testing.T) {
	for _, lans := range [][]string{nil, {`lan0" accept`}, {"lan0", `x", "wan0`}, {"lan0", "lan0"}, {"wan0"},
		{"lan0", ""}, {"nr-ifb"}, {"lan0\nflush ruleset"}} {
		if _, err := Ruleset(Config{LANs: lans, WAN: "wan0", PortalPort: 8080}); err == nil {
			t.Errorf("accepted LAN interfaces %q", lans)
		}
	}
	if _, err := Ruleset(Config{LANs: []string{"lan0"}, WAN: "wan0", PortalPort: 8080, LANPorts: []int{8443}}); err != nil {
		t.Error(err)
	}
}

func TestRulesetNetworksAndNAT(t *testing.T) {
	one, err := Ruleset(Config{LANs: []string{"lan0"}, WAN: "wan0", PortalPort: 8080})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(one, `iifname "lan0" oifname "wan0"`) || !strings.Contains(one, "masquerade") || strings.Contains(one, "fib saddr") {
		t.Errorf("one network:\n%s", one)
	}
	two, err := Ruleset(Config{LANs: []string{"lan0", "lan0.20"}, WAN: "wan0", PortalPort: 8080, SyslogPort: 5514, NoNAT: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`iifname { "lan0", "lan0.20" } oifname "wan0"`,
		`oifname { "lan0", "lan0.20" } ct state established,related`,
		`iifname { "lan0", "lan0.20" } fib saddr . iif oif missing drop`,
		`iifname { "lan0", "lan0.20" } reject`,
		`iifname { "lan0", "lan0.20" } udp dport 5514 accept`,
	} {
		if !strings.Contains(two, want) {
			t.Errorf("missing %q in\n%s", want, two)
		}
	}
	if strings.Contains(two, "masquerade") {
		t.Error("NAT was not turned off")
	}
}

func TestParseCounters(t *testing.T) {
	table := `{"nftables":[{"metainfo":{}},
		{"set":{"name":"local_nets","elem":[{"prefix":{"addr":"192.168.1.0","len":24}}]}},
		{"set":{"name":"auth_up","elem":[{"elem":{"val":{"concat":["aa:bb:cc:dd:ee:ff","10.0.0.2"]},"counter":{"bytes":100}}}]}},
		{"set":{"name":"auth_down","elem":[{"elem":{"val":"10.0.0.2","counter":{"bytes":900}}}]}},
		{"set":{"name":"local_up","elem":[
			{"elem":{"val":{"concat":["aa:bb:cc:dd:ee:ff","10.0.0.2"]},"counter":{"bytes":5}}},
			{"elem":{"val":{"concat":["aa:bb:cc:dd:ee:01","10.0.0.3"]},"counter":{"bytes":6}}}]}},
		{"set":{"name":"local_down","elem":[{"elem":{"val":"10.0.0.2","counter":{"bytes":50}}}]}}]}`
	got, err := parseCounters([]byte(table))
	if err != nil || len(got) != 2 {
		t.Fatalf("got %+v, %v", got, err)
	}
	byIP := map[string]Counter{}
	for _, c := range got {
		byIP[c.IP] = c
	}
	if c := byIP["10.0.0.2"]; !c.Internet || c.Up != 100 || c.Down != 900 || c.LocalUp != 5 || c.LocalDown != 50 {
		t.Errorf("both: %+v", c)
	}
	if c := byIP["10.0.0.3"]; c.Internet || c.LocalUp != 6 {
		t.Errorf("local only: %+v", c)
	}
}

func TestParseNetworks(t *testing.T) {
	got, err := ParseNetworks([]string{"192.168.1.77/24", "10.9.8.7"})
	if err != nil || got[0] != "192.168.1.0/24" || got[1] != "10.9.8.7/32" {
		t.Errorf("got %v, %v", got, err)
	}
	for _, bad := range []string{"0.0.0.0/0", "fe80::/64", "10.0.0.0/8 }; flush ruleset", "printer"} {
		if _, err := ParseNetworks([]string{bad}); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestForwardDrops(t *testing.T) {
	got, err := forwardDrops([]byte(`{"nftables":[{"metainfo":{}},
		{"chain":{"family":"ip","table":"filter","name":"FORWARD","hook":"forward","policy":"drop"}},
		{"chain":{"family":"inet","table":"netration","name":"forward","hook":"forward","policy":"drop"}},
		{"chain":{"family":"ip","table":"filter","name":"DOCKER"}}]}`))
	if err != nil || len(got) != 1 || got[0] != "ip filter FORWARD" {
		t.Fatalf("got %v, %v", got, err)
	}
}
