package store

import (
	"context"
	"time"
)

// Expired reports whether a temporary account has run out.
func (u User) Expired(now time.Time) bool { return !u.Expires.IsZero() && !now.Before(u.Expires) }

// AddGuests creates temporary accounts, all or none.
func (s *Store) AddGuests(ctx context.Context, list []NewUser, expires time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, u := range list {
		if _, err := tx.ExecContext(ctx, `INSERT INTO users (username, password_hash, group_id, expires_at) VALUES (?,?,?,?)`,
			u.Username, u.PasswordHash, u.GroupID, expires.Unix()); err != nil {
			return err
		}
	}
	return tx.Commit()
}
