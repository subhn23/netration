package web

import (
	"context"
	"errors"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"netration/internal/auth"
	"netration/internal/firewall"
	"netration/internal/logs"
	"netration/internal/session"
	"netration/internal/store"
)

// deviceView is one row of the device list that admins and users share.
type deviceView struct {
	store.UserDevice
	deviceInfo
	IP         string // while online
	Online     bool
	ThisDevice bool
	PrivateMAC bool   // a randomised address, which may change
	Access     string // what an online device can reach
}

const (
	accessFull  = "Internet"
	accessLocal = "No internet"
)

// Kind picks the device's icon and colour.
func (d deviceView) Kind() string {
	switch d.Type {
	case "Phone":
		return "phone"
	case "Tablet":
		return "tablet"
	case "Computer":
		return "laptop"
	}
	return "unknown"
}

// Name is the chosen name, or else the most telling one known.
func (d deviceView) Name() string {
	switch {
	case d.Nickname != "":
		return d.Nickname
	case d.Hostname != "" && !generated.MatchString(d.Hostname):
		return d.Hostname
	case d.Model != "":
		return d.Model
	case d.OS != "" && d.Type != "":
		return d.OS + " " + strings.ToLower(d.Type)
	case d.Hostname != "":
		return d.Hostname
	}
	return "Unnamed device"
}

// generated matches host names that say nothing about which device it is.
var generated = regexp.MustCompile(`(?i)^(android[-_][0-9a-f]{8,}|(desktop|laptop|win)-[0-9a-z]{7,}|[0-9a-f]{12})$`)

const maxNickname = 40

// rename gives one of a user's devices the name typed into the form.
func rename(ctx context.Context, st *store.Store, userID int64, r *http.Request) error {
	name := strings.TrimSpace(r.PostFormValue("name"))
	if utf8.RuneCountInString(name) > maxNickname || strings.ContainsFunc(name, unicode.IsControl) {
		return errors.New("use a shorter name for the device")
	}
	return st.SetNickname(ctx, userID, strings.TrimSpace(r.PostFormValue("mac")), name)
}

func (a *Admin) renameDevice(r *http.Request) error {
	userID, err := id(r)
	if err != nil {
		return err
	}
	return rename(r.Context(), a.Sessions.Store, userID, r)
}

func (p *Portal) renameDevice(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	u, _, err := p.owner(w, r)
	if err != nil {
		p.show(w, r, http.StatusForbidden, "")
		return
	}
	switch err := rename(r.Context(), p.Sessions.Store, u.ID, r); {
	case errors.Is(err, store.ErrNotFound):
		p.show(w, r, http.StatusNotFound, "That device is not on your account.")
	case err != nil:
		p.show(w, r, http.StatusBadRequest, err.Error()+".")
	default:
		http.Redirect(w, r, "/", http.StatusSeeOther)
	}
}

type deviceList struct {
	Devices  []deviceView
	Action   string // where the block and unblock forms post to
	ForUser  bool   // the reader is the account's owner
	ReadOnly bool   // the reader may not change these devices
}

func devicesOf(ctx context.Context, m *session.Manager, userID int64, thisMAC string) ([]deviceView, error) {
	known, err := m.Store.UserDevices(ctx, userID)
	if err != nil {
		return nil, err
	}
	sessions, err := m.Store.ActiveSessions(ctx)
	if err != nil {
		return nil, err
	}
	u, err := m.Store.UserByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	status, err := m.Status(ctx, u)
	if err != nil {
		return nil, err
	}
	online, access := map[string]string{}, map[string]string{}
	for _, s := range sessions {
		if s.UserID != userID {
			continue
		}
		online[s.MAC] = s.IP
		internet, err := m.HasInternet(ctx, s.ID, status)
		if err != nil {
			return nil, err
		}
		if access[s.MAC] = accessLocal; internet {
			access[s.MAC] = accessFull
		}
	}
	out := make([]deviceView, 0, len(known))
	for _, d := range known {
		if m.Location != nil {
			d.FirstSeen, d.LastSeen = d.FirstSeen.In(m.Location), d.LastSeen.In(m.Location)
		}
		v := deviceView{UserDevice: d, deviceInfo: parseAgent(d.UserAgent), ThisDevice: d.MAC == thisMAC}
		v.IP, v.Online = online[d.MAC]
		v.Access = access[d.MAC]
		if hw, err := net.ParseMAC(d.MAC); err == nil {
			v.PrivateMAC = hw[0]&2 != 0
		}
		out = append(out, v)
	}
	return out, nil
}

// Admin side.

func (a *Admin) userPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID, err := id(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	u, err := a.Sessions.Store.UserByID(ctx, userID)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	} else if err != nil {
		fail(w, err)
		return
	}
	status, err := a.Sessions.Status(ctx, u)
	if err != nil {
		fail(w, err)
		return
	}
	devices, err := devicesOf(ctx, a.Sessions, u.ID, "")
	if err != nil {
		fail(w, err)
		return
	}
	base := "/admin/users/" + strconv.FormatInt(u.ID, 10)
	graph, err := graphOf(ctx, a.Sessions, u.ID, status.HasLocal, base, r.URL.Query(), 800)
	if err != nil {
		fail(w, err)
		return
	}
	groups, err := a.Sessions.Store.Groups(ctx)
	if err != nil {
		fail(w, err)
		return
	}
	history, err := a.Sessions.Store.UserSessions(ctx, u.ID, 50)
	if err != nil {
		fail(w, err)
		return
	}
	for i := range history {
		history[i].Started, history[i].Ended = history[i].Started.In(a.now().Location()), inZone(history[i].Ended, a.now().Location())
	}
	var choices [][2]string
	for _, g := range groups {
		choices = append(choices, [2]string{strconv.FormatInt(g.ID, 10), g.Name})
	}
	a.page(w, r, "user.html", "Users", map[string]any{"Status": status, "Usage": graph,
		"GroupOptions": options(choices), "Self": who(r).id == u.ID, "History": history,
		"Protected": u.IsAdmin,
		"List":      deviceList{Devices: devices, Action: base + "/devices", ReadOnly: u.IsAdmin && who(r).role != store.RoleFull}})
}

func (a *Admin) deviceAction(block bool) func(*http.Request) error {
	return func(r *http.Request) error {
		userID, err := id(r)
		if err != nil {
			return err
		}
		if block {
			return a.Sessions.BlockDevice(r.Context(), userID, r.PostFormValue("mac"), store.ByAdmin)
		}
		return a.Sessions.UnblockDevice(r.Context(), userID, r.PostFormValue("mac"), store.ByAdmin)
	}
}

// User side. These pages work without JavaScript.

// owner returns the account whose devices this request may manage. A device
// blocked on the account may not, or it could simply unblock itself.
func (p *Portal) owner(w http.ResponseWriter, r *http.Request) (store.User, firewall.Client, error) {
	c, err := p.client(r)
	if err != nil {
		return store.User{}, c, err
	}
	// Whoever is online from this device is signed in. Otherwise the browser
	// has to be.
	s, online, err := p.Sessions.SessionFor(r.Context(), c)
	if err != nil {
		return store.User{}, c, err
	}
	// The browser's sign-in is read either way, so that using the page renews it.
	u, _, err := p.signedIn(w, r, c)
	if online {
		if err != nil && !errors.Is(err, errNotSignedIn) {
			return store.User{}, c, err
		}
		u, err = p.Sessions.Store.UserByID(r.Context(), s.UserID)
	}
	if err != nil {
		return store.User{}, c, err
	}
	if !u.Enabled || u.Expired(p.now()) {
		return u, c, session.ErrDisabled
	}
	by, err := p.Sessions.Store.BlockedBy(r.Context(), u.ID, c.MAC)
	if err == nil && by != "" {
		err = session.ErrDeviceBlocked
	}
	return u, c, err
}

var errNotSignedIn = errors.New("sign in to see your devices")

func (p *Portal) deviceAction(block bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		u, c, err := p.owner(w, r)
		if err != nil {
			p.show(w, r, http.StatusForbidden, "")
			return
		}
		mac := strings.TrimSpace(r.PostFormValue("mac"))
		word := "unblocked"
		if block {
			word = "blocked"
			err = p.Sessions.BlockDevice(r.Context(), u.ID, mac, store.ByUser)
		} else {
			err = p.Sessions.UnblockDevice(r.Context(), u.ID, mac, store.ByUser)
		}
		switch {
		case errors.Is(err, session.ErrAdminBlock):
			p.show(w, r, http.StatusForbidden, err.Error())
		case errors.Is(err, store.ErrNotFound):
			p.show(w, r, http.StatusNotFound, "That device is not on your account.")
		case err != nil:
			fail(w, err)
		default:
			if p.Record != nil {
				p.Record(logs.Entry{Time: time.Now(), Type: logs.Auth, Message: "user " + word + " device " + clip(mac),
					User: u.Username, IP: c.IP, MAC: c.MAC})
			}
			http.Redirect(w, r, "/", http.StatusSeeOther)
		}
	}
}

func (p *Portal) signOutDevice(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	u, _, err := p.owner(w, r)
	if err != nil {
		p.show(w, r, http.StatusForbidden, "")
		return
	}
	err = p.Sessions.SignOutDevice(r.Context(), u.ID, strings.TrimSpace(r.PostFormValue("mac")))
	if errors.Is(err, store.ErrNotFound) {
		p.show(w, r, http.StatusNotFound, "That device is not on your account.")
	} else if err != nil {
		fail(w, err)
	} else {
		http.Redirect(w, r, "/", http.StatusSeeOther)
	}
}

func (p *Portal) changePassword(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	u, c, err := p.owner(w, r)
	if err != nil {
		p.show(w, r, http.StatusForbidden, "")
		return
	}
	// Guessing the current password is limited like signing in.
	if !p.limit.allow(c.IP) {
		p.show(w, r, http.StatusTooManyRequests, "Too many attempts. Wait a minute.")
		return
	}
	password := r.PostFormValue("password")
	weak := auth.Check(password, u.Username, minPassword(u.IsAdmin))
	switch {
	case !auth.Verify(u.PasswordHash, r.PostFormValue("current_password")):
		p.show(w, r, http.StatusForbidden, "The current password is wrong.")
	case weak != nil:
		p.show(w, r, http.StatusBadRequest, weak.Error()+".")
	case password != r.PostFormValue("repeat_password"):
		p.show(w, r, http.StatusBadRequest, "The two new passwords are not the same.")
	default:
		// Changing the password ends every sign-in; this browser gets a new
		// one of the same kind.
		_, kept, err := p.signedIn(w, r, c)
		if err != nil && !errors.Is(err, errNotSignedIn) {
			fail(w, err)
			return
		}
		if err := p.Sessions.SetPassword(r.Context(), u.ID, password, c.MAC); err != nil {
			fail(w, err)
			return
		}
		// Stay signed in here; every other sign-in to this page ends.
		if u, err = p.Sessions.Store.UserByID(r.Context(), u.ID); err != nil {
			fail(w, err)
			return
		}
		if err := p.signIn(w, r, u, c, kept); err != nil {
			fail(w, err)
			return
		}
		p.passwordGiven(w, r, u)
		if p.Record != nil {
			p.Record(logs.Entry{Time: time.Now(), Type: logs.Auth, Message: "user changed their password",
				User: u.Username, IP: c.IP, MAC: c.MAC})
		}
		http.Redirect(w, r, "/?changed=1", http.StatusSeeOther)
	}
}

func (a *Admin) signOutDevice(r *http.Request) error {
	userID, err := id(r)
	if err != nil {
		return err
	}
	return a.Sessions.SignOutDevice(r.Context(), userID, r.PostFormValue("mac"))
}

// resetPassword signs the user out everywhere. describe() keeps the password
// out of the audit log.
func (a *Admin) resetPassword(r *http.Request) error {
	userID, err := id(r)
	if err != nil {
		return err
	}
	u, err := a.Sessions.Store.UserByID(r.Context(), userID)
	if err != nil {
		return err
	}
	password := r.PostFormValue("password")
	if err := auth.Check(password, u.Username, minPassword(u.IsAdmin)); err != nil {
		return err
	}
	return a.Sessions.SetPassword(r.Context(), userID, password, "")
}

// inZone moves t to zone, leaving an unset time unset.
func inZone(t time.Time, zone *time.Location) time.Time {
	if t.IsZero() {
		return t
	}
	return t.In(zone)
}

// minPassword is the shortest password for an account.
func minPassword(admin bool) int {
	if admin {
		return minAdminPassword
	}
	return auth.MinPasswordLen
}
