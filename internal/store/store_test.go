package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// Hours must be the site's hours, even where the zone is offset by 30 minutes.
func TestTrafficUsesLocalHours(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.AddGroup(ctx, Group{Name: "g", QuotaBytes: 1, Period: "daily", DeviceLimit: 1}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddUser(ctx, "asha", "x", 1); err != nil {
		t.Fatal(err)
	}
	ist := time.FixedZone("IST", 5*3600+1800)
	at := time.Date(2026, 12, 24, 0, 10, 0, 0, ist)
	if err := s.Account(ctx, Session{UserID: 1, LastSeen: at}, "2026-12-24", Bytes{Up: 1, Down: 2}); err != nil {
		t.Fatal(err)
	}
	midnight := time.Date(2026, 12, 24, 0, 0, 0, 0, ist)
	got, err := s.TrafficSince(ctx, midnight)
	if err != nil || len(got) != 1 || !got[0].Hour.Equal(midnight) || got[0].Down != 2 {
		t.Fatalf("%+v %v", got, err)
	}
}
