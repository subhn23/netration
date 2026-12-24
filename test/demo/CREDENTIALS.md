# Demo sign-ins

These work only in the local demo (`go run ./test/demo`). Never use them on a real gateway.

| Screen | Address | Username | Password |
|---|---|---|---|
| Sign-in page (admin sees the Admin Console button) | http://127.0.0.1:8543 | admin | `demo-password-only` |
| User login page | http://127.0.0.1:8543 | asha | `demo-password-only` |
| User login page | http://127.0.0.1:8543 | ravi | `demo-password-only` |
| User login page | http://127.0.0.1:8543 | guest1 | `demo-password-only` |
| User login page | http://127.0.0.1:8543 | printers | `demo-password-only` |

A real installation has no built-in password: you choose the first admin password in `NETRATION_ADMIN_PASSWORD`, and create users on the Users page. The server-only console address, http://127.0.0.1:9190 here, also accepts the admin sign-in.

`guest1` starts out blocked: signing in with it on the user page shows what a blocked person sees. Unblock it on the admin Users page.
