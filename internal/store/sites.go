package store

import (
	"context"
	"time"
)

const siteSchema = `
CREATE TABLE IF NOT EXISTS sites (
	day TEXT NOT NULL,
	user_id INTEGER NOT NULL REFERENCES users(id),
	domain TEXT NOT NULL,
	lookups INTEGER NOT NULL,
	PRIMARY KEY (day, user_id, domain)
);
`

// Site is how often one user looked up a domain.
type Site struct {
	UserID  int64
	Domain  string
	Lookups uint64
}

// SiteLookup is one lookup to count.
type SiteLookup struct {
	UserID int64
	Domain string
	Time   time.Time // its date, in its own time zone, is the day counted
}

// CountSites adds lookups to the daily totals.
func (s *Store) CountSites(ctx context.Context, list []SiteLookup) error {
	if len(list) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, x := range list {
		if _, err := tx.ExecContext(ctx, `INSERT INTO sites (day, user_id, domain, lookups) VALUES (?,?,?,1)
			ON CONFLICT (day, user_id, domain) DO UPDATE SET lookups = lookups + 1`,
			x.Time.Format(time.DateOnly), x.UserID, x.Domain); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Sites totals lookups per user and domain from the given day on. A userID of 0
// means everyone.
func (s *Store) Sites(ctx context.Context, userID int64, from time.Time) ([]Site, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT user_id, domain, sum(lookups) FROM sites
		WHERE day >= ? AND (?=0 OR user_id=?) GROUP BY user_id, domain`, from.Format(time.DateOnly), userID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Site
	for rows.Next() {
		var x Site
		if err := rows.Scan(&x.UserID, &x.Domain, &x.Lookups); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// PurgeSites deletes the totals of days before t.
func (s *Store) PurgeSites(ctx context.Context, t time.Time) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sites WHERE day < ?`, t.Format(time.DateOnly))
	return err
}
