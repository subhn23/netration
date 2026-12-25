# NetRation: supporting other network infrastructures

Status: design proposal, 2026-12-25. Nothing here is built or tested.

It assumes that several LAN/VLAN interfaces and an optional no-NAT mode (both being built separately) already exist. Line numbers refer to the branch `fix-install-test`, before that work, so expect them to move. **[unverified]** marks a claim about kernel, nftables or daemon behaviour that must be proved in a VM before it is relied on.

## 0. The shared problem and the shared foundation

A client today is exactly one Ethernet MAC plus one IPv4 address:

- `internal/firewall/firewall.go:17-20` (`Client`), `:97-107` (`Normalize` requires a 6-byte MAC and an IPv4 address).
- `firewall.go:153-159`: sets keyed `ether_addr . ipv4_addr` (upload) and `ipv4_addr` (download).
- `internal/session/session.go:264,414,448,514-519`: sessions are matched on MAC and IP.
- `internal/store/store.go:32-33,57-61`: `sessions.mac`, `sessions.ip` and `devices.mac` (primary key).

**Foundation step, before (a), (b) and (d).** No change in behaviour.

1. Give each client network a type: `l2` (MAC visible) or `routed` (behind a router). `Client` carries the type, one IPv4 address and an optional MAC. `Normalize` requires a MAC only for `l2`.
2. Never compare or look up an empty MAC. This matters: with empty MACs, `session.go:264` would treat every routed session as the same device and each sign-in would sign out everyone else. The same applies to `ForgetOthers`, `Remember` and `BlockedBy` (`internal/store/devices.go:100-160`).
3. Split `Ruleset` (`firewall.go:120-200`) into per-network-type fragments, so that the later steps do not all edit one format string.

Effort: Small to Medium.

## (a) Clients behind routers or layer 3 switches

### What assumes otherwise

| Where | Assumption |
|---|---|
| `cmd/netration/main.go:307-333,381`; `internal/web/web.go:144-153` | The portal finds the MAC in `/proc/net/arp` on the LAN interface. A routed client is never there, so it gets "device was not recognised" (`internal/web/portal.go:61-65`). |
| `firewall.go:165-166,183-188` | Every rule matches `ether saddr`, which behind a router is the router's MAC. |
| `internal/dhcp/dhcp.go:58-90` | One connected subnet; the range and router option come from the interface address. |
| `internal/dhcp/supervisor.go:49-67`, `internal/events/events.go:142-160,188-192` | Connection logging keeps only sources inside the interface's own subnet. |
| `session.go:617-627,697-699`; `session/devices.go:35-51` | Auto sign-in, "lease ended" and device names come from leases keyed by MAC. |
| `session.go:238,285`; `web/devices.go:153-154` | Device blocking, approval, remembering and the private-address label are by MAC. |

### Approach

1. The administrator lists each routed subnet, its LAN interface and its next hop. The agent adds the routes (needed for replies and for the portal redirect).
2. Add `set auth_up_r { type ipv4_addr; flags dynamic; counter; }` and matching mark maps. The download sets are already keyed by address. Rules for routed subnets match `iifname` and `ip saddr` only. Keep them separate: an L2 subnet must never fall back to address-only matching.
3. Identity is the source address. The portal skips the MAC lookup when `RemoteAddr` is in a routed subnet.
4. Features that need a MAC are off for routed clients: device approval, "Remember my device", device blocking (block the account instead) and auto sign-in. The sign-in page hides them. The device list is keyed by address and says so.
5. DHCP stays on the router, or the router relays it to NetRation (`ip helper-address`). With relay, dnsmasq needs a `dhcp-range` with an explicit netmask per remote subnet and a per-subnet router option. The global `option:router` at `dhcp.go:89` would be wrong. Lease MACs then give names and a hint of which device it is, but **not an enforceable identity**: the MAC is whatever the client put in the request, and packets still arrive with the router's MAC. **[unverified]** with `bind-interfaces`.
6. Optional later: read the layer 3 switch's ARP table over SNMP for audit logs. Not for enforcement (it is polled, so it is late), and the site's switch has no SNMP (DESIGN section 13).

### Security weaknesses

- **Address takeover.** Anyone on the same subnet who takes a signed-in address gets that session and spends that quota. Today they must copy the MAC too. NetRation cannot prevent this from behind a router. It needs DHCP snooping, IP source guard or dynamic ARP inspection on the access switches.
- **Address reuse.** When a device leaves, the next holder of the address inherits the session until the idle timeout. Use a shorter idle timeout for routed subnets, and end the session when a relayed lease for that address is given to a different MAC.
- **A NAT router downstream** (a home Wi-Fi router plugged into a room) makes everyone behind it one client: one sign-in opens all of them, on one quota. The device limit cannot see this.
- Source spoofing across subnets: add `fib saddr . iif oif missing drop` for client interfaces and ask for uRPF on the router.
- The login rate limit (`portal.go` login, 10 a minute per address) is shared by everyone behind such a NAT router.

### Test (namespaces)

`nr-client1`, `nr-client2` -- veth/bridge -- `nr-l3` (forwarding on, no NAT, a `dnsmasq --dhcp-relay` or `dhcrelay`) -- `nr-gw` -- `nr-inet`.

Check: blocked, redirected and signed in through the router; two clients counted apart; signing in the second does not sign out the first; taking the first's address shows the known weakness; counters within 5%; spoofed source from the wrong interface dropped; relayed lease in the lease file.

**Effort:** Medium (Large with relay and its admin screens). **Depends on:** foundation.

## (b) IPv6

### Where things stand

IPv6 is not leaking today. The table is `inet`, forwarding policy is drop, and `firewall.go:191` rejects everything else from the LAN. It also does not work: only `ip_forward` is enabled (`main.go:236-239`), and `firewall.go:177` drops ICMPv6 neighbour discovery arriving at the gateway.

### What assumes IPv4

| Where | If IPv6 were simply switched on |
|---|---|
| `firewall.go:141-147` (DNS filter sets and redirects by `ip saddr`) | **Bypass:** category blocking does not apply to lookups sent over IPv6, nor does the port 853 block. |
| `firewall.go:241-246` (`tc` filter `protocol ip`) | **Bypass:** IPv6 is not speed limited, including the exhausted-quota throttle. |
| `firewall.go:153-159,183-190` | No IPv6 counting or permission. |
| `firewall.go:165-167` | No IPv6 redirect to the portal. |
| `firewall.go:64-81` | Local networks are IPv4 only, so local IPv6 traffic would count as internet. |
| `dhcp.go:59,157`; `supervisor.go:62` | No router advertisements; IPv6 leases discarded. |
| `events.go:83,155-158`; `web/logging.go:134-145` | Logs from IPv6 addresses get no user, and such connections are dropped from the log. |

### Approach: bind the device, not its addresses

A phone has a link-local address, a stable one and several temporary (privacy) addresses that change. Tracking each in an allow set means learning new ones continuously and adding up counters across them. Avoid that:

1. **The portal stays IPv4-only** (publish no AAAA record for it). The user signs in over IPv4, which gives the MAC. Signing in covers that MAC's IPv6 too.
2. **Upload** is permitted and counted by MAC alone: `set up6 { type ether_addr; flags dynamic; counter; }`.
3. **Download** is counted by connection, not address. On upload, `ct mark set ether saddr map @session_of_mac`; replies need `ct state established,related ct mark @down6`, where `down6 { type mark; flags dynamic; counter; }` holds the signed-in session IDs. Revoking removes the ID, so open connections stop. Set `meta mark` from the user's class as now, so `tc` works unchanged apart from adding a `protocol ipv6` filter.
4. No change to the session schema beyond two more counter readings. Temporary addresses need no handling at all.

**[unverified]** that this combination counts correctly; prototype it first. `ct mark` becomes reserved for this, which (c) must respect.

Alternative if per-address records are wanted: add `(MAC, IPv6)` pairs from the packet path (`add @set`, which needs a `dynamic` set and a size limit) or from the neighbour table. More state, more ways to be wrong. Not recommended.

For routed subnets (a) there is no MAC, so bind the address: typically the client's whole /64 cannot be attributed to one device, and privacy addresses would each need a sign-in. **Do not offer IPv6 to routed clients in the first version.**

Addressing:

- NetRation advertises each LAN's /64 with SLAAC and DNS in the advertisement (dnsmasq `enable-ra`, `ra-stateless`/`slaac`). Android does not use DHCPv6 to get addresses, so SLAAC is required.
- The prefix comes from the ISP by DHCPv6 prefix delegation on the WAN. NetRation has no PD client; configure the system's (systemd-networkd) and read the result.
- The provider's router must delegate a prefix to NetRation. The ER7206 sits in front at this site: whether it can is **[unverified]**.
- Masquerading a private (ULA) prefix also works with the current rule at `firewall.go:195`, but clients commonly prefer IPv4 over ULA, so it gives little (RFC 6724).

Also needed: accept ICMPv6 neighbour and router solicitation and advertisement on LAN input, and the RFC 4890 types in forwarding; `ip6 forwarding=1` (and `accept_ra=2` on a WAN that learns its route that way); redirect DNS and 853 by `ether saddr` for both families, with the filtering dnsmasq instances listening on IPv6 (**[unverified]**); `local_nets6`; a neighbour-table watcher in the agent so that logs can name the user (logging only, never permission).

### Security weaknesses

- **MAC alone** is enough to use a session over IPv6; IPv4 needs MAC and IP. On a shared LAN both are visible to the same attacker, so the practical loss is small.
- Forging another device's MAC inside its sign-in is possible as today. Port isolation and switch port security help.
- **A second router on the LAN** (rogue router advertisements, or an ISP modem wired into the LAN) gives clients an IPv6 path around NetRation entirely. Require RA guard on switches. The agent can warn when it hears advertisements from another source.
- Routed replies are no longer hidden by NAT: client addresses are visible on the internet and unsolicited inbound packets must stay dropped.
- Any future rule written with `ip` rather than covering both families silently opens a gap. Add a test that runs every block/revoke/limit check in both families.
- Address logs are less useful: retain the neighbour-table events to tie an address to a device.

### Test (namespaces)

`nr-inet` runs a dnsmasq or `radvd` upstream and holds a documentation prefix (`2001:db8::/32`), routed to `nr-gw`; no PD needed for the first tests. Clients use SLAAC with `net.ipv6.conf.eth0.use_tempaddr=2`.

Check: unsigned IPv6 blocked (ping, TCP, DNS to an outside IPv6 resolver); after IPv4 sign-in both families work from stable and temporary addresses; bytes counted within 5%; revoke stops an IPv6 download; throttle applies to IPv6; blocked category stays blocked via an IPv6 resolver; a second namespace sending advertisements is reported.

**Effort:** Large. **Depends on:** foundation. Easier before (c) and (d).

## (c) Multiple internet links

**First question:** the ER7206 in front of NetRation is a multi-WAN router (vendor specification, **[unverified]** here). Using it for failover and balancing needs no NetRation code. What follows is for sites where NetRation terminates the links itself.

### What assumes one link

- `firewall.go:111,121` and `main.go:202`: a single `WAN` name; `firewall.go:137,178-179,183-190,195` use it in rules.
- `firewall.go:229-236,265-269`: upload shaping is set up on the one WAN device.
- `internal/web/health.go:26-40`: "internet reachable" follows the default route; it cannot say which link is down, and it runs in the unprivileged process, which cannot change routes.
- `dhcp.go:84-93`: no `server=` line, so DNS goes to whatever `/etc/resolv.conf` lists, perhaps a resolver reachable through only one provider.
- DESIGN "Local and internet traffic": local servers are behind "the" WAN interface.

### Failover (first)

1. `-wan` takes an ordered list. Rules use a named set of interfaces. Masquerade already follows the outgoing interface. Shapers are created on every WAN.
2. A monitor **in the agent** probes through each link (socket bound to the interface), with hysteresis, for example 3 failures down and 10 successes up.
3. One route table per link with `ip rule` by source address, so probes and replies use the right link; switch the main default route on failure.
4. On a switch, delete conntrack entries that used the old address. Masquerade does this by itself when an interface goes down, not when the far side fails while the link stays up (**[unverified]**).
5. Give dnsmasq explicit upstreams that work on every link.
6. Report each link on Health and in alerts.

Effort: Medium. Depends on: nothing. Behaviour: open connections break at the switch.

### Load sharing (later)

- Choose the link per **device**, not per connection, so that sites do not see the address change mid-session: in prerouting, for new outbound internet traffic, `meta mark set jhash ether saddr mod 100 map { 0-59 : 1, 60-99 : 2 }`, then `ip rule fwmark` picks the table (`ip saddr` for routed subnets). The later rules at `firewall.go:183-186` may overwrite `meta mark` for `tc`, after routing has been decided.
- The hash is stateless, so it needs no `ct mark` and does not collide with (b). When weights change or a link returns, flush the conntrack entries of devices that move.
- Local networks and the client subnets must be routed by explicit routes consulted before the mark rules.
- Set `rp_filter` to loose (2) on the WANs.
- Quotas and per-user limits are unaffected: counting is per client, whichever link carries it.
- One device never exceeds one link's speed. Per-link quotas or per-group link choice are separate features.

Effort: Medium. Depends on: failover.

IPv6 with two providers is harder: each delegates its own prefix, so packets must leave by the link matching their source, and failover means withdrawing a prefix from clients. **Proposed: IPv6 on the first link only**, IPv4 fails over; when link 1 is down, deprecate its prefix in advertisements.

### Security weaknesses

- Every WAN must get the drop rule at `firewall.go:179`; a link missed from the list exposes the gateway. Generate from one list and test each.
- A forged or blocked probe target can force a failover. Probe two targets per link.
- With IPv6 on link 1 only, anything wrong in the second link's IPv6 setup must fail closed: forwarding permits IPv6 out of link 1 only.

### Test (namespaces)

`nr-gw` with two veth uplinks to `nr-isp1` and `nr-isp2`, both routing to `nr-inet`. Fail a link two ways: `ip link set down`, and dropping forwarding inside `nr-ispN` (the realistic case). Check recovery time, that new connections use the other link, no flapping, that each uplink refuses inbound connections, shaping on both, and for sharing: split of many client MACs and stickiness across repeated connections.

## (d) Transparent bridge mode

NetRation sits between the existing router and the LAN. The router keeps DHCP, DNS, NAT and the gateway address.

```
router ── wan0 [ br0: NetRation, one management IP in the LAN ] lan0 ── switches
```

### What assumes routing

- `firewall.go:150-199`: everything is in an `inet` table, which does not see bridged frames; `iifname LAN oifname WAN` rules would match nothing and **all traffic would pass**.
- `firewall.go:163-168`: the portal redirect is NAT; `:193-196` masquerades.
- `main.go:236-239`, `dhcp.go` as a whole: NetRation is the router and DHCP server.
- `session.go:617-627`: auto sign-in and lease expiry need NetRation's leases.
- `main.go:381`: ARP lookups name `-lan`; they must name the bridge.
- `firewall.go:359`: counters are read from `table inet netration`.
- `events.go:142-160`: connection events need conntrack to see bridged traffic.

### Approach

1. A `table bridge netration` with the same sets and a forward chain with policy drop. Accept ARP and DHCP; permit IPv4 by `ether saddr . ip saddr` between the two ports; drop IPv6 and every other ethertype not listed. Connection tracking in the bridge family exists from kernel 5.3 (`nf_conntrack_bridge` module), which the `ct state established` rules need.
2. The bridge family has no NAT, so no redirect. For unsigned clients' port 80 and DNS, rewrite the frame in bridge prerouting to the bridge's own MAC (`meta pkttype set host ether daddr set <br0 MAC>`); it then goes up the IP stack, where an ordinary `inet` redirect applies. Return traffic must route out of `br0`. **[unverified]**, and the riskiest part: prototype before anything else. Fallback: `br_netfilter`, which changes behaviour for the whole host and is not recommended.
3. `reject` is only allowed in bridge input and prerouting, so the forward chain drops; rejects, if wanted for fast failure, go in prerouting.
4. Portal address: `br0` takes a static LAN address; the certificate name must resolve to it (router DNS, or the DNS interception above). DHCP option 114 cannot be set, so sign-in pop-ups rely on the HTTP redirect.
5. MACs: approved and remembered devices need MAC-to-IP from the neighbour table or from watching DHCP replies cross the bridge. "Lease ended" falls back to the idle timeout.
6. Shape on the two bridge ports, not on `br0`. That `meta mark` set in bridge forward reaches `tc` there is **[unverified]**.

### Security weaknesses

- Clients and the router are on one segment. A client can send straight to any other device on the router side, and the router's admin page is reachable unless a bridge rule blocks it.
- The rules must be loaded **before** the ports join the bridge, or the gateway is open during boot. If the ruleset is flushed, a bridge passes everything, whereas a router with forwarding off passes nothing. Have the agent bring the ports up.
- Any second cable from the LAN to the router bypasses NetRation (and can loop: decide STP).
- MAC copying, as today. The router sees real client addresses, so no new hiding.
- IPv6 from the router must stay dropped until bridge IPv6 is built, or it is a complete bypass.

### Test (namespaces)

`nr-client` -- `[lan0 | br0 | wan0]` in `nr-gw` -- `nr-router` (dnsmasq DHCP and DNS, NAT) -- `nr-inet`. Check: DHCP works before sign-in; everything else blocked, including IPv6 and an odd ethertype; redirect and sign-in; counters against a known download; revoke mid-download; limits both ways; reboot and `nft flush ruleset` behaviour. Run on the Debian 13 kernel in a VM, not only in a container, so module availability is tested.

**Effort:** Large. **Depends on:** foundation; combining it with (b) or routed clients is extra work and not proposed.

## Order, parallel work and decisions

### Dependencies

```
multi-LAN, no-NAT (in progress)
   └─ foundation ─┬─ (a) routed clients
                  ├─ (b) IPv6 (L2 clients)
                  └─ (d) bridge
(c) failover ── (c) load sharing
```

### Recommended order

1. Land multi-LAN and no-NAT. Run `test/e2e.sh`.
2. Foundation.
3. (a) routed clients, and alongside it (c) failover.
4. (b) IPv6.
5. (c) load sharing, if the ER7206 will not do it.
6. (d) bridge, only if a site needs it: most of its value is "no renumbering", and it is the easiest to get wrong.

### What can be built in parallel

- **Safe:** failover monitor, routes and health reporting (new package) alongside (a). Keep its ruleset change (list of WANs) as a small early commit.
- **Safe:** throwaway nftables prototypes for (b) `ct mark` counting and (d) frame redirect, at any time. They settle the largest unknowns.
- **Safe after the foundation:** the (a) admin screens and DHCP relay support.
- **Not safe:** (b), (d) and the foundation at once. All rewrite `Ruleset`, `parseCounters` and `Client`. Nor should these start before multi-LAN lands, which changes `firewall.Config`.

### Decisions for the user

1. **Routed clients:** accept sign-in by IP address alone, weaker than today and dependent on the switches preventing address spoofing? And without "Remember my device" and device approval?
2. **Multiple links:** let the ER7206 (or another router) handle them, or must NetRation? Failover only, or load sharing too?
3. **IPv6:** is it needed now, and does the provider and edge router delegate a prefix? Is IPv6 on the first link only acceptable?
4. **Bridge mode:** is there a real site that cannot let NetRation be the router? If not, leave it out.
