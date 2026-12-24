package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// A login keeps a browser signed in to the user's page. Only hashes of its
// tokens are stored.
const loginSchema = `
CREATE TABLE IF NOT EXISTS user_logins (
	id INTEGER PRIMARY KEY,
	user_id INTEGER NOT NULL REFERENCES users(id),
	mac TEXT NOT NULL,
	token TEXT NOT NULL UNIQUE,
	previous TEXT NOT NULL DEFAULT '',
	rotated_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS user_logins_previous ON user_logins(previous);
`

// Login is one signed-in browser.
type Login struct {
	ID      int64
	UserID  int64
	Current bool // the token is the newest, not the one before it
	Rotated time.Time
	Expires time.Time
}

// CreateLogin saves a new sign-in and drops those that have expired.
func (s *Store) CreateLogin(ctx context.Context, userID int64, mac, token string, now, expires time.Time) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM user_logins WHERE expires_at < ?`, now.Unix()); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO user_logins (user_id, mac, token, rotated_at, expires_at)
		VALUES (?,?,?,?,?)`, userID, mac, token, now.Unix(), expires.Unix())
	return err
}

// FindLogin looks a token up, whether it is current or just replaced.
func (s *Store) FindLogin(ctx context.Context, token string) (Login, error) {
	var l Login
	var rotated, expires int64
	err := s.db.QueryRowContext(ctx, `SELECT id, user_id, token=?, rotated_at, expires_at
		FROM user_logins WHERE token=? OR previous=?`, token, token, token).
		Scan(&l.ID, &l.UserID, &l.Current, &rotated, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	l.Rotated, l.Expires = time.Unix(rotated, 0), time.Unix(expires, 0)
	return l, err
}

// RotateLogin replaces a token. It reports false if another request got there
// first.
func (s *Store) RotateLogin(ctx context.Context, id int64, old, next, mac string, now, expires time.Time) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE user_logins SET token=?, previous=?, mac=?, rotated_at=?, expires_at=?
		WHERE id=? AND token=?`, next, old, mac, now.Unix(), expires.Unix(), id, old)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// DeleteLogin ends one sign-in.
func (s *Store) DeleteLogin(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM user_logins WHERE id=?`, id)
	return err
}

// DeleteLogins ends a user's sign-ins from one device, or all when mac is empty.
func (s *Store) DeleteLogins(ctx context.Context, userID int64, mac string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM user_logins WHERE user_id=? AND (?='' OR mac=?)`, userID, mac, mac)
	return err
}
