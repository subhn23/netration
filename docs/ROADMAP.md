# NetRation roadmap

Proposed features, as of 2026-12-24. Effort is a rough estimate.

## More visibility

| Feature | What it gives | Effort | Status |
|---|---|---|---|
| Live usage | Who is using the bandwidth now, and how fast | Small | Built, not yet tried on a real gateway |
| Reports | Monthly data use by user and group, as CSV | Small | Built, not yet tried on a real gateway |
| User timeline | Sign-ins, disconnects and cut-offs on each user's page | Small | Built, not yet tried on a real gateway |
| System health | Internet link, disk space, log size, last backup | Medium | Built, not yet tried on a real gateway |
| Website trends and alerts | Change over time, and a flag for chosen kinds | Medium | Built, not yet tried on a real gateway |
| Alerts to your phone | Dashboard warnings by email or Telegram | Medium | Built, not yet tried on a real gateway |

## More control

| Feature | What it gives | Effort | Status |
|---|---|---|---|
| Block by category | Stops lookups for a kind of website, per group. Encrypted DNS or a VPN can get around it | Large | Built, not yet tried on a real gateway |
| Time schedules | Internet hours per group | Medium | Built, not yet tried on a real gateway |
| Read-only and limited admins | Day-to-day work without seeing browsing history | Medium | Built, not yet tried on a real gateway |
| Guest vouchers | Temporary accounts that expire by themselves | Medium | Built, not yet tried on a real gateway |
| Bulk add and search | CSV upload and a user filter | Small | Built, not yet tried on a real gateway |

## Before real use

- Look at every new screen in a browser and on a phone.
- Run `test/e2e.sh` and `test/install.sh` on Linux.
- Try each backup destination and alert channel against the real service.
