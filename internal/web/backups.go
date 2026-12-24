package web

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"netration/internal/auth"
	"netration/internal/backup"
)

// These handlers do not use action: it logs the submitted form, which here
// holds access tokens.

type destinationRow struct {
	backup.Destination
	backup.Status
}

func (a *Admin) backupsPage(w http.ResponseWriter, r *http.Request) {
	if a.Backup == nil {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	public, err := a.Backup.PublicKey(ctx)
	if err != nil {
		fail(w, err)
		return
	}
	list, err := a.Backup.Destinations(ctx)
	if err != nil {
		fail(w, err)
		return
	}
	status, err := a.Backup.Statuses(ctx)
	if err != nil {
		fail(w, err)
		return
	}
	var rows []destinationRow
	for _, d := range list {
		rows = append(rows, destinationRow{d, status[d.Name]})
	}
	a.page(w, r, "backups.html", "Backups", map[string]any{
		"PublicKey": public, "Destinations": rows, "Uploading": a.uploading.Load()})
}

// confirm asks for the password again: a console left open must not be enough
// to take a copy of everything elsewhere.
func (a *Admin) confirm(r *http.Request) error {
	s := who(r)
	if !a.auth.limit.allow("confirm " + strings.ToLower(s.name)) {
		return errors.New("too many attempts: wait a minute")
	}
	u, err := a.Sessions.Store.UserByID(r.Context(), s.id)
	if err != nil {
		return err
	}
	if !auth.Verify(u.PasswordHash, r.PostFormValue("current_password")) {
		return errors.New("your password is wrong")
	}
	return nil
}

// refuse reports and logs a failed change.
func (a *Admin) refuse(w http.ResponseWriter, r *http.Request, what string, err error) {
	a.record(who(r).name, "failed: "+what+": "+err.Error(), remoteIP(r))
	http.Error(w, err.Error(), http.StatusBadRequest)
}

func (a *Admin) done(w http.ResponseWriter, r *http.Request, what string) {
	a.record(who(r).name, what, remoteIP(r))
	http.Redirect(w, r, "/admin/backups", http.StatusSeeOther)
}

// ready limits the request body and reports whether backups are available.
func (a *Admin) ready(w http.ResponseWriter, r *http.Request) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if a.Backup == nil {
		http.NotFound(w, r)
		return false
	}
	return true
}

// attach sends data as a file to save.
func attach(w http.ResponseWriter, name string, data []byte) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Write(data)
}

// newBackupKey makes a key pair. The private half is in the response and
// nowhere else, so it can be downloaded only this once.
func (a *Admin) newBackupKey(w http.ResponseWriter, r *http.Request) {
	if !a.ready(w, r) {
		return
	}
	const what = "create backup key"
	if err := a.confirm(r); err != nil {
		a.refuse(w, r, what, err)
		return
	}
	old, err := a.Backup.PublicKey(r.Context())
	if err == nil && old != "" && r.PostFormValue("replace") == "" {
		err = errors.New("there is already a key: tick the box to replace it")
	}
	if err != nil {
		a.refuse(w, r, what, err)
		return
	}
	file, public, err := backup.NewKey(time.Now())
	if err == nil {
		err = a.Backup.SetPublicKey(r.Context(), public)
	}
	if err != nil {
		a.refuse(w, r, what, err)
		return
	}
	a.record(who(r).name, "created a new backup key "+public, remoteIP(r))
	attach(w, "netration-backup-key.txt", []byte(file))
}

func (a *Admin) addDestinations(w http.ResponseWriter, r *http.Request) {
	if !a.ready(w, r) {
		return
	}
	const what = "save backup destinations"
	if err := a.confirm(r); err != nil {
		a.refuse(w, r, what, err)
		return
	}
	names, err := a.Backup.Add(r.Context(), r.PostFormValue("config"))
	if err != nil {
		a.refuse(w, r, what, err)
		return
	}
	a.done(w, r, "saved backup destinations "+strings.Join(names, ", "))
}

func (a *Admin) removeDestination(w http.ResponseWriter, r *http.Request) {
	if !a.ready(w, r) {
		return
	}
	name := clip(r.PostFormValue("name"))
	err := a.confirm(r)
	if err == nil {
		err = a.Backup.Remove(r.Context(), name)
	}
	if err != nil {
		a.refuse(w, r, "remove backup destination "+name, err)
		return
	}
	a.done(w, r, "removed backup destination "+name)
}

// encrypted is a fresh encrypted backup and the name to save it under.
func (a *Admin) encrypted(ctx context.Context) (string, []byte, error) {
	public, err := a.Backup.PublicKey(ctx)
	if err != nil {
		return "", nil, err
	}
	if public == "" {
		return "", nil, errors.New("create a backup key first")
	}
	var data bytes.Buffer
	if err := backup.Encrypt(ctx, a.Backup.DB, public, &data); err != nil {
		return "", nil, err
	}
	return backup.Name(time.Now(), ".age"), data.Bytes(), nil
}

func (a *Admin) downloadBackup(w http.ResponseWriter, r *http.Request) {
	if !a.ready(w, r) {
		return
	}
	name, data, err := a.encrypted(r.Context())
	if err != nil {
		a.refuse(w, r, "download a backup", err)
		return
	}
	a.record(who(r).name, "downloaded an encrypted backup", remoteIP(r))
	// The .txt ending lets phones offer it to other apps.
	attach(w, name+".txt", data)
}

// runBackup sends a backup to the destinations. It carries on after the
// response, as uploads can be slow.
func (a *Admin) runBackup(w http.ResponseWriter, r *http.Request) {
	if !a.ready(w, r) {
		return
	}
	const what = "back up to the destinations now"
	name, data, err := a.encrypted(r.Context())
	if err != nil {
		a.refuse(w, r, what, err)
		return
	}
	if !a.uploading.CompareAndSwap(false, true) {
		a.refuse(w, r, what, errors.New("a backup is already being sent"))
		return
	}
	dir, err := os.MkdirTemp("", "netration-send-")
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, name), data, 0o600)
	}
	if err != nil {
		a.uploading.Store(false)
		os.RemoveAll(dir)
		a.refuse(w, r, what, err)
		return
	}
	go func() {
		defer a.uploading.Store(false)
		defer os.RemoveAll(dir)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		if err := a.Backup.Upload(ctx, filepath.Join(dir, name)); err != nil {
			slog.Error("backup upload failed", "err", err)
		}
	}()
	a.done(w, r, what)
}

// backupProblems are the destinations that are not getting backups.
func (a *Admin) backupProblems(ctx context.Context) []string {
	if a.Backup == nil {
		return nil
	}
	list, err := a.Backup.Destinations(ctx)
	status, errStatus := a.Backup.Statuses(ctx)
	if err := errors.Join(err, errStatus); err != nil {
		return []string{"Backup settings cannot be read: " + err.Error()}
	}
	var out []string
	for _, d := range list {
		s := status[d.Name]
		switch {
		case s.Error != "":
			out = append(out, "The last backup to "+d.Name+" failed. See the Backups page.")
		case !s.Succeeded.IsZero() && time.Since(s.Succeeded) > 48*time.Hour:
			out = append(out, "No backup has reached "+d.Name+" for two days.")
		}
	}
	return out
}
