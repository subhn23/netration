#!/usr/bin/env bash
# End-to-end test of the real firewall using three network namespaces:
#
#   nr-client (10.20.0.2) --\\
#                            nr-gw (NetRation) -- nr-inet (192.0.2.2, and 198.51.100.2 as a local server)
#   nr-printer (DHCP) -------//
#
# Run as root on a disposable Linux machine or VM:
#   sudo test/e2e.sh /path/to/netration /path/to/victoria-logs
# Needs: ip, nft, tc, curl, python3, dnsmasq, udhcpc, conntrack.
set -euo pipefail

BIN=$(realpath "${1:?usage: e2e.sh /path/to/netration /path/to/victoria-logs}")
LOGSERVER=$(realpath "${2:?usage: e2e.sh /path/to/netration /path/to/victoria-logs}")
[ "$(id -u)" = 0 ] || { echo "run as root" >&2; exit 1; }
for tool in ip nft tc curl python3 dnsmasq udhcpc conntrack; do
    command -v "$tool" >/dev/null || { echo "missing: $tool" >&2; exit 1; }
done

WORK=$(mktemp -d)
chmod 755 "$WORK" # dnsmasq drops privileges and reads its files here
NAMESPACES="nr-client nr-printer nr-gw nr-inet"
for ns in $NAMESPACES; do
    ip netns list | grep -qw "$ns" && { echo "namespace $ns already exists" >&2; exit 1; }
done

PIDS=()
cleanup() {
    status=$?
    [ ${#PIDS[@]} -gt 0 ] && kill "${PIDS[@]}" 2>/dev/null || true
    for ns in $NAMESPACES; do
        # Deleting a namespace does not stop what runs in it.
        ip netns pids "$ns" 2>/dev/null | xargs -r kill 2>/dev/null || true
        ip netns del "$ns" 2>/dev/null || true
    done
    [ $status -ne 0 ] && tail -n 30 "$WORK"/*.log >&2
    rm -rf "$WORK" /etc/netns/nr-gw
}
trap cleanup EXIT
# The gateway forwards DNS to a stand-in on the internet side.
[ -e /etc/netns/nr-gw ] && { echo "/etc/netns/nr-gw already exists" >&2; exit 1; }
mkdir -p /etc/netns/nr-gw
echo 'nameserver 192.0.2.2' >/etc/netns/nr-gw/resolv.conf

client() { ip netns exec nr-client "$@"; }
gw() { ip netns exec nr-gw "$@"; }
pass() { echo "ok   $1"; }
die() { echo "FAIL $1" >&2; exit 1; }

for ns in $NAMESPACES; do ip netns add "$ns"; ip -n "$ns" link set lo up; done
ip -n nr-gw link add lan0 type bridge
ip -n nr-client link add eth0 type veth peer name port1 netns nr-gw
ip -n nr-printer link add eth0 type veth peer name port2 netns nr-gw
for port in port1 port2; do ip -n nr-gw link set "$port" master lan0 up; done
ip -n nr-printer link set eth0 up
ip -n nr-inet link add eth0 type veth peer name wan0 netns nr-gw
ip -n nr-client addr add 10.20.0.2/22 dev eth0
ip -n nr-gw addr add 10.20.0.1/22 dev lan0
ip -n nr-gw addr add 192.0.2.1/24 dev wan0
ip -n nr-inet addr add 192.0.2.2/24 dev eth0
ip -n nr-client link set eth0 up
ip -n nr-gw link set lan0 up
ip -n nr-gw link set wan0 up
ip -n nr-inet link set eth0 up
ip -n nr-client route add default via 10.20.0.1
# A second network behind the WAN interface, which the test declares local.
ip -n nr-inet addr add 198.51.100.2/24 dev eth0
ip -n nr-gw route add 198.51.100.0/24 via 192.0.2.2

mkdir "$WORK/site"
head -c 20000000 /dev/zero >"$WORK/site/file"
# Serves files, and accepts and discards uploads.
cat >"$WORK/server.py" <<'PY'
import functools, http.server, sys

class Handler(http.server.SimpleHTTPRequestHandler):
    def do_POST(self):
        left = int(self.headers["Content-Length"])
        while left:
            left -= len(self.rfile.read(min(left, 65536)))
        self.send_response(204)
        self.end_headers()

handler = functools.partial(Handler, directory=sys.argv[1])
http.server.ThreadingHTTPServer(("", 8000), handler).serve_forever()
PY
head -c 3000000 /dev/zero >"$WORK/site/small"
ip netns exec nr-inet python3 -I "$WORK/server.py" "$WORK/site" >"$WORK/inet.log" 2>&1 &
PIDS+=($!)

ip netns exec nr-gw "$BIN" agent -socket "$WORK/agent.sock" -state-dir "$WORK/agent" >>"$WORK/agent.log" 2>&1 &
AGENT=$!
PIDS+=($AGENT)
export NETRATION_ADMIN_PASSWORD=e2e-admin-password
ip netns exec nr-gw "$BIN" web -socket "$WORK/agent.sock" -db "$WORK/db" -url http://10.20.0.1:8443 \
    -log-server "$LOGSERVER" -log-dir "$WORK/logs" -insecure-http -interval 1s >"$WORK/web.log" 2>&1 &
PIDS+=($!)

admin() { gw curl -fsS -b "$WORK/cookies" -c "$WORK/cookies" "$@"; }
for _ in $(seq 50); do admin http://127.0.0.1:9090/login >/dev/null 2>&1 && break; sleep 0.2; done
admin -o /dev/null -d username=admin -d password="$NETRATION_ADMIN_PASSWORD" http://127.0.0.1:9090/login

admin -o /dev/null -d name=test -d quota_gb=0.05 -d period=daily -d devices=1 http://127.0.0.1:9090/admin/groups
admin -o /dev/null -d username=asha -d password=e2e-user-password -d group=2 http://127.0.0.1:9090/admin/users

sql() { python3 -I -c 'import sqlite3,sys; print(sqlite3.connect(sys.argv[1]).execute(sys.argv[2]).fetchone()[0])' "$WORK/db" "$1"; }
online() { client curl -fsS --max-time 3 -o /dev/null http://192.0.2.2:8000/ 2>/dev/null; }
login() { client curl -fsS -o /dev/null -d username=asha -d password=e2e-user-password http://10.20.0.1:8443/login; }
logout() { client curl -fsS -o /dev/null -X POST http://10.20.0.1:8443/logout; }
download() { client curl -fsS --max-time 20 -o /dev/null http://192.0.2.2:8000/file; }

online && die "unsigned client reached the internet"
pass "unsigned client is blocked"

location=$(client curl -s --max-time 3 -o /dev/null -w '%{redirect_url}' http://192.0.2.2/)
[ "$location" = http://10.20.0.1:8443/ ] || die "no portal redirect (got '$location')"
pass "plain HTTP is redirected to the portal"

client curl -s --max-time 3 http://10.20.0.1:9090/ >/dev/null && die "client reached the admin screen"
pass "admin screen is not reachable from the LAN"
[ "$(client curl -s -o /dev/null -w '%{http_code}' http://10.20.0.1:8443/admin/)" = 303 ] ||
    die "the console opened on the user site without a sign-in"
pass "console on the user site needs an administrator sign-in"

login
online || die "signed-in client is still blocked"
pass "signed-in client is online"

download
sleep 3
used=$(sql 'SELECT sum(bytes_up + bytes_down) FROM usage')
# 20 MB of payload plus protocol overhead, within 5%.
[ "$used" -ge 20000000 ] && [ "$used" -le 21000000 ] || die "counted $used bytes for a 20000000 byte download"
pass "counted $used bytes for a 20000000 byte download"

client curl -fsS --limit-rate 1M --max-time 12 -o /dev/null http://192.0.2.2:8000/file 2>/dev/null &
transfer=$!
sleep 2
admin -o /dev/null -X POST "http://127.0.0.1:9090/admin/sessions/$(sql 'SELECT max(id) FROM sessions')/disconnect"
wait $transfer && die "download survived a disconnect"
online && die "disconnected client is still online"
pass "disconnect stops an active download"

login
download || true
download || true
sleep 3
online && die "client is online after using up the quota"
reason=$(sql 'SELECT end_reason FROM sessions ORDER BY id DESC LIMIT 1')
[ "$reason" = "quota exhausted" ] || die "session ended with '$reason'"
login 2>/dev/null && die "login succeeded with no quota left"
pass "quota exhaustion disconnects and refuses new logins"

admin -o /dev/null -d gb=1 http://127.0.0.1:9090/admin/users/2/topup
login
online || die "topped-up client is blocked"
logout
online && die "client is online after signing out"
pass "top up and sign out work"

# Speeds are bytes per second: 1 Mbps is 125000. Allow for headers and bursts.
down_speed() { client curl -fsS --max-time 40 -o /dev/null -w '%{speed_download}' "http://192.0.2.2:8000/$1" | cut -d. -f1; }
up_speed() { client curl -fsS --max-time 40 -o /dev/null -w '%{speed_upload}' -H 'Expect:' --data-binary "@$WORK/site/small" http://192.0.2.2:8000/ | cut -d. -f1; }
between() { [ "$1" -ge "$2" ] && [ "$1" -le "$3" ] || die "$4: $1 bytes/s, expected $2-$3"; pass "$4: $1 bytes/s"; }

admin -o /dev/null -d down_mbps=8 -d up_mbps=4 -d action=block http://127.0.0.1:9090/admin/groups/2
login
between "$(down_speed small)" 800000 1100000 "download limited to 8 Mbps"
between "$(up_speed)" 400000 600000 "upload limited to 4 Mbps"

stop_agent() {
    kill "$AGENT"
    wait "$AGENT" 2>/dev/null || true
    kill -0 "$AGENT" 2>/dev/null && die "the agent did not stop"
    return 0
}
start_agent() {
    ip netns exec nr-gw "$BIN" agent -socket "$WORK/agent.sock" -state-dir "$WORK/agent" >>"$WORK/agent.log" 2>&1 &
    AGENT=$!
    PIDS+=($AGENT)
}
stop_agent
online || die "the rules were lost when the agent stopped"
start_agent
sleep 4
online || die "session not restored after an agent restart"
between "$(down_speed small)" 800000 1100000 "limit restored after an agent restart"

admin -o /dev/null -d down_mbps= -d up_mbps= -d action=block http://127.0.0.1:9090/admin/groups/2
sleep 3
speed=$(down_speed file)
[ "$speed" -gt 4000000 ] || die "still limited after removing the limit: $speed bytes/s"
pass "removing the limit takes effect while signed in"
logout

admin -o /dev/null -d name=slow -d quota_gb=0.001 -d period=daily -d devices=1 \
    -d action=throttle -d throttle_mbps=2 http://127.0.0.1:9090/admin/groups
admin -o /dev/null -d username=ravi -d password=e2e-user-password -d group=3 http://127.0.0.1:9090/admin/users
client curl -fsS -o /dev/null -d username=ravi -d password=e2e-user-password http://10.20.0.1:8443/login
down_speed small >/dev/null
sleep 3
online || die "throttled user was disconnected"
between "$(down_speed small)" 190000 290000 "out of quota: slowed to 2 Mbps"

# DHCP and approved devices.
printer() { ip netns exec nr-printer "$@"; }
cat >"$WORK/udhcpc.sh" <<'SH'
#!/bin/sh
[ "$1" = bound ] || [ "$1" = renew ] || exit 0
ip addr replace "$ip/$mask" dev "$interface"
ip route replace default via "$router"
echo "$router" >"$LEASE_OUT"
SH
chmod +x "$WORK/udhcpc.sh"
lease() { printer env LEASE_OUT="$WORK/router" udhcpc -i eth0 -n -q -f -t 5 -T 1 -x hostname:office-printer -s "$WORK/udhcpc.sh" >>"$WORK/udhcpc.log" 2>&1; }
printer_online() { printer curl -fsS --max-time 3 -o /dev/null http://192.0.2.2:8000/small 2>/dev/null; }
save_dhcp() { admin -o /dev/null -d enabled=on -d range_start="$1" -d range_end="$2" -d lease_hours=1 http://127.0.0.1:9090/admin/dhcp; }

save_dhcp 10.20.0.1 10.20.0.60 2>/dev/null && die "a range containing the gateway was accepted"
save_dhcp 10.20.0.50 10.20.0.60
lease || die "no DHCP lease"
[ "$(cat "$WORK/router")" = 10.20.0.1 ] || die "wrong gateway in the lease"
page=$(admin http://127.0.0.1:9090/admin/network)
grep -q office-printer <<<"$page" || die "the lease is not shown on the network page"
pass "DHCP configured from the admin screen, lease listed"
printer_online && die "unapproved device is online"

mac=$(printer cat /sys/class/net/eth0/address)
admin -o /dev/null -d mac="$mac" -d label=printer -d user=2 http://127.0.0.1:9090/admin/devices
sleep 3
printer_online || die "approved device is not online"
pass "approved device goes online without signing in"
admin -o /dev/null -d mac="$mac" http://127.0.0.1:9090/admin/devices/remove
sleep 2
printer_online && die "removed device is still online"
pass "removing approval disconnects the device"

stop_agent
lease 2>/dev/null && die "DHCP kept running after the agent stopped"
start_agent
sleep 2
lease || die "DHCP did not come back after an agent restart"
pass "DHCP restarts with the agent"

# Local network and internet limits.
admin -o /dev/null -d networks=198.51.100.0/24 http://127.0.0.1:9090/admin/local-networks
admin -o /dev/null -d name=office -d quota_gb=0.03 -d period=daily -d devices=2 -d internet_devices=1 \
    -d local_down_mbps=8 http://127.0.0.1:9090/admin/groups
admin -o /dev/null -d username=meena -d password=e2e-user-password -d group=4 http://127.0.0.1:9090/admin/users
logout
client curl -fsS -o /dev/null -d username=meena -d password=e2e-user-password http://10.20.0.1:8443/login
sleep 2
usage() { sql "SELECT coalesce(sum($1), 0) FROM usage WHERE user_id = 4"; }
local_online() { client curl -fsS --max-time 3 -o /dev/null http://198.51.100.2:8000/ 2>/dev/null; }
online && local_online || die "not online on both networks"
between "$(client curl -fsS --max-time 40 -o /dev/null -w '%{speed_download}' http://198.51.100.2:8000/small | cut -d. -f1)" \
    800000 1100000 "local network limited to 8 Mbps"
[ "$(down_speed file)" -gt 4000000 ] || die "the local limit also slowed the internet"
pass "the local speed limit leaves the internet alone"
sleep 3
local_used=$(usage 'local_up + local_down')
net_used=$(usage 'bytes_up + bytes_down')
[ "$local_used" -ge 3000000 ] && [ "$local_used" -le 3300000 ] || die "local usage is $local_used for a 3000000 byte download"
[ "$net_used" -ge 20000000 ] && [ "$net_used" -le 21000000 ] || die "internet usage is $net_used for a 20000000 byte download"
pass "counted apart: local $local_used, internet $net_used"

# A second device of the same user gets the local network but not the internet.
admin -o /dev/null -d mac="$mac" -d label=printer -d user=4 http://127.0.0.1:9090/admin/devices
sleep 3
printer curl -fsS --max-time 3 -o /dev/null http://198.51.100.2:8000/ || die "second device has no local access"
printer_online && die "second device got internet beyond the internet device limit"
pass "extra devices get the local network only"

download || true
sleep 3
online && die "internet still works after its quota ran out"
local_online || die "local network lost when the internet quota ran out"
page=$(client curl -fsS http://10.20.0.1:8443/)
grep -q 'local network still works' <<<"$page" || die "the portal does not explain local-only access"
pass "out of internet quota, the local network still works"
stop_agent
start_agent
sleep 4
local_online || die "local access not restored after an agent restart"
online && die "internet came back after an agent restart"
pass "local and internet access survive an agent restart"
admin -o /dev/null -d mac="$mac" http://127.0.0.1:9090/admin/devices/remove

# A remembered device reconnects by itself, until its user signs out.
admin -o /dev/null -d name=tiny -d quota_gb=0.001 -d local_quota_gb=0.001 -d period=daily -d devices=1 http://127.0.0.1:9090/admin/groups
admin -o /dev/null -d username=kiran -d password=e2e-user-password -d group=5 http://127.0.0.1:9090/admin/users
portal() { printer curl -fsS -o /dev/null "$@"; }
portal -d username=kiran -d password=e2e-user-password -d remember=on http://10.20.0.1:8443/login
printer curl -fsS --max-time 10 -o /dev/null http://192.0.2.2:8000/small || true
printer curl -fsS --max-time 10 -o /dev/null http://198.51.100.2:8000/small || true
sleep 3
printer_online && die "remembered device is online with no quota"
admin -o /dev/null -d gb=1 http://127.0.0.1:9090/admin/users/5/topup
sleep 3
printer_online || die "remembered device did not reconnect by itself"
pass "a remembered device reconnects by itself"
portal -X POST http://10.20.0.1:8443/logout
sleep 3
printer_online && die "signed-out device was signed in again"
pass "signing out forgets the device"

# Logs.
export_logs() { admin "http://127.0.0.1:9090/admin/logs?format=csv&$1"; }
has() { grep -q -- "$2" <<<"$1"; }

# An earlier step stopped the agent; sign in again for fresh records.
admin -o /dev/null -d enabled=on -d log_queries=on -d range_start=10.20.0.50 -d range_end=10.20.0.60 -d lease_hours=1 \
    http://127.0.0.1:9090/admin/dhcp
admin -o /dev/null -d days=30 -d max_gb=1 -d connections=on -d syslog_sources=192.0.2.2 http://127.0.0.1:9090/admin/logs/settings
admin -o /dev/null -d gb=1 http://127.0.0.1:9090/admin/users/3/topup
client curl -fsS -o /dev/null -X POST http://10.20.0.1:8443/logout
client curl -s -o /dev/null -d username=ravi -d password=not-the-password http://10.20.0.1:8443/login
client curl -fsS -o /dev/null -d username=ravi -d password=e2e-user-password http://10.20.0.1:8443/login
sleep 4 # the log server restarts after a retention change
online || die "not online before the log checks"
# A DNS lookup from the signed-in client, and syslog from a listed and an unlisted device.
client python3 -I -c 'import socket,struct
q = struct.pack(">6H",1,256,1,0,0,0) + b"".join(bytes([len(p)])+p for p in b"lookup-check.example".split(b".")) + b"\0" + struct.pack(">2H",1,1)
socket.socket(socket.AF_INET, socket.SOCK_DGRAM).sendto(q, ("10.20.0.1", 53))'
send='import socket,sys; socket.socket(socket.AF_INET, socket.SOCK_DGRAM).sendto(sys.argv[2].encode(), (sys.argv[1], 5514))'
ip netns exec nr-inet python3 -I -c "$send" 192.0.2.1 "<134>router: link up from-listed"
client python3 -I -c "$send" 10.20.0.1 "<134>intruder: from-unlisted"
sleep 4

out=$(export_logs type=auth)
has "$out" ',auth,ravi,.*sign-in failed' || die "failed sign-in not logged"
has "$out" ',auth,ravi,.*signed in' || die "sign-in not logged"
has "$out" 'signed out: quota exhausted' || die "quota cut-off not logged"
pass "sign-ins, failures and quota cut-offs are logged"
out=$(export_logs 'type=conn&user=ravi')
has "$out" ',conn,ravi,,10.20.0.2,.*,192.0.2.2,8000,tcp' || die "connection not recorded: $out"
pass "connections are recorded against the user"
out=$(export_logs type=dns)
has "$out" ',dns,ravi,.*lookup-check.example' || die "DNS lookup not recorded: $out"
grep -q lookup-check "$WORK/agent.log" && die "a DNS lookup was written to the agent's log"
pass "DNS lookups are recorded against the user, not in the journal"
has "$(export_logs type=dhcp)" 'DHCPACK' || die "DHCP not logged"
out=$(export_logs type=syslog)
has "$out" from-listed || die "syslog from a listed device was not stored"
has "$out" from-unlisted && die "syslog from an unlisted device was stored"
pass "DHCP and syslog from listed devices are logged"
sleep 3 # new entries take a moment to become searchable
has "$(export_logs type=admin)" 'exported logs' || die "log searches are not recorded"
pass "admin actions and searches are recorded"

# Blocking kinds of website, and the short address.
ip netns exec nr-inet dnsmasq --keep-in-foreground --conf-file=/dev/null --pid-file= --no-resolv --no-hosts \
    --bind-interfaces --listen-address=192.0.2.2 --address=/#/203.0.113.7 >"$WORK/upstream.log" 2>&1 &
PIDS+=($!)
ip netns exec nr-inet python3 -I -m http.server 853 --directory "$WORK/site" >"$WORK/dot.log" 2>&1 &
PIDS+=($!)

# lookup SERVER NAME [tcp] prints the response code and the last IPv4 address.
cat >"$WORK/lookup.py" <<'PY'
import socket, struct, sys

server, name, tcp = sys.argv[1], sys.argv[2], len(sys.argv) > 3
q = struct.pack(">6H", 7, 256, 1, 0, 0, 0)
q += b"".join(bytes([len(p)]) + p.encode() for p in name.split(".")) + b"\0" + struct.pack(">2H", 1, 1)
try:
    s = socket.socket(socket.AF_INET, socket.SOCK_STREAM if tcp else socket.SOCK_DGRAM)
    s.settimeout(3)
    s.connect((server, 53))
    s.send(struct.pack(">H", len(q)) + q if tcp else q)
    r = s.recv(512)[2 if tcp else 0:]
except OSError:
    print("unanswered")
    sys.exit()
answers = struct.unpack(">H", r[6:8])[0]
print(r[3] & 15, socket.inet_ntoa(r[-4:]) if answers else "-")
PY
lookup() { client python3 -I "$WORK/lookup.py" "$@"; }
expect() { got=$(lookup "${@:3}"); [ "$got" = "$1" ] || die "$2: got '$got', wanted '$1'"; }
refused='3 -' answered='0 203.0.113.7'

admin -o /dev/null -d name=filtered -d quota_gb=1 -d period=daily -d devices=1 -d block=Gambling http://127.0.0.1:9090/admin/groups
filtered=$(sql "SELECT id FROM groups WHERE name = 'filtered'")
admin -o /dev/null -d username=gina -d password=e2e-user-password -d group="$filtered" http://127.0.0.1:9090/admin/users
client curl -fsS -o /dev/null -X POST http://10.20.0.1:8443/logout
sleep 2
expect "$answered" "a signed-out device is filtered" 10.20.0.1 bet365.com
client curl -fsS -o /dev/null -d username=gina -d password=e2e-user-password http://10.20.0.1:8443/login
sleep 3
expect "$refused" "blocked domain" 10.20.0.1 bet365.com
expect "$refused" "name under a blocked domain" 10.20.0.1 www.bet365.com
expect "$refused" "blocked domain over TCP" 10.20.0.1 bet365.com tcp
expect "$refused" "blocked domain asked of another server" 192.0.2.2 bet365.com
expect "$answered" "a domain that is not blocked" 10.20.0.1 wikipedia.org
got=$(printer python3 -I "$WORK/lookup.py" 10.20.0.1 bet365.com)
[ "$got" = "$answered" ] || die "a device outside the group is filtered: $got"
pass "a blocked kind cannot be looked up, on any server, by its group only"
client curl -s --max-time 3 -o /dev/null http://192.0.2.2:853/ && die "DNS over TLS was let through"
online || die "a filtered device has no internet"
pass "DNS over TLS is refused to a filtered device"
page=$(client curl -fsS http://10.20.0.1:8443/)
grep -q 'blocked for your group' <<<"$page" || die "the portal does not say what is blocked"
sleep 4
has "$(export_logs type=dns)" ',dns,gina,.*bet365.com' || die "a blocked lookup was not recorded"
pass "blocked lookups are recorded against the user"

stop_agent
start_agent
sleep 6
expect "$refused" "blocking after an agent restart" 10.20.0.1 bet365.com
pass "blocking survives an agent restart"

admin -o /dev/null -d action=block "http://127.0.0.1:9090/admin/groups/$filtered"
sleep 3
expect "$answered" "unblocked domain" 10.20.0.1 bet365.com
pass "removing the block takes effect while signed in"
# Shows that the refusal above was the filter's doing.
client curl -fsS --max-time 3 -o /dev/null http://192.0.2.2:853/ || die "port 853 is closed even without a block"

expect '0 10.20.0.1' "netration.lan" 10.20.0.1 netration.lan
[ "$(client curl -s --max-time 3 -o /dev/null -w '%{redirect_url}' --resolve netration.lan:80:10.20.0.1 http://netration.lan/)" = \
    http://10.20.0.1:8443/ ] || die "netration.lan does not lead a signed-in device to the portal"
pass "netration.lan opens the sign-in page"

echo "all checks passed"
