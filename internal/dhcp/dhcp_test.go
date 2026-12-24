package dhcp

import (
	"net/netip"
	"strings"
	"testing"
	"time"
)

var (
	gateway = netip.MustParsePrefix("10.20.0.1/22")
	good    = Config{Enabled: true, RangeStart: "10.20.0.10", RangeEnd: "10.20.3.250", LeaseHours: 8,
		PortalURL: "https://portal.example.org:8443"}
)

func TestRender(t *testing.T) {
	out, err := Render(good, "lan0", gateway, "/tmp/leases")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"dhcp-range=10.20.0.10,10.20.3.250,255.255.252.0,8h\n",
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
		if _, err := Render(c, "lan0", gateway, "/tmp/leases"); err == nil {
			t.Errorf("%s: accepted", name)
		}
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
