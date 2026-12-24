package logs

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

const (
	maxPending = 100_000
	batchSize  = 5_000
)

// Shipper queues entries and sends them in the background, so that signing in
// never waits for the log server. Entries are kept while the server is down,
// up to a limit.
type Shipper struct {
	Store Client

	mu      sync.Mutex
	pending []Entry
	dropped int
	lastErr string
}

// Add queues an entry without blocking.
func (s *Shipper) Add(e Entry) {
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pending) >= maxPending {
		s.dropped++
		return
	}
	s.pending = append(s.pending, e)
}

// Flush sends everything queued.
func (s *Shipper) Flush(ctx context.Context) error {
	for {
		s.mu.Lock()
		n := min(len(s.pending), batchSize)
		batch := s.pending[:n:n]
		s.mu.Unlock()
		if n == 0 {
			return nil
		}
		err := s.Store.Insert(ctx, batch)
		s.mu.Lock()
		if err != nil {
			s.lastErr = err.Error()
			s.mu.Unlock()
			return err
		}
		s.pending, s.lastErr = s.pending[n:], ""
		s.mu.Unlock()
	}
}

// State reports the queue, for the admin screen.
func (s *Shipper) State() (waiting, dropped int, lastErr string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.pending), s.dropped, s.lastErr
}

// Run flushes every second until ctx ends.
func (s *Shipper) Run(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	failing := false
	for {
		select {
		case <-ctx.Done():
			last, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			s.Flush(last)
			return
		case <-t.C:
			err := s.Flush(ctx)
			if err != nil && !failing {
				slog.Warn("logs are queued: the log server is not accepting them", "err", err)
			}
			failing = err != nil
		}
	}
}
