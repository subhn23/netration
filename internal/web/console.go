package web

import (
	"net/http"
	"strings"

	"netration/internal/store"
)

// passwordGiven opens the Admin Console for an administrator who has just
// entered their password, and closes anyone else's left in this browser.
func (p *Portal) passwordGiven(w http.ResponseWriter, r *http.Request, u store.User) {
	switch {
	case p.Admin == nil:
	case u.IsAdmin && u.Enabled:
		p.Admin.open(w, r, u)
	default:
		p.Admin.close(w, r)
	}
}

// resumeConsole opens the console for an administrator whose browser is still
// signed in to the page, so that no password is asked again.
func (p *Portal) resumeConsole(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := p.Admin.session(r); !ok {
			if c, err := p.client(r); err == nil {
				u, _, err := p.signedIn(w, r, c)
				if err == nil && u.IsAdmin && u.Enabled {
					p.Admin.open(w, r, u)
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

// openConsole asks for the password in a browser that has not signed in: its
// device is only online.
func (p *Portal) openConsole(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	u, c, err := p.owner(w, r)
	if err != nil || !u.IsAdmin {
		p.show(w, r, http.StatusForbidden, "")
		return
	}
	if !p.limit.allow(c.IP) || !p.limit.allow("admin:"+strings.ToLower(u.Username)) {
		p.show(w, r, http.StatusTooManyRequests, "Too many attempts. Wait a minute.")
		return
	}
	if _, err := p.Sessions.Authenticate(r.Context(), u.Username, r.PostFormValue("password")); err != nil {
		p.Admin.record(u.Username, "failed admin sign-in", c.IP)
		p.show(w, r, http.StatusForbidden, "Wrong password.")
		return
	}
	// Once is enough: this browser stays signed in.
	if err := p.signIn(w, r, u, c, true); err != nil {
		fail(w, err)
		return
	}
	p.Admin.open(w, r, u)
	http.Redirect(w, r, "/admin/", http.StatusSeeOther)
}
