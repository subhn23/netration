package session

import (
	"context"
	"errors"
	"slices"
	"testing"

	"netration/internal/store"
)

func TestBlockedKindsSendAGroupToAFilteringServer(t *testing.T) {
	ctx := context.Background()
	m, _, u := setup(t)
	clear(limits)
	var lists [][]string
	m.DNSFilters = func(_ context.Context, l [][]string) error { lists = l; return nil }
	check(t, m.Connect(ctx, u.ID, phone))

	rules := store.Rules{ExhaustAction: store.Block, Blocked: "Gambling"}
	check(t, m.Store.SetGroupRules(ctx, u.Group.ID, rules))
	check(t, m.Tick(ctx))
	if len(lists) != 1 || !slices.Contains(lists[0], "bet365.com") || slices.Contains(lists[0], "youtube.com") {
		t.Fatalf("lists: %v", lists)
	}
	if limits[phone].Filter != 1 {
		t.Errorf("filter: %d", limits[phone].Filter)
	}

	// Without a working server, nobody is sent to it.
	m.DNSFilters = func(context.Context, [][]string) error { return errors.New("port in use") }
	if m.Tick(ctx) == nil || m.FilterProblem() == "" {
		t.Error("the failure was not reported")
	}
	if limits[phone].Filter != 0 {
		t.Errorf("still filtered: %d", limits[phone].Filter)
	}

	m.DNSFilters = func(_ context.Context, l [][]string) error { lists = l; return nil }
	check(t, m.Tick(ctx))
	if limits[phone].Filter != 1 || m.FilterProblem() != "" {
		t.Errorf("not restored: %d", limits[phone].Filter)
	}
	rules.Blocked = ""
	check(t, m.Store.SetGroupRules(ctx, u.Group.ID, rules))
	check(t, m.Tick(ctx))
	if len(lists) != 0 || limits[phone].Filter != 0 {
		t.Errorf("still blocking: %v, filter %d", lists, limits[phone].Filter)
	}
}
