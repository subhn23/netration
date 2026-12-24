package session

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"netration/internal/firewall"
	"netration/internal/sites"
	"netration/internal/store"
)

// BlockedSets lists the distinct sets of blocked website kinds among groups. A
// set's place in the list, counted from 1, is the number of its DNS server.
func BlockedSets(groups []store.Group) []string {
	var out []string
	for _, g := range groups {
		if g.Blocked != "" && !slices.Contains(out, g.Blocked) {
			out = append(out, g.Blocked)
		}
	}
	slices.Sort(out)
	return out
}

// filterOf is the DNS server for a group, or 0 for the ordinary one.
func (m *Manager) filterOf(ctx context.Context, g store.Group) (int, error) {
	if g.Blocked == "" || m.filterProblem.Load() != nil {
		return 0, nil
	}
	groups, err := m.Store.Groups(ctx)
	if err != nil {
		return 0, err
	}
	n := slices.Index(BlockedSets(groups), g.Blocked) + 1
	if n > firewall.MaxFilters {
		n = 0
	}
	return n, nil
}

// setFilters brings the filtering DNS servers up to date. If that fails, nobody
// is sent to them, since a missing server would leave devices with no DNS.
func (m *Manager) setFilters(ctx context.Context) error {
	if m.DNSFilters == nil {
		return nil
	}
	groups, err := m.Store.Groups(ctx)
	if err != nil {
		return err
	}
	text, err := m.Store.Setting(ctx, sites.RulesSetting)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	custom, err := sites.ParseRules(text)
	if err != nil {
		return err
	}
	lists := [][]string{}
	for _, set := range BlockedSets(groups) {
		if len(lists) < firewall.MaxFilters {
			lists = append(lists, sites.DomainsIn(strings.Split(set, "\n"), custom))
		}
	}
	if err := m.DNSFilters(ctx, lists); err != nil {
		problem := err.Error()
		m.filterProblem.Store(&problem)
		return fmt.Errorf("websites are not being blocked: %w", err)
	}
	m.filterProblem.Store(nil)
	return nil
}

// FilterProblem says why websites are not being blocked, or returns "".
func (m *Manager) FilterProblem() string {
	if p := m.filterProblem.Load(); p != nil {
		return *p
	}
	return ""
}
