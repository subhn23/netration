package web

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"netration/internal/auth"
	"netration/internal/logs"
	"netration/internal/session"
	"netration/internal/store"
)

const (
	adminCookie = "netration_admin"
	adminIdle   = 2 * time.Hour
)

type adminSession struct {
	id      int64
	name    string
	hash    string // users only: a changed password ends the session
	role    string // of an administrator, read on each request
	expires time.Time
}

// adminAuth keeps signed-in administrators. Restarting signs everyone out.
type adminAuth struct {
	mu       sync.Mutex
	sessions map[string]adminSession
	limit    limiter
	dummy    sync.Once
	dummyPw  string
}

func (a *adminAuth) add(s adminSession) string {
	token := rand.Text()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sessions == nil {
		a.sessions = map[string]adminSession{}
	}
	for t, old := range a.sessions {
		if time.Now().After(old.expires) {
			delete(a.sessions, t)
		}
	}
	s.expires = time.Now().Add(adminIdle)
	a.sessions[token] = s
	return token
}

// use returns the session for token and extends it.
func (a *adminAuth) use(token string) (adminSession, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s, ok := a.sessions[token]
	if !ok || time.Now().After(s.expires) {
		delete(a.sessions, token)
		return adminSession{}, false
	}
	s.expires = time.Now().Add(adminIdle)
	a.sessions[token] = s
	return s, true
}

// remove signs out one session.
func (a *adminAuth) remove(token string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.sessions, token)
}

// administrators are group members with the role; the first one gets a group
// of their own.
const (
	adminGroup = "Administrators"
	firstAdmin = "admin"
)

func (a *Admin) admins(ctx context.Context) ([]store.User, error) {
	users, err := a.Sessions.Store.Users(ctx)
	return slices.DeleteFunc(users, func(u store.User) bool { return !u.IsAdmin }), err
}

// Bootstrap creates the first administrator, if there is none.
func (a *Admin) Bootstrap(ctx context.Context, password string) error {
	admins, err := a.admins(ctx)
	if err != nil || len(admins) > 0 {
		return err
	}
	if err := auth.Check(password, firstAdmin, minAdminPassword); err != nil {
		return fmt.Errorf("there is no administrator yet, and NETRATION_ADMIN_PASSWORD cannot be used: %w", err)
	}
	hash, err := auth.Hash(password)
	if err != nil {
		return err
	}
	st := a.Sessions.Store
	u, err := st.UserByName(ctx, firstAdmin)
	if errors.Is(err, store.ErrNotFound) {
		groups, err := st.Groups(ctx)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(groups, func(g store.Group) bool { return g.Name == adminGroup }) {
			if err := st.AddGroup(ctx, store.Group{Name: adminGroup, QuotaBytes: 100e9, Period: "monthly", DeviceLimit: 5}); err != nil {
				return err
			}
			if groups, err = st.Groups(ctx); err != nil {
				return err
			}
		}
		i := slices.IndexFunc(groups, func(g store.Group) bool { return g.Name == adminGroup })
		if err := st.AddUser(ctx, firstAdmin, hash, groups[i].ID); err != nil {
			return err
		}
		if u, err = st.UserByName(ctx, firstAdmin); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else if err := st.SetUserPassword(ctx, u.ID, hash); err != nil {
		return err
	}
	return st.SetAdmin(ctx, u.ID, true)
}

const minAdminPassword = 12

func (a *Admin) record(admin, message, ip string) {
	slog.Info("admin", "who", admin, "what", message)
	if a.Logs != nil {
		a.Logs.Record(logs.Entry{Type: logs.Admin, Message: message, Admin: admin, IP: ip})
	}
}

func remoteIP(r *http.Request) string {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	return host
}

// open starts an Admin Console session. Call it only for a browser that u has
// signed in to with the password: being online is not enough.
func (a *Admin) open(w http.ResponseWriter, r *http.Request, u store.User) {
	a.close(w, r)
	token := a.auth.add(adminSession{id: u.ID, name: u.Username, hash: u.PasswordHash})
	http.SetCookie(w, &http.Cookie{Name: adminCookie, Value: token,
		Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil})
	replaceCookie(r, &http.Cookie{Name: adminCookie, Value: token})
	a.record(u.Username, "signed in to the admin screen", remoteIP(r))
}

// close ends this browser's console session.
func (a *Admin) close(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(adminCookie); err == nil {
		a.auth.remove(c.Value)
		http.SetCookie(w, &http.Cookie{Name: adminCookie, Path: "/", MaxAge: -1, HttpOnly: true, Secure: r.TLS != nil})
	}
}

// session returns the administrator this request comes from. The account is
// read each time, so losing the role or changing the password ends it at once.
func (a *Admin) session(r *http.Request) (adminSession, bool) {
	c, err := r.Cookie(adminCookie)
	if err != nil {
		return adminSession{}, false
	}
	s, ok := a.auth.use(c.Value)
	if !ok {
		return adminSession{}, false
	}
	u, err := a.Sessions.Store.UserByID(r.Context(), s.id)
	if err != nil || !u.IsAdmin || !u.Enabled || u.PasswordHash != s.hash {
		return adminSession{}, false
	}
	s.role = u.Role
	return s, true
}

// console serves the Admin Console's pages, sending others to signIn.
func (a *Admin) console(pages http.Handler, signIn string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s, ok := a.session(r); ok {
			if err := a.permit(r, s.role); err != nil {
				a.record(s.name, "refused: "+r.Method+" "+clip(r.URL.Path), remoteIP(r))
				reject(w, err, http.StatusForbidden)
				return
			}
			pages.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, s)))
			return
		}
		http.Redirect(w, r, signIn, http.StatusSeeOther)
	})
}

// login is the sign-in on the gateway's own address, used for first setup and
// recovery. Everyone else signs in on the user page.
func (a *Admin) login(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	name := clip(strings.TrimSpace(r.PostFormValue("username")))
	page := map[string]any{"Brand": loadBrand(r.Context(), a.Sessions.Store)}
	if !a.auth.limit.allow(strings.ToLower(name)) {
		page["Error"] = "Too many attempts. Wait a minute."
		render(w, http.StatusTooManyRequests, "login.html", page)
		return
	}
	u, err := a.Sessions.Authenticate(r.Context(), name, r.PostFormValue("password"))
	if err != nil && !errors.Is(err, session.ErrCredentials) && !errors.Is(err, session.ErrDisabled) {
		fail(w, err)
		return
	}
	if err != nil || !u.IsAdmin {
		a.record(name, "failed admin sign-in", remoteIP(r))
		page["Error"] = "Wrong username or password."
		render(w, http.StatusForbidden, "login.html", page)
		return
	}
	a.open(w, r, u)
	http.Redirect(w, r, "/admin/", http.StatusSeeOther)
}

type ctxKey struct{}

// who returns the administrator making the request.
func who(r *http.Request) adminSession {
	s, _ := r.Context().Value(ctxKey{}).(adminSession)
	return s
}

// describe lists what was submitted, leaving out passwords.
func describe(r *http.Request) string {
	form := url.Values{}
	for k, v := range r.PostForm {
		if !strings.Contains(k, "password") {
			form[k] = v
		}
	}
	out := r.URL.Path
	if len(form) > 0 {
		out += " " + form.Encode()
	}
	if len(out) > 500 {
		out = out[:500]
	}
	return out
}

func (a *Admin) action(next string, do func(*http.Request) error) http.HandlerFunc {
	return a.limitedAction(next, 4096, do)
}

func (a *Admin) limitedAction(next string, limit int64, do func(*http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		err := do(r)
		// Name the account or device, not only its number.
		detail := describe(r)
		if err != nil {
			a.record(who(r).name, "failed: "+detail+": "+err.Error(), remoteIP(r))
			reject(w, err, http.StatusBadRequest)
			return
		}
		a.record(who(r).name, detail, remoteIP(r))
		http.Redirect(w, r, "/admin"+strings.ReplaceAll(next, "{id}", url.PathEscape(r.PathValue("id"))), http.StatusSeeOther)
	}
}

func (a *Admin) adminsPage(w http.ResponseWriter, r *http.Request) {
	admins, err := a.admins(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	groups, err := a.Sessions.Store.Groups(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	var choices [][2]string
	for _, g := range groups {
		choices = append(choices, [2]string{strconv.FormatInt(g.ID, 10), g.Name})
	}
	a.page(w, r, "admins.html", "Admins", map[string]any{"Admins": admins, "Me": who(r).id, "GroupOptions": options(choices)})
}

// addAdmin makes a user an administrator, creating the user if need be.
func (a *Admin) addAdmin(r *http.Request) error {
	ctx := r.Context()
	name := strings.TrimSpace(r.PostFormValue("username"))
	password := r.PostFormValue("password")
	if name == "" || len(name) > 50 {
		return errors.New("enter a username")
	}
	if err := auth.Check(password, name, minAdminPassword); err != nil {
		return err
	}
	st := a.Sessions.Store
	u, err := st.UserByName(ctx, name)
	switch {
	case errors.Is(err, store.ErrNotFound):
		if err := a.addUser(r); err != nil {
			return err
		}
		if u, err = st.UserByName(ctx, name); err != nil {
			return err
		}
	case err != nil:
		return err
	case u.IsAdmin:
		return errors.New("that user is already an administrator")
	default:
		if err := a.Sessions.SetPassword(ctx, u.ID, password, ""); err != nil {
			return err
		}
	}
	if err := st.SetAdmin(ctx, u.ID, true); err != nil {
		return err
	}
	if role := r.PostFormValue("role"); role != "" && role != "full" {
		return st.SetAdminRole(ctx, u.ID, role)
	}
	return nil
}

func (a *Admin) setRole(r *http.Request) error {
	target, err := id(r)
	if err != nil {
		return err
	}
	if target == who(r).id {
		return errors.New("you cannot change your own role")
	}
	role := r.PostFormValue("role")
	if role == "full" {
		role = store.RoleFull
	}
	return a.Sessions.Store.SetAdminRole(r.Context(), target, role)
}

// removeAdmin takes the role away; the user account stays.
func (a *Admin) removeAdmin(r *http.Request) error {
	target, err := id(r)
	if err != nil {
		return err
	}
	if target == who(r).id {
		return errors.New("you cannot remove your own role")
	}
	return a.Sessions.Store.SetAdmin(r.Context(), target, false)
}

// pages are the console's own routes, without the /admin prefix.
func (a *Admin) pages() http.Handler {
	private := http.NewServeMux()
	private.HandleFunc("GET /{$}", a.dashboard)
	private.HandleFunc("GET /users", a.usersPage)
	private.HandleFunc("GET /users/{id}", a.userPage)
	private.HandleFunc("POST /users/{id}/devices/block", a.action("/users/{id}", a.deviceAction(true)))
	private.HandleFunc("POST /users/{id}/devices/unblock", a.action("/users/{id}", a.deviceAction(false)))
	private.HandleFunc("POST /users/{id}/devices/signout", a.action("/users/{id}", a.signOutDevice))
	private.HandleFunc("POST /users/{id}/devices/rename", a.action("/users/{id}", a.renameDevice))
	private.HandleFunc("POST /users/{id}/password", a.action("/users/{id}", a.resetPassword))
	private.HandleFunc("POST /users/{id}/speed", a.action("/users/{id}", a.setSpeed))
	private.HandleFunc("POST /users/{id}/edit", a.action("/users/{id}", a.editUser))
	private.HandleFunc("POST /users/{id}/delete", a.action("/users", a.deleteUser))
	private.HandleFunc("GET /groups", a.groupsPage)
	private.HandleFunc("POST /groups/{id}/delete", a.action("/groups", a.deleteGroup))
	private.HandleFunc("GET /backups", a.backupsPage)
	private.HandleFunc("POST /backups/key", a.newBackupKey)
	private.HandleFunc("POST /backups/destinations", a.addDestinations)
	private.HandleFunc("POST /backups/destinations/remove", a.removeDestination)
	private.HandleFunc("POST /backups/run", a.runBackup)
	private.HandleFunc("POST /backups/download", a.downloadBackup)
	private.HandleFunc("GET /sites", a.sitesPage)
	private.HandleFunc("POST /sites/categories", a.limitedAction("/sites", 256<<10, a.setSiteRules))
	private.HandleFunc("POST /sites/group", a.groupSites)
	private.HandleFunc("GET /live", a.livePage)
	private.HandleFunc("GET /reports", a.reportsPage)
	private.HandleFunc("POST /users/import", a.limitedAction("/users", 64<<10, a.importUsers))
	private.HandleFunc("GET /health", a.healthPage)
	private.HandleFunc("GET /alerts", a.alertsPage)
	private.HandleFunc("POST /alerts", a.postAlerts)
	private.HandleFunc("POST /sites/watch", a.action("/sites", a.setWatch))
	private.HandleFunc("GET /vouchers", a.vouchersPage)
	private.HandleFunc("POST /vouchers", a.makeVouchers)
	private.HandleFunc("POST /vouchers/clear", a.action("/vouchers", a.clearVouchers))
	private.HandleFunc("GET /network", a.network)
	private.HandleFunc("GET /logs", a.logsPage)
	private.HandleFunc("GET /admins", a.adminsPage)
	private.HandleFunc("GET /branding", a.brandPage)
	private.HandleFunc("POST /local-networks", a.action("/network", a.setLocal))
	private.HandleFunc("POST /branding", a.limitedAction("/branding", 2*maxLogo, a.setBrand))
	private.HandleFunc("POST /groups", a.action("/groups", a.addGroup))
	private.HandleFunc("POST /groups/{id}", a.action("/groups", a.setRules))
	private.HandleFunc("POST /users", a.action("/users", a.addUser))
	private.HandleFunc("POST /users/{id}/topup", a.action("/users", a.topUp))
	private.HandleFunc("POST /users/{id}/unblock", a.action("/users", a.enable(true)))
	private.HandleFunc("POST /users/{id}/block", a.action("/users", a.enable(false)))
	private.HandleFunc("POST /sessions/{id}/disconnect", a.action("/users", a.disconnect))
	private.HandleFunc("POST /dhcp", a.action("/network", a.setDHCP))
	private.HandleFunc("POST /devices", a.action("/network", a.approveDevice))
	private.HandleFunc("POST /devices/remove", a.action("/network", a.removeDevice))
	private.HandleFunc("POST /logs/settings", a.action("/logs", a.setLogging))
	private.HandleFunc("POST /admins", a.action("/admins", a.addAdmin))
	private.HandleFunc("POST /admins/{id}/role", a.action("/admins", a.setRole))
	private.HandleFunc("POST /admins/{id}/delete", a.action("/admins", a.removeAdmin))

	return private
}

// Handler serves the console on the gateway's own address.
func (a *Admin) Handler() http.Handler {
	mux := http.NewServeMux()
	// Styles, fonts and the logo are needed by the sign-in page too.
	brandRoutes(mux, a.Sessions.Store)
	mux.HandleFunc("GET /login", func(w http.ResponseWriter, r *http.Request) {
		render(w, http.StatusOK, "login.html", map[string]any{"Brand": loadBrand(r.Context(), a.Sessions.Store)})
	})
	mux.HandleFunc("POST /login", a.login)
	mux.HandleFunc("POST /logout", func(w http.ResponseWriter, r *http.Request) {
		a.close(w, r)
		http.Redirect(w, r, "/login", http.StatusSeeOther)
	})
	mux.Handle("/admin/", http.StripPrefix("/admin", a.console(a.pages(), "/login")))
	mux.Handle("GET /{$}", http.RedirectHandler("/admin/", http.StatusSeeOther))
	return http.NewCrossOriginProtection().Handler(mux)
}
