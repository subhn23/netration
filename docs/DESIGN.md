# NetRation: Design Document

Status: Draft 1, 2026-12-24

NetRation is an open-source gateway, written in Go, that makes users log in before they reach the internet and enforces data quotas by group.

## 1. Scope and assumptions

| Item | Assumption |
|---|---|
| Users | About 200, up to about 500 devices |
| Internet link | 300 Mbps, one ISP |
| Switches | Managed, with SNMP (**to be confirmed per model**) |
| Routers | Stock firmware, AP/bridge mode, DHCP off, shared SSID |
| Server | 4-core x86, 8 GB RAM, 256 GB SSD, two Intel gigabit NICs, Debian 13 |

**In version 1:** login, groups, quotas, speed limits, admin screen, switch monitoring, logs.

**Not in version 1:** 802.1X/RADIUS, OpenWrt agents, high availability, multiple ISPs, IPv6, payments, HTTPS inspection (not planned at all).

## 2. Network design

```
ISP modem ── wan0 [ NetRation server ] lan0 ── core switch ── switches ── APs ── users
```

The client side may be several interfaces or VLANs, and the edge router may do the NAT: see "Several client networks" at the end.

| Network | Example | Contents |
|---|---|---|
| Client LAN | 10.20.0.0/22 | Users, wired and wireless. Gateway, DHCP and DNS are 10.20.0.1 |
| Management | 10.10.0.0/24 (VLAN on lan0) | Switch management addresses |

Setup rules:

- Connect each AP to its own managed switch port, using a **LAN** port on the AP. This gives per-AP load without any AP support.
- Enable **DHCP snooping** on the switches, trusting only the path to the server, to block rogue DHCP servers.
- Enable **port isolation** where possible. Traffic between clients does not pass through the server, so the server cannot police it.
- Stock APs usually cannot separate their own admin page from their clients, so give every AP a strong, unique admin password.
- **IPv6 is not forwarded** in version 1. Forwarding it without equivalent rules would bypass quotas.
- Nothing except the server may connect to the ISP modem. Turn off the modem's own Wi-Fi.

## 3. Components

One binary, two processes:

| Process | Privilege | Job |
|---|---|---|
| `netration web` | Unprivileged | Login portal, admin UI, API, quota logic, database |
| `netration agent` | Network admin capability | Applies firewall and shaping rules, manages daemon configs |

They talk over a local Unix socket with a small, fixed set of commands, such as `Allow`, `Revoke`, `SetRate` and `ReadCounters`. A flaw in the web process therefore does not grant root.

| Daemon | Used for |
|---|---|
| nftables (kernel) | Blocking, redirecting, counting, NAT |
| tc (kernel) | Speed limits |
| dnsmasq | DHCP, DNS, DNS query log |
| VictoriaMetrics | Time-series data for graphs |
| VictoriaLogs | Log storage and search, syslog from switches |

NetRation is the only source of truth. It generates each daemon's config from its database, validates it, applies it and reports service health. The daemons' own interfaces listen on localhost only.

## 4. Login flow

1. A device joins Wi-Fi and gets an address from dnsmasq.
2. DHCP option 114 gives the address of the captive portal API (RFC 8910 and RFC 8908). Devices that ignore it find the portal through the HTTP redirect.
3. The user signs in on the portal over HTTPS.
4. NetRation checks the password, account status, remaining quota and device limit.
5. It creates a session binding user, MAC and IP, and the agent allows that pair.

The portal needs a domain name you control (such as `portal.example.org`) with a publicly trusted certificate, resolved locally to 10.20.0.1. Renewal by DNS challenge avoids exposing the server to the internet.

A session ends on logout, idle timeout, quota exhaustion, admin disconnect or lease expiry. A returning known device may be signed in automatically if its group allows it. This is convenient but relies on the MAC address, which can be copied, so it is **off by default**.

## 5. Enforcement and accounting

### 5.1 Firewall

Sketch of the ruleset. It has not been run or tested yet.

```nft
table inet netration {
    set auth_up   { type ether_addr . ipv4_addr; flags dynamic; counter; }
    set auth_down { type ipv4_addr;              flags dynamic; counter; }

    chain prerouting {
        type nat hook prerouting priority dstnat;
        iifname "lan0" ether saddr . ip saddr != @auth_up tcp dport 80 redirect to :8080
    }
    chain forward {
        type filter hook forward priority filter; policy drop;
        iifname "lan0" oifname "wan0" ether saddr . ip saddr @auth_up accept
        iifname "wan0" oifname "lan0" ct state established,related ip daddr @auth_down accept
    }
    chain postrouting {
        type nat hook postrouting priority srcnat;
        oifname "wan0" masquerade
    }
}
```

- Every forwarded packet is checked against the sets, so revoking a user also stops open connections.
- Do not add a flowtable or a blanket "accept established" rule. Both would skip the checks or the counters.
- A separate input chain must allow clients only DHCP, DNS and the portal. The admin UI is reachable from a listed admin network only.

### 5.2 Counting

- The agent reads the per-element counters every 5 seconds.
- The web process adds the **change** since the last reading to the user's total. It handles counter resets after a reboot or re-login.
- All of a user's devices draw from one quota. Upload and download both count.
- Usage is stored in bytes. 1 GB means 1,000,000,000 bytes.
- Quota periods (daily, weekly or monthly) reset in the site's time zone.

**Overshoot:** a user can exceed the quota between readings. At the full 300 Mbps, 5 seconds is about 190 MB. Speed limits reduce this: at 20 Mbps it is about 13 MB. Kernel quota objects can tighten it later.

### 5.3 When quota runs out

Each group chooses one action: **block** (portal shows the reset time) or **throttle** (continue at a low rate).

### 5.4 Speed limits

HTB classes per user, shared by their devices, selected by a firewall mark set in the forward path. Download is shaped on `lan0` and upload on `wan0`. The mark is needed because NAT hides the client address on `wan0`.

### 5.5 Failure behaviour

| Event | Result |
|---|---|
| Web process stops | Signed-in users stay online; no new logins; no quota enforcement until restart |
| Server reboots | Forwarding is blocked until rules are loaded; sessions are rebuilt from the database |
| Server dies | No internet. Keep a documented manual bypass and a tested backup |

Alert when the web process is down, because quotas are not enforced during that time.

## 6. Data model

SQLite in WAL mode is enough at this size.

| Table | Main fields |
|---|---|
| `groups` | name, quota_bytes, period, down_kbps, up_kbps, device_limit, exhaust_action |
| `users` | username, password_hash (argon2id), group_id, status, quota_override |
| `devices` | user_id, mac, label, last_seen |
| `sessions` | user_id, device_id, ip, started_at, ended_at, end_reason |
| `usage` | user_id, period_start, bytes_up, bytes_down, bonus_bytes |
| `switches` | name, address, snmp_credentials (encrypted) |
| `ports` | switch_id, if_index, role (uplink, AP, client), ap_id |
| `access_points` | name, location, ip, model |
| `admins` | username, password_hash, role |
| `audit_log` | admin_id, action, target, at |
| `settings` | key, value |

## 7. API

JSON over HTTPS. Admin calls need a session with CSRF protection.

| Method and path | Purpose |
|---|---|
| `GET /api/captive` | Captive portal status (RFC 8908) |
| `POST /portal/login`, `POST /portal/logout` | User sign-in and sign-out |
| `GET /portal/me` | Own usage and remaining quota |
| `GET, POST, PATCH /admin/api/users` | Manage users, including CSV import |
| `GET, POST, PATCH /admin/api/groups` | Manage groups |
| `POST /admin/api/users/{id}/topup` | Add bonus data |
| `POST /admin/api/sessions/{id}/disconnect` | Disconnect a device |
| `GET /admin/api/network` | Switches, ports, APs and load |
| `GET /admin/api/logs` | Search logs |
| `GET /admin/api/health` | Service status |

Login attempts are rate limited.

## 8. Monitoring

SNMPv3 where the switch supports it, otherwise v2c restricted to the management network, read-only.

| Data | SNMP object | Interval |
|---|---|---|
| Port traffic | `ifHCInOctets`, `ifHCOutOctets` | 30 s |
| Port state and errors | `ifOperStatus`, `ifInErrors`, `ifOutErrors` | 30 s |
| MAC table | `dot1qTpFdbPort` (or `dot1dTpFdbPort`) | 60 s |

- **AP load** is the traffic on its switch port.
- **User location:** a MAC also appears on uplink ports, so only ports marked as AP or client count.
- **AP health:** ping latency and loss.
- Signal strength, channel use and AP CPU are not available from stock firmware.

## 9. Logs, privacy and security

| Source | Content |
|---|---|
| NetRation | Logins, quota events, admin actions |
| dnsmasq | DHCP leases, DNS queries |
| Connection tracking | Who connected where, and when |
| Switches | Syslog |

- DNS and connection logs reveal browsing. Show users a notice at login, limit access to named admins and record their searches.
- Retention is configurable. The proposed default is 180 days. Confirm your legal duties (in India, CERT-In directions and the DPDP Act) before deployment.
- Measure disk use in the pilot and set a size cap.
- Back up the database and config daily, encrypted and off the server.

## 10. Admin screens

| Screen | Contents |
|---|---|
| Dashboard | Internet throughput, online users, top consumers, alerts |
| Users and groups | Quotas, speed limits, devices, top up, disconnect |
| Network | Switch ports, AP load and connected users |
| Logs | Search by user, device or time |
| Settings | DHCP, portal, admins, backups, service health |

The UI uses server-rendered Go templates with htmx, embedded in the binary, so there is no separate frontend build.

## 11. Project layout

```
netration/
  cmd/netration/        main: web and agent subcommands
  internal/
    agent/              privileged command server
    firewall/           nftables
    shaper/             tc
    dhcp/               dnsmasq config and leases
    session/            login state
    quota/              accounting, periods, actions
    auth/               passwords, admin roles
    snmp/               switch polling
    logs/               VictoriaLogs client
    metrics/            VictoriaMetrics client
    store/              SQLite and migrations
    web/                portal, admin UI, API
  deploy/               systemd units, Debian package
  docs/
```

Libraries: `net/http`, `modernc.org/sqlite`, `github.com/gosnmp/gosnmp`, `golang.org/x/crypto/argon2`. Start by driving `nft` (JSON output) and `tc` as commands; move to netlink only if measurements show a need.

Proposed licence: Apache-2.0.

## 12. Build phases

| Phase | Delivers | Done when |
|---|---|---|
| 0. Prototype | Ruleset on a test machine | Unsigned clients are blocked, counters match a known download within 5%, revoke stops an active download |
| 1. Gateway | DHCP, portal, sessions | Android, iOS, Windows and macOS all reach the login page and sign in |
| 2. Quotas | Groups, accounting, limits, admin UI | Block and throttle work across two devices and survive a reboot |
| 3. Visibility | SNMP, graphs, logs, alerts | AP load matches switch counters; logs searchable by user |
| 4. Pilot | One area, then the whole site | Sustains 300 Mbps with 200 users; restore from backup tested |
| 5. Later | RADIUS/802.1X, OpenWrt agent, multiple ISPs | |

Test in phases 0 to 2 with Linux network namespaces or virtual machines, so no live network is needed.

## 13. Site hardware

Reported on 2026-12-24. This replaces the assumption in section 1 that the switches support SNMP.

| Device | Effect on the design |
|---|---|
| TP-Link ER7206 (router) | Stays at the internet edge: `ISP -> ER7206 -> NetRation -> switch -> APs`. There are then two layers of NAT. Its LAN subnet must differ from the client LAN, and anything else plugged into it bypasses NetRation. |
| TP-Link TL-SG1024DE (Easy Smart switch) | No SNMP support found (user reports, not an official statement). Section 8 cannot work with it: no per-AP load or user location. Needs an SNMP-capable switch for those. |
| WIS EAP500 (access point) | Must be set to AP mode, which turns off its NAT and DHCP. The wall-mount datasheet lists 80 users at most. SNMP and 802.1X support are unconfirmed. |

## 14. Open questions

1. Switch model numbers. Do they all support SNMP and DHCP snooping?
2. Router model numbers. Do they all have a true AP mode?
3. Actual user count, device count and internet speed.
4. How are accounts created: by admin, CSV import or self-registration?
5. What should happen to devices with no browser, such as printers, TVs and cameras? (Proposed: an admin-approved MAC list with its own group.)
6. Which log retention period applies?
7. Is "NetRation" clear to use? Trademark registers have not been checked, and the name is close to "NetRatings".

## Local and internet traffic

Added 2026-12-24. Admins list the local IPv4 networks (setting `local_networks`, nft set `local_nets`). They are reached through the WAN interface, such as servers behind the edge router. Each signed-in device is in `local_up`/`local_down`, and also in `auth_up`/`auth_down` when it may use the internet, so the two are counted apart. Local speed classes are the user's ID plus 0x8000. A user's oldest sessions get the internet, up to the group's limit. Traffic within the user subnet never reaches the server and cannot be counted.

## Several client networks

Added 2026-12-25. Both processes take `-lan` as a list of interfaces; VLAN interfaces are ordinary interfaces to NetRation, which never creates them. Routed (non-adjacent) clients, bridge mode, IPv6 and multiple WANs remain out of scope.

**One table, one DNS and DHCP server.** The nft rules match the set of LAN interfaces. Sessions, counters and marks stay keyed by address, which is why subnets must not overlap. One dnsmasq listens on all networks, with a tagged range, router and DNS option per network. Names such as the portal's resolve to the first network's gateway address for everyone; it is an address of the gateway itself, so every network reaches it through its own default route.

**Isolation.** The forward chain accepts only LAN to WAN and replies from WAN to LAN, so traffic between client networks is rejected. This is the safe default: nothing between networks could avoid sign-in or counting, and there is no option to open it. With several networks a reverse-path check also drops packets whose source address does not belong to the interface they arrived on, so a session cannot be used from another network.

**Download limits.** A user's tc class limits one interface. A class per LAN interface would let a user with devices on N networks download at N times their limit. Instead, with two or more networks, each LAN interface redirects the IPv4 packets it is about to send to one `ifb` device (`nr-ifb`), which holds the download classes; the packet keeps its mark, is shaped, and returns to its interface. One limit therefore covers all of a user's devices. The costs: the `ifb`, `act_mirred` and `cls_matchall` modules are needed; all client downloads pass through one queue, which has not been load tested; and the LAN interface's own queueing now sits after that one. A single network keeps the earlier layout with no `ifb`. Uploads need none of this, as they are all shaped on the WAN interface. The `ifb` device is left in place when going back to one network, so that no interface is ever left redirecting to a missing device.

Replacing an interface (deleting and creating a VLAN interface again) removes its redirect, and its downloads are unlimited until the agent restarts.

**Settings.** The stored DHCP settings keep their old fields for the first range and add `more_ranges` for the others, so nothing is migrated. A range belongs to whichever network's subnet contains it, so reordering `-lan` does not move ranges.

**NAT.** `-nat=false` omits the masquerade chain and changes nothing else. Enforcement and counting happen in the forward chain, which never depended on NAT. Upload classes are still chosen by mark.

