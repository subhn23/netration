package session

import (
	"time"

	"netration/internal/store"
)

// Rate is how fast a session moved data between its last two readings, in bits
// per second.
type Rate struct {
	Up, Down, LocalUp, LocalDown uint64
}

type reading struct {
	at   time.Time
	rate Rate
}

// measure works out a session's speed from what it used since the last reading.
// The caller holds mu.
func (m *Manager) measure(id int64, used store.Bytes) {
	now := m.now()
	next := reading{at: now}
	if last, ok := m.readings[id]; ok {
		if seconds := now.Sub(last.at).Seconds(); seconds >= 1 {
			per := func(bytes uint64) uint64 { return uint64(float64(bytes) * 8 / seconds) }
			next.rate = Rate{per(used.Up), per(used.Down), per(used.LocalUp), per(used.LocalDown)}
		}
	}
	if m.readings == nil {
		m.readings = map[int64]reading{}
	}
	m.readings[id] = next
}

// Rates is the current speed of each session, by session ID.
func (m *Manager) Rates() map[int64]Rate {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[int64]Rate, len(m.readings))
	for id, r := range m.readings {
		out[id] = r.rate
	}
	return out
}
