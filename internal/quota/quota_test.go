package quota

import (
	"testing"
	"time"
)

func TestPeriodStart(t *testing.T) {
	ist := time.FixedZone("IST", 5*3600+1800)
	// Thursday 2026-12-24.
	now := time.Date(2026, 12, 24, 0, 30, 0, 0, ist)
	for period, want := range map[string]string{Daily: "2026-12-24", Weekly: "2026-12-21", Monthly: "2026-12-01"} {
		if got := PeriodStart(period, now); got != want {
			t.Errorf("%s: got %s, want %s", period, got, want)
		}
	}
	sunday := time.Date(2027, 1, 3, 23, 0, 0, 0, ist)
	if got := PeriodStart(Weekly, sunday); got != "2026-12-28" {
		t.Errorf("week across new year: got %s", got)
	}
}

func TestDeltaAndRemaining(t *testing.T) {
	if Delta(10, 25) != 15 || Delta(100, 7) != 7 || Delta(5, 5) != 0 {
		t.Error("Delta is wrong")
	}
	if Remaining(100, 20, 50) != 70 || Remaining(100, 0, 150) != 0 {
		t.Error("Remaining is wrong")
	}
}

func TestNextReset(t *testing.T) {
	now := time.Date(2026, 12, 24, 15, 0, 0, 0, time.UTC) // a Thursday
	for period, want := range map[string]string{Daily: "2026-12-25", Weekly: "2026-12-28", Monthly: "2027-01-01"} {
		if got := NextReset(period, now).Format(time.DateOnly); got != want {
			t.Errorf("%s: %s, want %s", period, got, want)
		}
	}
}
