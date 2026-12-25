# NetRation to-do

## Done on 2026-12-24: user experience

- [x] **Remember my device** so a known device reconnects without signing in again
  - [x] Choice on the sign-in page, forgotten after 30 days unused
  - [x] Forgotten on sign out, admin disconnect, block and password change
  - [x] An idle remembered device gives up its device and internet place to one in use
- [x] **Passwords**
  - [x] Users change their own password
  - [x] Admins reset a user's password
- [x] **Clear status page**
  - [x] Date the quota resets
  - [x] Warning from 80% of a quota
  - [x] Confirmation before blocking a device
  - [x] Sign out another of your devices

- [x] One page after signing in: balance, usage graph over time, devices and password
- [x] Say which device is using the internet allowance

## Next: admin

- [x] Add users in bulk from a CSV file
- [x] Search and filter the user list
- [x] Block websites by category
- [x] Edit a user: rename, change group, delete
- [x] Speed limit for one user
- [x] Back up and restore the database
- [x] Encrypt backups and copy them off the server
- [ ] Try each backup destination against the real service
- [x] Delete or rename a group, change its reset period

## Later

- [x] Let users rename devices; friendlier device names
- [x] Email users before they are cut off
- [x] A memorable address for the sign-in page (http://netration.lan)
- [x] Restyle messages so they start with capitals everywhere

## Before real use

- [ ] Try one Android phone and one iPhone through the EAP500 (pop-up sign-in window, cookies)
- [ ] Public HTTPS certificate for the sign-in page
- [ ] Put local servers behind a different network so their traffic can be counted
- [x] Try website blocking and http://netration.lan on Linux (`test/e2e.sh`, in a VM)
- [x] Rerun `test/install.sh` (passes in an Ubuntu VM, 2026-12-25, after updating its admin URLs)
- [ ] Test on the real hardware (ER7206, TL-SG1024DE, EAP500), on x86 and under load
- [ ] Check how fast logs fill the disk
- [x] Put the project under git
- [ ] Check the NetRation name against trademark registers
- [ ] Decide whether to charge speed-limited users for packets the limiter drops (about 6% extra on a 3 MB download at 8 Mbps)
