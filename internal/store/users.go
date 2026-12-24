package store

import (
	"context"
	"errors"
)

// ErrNameTaken is returned when another user already has a username.
var ErrNameTaken = errors.New("that username is already taken")

// UpdateUser renames a user and puts them in a group.
func (s *Store) UpdateUser(ctx context.Context, id int64, username string, groupID int64) error {
	var taken bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE username=? AND id<>?)`,
		username, id).Scan(&taken); err != nil {
		return err
	}
	if taken {
		return ErrNameTaken
	}
	res, err := s.db.ExecContext(ctx, `UPDATE users SET username=?, group_id=? WHERE id=?`, username, groupID, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(ErrNotFound, err)
	}
	return nil
}

// DeleteUser removes a user with their sessions, usage and devices. Like
// SetAdmin it never removes the last administrator who is not blocked.
func (s *Store) DeleteUser(ctx context.Context, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var allowed bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id=?
		AND (NOT is_admin OR admin_role<>'' OR `+anotherFull+`))`, id, id).Scan(&allowed); err != nil {
		return err
	}
	if !allowed {
		return ErrNotFound
	}
	for _, q := range []string{
		`DELETE FROM sessions WHERE user_id=?`,
		`DELETE FROM quota_warnings WHERE user_id=?`,
		`DELETE FROM usage WHERE user_id=?`,
		`DELETE FROM traffic WHERE user_id=?`,
		`DELETE FROM devices WHERE user_id=?`,
		`DELETE FROM user_devices WHERE user_id=?`,
		`DELETE FROM user_logins WHERE user_id=?`,
		`DELETE FROM sites WHERE user_id=?`,
		`DELETE FROM users WHERE id=?`,
	} {
		if _, err := tx.ExecContext(ctx, q, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}
