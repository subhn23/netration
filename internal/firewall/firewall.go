// Package firewall drives nftables through the nft command.
package firewall

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os/exec"
	"regexp"
	"strings"
)

// Client is one signed-in device.
type Client struct {
	MAC string `json:"mac"`
	IP  string `json:"ip"`
}

// Counter is the traffic of one signed-in client. Internet and local network
// traffic are counted apart, each from when that access was granted.
type Counter struct {
	Client
	Internet  bool   `json:"internet"` // whether it may reach the internet
	Up        uint64 `json:"up"`
	Down      uint64 `json:"down"`
	LocalUp   uint64 `json:"local_up"`
	LocalDown uint64 `json:"local_down"`
}

// Limit is a user's speed limit. All of a user's devices share one class.
// A rate of 0 means unlimited.
type Limit struct {
	Class         uint32 `json:"class"`
	DownKbps      uint32 `json:"down_kbps"`
	UpKbps        uint32 `json:"up_kbps"`
	LocalDownKbps uint32 `json:"local_down_kbps"`
	LocalUpKbps   uint32 `json:"local_up_kbps"`
	// Filter sends the client's DNS lookups to a filtering server, numbered
	// from 1. 0 is the ordinary one.
	Filter int `json:"filter"`
}

// Each distinct set of blocked website kinds has its own DNS server, on port
// FilterPort plus its number.
const (
	MaxFilters = 8
	FilterPort = 5300
)

// MaxClass is the largest user class. tc class numbers have 16 bits, and the
// top one marks a user's separate local network class.
const MaxClass = 0x7ffe

const localClass = 0x8000

// MaxLocalNetworks bounds the list of local networks.
const MaxLocalNetworks = 64

// ParseNetworks validates IPv4 networks such as 192.168.1.0/24. A single
// address means that host only.
func ParseNetworks(list []string) ([]string, error) {
	if len(list) > MaxLocalNetworks {
		return nil, fmt.Errorf("at most %d local networks", MaxLocalNetworks)
	}
	out := make([]string, 0, len(list))
	for _, s := range list {
		p, err := netip.ParsePrefix(s)
		if a, errAddr := netip.ParseAddr(s); err != nil && errAddr == nil {
			p, err = netip.PrefixFrom(a, a.BitLen()), nil
		}
		// A very wide network would count the internet as local.
		if err != nil || !p.Addr().Is4() || p.Bits() < 8 {
			return nil, fmt.Errorf("%q is not a local IPv4 network such as 192.168.1.0/24", s)
		}
		out = append(out, p.Masked().String())
	}
	return out, nil
}

// Firewall is what the session logic needs from the enforcement layer.
type Firewall interface {
	// Allow signs a client in to the local networks, and to the internet if
	// asked. Calling it again changes internet access and keeps the counters.
	Allow(ctx context.Context, c Client, internet bool) error
	// SetLocal says which destinations are local rather than internet.
	SetLocal(ctx context.Context, networks []string) error
	Revoke(ctx context.Context, c Client) error
	Shape(ctx context.Context, c Client, l Limit) error
	Counters(ctx context.Context) ([]Counter, error)
}

// Normalize validates c. Values end up in nft commands, so nothing other than
// a canonical MAC and IPv4 address may pass.
func Normalize(c Client) (Client, error) {
	mac, err := net.ParseMAC(c.MAC)
	if err != nil || len(mac) != 6 {
		return Client{}, fmt.Errorf("invalid MAC address %q", c.MAC)
	}
	ip, err := netip.ParseAddr(c.IP)
	if err != nil || !ip.Is4() {
		return Client{}, fmt.Errorf("invalid IPv4 address %q", c.IP)
	}
	return Client{MAC: mac.String(), IP: ip.String()}, nil
}

// Config describes the gateway's interfaces and local ports.
type Config struct {
	LANs       []string // the client networks
	WAN        string
	NoNAT      bool  // the edge router does NAT and routes the client networks back
	PortalPort int   // plain HTTP port that unsigned clients are redirected to
	LANPorts   []int // other TCP ports on the gateway that clients may reach
	SyslogPort int   // UDP port for device syslog; 0 to keep it closed
}

var ifaceName = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,15}$`)

// shareDevice is where downloads are shaped when there are several client
// networks, so that a user's devices on all of them share one limit.
const shareDevice = "nr-ifb"

// downDevice is the interface that carries the download classes.
func (c Config) downDevice() string {
	if len(c.LANs) == 1 {
		return c.LANs[0]
	}
	return shareDevice
}

func (c Config) validateInterfaces() error {
	seen := map[string]bool{c.WAN: true, shareDevice: true}
	if !ifaceName.MatchString(c.WAN) || c.WAN == shareDevice || len(c.LANs) == 0 {
		return fmt.Errorf("invalid interfaces LAN=%q WAN=%q", c.LANs, c.WAN)
	}
	for _, lan := range c.LANs {
		if !ifaceName.MatchString(lan) || seen[lan] {
			return fmt.Errorf("invalid interfaces LAN=%q WAN=%q", c.LANs, c.WAN)
		}
		seen[lan] = true
	}
	return nil
}

// match is the nft expression for any of the interfaces, whose names have
// been validated.
func match(names []string) string {
	if len(names) == 1 {
		return `"` + names[0] + `"`
	}
	return `{ "` + strings.Join(names, `", "`) + `" }`
}

// Ruleset returns the nft script that replaces the netration table.
func Ruleset(c Config) (string, error) {
	if err := c.validateInterfaces(); err != nil {
		return "", err
	}
	lan := match(c.LANs)
	ports := []string{"53"}
	for _, p := range append([]int{c.PortalPort}, c.LANPorts...) {
		if p < 1 || p > 65535 {
			return "", fmt.Errorf("invalid port %d", p)
		}
		ports = append(ports, fmt.Sprint(p))
	}
	var syslogLAN, syslogWAN string
	if c.SyslogPort < 0 || c.SyslogPort > 65535 {
		return "", fmt.Errorf("invalid port %d", c.SyslogPort)
	} else if c.SyslogPort > 0 {
		// Switches and access points are on the LAN; the edge router is on the WAN.
		syslogLAN = fmt.Sprintf("iifname %s udp dport %d accept", lan, c.SyslogPort)
		syslogWAN = fmt.Sprintf("iifname %q udp dport %d accept", c.WAN, c.SyslogPort)
	}
	var filterSets, filterDNS, filterTLS string
	for n := 1; n <= MaxFilters; n++ {
		filterSets += fmt.Sprintf("\tset filter%d { type ipv4_addr; }\n", n)
		// Every DNS request goes there, whichever server the device asked.
		for _, proto := range []string{"udp", "tcp"} {
			filterDNS += fmt.Sprintf("\t\tiifname %s ip saddr @filter%d %s dport 53 redirect to :%d\n", lan, n, proto, FilterPort+n)
		}
		// Encrypted DNS over TLS would go round it.
		filterTLS += fmt.Sprintf("\t\tiifname %s ip saddr @filter%d meta l4proto { tcp, udp } th dport 853 reject\n", lan, n)
	}
	filterPorts := fmt.Sprintf("%d-%d", FilterPort+1, FilterPort+MaxFilters)
	// With several client networks, a source address must belong to the
	// network it arrives from, or one network could use another's sessions.
	var antiSpoof string
	if len(c.LANs) > 1 {
		antiSpoof = fmt.Sprintf("\t\tiifname %s fib saddr . iif oif missing drop\n", lan)
	}
	var nat string
	if !c.NoNAT {
		nat = fmt.Sprintf(`	chain postrouting {
		type nat hook postrouting priority srcnat;
		oifname "%s" masquerade
	}
`, c.WAN)
	}
	return fmt.Sprintf(`table inet netration
delete table inet netration
table inet netration {
%[7]s	set auth_up   { type ether_addr . ipv4_addr; flags dynamic; counter; }
	set auth_down { type ipv4_addr; flags dynamic; counter; }
	map mark_up   { type ether_addr . ipv4_addr : mark; }
	map mark_down { type ipv4_addr : mark; }
	set local_nets { type ipv4_addr; flags interval; auto-merge; }
	set local_up   { type ether_addr . ipv4_addr; flags dynamic; counter; }
	set local_down { type ipv4_addr; flags dynamic; counter; }
	map local_mark_up   { type ether_addr . ipv4_addr : mark; }
	map local_mark_down { type ipv4_addr : mark; }

	chain prerouting {
		type nat hook prerouting priority dstnat;
%[8]s		iifname %[1]s ip daddr @local_nets ether saddr . ip saddr @local_up accept
		iifname %[1]s ether saddr . ip saddr != @auth_up tcp dport 80 redirect to :%[3]d
		iifname %[1]s fib daddr type local tcp dport 80 redirect to :%[3]d
	}
	chain input {
		type filter hook input priority filter; policy accept;
		iifname %[1]s udp dport { 53, 67 } accept
		iifname %[1]s meta l4proto { tcp, udp } th dport %[10]s accept
		%[5]s
		%[6]s
		iifname %[1]s tcp dport { %[4]s } accept
		iifname %[1]s icmp type echo-request accept
		iifname %[1]s drop
		iifname "%[2]s" ct state established,related accept
		iifname "%[2]s" drop
	}
	chain forward {
		type filter hook forward priority filter; policy drop;
%[11]s%[9]s		iifname %[1]s oifname "%[2]s" ip daddr != @local_nets meta mark set ether saddr . ip saddr map @mark_up
		iifname "%[2]s" oifname %[1]s ip saddr != @local_nets meta mark set ip daddr map @mark_down
		iifname %[1]s oifname "%[2]s" ip daddr @local_nets meta mark set ether saddr . ip saddr map @local_mark_up
		iifname "%[2]s" oifname %[1]s ip saddr @local_nets meta mark set ip daddr map @local_mark_down
		iifname %[1]s oifname "%[2]s" ip daddr @local_nets ether saddr . ip saddr @local_up accept
		iifname %[1]s oifname "%[2]s" ip daddr != @local_nets ether saddr . ip saddr @auth_up accept
		iifname "%[2]s" oifname %[1]s ct state established,related ip saddr @local_nets ip daddr @local_down accept
		iifname "%[2]s" oifname %[1]s ct state established,related ip saddr != @local_nets ip daddr @auth_down accept
		iifname %[1]s reject with icmpx type admin-prohibited
	}
%[12]s}
`, lan, c.WAN, c.PortalPort, strings.Join(ports, ", "), syslogLAN, syslogWAN,
		filterSets, filterDNS, filterTLS, filterPorts, antiSpoof, nat), nil
}

// NFT implements Firewall with the nft and tc commands. It needs CAP_NET_ADMIN.
type NFT struct{ Config Config }

func run(ctx context.Context, stdin string, args ...string) ([]byte, error) {
	return command(ctx, "nft", stdin, args...)
}

func command(ctx context.Context, name, stdin string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var out, errOut bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(stdin), &out, &errOut
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(errOut.String()))
	}
	return out.Bytes(), nil
}

// Apply loads the ruleset atomically and resets the shapers. All allowed
// clients and speed limits are removed.
func (n NFT) Apply(ctx context.Context) error {
	script, err := Ruleset(n.Config)
	if err != nil {
		return err
	}
	if _, err := run(ctx, script, "-f", "-"); err != nil {
		return err
	}
	return n.resetShapers(ctx)
}

// resetShapers gives the download and upload devices empty HTB trees. With
// several client networks, what leaves each of them passes through shareDevice.
func (n NFT) resetShapers(ctx context.Context) error {
	lans, down := n.Config.LANs, n.Config.downDevice()
	// Remove an earlier run's setup, which may have had a different number of
	// networks. These fail harmlessly when there is nothing to delete. The
	// shared device itself stays: deleting it would cut off any interface
	// still redirecting to it.
	for _, lan := range lans {
		command(ctx, "tc", "", "qdisc", "del", "dev", lan, "root")
		command(ctx, "tc", "", "qdisc", "del", "dev", lan, "clsact")
	}
	if down == shareDevice {
		_, addErr := command(ctx, "ip", "", "link", "add", shareDevice, "type", "ifb") // fails if it exists
		// The queue length also bounds the unshaped traffic.
		if _, err := command(ctx, "ip", "", "link", "set", shareDevice, "txqueuelen", "1000", "up"); err != nil {
			return errors.Join(addErr, err)
		}
	}
	for _, dev := range []string{down, n.Config.WAN} {
		// A shaper cannot be replaced once it has classes, so delete it.
		command(ctx, "tc", "", "qdisc", "del", "dev", dev, "root")
		// Traffic with no class (default 0) is sent unshaped.
		if _, err := command(ctx, "tc", "", "qdisc", "add", "dev", dev, "root", "handle", "1:", "htb", "default", "0"); err != nil {
			return err
		}
	}
	if down != shareDevice {
		return nil
	}
	for _, lan := range lans {
		if _, err := command(ctx, "tc", "", "qdisc", "add", "dev", lan, "clsact"); err != nil {
			return err
		}
		// The packet keeps its mark, and returns to lan once shaped.
		if _, err := command(ctx, "tc", "", "filter", "add", "dev", lan, "egress", "protocol", "ip",
			"matchall", "action", "mirred", "egress", "redirect", "dev", shareDevice); err != nil {
			return err
		}
	}
	return nil
}

// classCommands is the tc batch that creates or updates one user's class.
func classCommands(dev string, class, kbps uint32) string {
	return fmt.Sprintf("class replace dev %[1]s parent 1: classid 1:%[2]x htb rate %[3]dkbit ceil %[3]dkbit quantum 1514\n"+
		"qdisc replace dev %[1]s parent 1:%[2]x fq_codel\n"+
		"filter replace dev %[1]s parent 1: protocol ip prio 1 handle %[2]d fw classid 1:%[2]x\n",
		dev, class, kbps)
}

// Shape sets the speed limits that apply to one client.
func (n NFT) Shape(ctx context.Context, c Client, l Limit) error {
	c, err := Normalize(c)
	if err != nil {
		return err
	}
	if l.Class < 1 || l.Class > MaxClass {
		return fmt.Errorf("invalid class %d", l.Class)
	}
	var tc string
	script := ""
	up := c.MAC + " . " + c.IP
	for _, d := range []struct {
		dev, set, key string
		class, kbps   uint32
	}{
		{n.Config.downDevice(), "mark_down", c.IP, l.Class, l.DownKbps},
		{n.Config.WAN, "mark_up", up, l.Class, l.UpKbps},
		{n.Config.downDevice(), "local_mark_down", c.IP, l.Class | localClass, l.LocalDownKbps},
		{n.Config.WAN, "local_mark_up", up, l.Class | localClass, l.LocalUpKbps},
	} {
		script += fmt.Sprintf("destroy element inet netration %s { %s }\n", d.set, d.key)
		if d.kbps > 0 {
			tc += classCommands(d.dev, d.class, d.kbps)
			script += fmt.Sprintf("add element inet netration %s { %s : %d }\n", d.set, d.key, d.class)
		}
	}
	if l.Filter < 0 || l.Filter > MaxFilters {
		return fmt.Errorf("invalid filter %d", l.Filter)
	}
	script += unfilter(c.IP)
	if l.Filter > 0 {
		script += add(fmt.Sprintf("filter%d", l.Filter), c.IP)
	}
	// The class must exist before packets are marked for it.
	if tc != "" {
		if _, err := command(ctx, "tc", tc, "-batch", "-"); err != nil {
			return err
		}
	}
	_, err = run(ctx, script, "-f", "-")
	return err
}

// unfilter takes an address out of every filtered set.
func unfilter(ip string) string {
	var script string
	for n := 1; n <= MaxFilters; n++ {
		script += fmt.Sprintf("destroy element inet netration filter%d { %s }\n", n, ip)
	}
	return script
}

// drop removes elements. Adding first makes the delete succeed when they are
// already gone.
func drop(set, key string) string {
	return fmt.Sprintf("add element inet netration %[1]s { %[2]s }\ndelete element inet netration %[1]s { %[2]s }\n", set, key)
}

// "add" succeeds if the element already exists and keeps its counter.
func add(set, key string) string {
	return fmt.Sprintf("add element inet netration %s { %s }\n", set, key)
}

func (NFT) Allow(ctx context.Context, c Client, internet bool) error {
	c, err := Normalize(c)
	if err != nil {
		return err
	}
	up := c.MAC + " . " + c.IP
	script := add("local_up", up) + add("local_down", c.IP)
	if internet {
		script += add("auth_up", up) + add("auth_down", c.IP)
	} else {
		script += drop("auth_up", up) + drop("auth_down", c.IP)
	}
	_, err = run(ctx, script, "-f", "-")
	return err
}

func (NFT) Revoke(ctx context.Context, c Client) error {
	c, err := Normalize(c)
	if err != nil {
		return err
	}
	up := c.MAC + " . " + c.IP
	script := drop("auth_up", up) + drop("auth_down", c.IP) + drop("local_up", up) + drop("local_down", c.IP) + unfilter(c.IP)
	for set, key := range map[string]string{"mark_up": up, "mark_down": c.IP, "local_mark_up": up, "local_mark_down": c.IP} {
		script += fmt.Sprintf("destroy element inet netration %s { %s }\n", set, key)
	}
	_, err = run(ctx, script, "-f", "-")
	return err
}

// SetLocal replaces the list of local networks in one step.
func (NFT) SetLocal(ctx context.Context, networks []string) error {
	networks, err := ParseNetworks(networks)
	if err != nil {
		return err
	}
	script := "flush set inet netration local_nets\n"
	if len(networks) > 0 {
		script += add("local_nets", strings.Join(networks, ", "))
	}
	_, err = run(ctx, script, "-f", "-")
	return err
}

func (NFT) Counters(ctx context.Context) ([]Counter, error) {
	// One listing, so all four sets are read at the same moment.
	out, err := run(ctx, "", "-j", "list", "table", "inet", "netration")
	if err != nil {
		return nil, err
	}
	return parseCounters(out)
}

type element struct {
	Elem struct {
		Val     json.RawMessage `json:"val"`
		Counter struct {
			Bytes uint64 `json:"bytes"`
		} `json:"counter"`
	} `json:"elem"`
}

// sets returns the elements of each set in nft's JSON output.
func sets(data []byte) (map[string][]json.RawMessage, error) {
	var doc struct {
		Nftables []struct {
			Set *struct {
				Name string            `json:"name"`
				Elem []json.RawMessage `json:"elem"`
			} `json:"set"`
		} `json:"nftables"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parsing nft output: %w", err)
	}
	out := map[string][]json.RawMessage{}
	for _, item := range doc.Nftables {
		if item.Set != nil {
			out[item.Set.Name] = item.Set.Elem
		}
	}
	return out, nil
}

// byClient maps each element of an upload or download set to its byte count.
func byClient(all map[string][]json.RawMessage, name string) (map[string]uint64, error) {
	raw, ok := all[name]
	if !ok {
		return nil, fmt.Errorf("nft output has no set %s", name)
	}
	out := map[string]uint64{}
	for _, r := range raw {
		var e element
		if err := json.Unmarshal(r, &e); err != nil {
			return nil, fmt.Errorf("parsing %s element: %w", name, err)
		}
		var ip string
		if json.Unmarshal(e.Elem.Val, &ip) != nil {
			var v struct {
				Concat []string `json:"concat"`
			}
			if err := json.Unmarshal(e.Elem.Val, &v); err != nil || len(v.Concat) != 2 {
				return nil, fmt.Errorf("parsing %s element %s", name, e.Elem.Val)
			}
			ip = v.Concat[0] + " " + v.Concat[1]
		}
		out[ip] = e.Elem.Counter.Bytes
	}
	return out, nil
}

// parseCounters lists the signed-in clients, which are those in local_up.
func parseCounters(data []byte) ([]Counter, error) {
	all, err := sets(data)
	if err != nil {
		return nil, err
	}
	bytes := map[string]map[string]uint64{}
	for _, name := range []string{"auth_up", "auth_down", "local_up", "local_down"} {
		if bytes[name], err = byClient(all, name); err != nil {
			return nil, err
		}
	}
	out := make([]Counter, 0, len(bytes["local_up"]))
	for key, localUp := range bytes["local_up"] {
		mac, ip, _ := strings.Cut(key, " ")
		c, err := Normalize(Client{MAC: mac, IP: ip})
		if err != nil {
			return nil, err
		}
		up, internet := bytes["auth_up"][key]
		out = append(out, Counter{Client: c, Internet: internet, Up: up, Down: bytes["auth_down"][c.IP],
			LocalUp: localUp, LocalDown: bytes["local_down"][c.IP]})
	}
	return out, nil
}

// OtherForwardDrops lists forward chains outside NetRation that drop by
// default, such as Docker's. A packet must pass every such chain, so they can
// block signed-in users.
func (NFT) OtherForwardDrops(ctx context.Context) ([]string, error) {
	out, err := run(ctx, "", "-j", "list", "chains")
	if err != nil {
		return nil, err
	}
	return forwardDrops(out)
}

func forwardDrops(data []byte) ([]string, error) {
	var doc struct {
		Nftables []struct {
			Chain *struct {
				Family, Table, Name, Hook, Policy string
			} `json:"chain"`
		} `json:"nftables"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parsing nft output: %w", err)
	}
	var found []string
	for _, item := range doc.Nftables {
		if c := item.Chain; c != nil && c.Hook == "forward" && c.Policy == "drop" && c.Table != "netration" {
			found = append(found, c.Family+" "+c.Table+" "+c.Name)
		}
	}
	return found, nil
}
