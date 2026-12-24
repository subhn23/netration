package store

import (
	"context"
	"errors"
)

// Admin roles. The empty one may do everything, so that administrators made
// before there were roles keep what they had.
const (
	RoleFull     = ""
	RoleHelpdesk = "helpdesk" // looks after ordinary users
	RoleViewer   = "viewer"   // only looks
)

// anotherFull is true in SQL when some other administrator can do everything.
const anotherFull = `EXISTS (SELECT 1 FROM users WHERE is_admin AND enabled AND admin_role='' AND id<>?)`

// SetAdminRole changes what an administrator may do. It never limits the last
// one who may do everything.
func (s *Store) SetAdminRole(ctx context.Context, userID int64, role string) error {
	if role != RoleFull && role != RoleHelpdesk && role != RoleViewer {
		return errors.New("unknown role")
	}
	res, err := s.db.ExecContext(ctx, `UPDATE users SET admin_role=? WHERE id=? AND is_admin AND (?='' OR `+anotherFull+`)`,
		role, userID, role, userID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(ErrNotFound, err)
	}
	return nil
}
