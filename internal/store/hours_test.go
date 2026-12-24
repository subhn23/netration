package store

import (
	"testing"
	"time"
)

func TestHours(t *testing.T) {
	// 2026-12-21 is a Monday.
	at := func(day, hour int) time.Time { return time.Date(2026, 12, 21+day, hour, 0, 0, 0, time.UTC) }
	office := Hours{Days: 0b0011111, From: 9 * 60, To: 18 * 60}
	night := Hours{Days: 1 << 4, From: 22 * 60, To: 2 * 60} // Friday night
	for i, c := range []struct {
		h      Hours
		t      time.Time
		closed bool
	}{
		{Hours{}, at(6, 3), false},
		{office, at(0, 9), false}, {office, at(0, 8), true}, {office, at(0, 18), true}, {office, at(5, 12), true},
		{night, at(4, 23), false}, {night, at(5, 1), false}, {night, at(5, 2), true}, {night, at(5, 23), true}, {night, at(4, 1), true},
		{Hours{Days: 1}, at(0, 0), false}, {Hours{Days: 1}, at(1, 0), true},
	} {
		if c.h.Closed(c.t) != c.closed {
			t.Errorf("case %d: closed = %v", i, !c.closed)
		}
	}
}
