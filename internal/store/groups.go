package store

import (
	"context"
	"errors"
)

var (
	ErrGroupNameTaken = errors.New("there is already a group with that name")
	ErrGroupInUse     = errors.New("move or delete the group's users first")
)

// UpdateGroup renames a group and changes how often its quotas reset.
func (s *Store) UpdateGroup(ctx context.Context, id int64, name, period string) error {
	var taken bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM groups WHERE name=? AND id<>?)`,
		name, id).Scan(&taken); err != nil {
		return err
	}
	if taken {
		return ErrGroupNameTaken
	}
	res, err := s.db.ExecContext(ctx, `UPDATE groups SET name=?, period=? WHERE id=?`, name, period, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(ErrNotFound, err)
	}
	return nil
}

// DeleteGroup removes a group that has no users.
func (s *Store) DeleteGroup(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM groups WHERE id=? AND NOT EXISTS (SELECT 1 FROM users WHERE group_id=?)`, id, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(ErrGroupInUse, err)
	}
	return nil
}
