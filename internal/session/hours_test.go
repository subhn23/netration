package session

import (
	"context"
	"errors"
	"testing"
	"time"

	"netration/internal/store"
)

func TestInternetHoursAndExpiry(t *testing.T) {
	m, fw, u := setup(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	m.Now = func() time.Time { return now }
	rules := store.Rules{ExhaustAction: store.Block, Hours: store.Hours{Days: 127, From: 9 * 60, To: 11 * 60}}
	if err := m.Store.SetGroupRules(ctx, u.Group.ID, rules); err != nil {
		t.Fatal(err)
	}
	if err := m.Login(ctx, "asha", password, phone); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Hour)
	if err := m.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := fw[phone]; ok {
		t.Fatal("still online outside the hours")
	}
	if err := m.Login(ctx, "asha", password, phone); !errors.Is(err, ErrClosed) {
		t.Fatalf("sign in outside the hours: %v", err)
	}

	at := func(hour, minute int) time.Time { return time.Date(2026, 12, 22, hour, minute, 0, 0, time.UTC) }
	if err := m.Store.AddGuests(ctx, []store.NewUser{{Username: "guest", PasswordHash: u.PasswordHash, GroupID: u.Group.ID}},
		at(10, 0)); err != nil {
		t.Fatal(err)
	}
	now = at(10, 30)
	if err := m.Login(ctx, "guest", password, laptop); !errors.Is(err, ErrDisabled) {
		t.Fatalf("expired guest signed in: %v", err)
	}
	now = at(9, 30)
	if err := m.Login(ctx, "guest", password, laptop); err != nil {
		t.Fatal(err)
	}
	now = at(10, 0)
	if err := m.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := fw[laptop]; ok {
		t.Error("expired guest still online")
	}
}
