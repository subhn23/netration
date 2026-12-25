package dhcp

import (
	"net/netip"
	"strings"
	"testing"
	"time"
)

var (
	one  = []Network{{"lan0", netip.MustParsePrefix("10.20.0.1/22")}}
	two  = append(one[:1:1], Network{"lan0.20", netip.MustParsePrefix("10.30.0.1/24")})
	good = Config{Enabled: true, RangeStart: "10.20.0.10", RangeEnd: "10.20.3.250", LeaseHours: 8,
		PortalURL: "https://portal.example.org:8443"}
)

func TestRender(t *testing.T) {
	out, err := Render(good, one, "/tmp/leases")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"interface=lan0\n",
		"dhcp-range=set:net0,10.20.0.10,10.20.3.250,255.255.252.0,8h\n",
		"dhcp-option=tag:net0,option:router,10.20.0.1\n",
		"address=/portal.example.org/10.20.0.1\n",
		`dhcp-option=114,"https://portal.example.org:8443/api/captive"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	if strings.Contains(out, "log-queries") {
		t.Error("queries logged without being asked")
	}
}

func TestRenderRejects(t *testing.T) {
	for name, change := range map[string]func(*Config){
		"outside subnet": func(c *Config) { c.RangeEnd = "10.21.0.5" },
		"broadcast":      func(c *Config) { c.RangeEnd = "10.20.3.255" },
		"gateway inside": func(c *Config) { c.RangeStart = "10.20.0.1" },
		"reversed":       func(c *Config) { c.RangeStart, c.RangeEnd = c.RangeEnd, c.RangeStart },
		"no lease time":  func(c *Config) { c.LeaseHours = 0 },
		"injected line":  func(c *Config) { c.PortalURL = "https://a.test/\nserver=6.6.6.6" },
		"injected range": func(c *Config) { c.RangeStart = "10.20.0.10\nlog-queries" },
	} {
		c := good
		change(&c)
		if _, err := Render(c, one, "/tmp/leases"); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestRenderNetworks(t *testing.T) {
	c := good
	c.More = []Range{{"10.30.0.50", "10.30.0.60"}}
	out, err := Render(c, two, "/tmp/leases")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"interface=lan0\ninterface=lan0.20\n",
		"dhcp-range=set:net1,10.30.0.50,10.30.0.60,255.255.255.0,8h\n",
		"dhcp-option=tag:net1,option:router,10.30.0.1\n",
		"dhcp-option=tag:net1,option:dns-server,10.30.0.1\n",
		"address=/netration.lan/10.20.0.1\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	// A network without a range gets no DHCP.
	out, err = Render(good, two, "/tmp/leases")
	if err != nil || !strings.Contains(out, "no-dhcp-interface=lan0.20\n") {
		t.Errorf("%v\n%s", err, out)
	}
	for name, more := range map[string]Range{
		"two in one network": {"10.20.1.1", "10.20.1.9"},
		"across networks":    {"10.30.0.50", "10.20.0.60"},
		"on no network":      {"10.40.0.50", "10.40.0.60"},
		"its gateway":        {"10.30.0.1", "10.30.0.60"},
		"half":               {"10.30.0.50", ""},
		"injected":           {"10.30.0.50", "10.30.0.60\nlog-queries"},
	} {
		c.More = []Range{more}
		if _, err := Render(c, two, "/tmp/leases"); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	overlapping := append(one[:1:1], Network{"lan1", netip.MustParsePrefix("10.20.1.1/24")})
	if _, err := Render(good, overlapping, "/tmp/leases"); err == nil {
		t.Error("overlapping subnets were accepted")
	}
}

func TestParseLeases(t *testing.T) {
	now := time.Unix(1000, 0)
	got, err := ParseLeases(strings.NewReader(
		"2000 AA:BB:CC:00:00:01 10.20.0.10 printer *\n"+
			"500 aa:bb:cc:00:00:02 10.20.0.11 old *\n"+
			"0 aa:bb:cc:00:00:03 10.20.0.12 * *\n"+
			"garbage\n"), now)
	if err != nil || len(got) != 2 {
		t.Fatalf("%+v %v", got, err)
	}
	if got[0].MAC != "aa:bb:cc:00:00:01" || got[1].Hostname != "" || !got[1].Expires.IsZero() {
		t.Errorf("%+v", got)
	}
}
