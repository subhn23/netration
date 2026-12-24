package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"netration/internal/store"
)

const (
	recipientSetting    = "backup_recipient"
	destinationsSetting = "backup_destinations"
	statusSetting       = "backup_status"
)

// remoteKeep is how many backups stay at each destination.
const remoteKeep = 30

// Runner makes and sends backups.
type Runner struct {
	Store  *store.Store
	DB     string // database file
	Rclone string // program; empty means rclone

	mu sync.Mutex // guards changes to the stored settings, not held while sending
}

// Status is how the last upload to a destination went.
type Status struct {
	Tried, Succeeded time.Time
	Error            string
}

func (r *Runner) setting(ctx context.Context, key string) (string, error) {
	v, err := r.Store.Setting(ctx, key)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	return v, err
}

// PublicKey is what backups are encrypted to, or empty before there is a key.
func (r *Runner) PublicKey(ctx context.Context) (string, error) {
	return r.setting(ctx, recipientSetting)
}

func (r *Runner) SetPublicKey(ctx context.Context, public string) error {
	return r.Store.SetSetting(ctx, recipientSetting, public)
}

func (r *Runner) Destinations(ctx context.Context) ([]Destination, error) {
	text, err := r.setting(ctx, destinationsSetting)
	if err != nil {
		return nil, err
	}
	return Parse(text)
}

// Add saves the destinations in text, replacing any of the same name, and
// returns their names.
func (r *Runner) Add(ctx context.Context, text string) ([]string, error) {
	add, err := Parse(text)
	if err != nil {
		return nil, err
	}
	if len(add) == 0 {
		return nil, errors.New("paste at least one destination")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	list, err := r.Destinations(ctx)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, d := range add {
		names = append(names, d.Name)
		list = append(slices.DeleteFunc(list, func(x Destination) bool { return x.Name == d.Name }), d)
	}
	return names, r.Store.SetSetting(ctx, destinationsSetting, format(list))
}

func (r *Runner) Remove(ctx context.Context, name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	list, err := r.Destinations(ctx)
	if err != nil {
		return err
	}
	rest := slices.DeleteFunc(slices.Clone(list), func(d Destination) bool { return d.Name == name })
	if len(rest) == len(list) {
		return store.ErrNotFound
	}
	return r.Store.SetSetting(ctx, destinationsSetting, format(rest))
}

// Statuses is the last result for each destination, by name.
func (r *Runner) Statuses(ctx context.Context) (map[string]Status, error) {
	out := map[string]Status{}
	text, err := r.setting(ctx, statusSetting)
	if err != nil || text == "" {
		return out, err
	}
	return out, json.Unmarshal([]byte(text), &out)
}

// Upload sends an encrypted backup file to every destination. One failing does
// not stop the others.
func (r *Runner) Upload(ctx context.Context, file string) error {
	// Never send the database as it is.
	if ok, err := Encrypted(file); err != nil || !ok {
		return errors.Join(errors.New("only encrypted backups are uploaded"), err)
	}
	list, err := r.Destinations(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, d := range list {
		tried, token := time.Now(), d.option("token")
		errSend := r.send(ctx, &d, file)
		if errSend != nil {
			errs = append(errs, fmt.Errorf("%s: %w", d.Name, errSend))
		}
		errs = append(errs, r.record(ctx, d, token, tried, errSend))
	}
	return errors.Join(errs...)
}

// record saves how an upload went, and the access token if sending renewed it.
func (r *Runner) record(ctx context.Context, d Destination, oldToken string, tried time.Time, result error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	status, err := r.Statuses(ctx)
	if err != nil {
		return err
	}
	s := status[d.Name]
	s.Tried, s.Error = tried, ""
	if result == nil {
		s.Succeeded = tried
	} else {
		s.Error = clip(result.Error(), 300)
	}
	status[d.Name] = s
	data, err := json.Marshal(status)
	if err != nil {
		return err
	}
	if err := r.Store.SetSetting(ctx, statusSetting, string(data)); err != nil {
		return err
	}
	if d.option("token") == oldToken {
		return nil
	}
	// The list may have changed while sending, so read it again.
	list, err := r.Destinations(ctx)
	if err != nil {
		return err
	}
	for _, x := range list {
		if x.Name == d.Name && x.option("token") == oldToken {
			for j := range x.options {
				if x.options[j][0] == "token" {
					x.options[j][1] = d.option("token")
				}
			}
		}
	}
	return r.Store.SetSetting(ctx, destinationsSetting, format(list))
}

// send copies file to d and prunes old backups there.
func (r *Runner) send(ctx context.Context, d *Destination, file string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	dir, err := os.MkdirTemp("", "netration-rclone-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)

	var conf strings.Builder
	fmt.Fprintf(&conf, "[%s]\ntype = %s\n", d.Name, d.Type)
	for _, o := range d.options {
		if o[0] != "host_key" {
			fmt.Fprintf(&conf, "%s = %s\n", o[0], o[1])
		}
	}
	if d.Type == "sftp" {
		host := d.option("host")
		if port := d.option("port"); port != "" && port != "22" {
			host = "[" + strings.Trim(net.JoinHostPort(host, ""), "[]:") + "]:" + port
		}
		known := filepath.Join(dir, "known_hosts")
		if err := os.WriteFile(known, []byte(host+" "+d.option("host_key")+"\n"), 0o600); err != nil {
			return err
		}
		fmt.Fprintf(&conf, "known_hosts_file = %s\n", known)
	}
	config := filepath.Join(dir, "rclone.conf")
	if err := os.WriteFile(config, []byte(conf.String()), 0o600); err != nil {
		return err
	}

	rclone := func(args ...string) (string, error) {
		program := r.Rclone
		if program == "" {
			program = "rclone"
		}
		cmd := exec.CommandContext(ctx, program,
			append([]string{"--config", config, "--contimeout", "20s", "--retries", "2"}, args...)...)
		var out, errOut bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errOut
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir}
		if err := cmd.Run(); err != nil {
			if errors.Is(err, exec.ErrNotFound) {
				return "", errors.New("rclone is not installed on the server")
			}
			return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(errOut.String()))
		}
		return out.String(), nil
	}
	defer func() {
		if data, err := os.ReadFile(config); err == nil {
			keepToken(d, string(data))
		}
	}()

	remote := d.Name + ":" + d.Folder
	if _, err := rclone("copyto", file, remote+"/"+filepath.Base(file)); err != nil {
		return err
	}
	listing, err := rclone("lsf", "--files-only", remote)
	if err != nil {
		return err
	}
	var old []string
	for _, name := range strings.Split(listing, "\n") {
		if ok, _ := filepath.Match("netration-????????-??????.age", name); ok {
			old = append(old, name)
		}
	}
	slices.Sort(old) // the names sort by date
	for ; len(old) > remoteKeep; old = old[1:] {
		if _, err := rclone("deletefile", remote+"/"+old[0]); err != nil {
			return err
		}
	}
	return nil
}

// keepToken copies a renewed token from rclone's configuration back into d.
func keepToken(d *Destination, conf string) {
	for _, line := range strings.Split(conf, "\n") {
		key, value, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(key) != "token" {
			continue
		}
		for i := range d.options {
			if d.options[i][0] == "token" {
				d.options[i][1] = strings.TrimSpace(value)
			}
		}
	}
}

// Name is the file name for a backup made at t.
func Name(t time.Time, ext string) string {
	return "netration-" + t.UTC().Format("20060102-150405") + ext
}
