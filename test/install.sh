#!/usr/bin/env bash
# Install test: installs NetRation with the real systemd units and HTTPS, then
# checks it before and after a reboot. It CHANGES THE SYSTEM, so run it only on
# a disposable VM:
#
#   sudo NETRATION_DISPOSABLE=1 test/install.sh setup /path/to/netration /path/to/victoria-logs
#   (reboot)
#   sudo NETRATION_DISPOSABLE=1 test/install.sh verify
#
# Needs: ip, nft, tc, curl, python3, openssl, dnsmasq, udhcpc, conntrack, systemd.
set -euo pipefail

[ "${NETRATION_DISPOSABLE:-}" = 1 ] || { echo "set NETRATION_DISPOSABLE=1 on a throwaway VM" >&2; exit 1; }
[ "$(id -u)" = 0 ] || { echo "run as root" >&2; exit 1; }
REPO=$(cd "$(dirname "$0")/.." && pwd)
T=/var/lib/nr-test
PASSWORD=install-test-password

pass() { echo "ok   $1"; }
die() {
    echo "FAIL $1" >&2
    journalctl -u netration-agent -u netration-web -u nr-testnet -n 30 --no-pager >&2
    exit 1
}
client() { ip netns exec nr-client "$@"; }
admin() { curl -fsS -b "$T/cookies" -c "$T/cookies" "$@"; }
admin_login() { admin -o /dev/null -d username=admin -d password=$PASSWORD http://127.0.0.1:9090/login; }
portal() { client curl -fsS --max-time 5 --cacert "$T/ca.pem" "$@"; }
online() { client curl -fsS --max-time 3 -o /dev/null http://192.0.2.2:8000/ 2>/dev/null; }
wait_for() { for _ in $(seq 60); do "$@" >/dev/null 2>&1 && return 0; sleep 0.5; done; return 1; }
lease() {
    rm -f "$T/lease"
    client udhcpc -i eth0 -n -q -f -t 5 -T 1 -O 114 -s "$T/udhcpc.sh" >"$T/udhcpc.log" 2>&1
}

logged() {
    out=$(admin "http://127.0.0.1:9090/admin/logs?format=csv&$1") && grep -q -- "$2" <<<"$out"
}

setup() {
    BIN=$(realpath "${1:?usage: install.sh setup /path/to/netration /path/to/victoria-logs}")
    LOGSERVER=$(realpath "${2:?usage: install.sh setup /path/to/netration /path/to/victoria-logs}")
    mkdir -p "$T" /etc/netration/tls /etc/netns/nr-client

    # A fake client and internet, recreated at every boot before NetRation.
    cat >"$T/testnet.sh" <<'SH'
#!/bin/sh
set -e
ip netns add nr-client
ip netns add nr-inet
ip link add lan0 type veth peer name eth0 netns nr-client
ip link add wan0 type veth peer name eth0 netns nr-inet
ip -n nr-client link set eth0 address 02:00:00:00:00:02
ip addr add 10.20.0.1/22 dev lan0
ip addr add 192.0.2.1/24 dev wan0
ip link set lan0 up
ip link set wan0 up
ip -n nr-client link set lo up
ip -n nr-client link set eth0 up
ip -n nr-inet link set eth0 up
ip -n nr-inet addr add 192.0.2.2/24 dev eth0
SH
    cat >"$T/udhcpc.sh" <<SH
#!/bin/sh
[ "\$1" = bound ] || exit 0
ip addr replace "\$ip/\$mask" dev "\$interface"
ip route replace default via "\$router"
printf '%s\n%s\n%s\n' "\$ip" "\$dns" "\$opt114" >$T/lease
SH
    chmod +x "$T/testnet.sh" "$T/udhcpc.sh"
    echo "nameserver 10.20.0.1" >/etc/netns/nr-client/resolv.conf
    # Where systemd-resolved is in nsswitch.conf it answers for the host, not this client.
    echo "hosts: files dns" >/etc/netns/nr-client/nsswitch.conf

    cat >/etc/systemd/system/nr-testnet.service <<UNIT
[Unit]
Description=NetRation install-test network
Before=netration-agent.service
[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=$T/testnet.sh
[Install]
WantedBy=multi-user.target
UNIT
    cat >/etc/systemd/system/nr-testweb.service <<UNIT
[Unit]
Description=NetRation install-test web server
After=nr-testnet.service
Requires=nr-testnet.service
[Service]
ExecStart=/usr/sbin/ip netns exec nr-inet /usr/bin/python3 -I -m http.server 8000 --directory /usr/share/doc
[Install]
WantedBy=multi-user.target
UNIT

    # A private certificate authority standing in for a public one.
    openssl req -x509 -newkey rsa:2048 -nodes -days 2 -subj "/CN=nr-test-ca" \
        -keyout "$T/ca.key" -out "$T/ca.pem" 2>/dev/null
    openssl req -newkey rsa:2048 -nodes -subj "/CN=portal.example.org" \
        -keyout /etc/netration/tls/privkey.pem -out "$T/portal.csr" 2>/dev/null
    openssl x509 -req -in "$T/portal.csr" -CA "$T/ca.pem" -CAkey "$T/ca.key" -CAcreateserial -days 2 \
        -extfile <(echo "subjectAltName=DNS:portal.example.org") -out /etc/netration/tls/fullchain.pem 2>/dev/null

    # The installation itself, as the README describes it.
    install -m 755 "$BIN" /usr/local/bin/netration
    install -m 755 "$LOGSERVER" /usr/local/bin/victoria-logs
    id netration >/dev/null 2>&1 || useradd --system --no-create-home --shell /usr/sbin/nologin netration
    chgrp -R netration /etc/netration/tls
    chmod 750 /etc/netration/tls
    chmod 640 /etc/netration/tls/*.pem
    (umask 077; echo "NETRATION_ADMIN_PASSWORD=$PASSWORD" >/etc/netration/web.env)
    install -m 644 "$REPO"/deploy/netration-*.service /etc/systemd/system/
    systemctl daemon-reload
    systemctl enable --now nr-testnet nr-testweb netration-agent netration-web 2>/dev/null

    wait_for admin http://127.0.0.1:9090/login || die "the admin screen did not come up"
    admin_login
    pass "services installed and started"

    admin -o /dev/null -d enabled=on -d range_start=10.20.0.10 -d range_end=10.20.0.200 -d lease_hours=8 \
        http://127.0.0.1:9090/admin/dhcp || die "DHCP could not be configured under systemd"
    # Saving again has to stop the running dnsmasq, which is another user's.
    admin -o /dev/null -d enabled=on -d range_start=10.20.0.10 -d range_end=10.20.0.200 -d lease_hours=8 \
        http://127.0.0.1:9090/admin/dhcp || die "DHCP settings could not be changed under systemd"
    admin -o /dev/null -d name=staff -d quota_gb=1 -d period=monthly -d devices=2 -d down_mbps=20 \
        http://127.0.0.1:9090/admin/groups
    admin -o /dev/null -d username=asha -d password=install-user-password -d group=2 http://127.0.0.1:9090/admin/users

    lease || die "no DHCP lease"
    [ "$(sed -n 2p "$T/lease")" = 10.20.0.1 ] || die "the gateway was not given as DNS server"
    # udhcpc shows options it does not know as hexadecimal.
    api=$(sed -n 3p "$T/lease" | python3 -I -c 'import sys; print(bytes.fromhex(sys.stdin.read().strip()).decode())')
    [ "$api" = https://portal.example.org:8443/api/captive ] || die "DHCP option 114 was '$api'"
    pass "DHCP gives an address, DNS and the captive portal API"

    portal "$api" | grep -q '"captive":true' || die "captive API did not report captive"
    pass "portal is reachable by name over HTTPS"
    online && die "online before signing in"
    portal -o /dev/null -d username=asha -d password=install-user-password https://portal.example.org:8443/login
    online || die "not online after signing in"
    portal "$api" | grep -q '"captive":false' || die "captive API still reports captive"
    pass "sign in over HTTPS puts the device online"

    [ "$(stat -c '%U' /var/lib/netration)" = netration ] || die "database directory has the wrong owner"
    ps -o user= -p "$(systemctl show -p MainPID --value netration-web)" | grep -qx netration || die "web process is not unprivileged"
    pass "web process runs unprivileged"
    wait_for logged 'type=auth' 'signed in' || die "the sign-in is not in the logs"
    wait_for logged 'type=conn' 'asha,,10.20.0' || die "no connection record under systemd"
    pass "logs are stored and searchable under systemd"
    cat /proc/sys/kernel/random/boot_id >"$T/boot_id"
    echo "setup complete: now reboot, then run verify"
}

verify() {
    [ "$(cat "$T/boot_id")" != "$(cat /proc/sys/kernel/random/boot_id)" ] || die "the machine has not rebooted"
    for unit in netration-agent netration-web; do
        wait_for systemctl is-active --quiet "$unit" || die "$unit did not start at boot"
    done
    wait_for admin http://127.0.0.1:9090/login || die "the admin screen did not come back"
    admin_login
    pass "services start at boot"
    wait_for nft list table inet netration || die "firewall rules are missing"
    wait_for pgrep -f '[d]nsmasq --keep-in-foreground' || die "DHCP did not start at boot"
    lease || die "no DHCP lease after reboot"
    pass "firewall and DHCP are back"
    wait_for online || die "the signed-in device was not restored"
    nft list map inet netration mark_down | grep -q 10.20.0 || die "the speed limit was not restored"
    pass "session and speed limit survive the reboot"
    page=$(admin http://127.0.0.1:9090/admin/users) && grep -q asha <<<"$page" || die "users were lost"
    wait_for logged 'type=auth' 'signed in' || die "logs were lost in the reboot"
    pass "logs survive the reboot"
    portal -o /dev/null -X POST https://portal.example.org:8443/logout
    online && die "online after signing out"
    pass "sign out still works"
    echo "all install checks passed"
}

case "${1:-}" in
    setup) setup "${2:-}" "${3:-}" ;;
    verify) verify ;;
    *) echo "usage: install.sh setup /path/to/netration /path/to/victoria-logs | verify" >&2; exit 2 ;;
esac
