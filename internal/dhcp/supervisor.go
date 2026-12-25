package dhcp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"netration/internal/firewall"
)

// Supervisor runs dnsmasq as a child process from a generated configuration,
// restarting it if it stops.
type Supervisor struct {
	LANs []string
	Dir  string    // holds the configuration and lease file; readable by dnsmasq
	Log  io.Writer // receives dnsmasq's log; standard error if nil

	name    string // of the configuration file; "dnsmasq.conf" if empty
	filters []*Supervisor

	mu      sync.Mutex
	cmd     *exec.Cmd
	exited  chan struct{}
	lastErr string
}

func (s *Supervisor) conf() string {
	name := s.name
	if name == "" {
		name = "dnsmasq.conf"
	}
	return filepath.Join(s.Dir, name)
}
func (s *Supervisor) leases() string { return filepath.Join(s.Dir, "dnsmasq.leases") }

// address returns the server's address and prefix on an interface.
func address(name string) (netip.Prefix, error) {
	iface, err := net.InterfaceByName(name)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("interface %s: %w", name, err)
	}
	addrs, err := iface.Addrs()
	if err != nil {
		return netip.Prefix{}, err
	}
	for _, a := range addrs {
		if p, err := netip.ParsePrefix(a.String()); err == nil && p.Addr().Is4() {
			return p, nil
		}
	}
	return netip.Prefix{}, fmt.Errorf("interface %s has no IPv4 address", name)
}

// networks returns every client network, all of which must have an address.
func (s *Supervisor) networks() ([]Network, error) {
	var out []Network
	for _, name := range s.LANs {
		p, err := address(name)
		if err != nil {
			return nil, err
		}
		out = append(out, Network{name, p})
	}
	return out, disjoint(out)
}

// Subnets returns the server's address and prefix on each client network.
func (s *Supervisor) Subnets() ([]netip.Prefix, error) {
	networks, err := s.networks()
	var out []netip.Prefix
	for _, n := range networks {
		out = append(out, n.Gateway)
	}
	return out, err
}

// Run keeps dnsmasq running while a configuration exists, until ctx ends.
func (s *Supervisor) Run(ctx context.Context) {
	for {
		s.mu.Lock()
		if _, err := os.Stat(s.conf()); err == nil && !s.running() {
			if err := s.start(); err != nil {
				slog.Error("dnsmasq", "err", err)
			}
		}
		for _, f := range s.filters {
			if !f.running() {
				if err := f.start(); err != nil {
					slog.Error("filtering dnsmasq", "err", err)
				}
			}
		}
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			s.mu.Lock()
			s.stop()
			for _, f := range s.filters {
				f.stop()
			}
			s.mu.Unlock()
			return
		case <-time.After(5 * time.Second):
		}
	}
}

func (s *Supervisor) running() bool {
	if s.cmd == nil {
		return false
	}
	select {
	case <-s.exited:
		return false
	default:
		return true
	}
}

// start launches dnsmasq and fails if it exits at once, for example because
// another program holds the DNS port. The caller holds mu.
func (s *Supervisor) start() error {
	var output bytes.Buffer
	cmd := exec.Command("dnsmasq", "--keep-in-foreground", "--log-facility=-", "--conf-file="+s.conf())
	startup := &limited{buf: &output, left: 4096}
	log := s.Log
	if log == nil {
		log = os.Stderr
	}
	cmd.Stdout, cmd.Stderr = os.Stdout, &tee{startup, log}
	cmd.SysProcAttr = childAttr()
	if err := cmd.Start(); err != nil {
		s.lastErr = err.Error()
		return err
	}
	exited := make(chan struct{})
	go func() {
		cmd.Wait()
		close(exited)
	}()
	s.cmd, s.exited = cmd, exited
	select {
	case <-exited:
		s.lastErr = strings.TrimSpace(output.String())
		return fmt.Errorf("dnsmasq did not start: %s", s.lastErr)
	case <-time.After(500 * time.Millisecond):
		s.lastErr = ""
		return nil
	}
}

func (s *Supervisor) stop() {
	if !s.running() {
		return
	}
	s.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-s.exited:
	case <-time.After(3 * time.Second):
		s.cmd.Process.Kill()
		<-s.exited
	}
}

// Apply validates and installs c. If dnsmasq will not run with it, the
// previous configuration is restored.
func (s *Supervisor) Apply(ctx context.Context, c Config) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !c.Enabled {
		s.stop()
		if err := os.Remove(s.conf()); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	networks, err := s.networks()
	if err != nil {
		return err
	}
	text, err := Render(c, networks, s.leases())
	if err != nil {
		return err
	}
	next := s.conf() + ".new"
	if err := os.WriteFile(next, []byte(text), 0o644); err != nil {
		return err
	}
	defer os.Remove(next)
	if out, err := exec.CommandContext(ctx, "dnsmasq", "--test", "--conf-file="+next).CombinedOutput(); err != nil {
		return fmt.Errorf("dnsmasq rejected the configuration: %s", bytes.TrimSpace(out))
	}
	previous, previousErr := os.ReadFile(s.conf())
	if err := os.Rename(next, s.conf()); err != nil {
		return err
	}
	s.stop()
	if err := s.start(); err != nil {
		if previousErr != nil {
			return errors.Join(err, os.Remove(s.conf()))
		}
		return errors.Join(err, os.WriteFile(s.conf(), previous, 0o644), s.start())
	}
	return nil
}

// Filter runs one DNS server for each list of blocked domains, numbered from 1,
// and stops any others. A server whose list has not changed is left alone.
func (s *Supervisor) Filter(ctx context.Context, lists [][]string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for len(s.filters) > len(lists) {
		last := s.filters[len(s.filters)-1]
		last.stop()
		s.filters = s.filters[:len(s.filters)-1]
		if err := os.Remove(last.conf()); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if len(lists) == 0 {
		return nil
	}
	gateway, err := address(s.LANs[0])
	if err != nil {
		return err
	}
	// Names and logging are as on the ordinary server.
	main, err := os.ReadFile(s.conf())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for i, domains := range lists {
		if i == len(s.filters) {
			s.filters = append(s.filters, &Supervisor{Dir: s.Dir, Log: s.Log, name: fmt.Sprintf("dnsmasq-filter%d.conf", i+1)})
		}
		f := s.filters[i]
		text, err := RenderFilter(s.LANs, gateway.Addr(), firewall.FilterPort+i+1, string(main), domains)
		if err != nil {
			return err
		}
		if old, err := os.ReadFile(f.conf()); err == nil && string(old) == text && f.running() {
			continue
		}
		if err := os.WriteFile(f.conf(), []byte(text), 0o644); err != nil {
			return err
		}
		f.stop()
		if err := f.start(); err != nil {
			return err
		}
	}
	return nil
}

// Status reports whether dnsmasq is running and what it has leased.
func (s *Supervisor) Status(context.Context) (Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := Status{Running: s.running(), Error: s.lastErr}
	for _, name := range s.LANs {
		p, _ := address(name) // left unset if there is none
		st.Networks = append(st.Networks, Network{name, p})
	}
	if !st.Running {
		return st, nil
	}
	f, err := os.Open(s.leases())
	if errors.Is(err, fs.ErrNotExist) {
		return st, nil
	} else if err != nil {
		return st, err
	}
	defer f.Close()
	st.Leases, err = ParseLeases(f, time.Now())
	return st, err
}
