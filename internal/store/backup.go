package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// Backup copies the database at path into the new file out. It is safe while
// NetRation is running. The copy holds password hashes, so only its owner may
// read it.
func Backup(ctx context.Context, path, out string) (err error) {
	// Opening a missing database would create an empty one and back that up.
	if _, err := os.Stat(path); err != nil {
		return err
	}
	f, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			os.Remove(out)
		}
	}()
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.ExecContext(ctx, `VACUUM INTO ?`, out)
	return err
}

// Restore replaces the database at path with the backup file from. NetRation
// must be stopped. The database that was there is kept beside it, and its name
// returned. Nobody stays signed in: sign-ins ended since the backup was made
// must not come back.
func Restore(ctx context.Context, from, path string) (kept string, err error) {
	next := path + ".restoring"
	os.Remove(next)
	defer os.Remove(next)
	if err := copyFile(from, next); err != nil {
		return "", err
	}
	if err := prepare(ctx, next); err != nil {
		return "", fmt.Errorf("%s is not a usable NetRation backup: %w", from, err)
	}

	owner, errOld := os.Stat(path)
	switch {
	case errors.Is(errOld, os.ErrNotExist):
		owner, err = os.Stat(filepath.Dir(path))
		if err != nil {
			return "", err
		}
	case errOld != nil:
		return "", errOld
	default:
		if err := unused(ctx, path); err != nil {
			return "", err
		}
		kept = path + ".before-restore"
	}
	// So that a restore run as root leaves a file the web process can write.
	if x, ok := owner.Sys().(*syscall.Stat_t); ok && os.Geteuid() == 0 {
		if err := os.Chown(next, int(x.Uid), int(x.Gid)); err != nil {
			return "", err
		}
	}
	if kept != "" {
		if err := os.Rename(path, kept); err != nil {
			return "", err
		}
	}
	// Left over from the old database, these would be applied to the new one.
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Remove(path + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return kept, err
		}
	}
	return kept, os.Rename(next, path)
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Sync(), out.Close())
}

// prepare checks a copy of a backup and ends everything that was signed in.
func prepare(ctx context.Context, path string) error {
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var result string
	if err := db.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return errors.New(result)
	}
	for _, q := range []string{
		`UPDATE sessions SET ended_at=last_seen, end_reason='restored from backup' WHERE ended_at IS NULL`,
		`UPDATE user_devices SET remembered=0`,
		`DELETE FROM user_logins`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	return db.Close()
}

// unused fails if another process has the database open. It also folds the
// write-ahead log into the file, so the kept copy is complete.
func unused(ctx context.Context, path string) error {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=locking_mode(EXCLUSIVE)")
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, q := range []string{`BEGIN EXCLUSIVE`, `COMMIT`, `PRAGMA wal_checkpoint(TRUNCATE)`} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("cannot lock the database; stop netration-web first: %w", err)
		}
	}
	return db.Close()
}
