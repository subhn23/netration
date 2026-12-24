package web

import (
	"errors"
	"net/http"
	"regexp"
	"strconv"

	"netration/internal/store"
)

var errRole = errors.New("your admin role does not allow this")

// What the limited roles may reach. Anything not listed, including every new
// page, is for full administrators only.
var (
	// Read by helpdesk and viewers: nothing showing browsing, logs or secrets.
	sharedPages = regexp.MustCompile(`^/(|users|users/\d+|groups|live|reports|health)$`)
	// The everyday work of looking after users.
	helpdeskActions = regexp.MustCompile(`^/(users|users/import|users/\d+/(topup|block|unblock|password|edit|speed|devices/(block|unblock|signout|rename))|sessions/\d+/disconnect)$`)
	helpdeskPages   = regexp.MustCompile(`^/vouchers$`)
	helpdeskVoucher = regexp.MustCompile(`^/vouchers(/clear)?$`)
	onUser          = regexp.MustCompile(`^/users/(\d+)/`)
)

// permit reports whether role may make this request.
func (a *Admin) permit(r *http.Request, role string) error {
	path := r.URL.Path
	if role == store.RoleFull {
		return nil
	}
	read := r.Method == http.MethodGet || r.Method == http.MethodHead
	switch {
	case read && sharedPages.MatchString(path):
		return nil
	case role != store.RoleHelpdesk:
		return errRole
	case read && helpdeskPages.MatchString(path), !read && helpdeskVoucher.MatchString(path):
		return nil
	case read || !helpdeskActions.MatchString(path):
		return errRole
	}
	// Changing an administrator's account could be a way to take it over.
	if m := onUser.FindStringSubmatch(path); m != nil {
		id, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil {
			return errRole
		}
		u, err := a.Sessions.Store.UserByID(r.Context(), id)
		if err != nil || u.IsAdmin {
			return errors.New("only a full administrator can change an administrator's account")
		}
	}
	return nil
}
