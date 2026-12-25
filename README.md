<img src="internal/web/static/icon.svg" width="72" alt="">

# NetRation

A Linux gateway that makes users sign in before they reach the internet and limits data use by group. See [docs/DESIGN.md](docs/DESIGN.md).

**Status: early development. Do not deploy it on a live network yet.** The unit, end-to-end and install tests (systemd, HTTPS with a private certificate, DHCP, reboot) pass in ARM64 virtual machines running Ubuntu 24.04 (kernel 6.8) and Debian 13 (kernel 6.12). On GitHub's x86-64 and ARM64 virtual machines (Ubuntu 24.04), the unit and end-to-end tests and install setup, without the reboot check, also pass. Other distributions, real phones, access points, a publicly trusted certificate, physical hardware and load have not been tested.

## Screenshots

Taken from the local demo (`go run ./test/demo`). All data is made up.

**Admin dashboard**

<img src="docs/screenshots/dashboard.png" width="800" alt="Admin dashboard">

**Monthly usage report**

<img src="docs/screenshots/reports.png" width="800" alt="Monthly usage report">

**Website categories**

<img src="docs/screenshots/websites.png" width="800" alt="Website categories">

<p>
  <img src="docs/screenshots/portal-phone.png" width="260" alt="A user’s own page on a phone">
</p>

<sub>A user’s own page on a phone</sub>

## What exists

| Area | State |
|---|---|
| Captive portal, sign in and out, captive portal API | Built |
| Daily, weekly and monthly group quotas, top up, device limit | Built |
| Blocking and counting with nftables | Built, passes the end-to-end test |
| Admin screen: users, groups, online devices | Basic |
| Speed limits per group and per user, slow down on exhaustion | Built, passes the end-to-end test |
| DHCP and DNS managed from the admin screen | Built, passes the end-to-end test |
| Several client networks, including VLANs; NAT can be turned off | Built, passes the end-to-end test |
| Approved devices that skip sign in (printers, TVs) | Built, passes the end-to-end test |
| Individual admin accounts, full, helpdesk and viewer roles | Built |
| Live usage, reports, health, alerts, internet hours, guest vouchers | Built, not tried on a real gateway |
| Kinds of website, overall and per user | Built |
| Edit and delete users | Built |
| Encrypted backups, sent off the server with rclone | Built, not tried against real services |
| Logs: sign-ins, admin actions, DHCP, DNS, connections, syslog; search and CSV export | Built |
| Dashboard with usage graphs, built with [Sutra UI](internal/web/static/sutra) web components | Built |
| Switch monitoring | Not built |

Difference from the design so far: the admin screen is also part of the user site, behind an administrator sign-in.

## Build and test

```sh
go test ./...
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o netration ./cmd/netration
```

End-to-end test, as root on a disposable Linux VM with `nft`, `ip`, `tc`, `curl`, `python3`, `dnsmasq`, `udhcpc` and `conntrack`, and a VictoriaLogs binary:

```sh
sudo test/e2e.sh ./netration /path/to/victoria-logs
```

## Reaching the Admin Console

Administrators are ordinary users with a role. They sign in on the same page as everyone else and see an **Admin Console** button at the top. The console is reachable from the LAN only, at `/admin/` on the user site. A browser that has signed in with the password opens it without asking again, for as long as that sign-in lasts (30 days from the last visit with "Keep me signed in"). Anyone holding an administrator's unlocked device can therefore use it. A device that is only online, in a browser that has not signed in, is asked for the password once.

The first start creates the user `admin`, in a group called Administrators, with the password from `NETRATION_ADMIN_PASSWORD`. Give each person their own account on the Admins page.

For first setup, or if the LAN is down, the console also listens on the gateway itself at `127.0.0.1:9090`: run `ssh -L 9090:127.0.0.1:9090 you@gateway` and open <http://localhost:9090>.

## Install

Use a dedicated Debian or Ubuntu machine. **Do not run Docker or another firewall manager on it**: their rules also filter forwarded traffic and will block signed-in users. The agent logs a warning if it sees this.

1. Install the programs: `apt install nftables iproute2 dnsmasq-base conntrack rclone`. Put the [VictoriaLogs](https://docs.victoriametrics.com/victorialogs/) binary at `/usr/local/bin/victoria-logs`; NetRation runs it itself.
2. Copy the binary to `/usr/local/bin/netration` and create the service account: `useradd --system --no-create-home --shell /usr/sbin/nologin netration`.
3. Put the portal's certificate and key in `/etc/netration/tls/`, owned by `root:netration`, with mode 750 on the directory and 640 on the files.
4. Put `NETRATION_ADMIN_PASSWORD=...` (12 characters or more) in `/etc/netration/web.env`, readable by root only.
5. Give each LAN interface a static address, edit the interface names and portal address in `deploy/*.service`, copy them to `/etc/systemd/system/` and run `systemctl enable --now netration-agent netration-web`.

`test/install.sh` performs these steps on a disposable VM and checks the result across a reboot.

**Upgrading:** copy the new `deploy/netration-agent.service` too, keeping your interface names. Earlier copies lack `CAP_KILL`, and with them saving the DHCP settings while DHCP is running hangs.

## Several client networks

Give both services the same list of interfaces, such as `-lan lan0,lan0.20,lan1`, in `deploy/*.service`. NetRation does not create interfaces: make VLAN (802.1Q) interfaces in the operating system, so that they exist and have a static IPv4 address at boot. The agent retries until every listed interface exists, and forwards nothing until then. Then restart both services and **save the Network page**, which shows an address range for each network. Until you save, the new networks have no DHCP or DNS. Save it again after removing a network too.

Example with netplan, for VLAN 20 on `lan0`:

```yaml
network:
  version: 2
  ethernets:
    lan0: {addresses: [10.20.0.1/22]}
  vlans:
    lan0.20: {id: 20, link: lan0, addresses: [10.40.0.1/24]}
```

- Sign-in, counting, speed limits, DHCP, DNS and website blocking work on every network. A user's quota, speed limit and device limit are shared by their devices on all of them.
- **Client networks cannot reach each other**, signed in or not. There is no setting to allow it. Put shared servers and printers behind the WAN interface and list them as local networks.
- Subnets must not overlap. Devices must be on the same layer 2 network as their gateway interface; clients behind another router are not supported.
- Every network reaches the portal and `netration.lan` at the first interface's address.
- A network with its range fields left empty gets DNS but no addresses.
- A device is known by its MAC address, so one that joins two networks at once with the same address can be signed in on only one.
- List a VLAN's parent interface only if it carries clients untagged. An unlisted interface forwards nothing, but NetRation does not restrict what reaches the gateway itself on it: do not give it an address on a client network.
- With two or more networks, downloads are shaped on a virtual interface, `nr-ifb`, which needs the kernel's `ifb`, `act_mirred` and `cls_matchall` modules. One network is shaped on the LAN interface, as before.

## Without NAT

By default NetRation hides client addresses behind its WAN address. If the edge router does NAT itself, add `-nat=false` to the **agent** service. The router then needs a static route for every client network through NetRation's WAN address, and must NAT those networks; without both, clients get no internet. Devices on the WAN side still cannot open connections to clients. Restart the agent after changing this.

## Backup and restore

To back up daily, copy `deploy/netration-backup.service` and `.timer` to `/etc/systemd/system/` and run `systemctl enable --now netration-backup.timer`. The newest 14 copies are kept in `/var/lib/netration-backup`. To make one now: `systemctl start netration-backup`.

**Create a key first**, on the Backups page. The key file downloads once; keep it off the server. From then on backups are encrypted with [age](https://age-encryption.org). Until then they are plain copies, kept on this machine only. Plain copies made earlier stay until they are pruned.

### Sending backups elsewhere

Install [rclone](https://rclone.org) on the gateway (`apt install rclone`). Set up the service with `rclone config` on your own computer and paste the result of `rclone config show NAME` on the Backups page. SSH (SFTP), Google Drive, Dropbox, OneDrive, S3, WebDAV and SMB are accepted. The daily backup is sent to each, the newest 30 are kept there, and failures show on the dashboard.

The Backups page can also download an encrypted backup, or share it from a phone to WhatsApp, Bluetooth or another app. These two cannot be automatic.

### Restoring

```sh
systemctl stop netration-web
netration restore -key netration-backup-key.txt netration-YYYYMMDD-HHMMSS.age
systemctl start netration-web
```

Delete the key file from the server afterwards. Everyone has to sign in again, and anything changed since the backup is lost. The replaced database is kept as `netration.db.before-restore` until the next restore. Backups do not include logs, the certificate, `/etc/netration/web.env` or your edits to the service files. On a new machine, also open the Network page and save the DHCP settings.

## Editing and deleting users

Click a user to rename them, move them to another group or delete them. Deleting removes the account, its devices and its usage history; log entries are kept under the old username. Block the user instead if it is temporary.

## Editing and deleting groups

On the Groups page you can rename a group and change how often its quotas reset. A new reset period may restart the usage counted against its users. A group can be deleted only when it has no users.

## DHCP

The agent runs `dnsmasq` itself, so install only the program, not the distribution's service: `apt install dnsmasq-base`. Give each LAN interface a static address, then set the address ranges on the admin screen's Network page.

## Screens without Linux

`go run ./test/demo` shows the real screens with made-up data and a pretend firewall (needs `victoria-logs` installed). Sign-ins are in `test/demo/CREDENTIALS.md`.

The admin screens use the Sutra UI web components, copied into the binary. Refresh the copy with `tool/vendor-sutra.sh`.

## Local network and internet limits

List your local networks on the Network page. Each group then has a separate quota and speed for the local network and for the internet, and can limit how many of a user's devices get internet while all of them keep local access. When the internet quota runs out, the local network keeps working.

Only traffic that passes through this server is counted. A server on the same switch or Wi-Fi network as the user is reached directly and is neither counted nor limited. Put local servers on a different network, such as behind the edge router.

## Admin roles

On the Admins page each administrator is **Full** (everything), **Helpdesk** (adds and helps ordinary users and makes vouchers) or **Viewer** (only looks). The last two see no websites, logs, backups or alert settings, and cannot change an administrator's account.

## Other admin screens

- **Live:** each online device's speed since the last reading.
- **Reports:** data used in a month by user and group, with CSV download. Kept as long as logs are.
- **Health:** internet link (tried every minute against 1.1.1.1 and 8.8.8.8), services, disk space and backups.
- **Alerts:** dashboard warnings by Telegram or email, without user names.
- **Vouchers:** temporary accounts that stop working after a set time.
- **Users:** search, filter by group and add up to 200 at a time from `username,password,group` lines. Each user's page has a timeline.

## Internet hours

A group can be limited to certain days and times on the Groups page. Outside them its users have no internet; the local network still works.

## Websites

The Websites page shows which kinds of website signed-in users looked up, for everyone and for each user, with the top domains. It needs **Log DNS lookups** on the Network page, and counts from when that is turned on.

- Counts are DNS lookups, not visits, time or data. Only the domain is kept, not the pages.
- A device using its own encrypted DNS or a VPN does not show.
- Only well-known sites have a built-in category. Tick several domains and give them a group name, or edit the rules as text. Groups apply to past lookups too.
- While lookups are recorded, the sign-in page tells users. Opening one user's list is logged.
- Totals are kept as long as logs are, and are part of database backups.

## Blocking kinds of website

On **Groups**, tick the kinds of website a group may not look up. The domains are those NetRation already recognises for the Websites page, plus your own categories there.

Each distinct block list (at most 8) gets its own DNS-only dnsmasq on port 5301 and up, and the firewall sends the DNS requests of that group's signed-in devices to it, whichever DNS server the device asked. DNS over TLS (port 853) is refused for them. A VPN, DNS over HTTPS, or an address typed in directly gets round the block, and only listed domains are blocked. A device may keep an earlier answer for a few minutes. If a blocking server cannot start, the sites are **not** blocked, and the Health page says why.

## A short address

While NetRation serves DNS, `http://netration.lan` opens the sign-in page from the client network. Type the `http://` in full, or some browsers search for it instead. Devices using their own DNS server cannot resolve it.

## Warnings to users

Give a user an email address on their page and they are warned at 80% and 95% of a quota, and when it runs out, once each per period. This uses the mail server on the Alerts page.

## Speed limit for one user

Click a user and set **Internet speed limit**. It applies to internet traffic only, is shared by all of that user's devices, and takes effect within a few seconds. The group's limit still applies: the lower of the two wins, so this cannot make a user faster than their group.

## Devices

A device can be given a name, by its owner or by an administrator.

Click a user to see the devices that have used the account: name, operating system, type, MAC and IP address, and when they were seen. Admins can block or unblock any of them. Users get the same list on their own page after signing in, and can block their own devices; only an admin can lift an admin's block.

The operating system and type come from the browser's own description, so a device that never signed in through a browser (a printer approved by MAC) shows only its DHCP name. Blocking is by MAC address: a phone that changes its private address, or anyone who copies another MAC, appears as a new device. Block the user if the password is known to someone else.

## Staying signed in, and passwords

"Keep me signed in on this device" (ticked by default) lets a device reconnect by itself and stops the idle sign-out while it holds a DHCP lease from NetRation, so it needs NetRation to serve DHCP. It is forgotten after 30 days unused, on sign out, admin disconnect, block or password change. Anyone who copies a remembered device's MAC address gets the same access.

Users change their password on their own page; admins reset it on the user's page. Both sign out the user's other devices.

A new password needs 8 characters, or 12 for an administrator. Common words and patterns (also dressed up, such as `P@ssw0rd2024`), too few different characters, short all-digit passwords and ones built on the username are refused. No mix of capitals or symbols is required, and passwords are not sent to any outside service. Passwords set earlier are not rechecked.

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
