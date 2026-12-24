package session

import (
	"context"
	"testing"
	"time"
)

func TestRates(t *testing.T) {
	m, fw, _ := setup(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	m.Now = func() time.Time { return now }
	if err := m.Login(ctx, "asha", password, phone); err != nil {
		t.Fatal(err)
	}
	if err := m.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	now = now.Add(5 * time.Second)
	fw.use(phone, 50, 500)
	if err := m.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	var got Rate
	for _, r := range m.Rates() {
		got = r
	}
	if got.Down != 800 || got.Up != 80 {
		t.Fatalf("rate %+v", got)
	}
}
