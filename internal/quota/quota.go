// Package quota holds the pure accounting rules.
package quota

import "time"

const (
	Daily   = "daily"
	Weekly  = "weekly"
	Monthly = "monthly"
)

// GB is the number of bytes in one gigabyte as NetRation counts it.
const GB = 1_000_000_000

// ValidPeriod reports whether p is a supported quota period.
func ValidPeriod(p string) bool { return p == Daily || p == Weekly || p == Monthly }

// PeriodStart returns the date (YYYY-MM-DD) on which the period containing now
// began, in now's time zone. Weeks start on Monday.
func PeriodStart(period string, now time.Time) string {
	y, m, d := now.Date()
	switch period {
	case Weekly:
		d -= (int(now.Weekday()) + 6) % 7
	case Monthly:
		d = 1
	}
	return time.Date(y, m, d, 12, 0, 0, 0, now.Location()).Format(time.DateOnly)
}

// Delta returns the bytes added since the last reading. A reading lower than
// the last one means the counter was reset, so all of it is new.
func Delta(last, current uint64) uint64 {
	if current < last {
		return current
	}
	return current - last
}

// Remaining returns the bytes left, never below zero.
func Remaining(limit, bonus, used uint64) uint64 {
	if total := limit + bonus; used < total {
		return total - used
	}
	return 0
}

// NextReset returns the start of the period after the one containing now.
func NextReset(period string, now time.Time) time.Time {
	y, m, d := now.Date()
	switch period {
	case Weekly:
		d += 7 - (int(now.Weekday())+6)%7
	case Monthly:
		m, d = m+1, 1
	default:
		d++
	}
	return time.Date(y, m, d, 0, 0, 0, 0, now.Location())
}
