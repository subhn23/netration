package store

import (
	"context"
	"time"
)

// SiteDay is how often one user looked up a domain on one day.
type SiteDay struct {
	Day string // YYYY-MM-DD
	Site
}

// SiteDays returns the daily totals from the given day on.
func (s *Store) SiteDays(ctx context.Context, from time.Time) ([]SiteDay, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT day, user_id, domain, lookups FROM sites WHERE day >= ?`,
		from.Format(time.DateOnly))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SiteDay
	for rows.Next() {
		var x SiteDay
		if err := rows.Scan(&x.Day, &x.UserID, &x.Domain, &x.Lookups); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}
