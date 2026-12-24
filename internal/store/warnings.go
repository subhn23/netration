package store

import (
	"context"
	"database/sql"
	"errors"
)

// SetUserEmail sets where a user is warned about their quota.
func (s *Store) SetUserEmail(ctx context.Context, id int64, email string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE users SET email=? WHERE id=?`, email, id)
	return err
}

// Warned returns the highest level a user was warned of in a period, or 0.
func (s *Store) Warned(ctx context.Context, userID int64, kind, period string) (int, error) {
	var level int
	err := s.db.QueryRowContext(ctx, `SELECT level FROM quota_warnings WHERE user_id=? AND kind=? AND period_start=?`,
		userID, kind, period).Scan(&level)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return level, err
}

// SetWarned records a warning. Only the latest period is kept.
func (s *Store) SetWarned(ctx context.Context, userID int64, kind, period string, level int) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM quota_warnings WHERE user_id=? AND kind=?`, userID, kind); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO quota_warnings (user_id, kind, period_start, level) VALUES (?,?,?,?)`,
		userID, kind, period, level)
	return err
}
