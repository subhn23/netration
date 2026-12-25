package dhcp

import (
	"net/netip"
	"strings"
	"testing"
)

func TestRenderFilter(t *testing.T) {
	main := "interface=lan0\naddress=/netration.lan/10.20.0.1\naddress=/portal.example.org/10.20.0.1\ndhcp-range=a,b\nlog-queries\n"
	text, err := RenderFilter([]string{"lan0", "lan1"}, netip.MustParseAddr("10.20.0.1"), 5301, main, []string{"bet365.com"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"port=5301\n", "interface=lan1\nno-dhcp-interface=lan1\n", "address=/bet365.com/\n", "address=/portal.example.org/10.20.0.1\n", "log-queries\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in\n%s", want, text)
		}
	}
	if strings.Contains(text, "dhcp-range") || strings.Count(text, "address=/netration.lan/") != 1 {
		t.Errorf("unexpected lines:\n%s", text)
	}
	if _, err := RenderFilter([]string{"lan0"}, netip.MustParseAddr("10.20.0.1"), 5301, "", []string{"a.com/1.2.3.4\nserver=x"}); err == nil {
		t.Error("a bad domain was accepted")
	}
}
