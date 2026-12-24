package logs

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

// Retention limits how long, and how much, is kept.
type Retention struct {
	Days  int
	MaxGB int
}

// Validate reports whether r is usable.
func (r Retention) Validate() error {
	if r.Days < 1 || r.Days > 3650 || r.MaxGB < 1 || r.MaxGB > 100_000 {
		return fmt.Errorf("keep logs for 1 to 3650 days, using at least 1 GB")
	}
	return nil
}

// Server runs VictoriaLogs as a child process, listening on this machine only.
type Server struct {
	Binary, Dir, Listen string

	mu      sync.Mutex
	current Retention
	restart chan struct{}
	lastErr string
}

// Configure sets the retention, restarting the server if it changed.
func (s *Server) Configure(r Retention) error {
	if err := r.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current == r {
		return nil
	}
	s.current = r
	if s.restart != nil {
		close(s.restart)
		s.restart = nil
	}
	return nil
}

// Error is why the server is not running, or empty.
func (s *Server) Error() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastErr
}

func (s *Server) setError(msg string) {
	s.mu.Lock()
	s.lastErr = msg
	s.mu.Unlock()
}

// Run keeps the server running until ctx ends. Call Configure first.
func (s *Server) Run(ctx context.Context) {
	for ctx.Err() == nil {
		s.mu.Lock()
		r, restart := s.current, make(chan struct{})
		s.restart = restart
		s.mu.Unlock()

		run, cancel := context.WithCancel(ctx)
		cmd := exec.CommandContext(run, s.Binary,
			"-httpListenAddr="+s.Listen,
			"-storageDataPath="+s.Dir,
			fmt.Sprintf("-retentionPeriod=%dd", r.Days),
			fmt.Sprintf("-retention.maxDiskSpaceUsageBytes=%dGB", r.MaxGB),
			"-loggerLevel=WARN")
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		cmd.SysProcAttr = childAttr()
		// Ask it to stop, so that it saves what it holds in memory.
		cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
		cmd.WaitDelay = 10 * time.Second

		exited := make(chan error, 1)
		if err := cmd.Start(); err != nil {
			exited <- err
		} else {
			s.setError("")
			go func() { exited <- cmd.Wait() }()
		}
		select {
		case err := <-exited:
			if ctx.Err() == nil {
				s.setError(fmt.Sprintf("the log server stopped: %v", err))
				slog.Error("log server stopped", "err", err)
				select {
				case <-ctx.Done():
				case <-restart:
				case <-time.After(5 * time.Second):
				}
			}
		case <-restart:
			cancel()
			<-exited
		case <-ctx.Done():
			<-exited
		}
		cancel()
	}
}
