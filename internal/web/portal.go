package web

import (
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"netration/internal/firewall"
	"netration/internal/logs"
	"netration/internal/session"
	"netration/internal/store"
)

// portalPage is the one page users see: the sign-in form, and after it their
// balance, usage over time, devices and password.
type portalPage struct {
	RecordsSites bool // the user is told that lookups are recorded
	Title        string
	Brand        Brand
	Error        string
	Done         string
	Online       bool // this device
	// Console shows the Admin Console button; AskConsole its password form.
	Console, AskConsole bool
	// SignedIn means the visitor may manage the account: this device is
	// online as the user, or this browser is signed in.
	SignedIn bool
	Status   session.Status

	Remembered   bool // this device signs in by itself
	InternetHere bool
	InternetOn   []string // the user's other devices that have internet

	usageGraph // this user's own traffic

	List deviceList
}

// Account reports whether there is an account to show.
func (p portalPage) Account() bool { return p.Online || p.SignedIn }

// Meter is the share of a quota used, in percent.
func (p portalPage) Meter(used, total uint64) float64 {
	if total == 0 {
		return 0
	}
	return min(100, 100*float64(used)/float64(total))
}

func (p *Portal) show(w http.ResponseWriter, r *http.Request, code int, message string) {
	ctx := r.Context()
	page := portalPage{Title: "Sign in", Brand: loadBrand(ctx, p.Sessions.Store), Error: message,
		RecordsSites: recordsSites(ctx, p.Sessions.Store)}
	if r.Method == http.MethodGet && r.URL.Query().Get("changed") != "" {
		page.Done = "Your password is changed. Your other devices have been signed out."
	}
	c, err := p.client(r)
	if err != nil {
		slog.Warn("unknown client", "addr", r.RemoteAddr, "err", err)
		page.Error = "Your device was not recognised. Reconnect to the Wi-Fi and try again."
		render(w, http.StatusForbidden, "portal.html", page)
		return
	}
	s, online, err := p.Sessions.SessionFor(ctx, c)
	if err != nil {
		fail(w, err)
		return
	}
	owner, _, err := p.owner(w, r)
	switch {
	case err == nil:
		page.SignedIn = true
	case errors.Is(err, errNotSignedIn):
	case errors.Is(err, session.ErrDisabled), errors.Is(err, session.ErrDeviceBlocked):
		page.Error, code = err.Error(), http.StatusForbidden
	default:
		fail(w, err)
		return
	}
	u := owner
	if online {
		if u, err = p.Sessions.Store.UserByID(ctx, s.UserID); err != nil {
			fail(w, err)
			return
		}
		page.Online = true
		if err := p.fillOnline(r, &page, s, u, c); err != nil {
			fail(w, err)
			return
		}
	}
	// The button is offered to administrators only.
	page.Console = p.Admin != nil && page.SignedIn && u.IsAdmin
	page.AskConsole = page.Console && r.URL.Query().Get("console") != ""
	if page.Account() {
		page.Title = "My account"
		if err := p.fillAccount(r, &page, u, c); err != nil {
			fail(w, err)
			return
		}
	}
	render(w, code, "portal.html", page)
}

func (p *Portal) fillOnline(r *http.Request, page *portalPage, s store.Session, u store.User, c firewall.Client) error {
	ctx := r.Context()
	if err := p.Sessions.Store.SetDeviceAgent(ctx, u.ID, c.MAC, r.UserAgent()); err != nil {
		return err
	}
	remembered, err := p.Sessions.Store.Remembered(ctx, time.Now().Add(-session.RememberFor))
	if err != nil {
		return err
	}
	page.Remembered = remembered[c.MAC] == u.ID
	status, err := p.Sessions.Status(ctx, u)
	if err != nil {
		return err
	}
	page.InternetHere, err = p.Sessions.HasInternet(ctx, s.ID, status)
	return err
}

func (p *Portal) fillAccount(r *http.Request, page *portalPage, u store.User, c firewall.Client) error {
	ctx := r.Context()
	var err error
	if page.Status, err = p.Sessions.Status(ctx, u); err != nil {
		return err
	}

	page.usageGraph, err = graphOf(ctx, p.Sessions, u.ID, page.Status.HasLocal, "/", r.URL.Query(), 680)
	if err != nil {
		return err
	}

	// Which of the user's devices are using the internet allowance.
	devices, err := devicesOf(ctx, p.Sessions, u.ID, c.MAC)
	if err != nil {
		return err
	}
	for _, d := range devices {
		if d.Access == accessFull && !d.ThisDevice {
			page.InternetOn = append(page.InternetOn, d.Name())
		}
	}
	slices.Sort(page.InternetOn)
	if page.SignedIn {
		page.List = deviceList{Devices: devices, Action: "/devices", ForUser: true}
	}
	return nil
}

func (p *Portal) login(w http.ResponseWriter, r *http.Request) {
	c, err := p.client(r)
	if err != nil {
		p.show(w, r, http.StatusForbidden, "")
		return
	}
	if !p.limit.allow(c.IP) {
		p.show(w, r, http.StatusTooManyRequests, "Too many attempts. Wait a minute.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	username := r.PostFormValue("username")
	err = p.Sessions.Login(r.Context(), username, r.PostFormValue("password"), c)
	// These outcomes all mean the password was right, so the user may see and
	// manage the account, including when this device cannot go online.
	if err == nil || errors.Is(err, session.ErrDeviceLimit) || errors.Is(err, session.ErrExhausted) || errors.Is(err, session.ErrClosed) {
		u, lookupErr := p.Sessions.Store.UserByName(r.Context(), username)
		if lookupErr != nil {
			fail(w, lookupErr)
			return
		}
		if signInErr := p.signIn(w, r, u, c, r.PostFormValue("remember") != ""); signInErr != nil {
			fail(w, signInErr)
			return
		}
		p.passwordGiven(w, r, u)
		p.connected(w, r, u, c, err)
		return
	}
	p.refused(w, r, username, c, err)
}

// connect puts this device online for a user already signed in to the page.
func (p *Portal) connect(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	c, err := p.client(r)
	if err != nil {
		p.show(w, r, http.StatusForbidden, "")
		return
	}
	u, _, err := p.signedIn(w, r, c)
	if err != nil {
		p.show(w, r, http.StatusForbidden, "")
		return
	}
	if r.PostFormValue("remember") != "" {
		if err := p.signIn(w, r, u, c, true); err != nil {
			fail(w, err)
			return
		}
	}
	p.connected(w, r, u, c, p.Sessions.Connect(r.Context(), u.ID, c))
}

// connected finishes an attempt to go online by a user who may manage the account.
func (p *Portal) connected(w http.ResponseWriter, r *http.Request, u store.User, c firewall.Client, err error) {
	if err != nil {
		p.refused(w, r, u.Username, c, err)
		return
	}
	if err := p.Sessions.Store.SetDeviceAgent(r.Context(), u.ID, c.MAC, r.UserAgent()); err != nil {
		fail(w, err)
		return
	}
	if r.PostFormValue("remember") != "" {
		if err := p.Sessions.Remember(r.Context(), u.ID, c.MAC); err != nil {
			fail(w, err)
			return
		}
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// refused explains why a device did not go online.
func (p *Portal) refused(w http.ResponseWriter, r *http.Request, username string, c firewall.Client, err error) {
	if p.Record != nil {
		p.Record(logs.Entry{Type: logs.Auth, Message: "sign-in failed: " + err.Error(),
			User: clip(username), IP: c.IP, MAC: c.MAC})
	}
	message := err.Error()
	switch {
	case errors.Is(err, session.ErrDeviceLimit):
		message += ". Sign one of them out below, then connect this device"
	case errors.Is(err, session.ErrExhausted):
		if u, lookupErr := p.Sessions.Store.UserByName(r.Context(), username); lookupErr == nil {
			if st, lookupErr := p.Sessions.Status(r.Context(), u); lookupErr == nil {
				message += ". It starts again on " + st.Resets.Format("Monday 2 January")
			}
		}
	case errors.Is(err, session.ErrCredentials), errors.Is(err, session.ErrDisabled), errors.Is(err, session.ErrDeviceBlocked),
		errors.Is(err, session.ErrClosed):
	default:
		fail(w, err)
		return
	}
	p.show(w, r, http.StatusForbidden, strings.TrimSpace(message))
}

// logout takes this device offline and forgets the sign-in to this page.
func (p *Portal) logout(w http.ResponseWriter, r *http.Request) {
	c, err := p.client(r)
	if err == nil {
		s, ok, lookupErr := p.Sessions.SessionFor(r.Context(), c)
		if err = lookupErr; err == nil && ok {
			err = p.Sessions.End(r.Context(), s.ID, "logout")
		}
	}
	if err != nil {
		fail(w, err)
		return
	}
	if err := p.endLogin(r); err != nil {
		fail(w, err)
		return
	}
	setUserCookie(w, r, "", -1)
	if p.Admin != nil {
		p.Admin.close(w, r)
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}
