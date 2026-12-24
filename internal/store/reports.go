package store

import (
	"context"
	"time"
)

// TrafficBetween totals each user's traffic in the hours from from up to to.
func (s *Store) TrafficBetween(ctx context.Context, from, to time.Time) (map[int64]Bytes, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT user_id, sum(bytes_up), sum(bytes_down), sum(local_up), sum(local_down)
		FROM traffic WHERE hour >= ? AND hour < ? GROUP BY user_id`, from.Unix(), to.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]Bytes{}
	for rows.Next() {
		var id int64
		var x Bytes
		if err := rows.Scan(&id, &x.Up, &x.Down, &x.LocalUp, &x.LocalDown); err != nil {
			return nil, err
		}
		out[id] = x
	}
	return out, rows.Err()
}

// PastSession is one time a device was online.
type PastSession struct {
	MAC, IP string
	Started time.Time
	Ended   time.Time // zero while online
	Reason  string    // why it ended
}

// UserSessions lists a user's most recent sessions, newest first.
func (s *Store) UserSessions(ctx context.Context, userID int64, limit int) ([]PastSession, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT mac, ip, started_at, coalesce(ended_at, 0), coalesce(end_reason, '')
		FROM sessions WHERE user_id=? ORDER BY id DESC LIMIT ?`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PastSession
	for rows.Next() {
		var x PastSession
		var started, ended int64
		if err := rows.Scan(&x.MAC, &x.IP, &started, &ended, &x.Reason); err != nil {
			return nil, err
		}
		x.Started = time.Unix(started, 0)
		if ended != 0 {
			x.Ended = time.Unix(ended, 0)
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// NewUser is an account to create.
type NewUser struct {
	Username, PasswordHash string
	GroupID                int64
}

// AddUsers creates all of the accounts, or none of them.
func (s *Store) AddUsers(ctx context.Context, list []NewUser) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, u := range list {
		if _, err := tx.ExecContext(ctx, `INSERT INTO users (username, password_hash, group_id) VALUES (?,?,?)`,
			u.Username, u.PasswordHash, u.GroupID); err != nil {
			return err
		}
	}
	return tx.Commit()
}
