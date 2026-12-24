package web

import (
	"crypto/rand"
	"errors"
	"math/big"
	"net/http"
	"strconv"
	"time"

	"netration/internal/auth"
	"netration/internal/firewall"
	"netration/internal/store"
)

const (
	maxVouchers = 50
	maxHours    = 24 * 90
)

// random text without letters and digits that are easily confused.
func random(n int) (string, error) {
	const letters = "abcdefghjkmnpqrstuvwxyz23456789"
	out := make([]byte, n)
	for i := range out {
		x, err := rand.Int(rand.Reader, big.NewInt(int64(len(letters))))
		if err != nil {
			return "", err
		}
		out[i] = letters[x.Int64()]
	}
	return string(out), nil
}

type voucher struct{ Username, Password string }

func (a *Admin) vouchers(w http.ResponseWriter, r *http.Request, made []voucher, expires time.Time) {
	ctx := r.Context()
	groups, err := a.Sessions.Store.Groups(ctx)
	if err != nil {
		fail(w, err)
		return
	}
	users, err := a.Sessions.Store.Users(ctx)
	if err != nil {
		fail(w, err)
		return
	}
	type guest struct {
		store.User
		Over bool
	}
	var guests []guest
	over := 0
	for _, u := range users {
		if u.Expires.IsZero() {
			continue
		}
		u.Expires = u.Expires.In(a.now().Location())
		x := guest{u, u.Expired(a.now())}
		if x.Over {
			over++
		}
		guests = append(guests, x)
	}
	var choices [][2]string
	for _, g := range groups {
		// A voucher must not be a way into the administrators' allowance.
		if g.Name != adminGroup {
			choices = append(choices, [2]string{strconv.FormatInt(g.ID, 10), g.Name})
		}
	}
	a.page(w, r, "vouchers.html", "Vouchers", map[string]any{"GroupOptions": options(choices), "HasGroups": len(choices) > 0,
		"Made": made, "Until": expires, "Guests": guests, "Over": over})
}

func (a *Admin) vouchersPage(w http.ResponseWriter, r *http.Request) {
	a.vouchers(w, r, nil, time.Time{})
}

// makeVouchers answers with the new passwords, which are shown only this once.
func (a *Admin) makeVouchers(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	made, expires, err := a.newGuests(r)
	if err != nil {
		a.record(who(r).name, "failed: make vouchers: "+err.Error(), remoteIP(r))
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	a.record(who(r).name, "made "+strconv.Itoa(len(made))+" guest vouchers, "+made[0].Username+" first", remoteIP(r))
	a.vouchers(w, r, made, expires)
}

func (a *Admin) newGuests(r *http.Request) ([]voucher, time.Time, error) {
	ctx := r.Context()
	count, err1 := strconv.Atoi(r.PostFormValue("count"))
	hours, err2 := strconv.Atoi(r.PostFormValue("hours"))
	group, err3 := strconv.ParseInt(r.PostFormValue("group"), 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || count < 1 || count > maxVouchers || hours < 1 || hours > maxHours {
		return nil, time.Time{}, errors.New("choose a group, 1 to 50 vouchers and 1 to 2160 hours")
	}
	groups, err := a.Sessions.Store.Groups(ctx)
	if err != nil {
		return nil, time.Time{}, err
	}
	ok := false
	for _, g := range groups {
		ok = ok || g.ID == group && g.Name != adminGroup
	}
	if !ok {
		return nil, time.Time{}, errors.New("choose a group for guests")
	}
	users, err := a.Sessions.Store.Users(ctx)
	if err != nil {
		return nil, time.Time{}, err
	}
	if len(users)+count > firewall.MaxClass {
		return nil, time.Time{}, errors.New("user limit reached")
	}
	var made []voucher
	var list []store.NewUser
	for range count {
		suffix, errName := random(5)
		password, errPassword := random(10)
		if err := errors.Join(errName, errPassword); err != nil {
			return nil, time.Time{}, err
		}
		hash, err := auth.Hash(password)
		if err != nil {
			return nil, time.Time{}, err
		}
		made = append(made, voucher{"guest-" + suffix, password})
		list = append(list, store.NewUser{Username: "guest-" + suffix, PasswordHash: hash, GroupID: group})
	}
	expires := a.now().Add(time.Duration(hours) * time.Hour)
	return made, expires, a.Sessions.Store.AddGuests(ctx, list, expires)
}

// clearVouchers deletes the accounts that have run out.
func (a *Admin) clearVouchers(r *http.Request) error {
	users, err := a.Sessions.Store.Users(r.Context())
	if err != nil {
		return err
	}
	for _, u := range users {
		if u.Expired(a.now()) && !u.IsAdmin {
			if err := a.Sessions.DeleteUser(r.Context(), u.ID); err != nil {
				return err
			}
		}
	}
	return nil
}
