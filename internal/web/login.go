package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"time"

	"netration/internal/firewall"
	"netration/internal/store"
)

// How the user's page keeps a browser signed in.
//
// A short sign-in lives in memory and ends with the browser. A kept one lasts
// 30 days from its last use, survives restarts, and its token is replaced as
// it is used. If a replaced token comes back, someone has a copy, and the
// sign-in ends for both of them.
const (
	userCookie = "netration_user"
	keptFor    = 30 * 24 * time.Hour
	rotateAge  = time.Hour
	// A browser may send the old token once more while the new one is on its way.
	rotateGrace = time.Minute
)

func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (p *Portal) now() time.Time {
	if p.Sessions.Now != nil {
		return p.Sessions.Now()
	}
	return time.Now()
}

func setUserCookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	// Lax, so that the cookie still arrives when a phone is redirected here
	// from another site. Posting from other sites is refused separately.
	cookie := &http.Cookie{Name: userCookie, Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: r.TLS != nil}
	http.SetCookie(w, cookie)
	// The page drawn in answer to this same request must see the change.
	if maxAge < 0 {
		replaceCookie(r, &http.Cookie{Name: userCookie})
		return
	}
	replaceCookie(r, cookie)
}

// replaceCookie puts c among the request's cookies in place of any of the same
// name, or only removes those when c has no value.
func replaceCookie(r *http.Request, c *http.Cookie) {
	others := r.Cookies()
	r.Header.Del("Cookie")
	for _, other := range others {
		if other.Name != c.Name {
			r.AddCookie(other)
		}
	}
	if c.Value != "" {
		r.AddCookie(c)
	}
}

// signIn keeps this browser signed in as u.
func (p *Portal) signIn(w http.ResponseWriter, r *http.Request, u store.User, c firewall.Client, keep bool) error {
	if err := p.endLogin(r); err != nil {
		return err
	}
	if !keep {
		token := p.users.add(adminSession{id: u.ID, name: u.Username, hash: u.PasswordHash})
		setUserCookie(w, r, token, 0)
		return nil
	}
	token, now := rand.Text(), p.now()
	if err := p.Sessions.Store.CreateLogin(r.Context(), u.ID, c.MAC, tokenHash(token), now, now.Add(keptFor)); err != nil {
		return err
	}
	setUserCookie(w, r, token, int(keptFor/time.Second))
	return nil
}

// signedIn returns the account this browser is signed in to, replacing a kept
// token that has been in use for a while.
func (p *Portal) signedIn(w http.ResponseWriter, r *http.Request, c firewall.Client) (store.User, bool, error) {
	ctx := r.Context()
	cookie, err := r.Cookie(userCookie)
	if err != nil {
		return store.User{}, false, errNotSignedIn
	}
	if s, ok := p.users.use(cookie.Value); ok {
		u, err := p.Sessions.Store.UserByID(ctx, s.id)
		if err == nil && u.PasswordHash != s.hash {
			err = errNotSignedIn
		}
		return u, false, err
	}
	hash := tokenHash(cookie.Value)
	login, err := p.Sessions.Store.FindLogin(ctx, hash)
	if errors.Is(err, store.ErrNotFound) {
		return store.User{}, false, errNotSignedIn
	} else if err != nil {
		return store.User{}, false, err
	}
	now := p.now()
	switch {
	case now.After(login.Expires), !login.Current && now.Sub(login.Rotated) > rotateGrace:
		if err := p.Sessions.Store.DeleteLogin(ctx, login.ID); err != nil {
			return store.User{}, false, err
		}
		setUserCookie(w, r, "", -1)
		return store.User{}, false, errNotSignedIn
	case login.Current && now.Sub(login.Rotated) >= rotateAge:
		next := rand.Text()
		won, err := p.Sessions.Store.RotateLogin(ctx, login.ID, hash, tokenHash(next), c.MAC, now, now.Add(keptFor))
		if err != nil {
			return store.User{}, false, err
		}
		if won {
			setUserCookie(w, r, next, int(keptFor/time.Second))
		}
	}
	u, err := p.Sessions.Store.UserByID(ctx, login.UserID)
	return u, true, err
}

// endLogin forgets whatever this browser is signed in with.
func (p *Portal) endLogin(r *http.Request) error {
	cookie, err := r.Cookie(userCookie)
	if err != nil {
		return nil
	}
	p.users.remove(cookie.Value)
	ctx := context.WithoutCancel(r.Context())
	login, err := p.Sessions.Store.FindLogin(ctx, tokenHash(cookie.Value))
	if errors.Is(err, store.ErrNotFound) {
		return nil
	} else if err != nil {
		return err
	}
	return p.Sessions.Store.DeleteLogin(ctx, login.ID)
}
