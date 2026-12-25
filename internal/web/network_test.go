package web

import (
	"net/netip"
	"reflect"
	"testing"

	"netration/internal/dhcp"
)

func TestRangeRows(t *testing.T) {
	lan := dhcp.Network{Interface: "lan0", Gateway: netip.MustParsePrefix("10.20.0.1/22")}
	vlan := dhcp.Network{Interface: "lan0.20", Gateway: netip.MustParsePrefix("10.30.0.1/24")}
	saved := dhcp.Config{RangeStart: "10.20.0.10", RangeEnd: "10.20.0.20"}
	for name, c := range map[string]struct {
		config   dhcp.Config
		networks []dhcp.Network
		want     []rangeRow
	}{
		"new":            {dhcp.Config{}, []dhcp.Network{lan}, []rangeRow{{}}},
		"one network":    {saved, []dhcp.Network{lan}, []rangeRow{{"", "10.20.0.10", "10.20.0.20"}}},
		"agent is down":  {saved, nil, []rangeRow{{"", "10.20.0.10", "10.20.0.20"}}},
		"second added":   {saved, []dhcp.Network{lan, vlan}, []rangeRow{{"lan0, 10.20.0.1/22", "10.20.0.10", "10.20.0.20"}, {"lan0.20, 10.30.0.1/24", "", ""}}},
		"reordered":      {saved, []dhcp.Network{vlan, lan}, []rangeRow{{"lan0.20, 10.30.0.1/24", "", ""}, {"lan0, 10.20.0.1/22", "10.20.0.10", "10.20.0.20"}}},
		"subnet changed": {saved, []dhcp.Network{vlan}, []rangeRow{{"", "10.20.0.10", "10.20.0.20"}}},
	} {
		if got := rangeRows(c.config, c.networks); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
}
