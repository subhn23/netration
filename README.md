<img src="internal/web/static/icon.svg" width="72" alt="">

# NetRation

A Linux gateway that makes users sign in before they reach the internet and limits data use by group. See [docs/DESIGN.md](docs/DESIGN.md).

**Status: early development. Do not deploy it on a live network yet.** The unit, end-to-end and install tests (systemd, HTTPS with a private certificate, DHCP, reboot) pass in an Ubuntu VM on ARM64 with kernel 6.8. Real phones, access points, a publicly trusted certificate, x86 hardware and load have not been tested.

## What exists

| Area | State |
|---|---|
| Captive portal, sign in and out, captive portal API | Built |
| Daily, weekly and monthly group quotas, top up, device limit | Built |
| Blocking and counting with nftables | Built, passes the end-to-end test |
| Admin screen: users, groups, online devices | Basic |
| Speed limits per group, slow down on exhaustion | Built, passes the end-to-end test |
| DHCP and DNS managed from the admin screen | Built, passes the end-to-end test |
| Approved devices that skip sign in (printers, TVs) | Built, passes the end-to-end test |
| Individual admin accounts | Built |
| Logs: sign-ins, admin actions, DHCP, DNS, connections, syslog; search and CSV export | Built |
| Dashboard with usage graphs, built with [Sutra UI](internal/web/static/sutra) web components | Built |
| Switch monitoring | Not built |

Difference from the design so far: the admin screen is also part of the user site, behind an administrator sign-in.

## Build and test

```sh
go test ./...
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o netration ./cmd/netration
```

End-to-end test, as root on a disposable Linux VM with `nft`, `tc`, `curl`, `python3`, `dnsmasq`, `udhcpc` and `conntrack`, and a VictoriaLogs binary:

```sh
sudo test/e2e.sh ./netration /path/to/victoria-logs
```

## Reaching the Admin Console

Administrators are ordinary users with a role. They sign in on the same page as everyone else and see an **Admin Console** button at the top. The console is reachable from the LAN only, at `/admin/` on the user site. A browser that has signed in with the password opens it without asking again, for as long as that sign-in lasts (30 days from the last visit with "Keep me signed in"). Anyone holding an administrator's unlocked device can therefore use it. A device that is only online, in a browser that has not signed in, is asked for the password once.

The first start creates the user `admin`, in a group called Administrators, with the password from `NETRATION_ADMIN_PASSWORD`. Give each person their own account on the Admins page.

For first setup, or if the LAN is down, the console also listens on the gateway itself at `127.0.0.1:9090`: run `ssh -L 9090:127.0.0.1:9090 you@gateway` and open <http://localhost:9090>.

## Install

Use a dedicated Debian or Ubuntu machine. **Do not run Docker or another firewall manager on it**: their rules also filter forwarded traffic and will block signed-in users. The agent logs a warning if it sees this.

1. Install the programs: `apt install nftables iproute2 dnsmasq-base conntrack`. Put the [VictoriaLogs](https://docs.victoriametrics.com/victorialogs/) binary at `/usr/local/bin/victoria-logs`; NetRation runs it itself.
2. Copy the binary to `/usr/local/bin/netration` and create the service account: `useradd --system --no-create-home --shell /usr/sbin/nologin netration`.
3. Put the portal's certificate and key in `/etc/netration/tls/`, owned by `root:netration`, with mode 750 on the directory and 640 on the files.
4. Put `NETRATION_ADMIN_PASSWORD=...` (12 characters or more) in `/etc/netration/web.env`, readable by root only.
5. Give the LAN interface a static address, edit the interface names and portal address in `deploy/*.service`, copy them to `/etc/systemd/system/` and run `systemctl enable --now netration-agent netration-web`.

`test/install.sh` performs these steps on a disposable VM and checks the result across a reboot.

## DHCP

The agent runs `dnsmasq` itself, so install only the program, not the distribution's service: `apt install dnsmasq-base`. Give the LAN interface a static address, then set the address range on the admin screen's Network page.

## Screens without Linux

`go run ./test/demo` shows the real screens with made-up data and a pretend firewall (needs `victoria-logs` installed). Sign-ins are in `test/demo/CREDENTIALS.md`.

The admin screens use the Sutra UI web components, copied into the binary. Refresh the copy with `tool/vendor-sutra.sh`.

## Local network and internet limits

List your local networks on the Network page. Each group then has a separate quota and speed for the local network and for the internet, and can limit how many of a user's devices get internet while all of them keep local access. When the internet quota runs out, the local network keeps working.

Only traffic that passes through this server is counted. A server on the same switch or Wi-Fi network as the user is reached directly and is neither counted nor limited. Put local servers on a different network, such as behind the edge router.

## Devices

Click a user to see the devices that have used the account: name, operating system, type, MAC and IP address, and when they were seen. Admins can block or unblock any of them. Users get the same list on their own page after signing in, and can block their own devices; only an admin can lift an admin's block.

The operating system and type come from the browser's own description, so a device that never signed in through a browser (a printer approved by MAC) shows only its DHCP name. Blocking is by MAC address: a phone that changes its private address, or anyone who copies another MAC, appears as a new device. Block the user if the password is known to someone else.

## Staying signed in, and passwords

"Keep me signed in on this device" (ticked by default) lets a device reconnect by itself and stops the idle sign-out while it holds a DHCP lease from NetRation, so it needs NetRation to serve DHCP. It is forgotten after 30 days unused, on sign out, admin disconnect, block or password change. Anyone who copies a remembered device's MAC address gets the same access.

Users change their password on their own page; admins reset it on the user's page. Both sign out the user's other devices.

## The user's page

After signing in, users see one page: their balance and reset date, a graph of their own data use (24 hours, 7 days or 30 days; internet or local), their devices and a password change. It works without JavaScript. A device that is online as a user sees all of this without typing a password, so someone who copies that device's MAC and IP addresses sees it too and can block its devices. Changing the password still needs the current one, and the Admin Console still needs the password.

With "Keep me signed in" ticked, the browser also stays signed in to the user's page for 30 days from its last visit, across restarts. The token is replaced as it is used, and only its hash is stored; a replaced token that comes back ends the sign-in. Signing out, an admin disconnect, a block or a password change ends it.

## Light and dark

Every screen follows the device's theme by default. The **Auto / Light / Dark** switch overrides it in that browser. Without JavaScript the switch is hidden and the device's theme applies.

## Branding

Admins set the name, logo (PNG or JPEG, up to 200 kB), accent colour, welcome message, notice and help contact on the Branding page. These apply to the admin screens and the user sign-in page. Text colours are adjusted so that any accent stays readable.

## Logs

The Logs page searches sign-ins, admin actions, DHCP, DNS lookups (off by default), connections and device syslog. Entries are deleted after the retention period (180 days unless changed) or when the size limit is reached. Check what your organisation is legally required to keep.

- Connection records hold the address and port reached, not page contents.
- Syslog is accepted only from the addresses listed on the Logs page, on UDP port 5514. UDP senders can be forged.
- Searching and downloading logs is itself logged.
- The log database has no authentication and listens on the server itself only.

## License

NetRation is licensed under the [Apache License 2.0](LICENSE). It bundles [Sutra UI](internal/web/static/sutra/LICENSE) (MIT) and the [IBM Plex fonts](internal/web/static/sutra/fonts/OFL-IBMPlex.txt) (SIL Open Font License).
