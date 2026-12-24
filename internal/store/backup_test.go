package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBackupAndRestore(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path, out := filepath.Join(dir, "live.db"), filepath.Join(dir, "backup.db")

	if Backup(ctx, path, out) == nil {
		t.Fatal("backed up a missing database")
	}
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(st.AddGroup(ctx, Group{Name: "staff", QuotaBytes: 1, Period: "daily", DeviceLimit: 1}))
	must(st.AddUser(ctx, "asha", "hash", 1))
	_, err = st.StartSession(ctx, 1, "aa:aa:aa:aa:aa:01", "10.0.0.1", time.Now())
	must(err)

	must(Backup(ctx, path, out)) // while open
	if info, err := os.Stat(out); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("backup: %v %v", info, err)
	}
	if Backup(ctx, path, out) == nil {
		t.Fatal("overwrote a backup")
	}
	must(st.AddUser(ctx, "later", "hash", 1))

	if _, err := Restore(ctx, out, path); err == nil {
		t.Fatal("restored over a database in use")
	}
	must(st.Close())
	bad := filepath.Join(dir, "bad.db")
	must(os.WriteFile(bad, []byte("not a database"), 0o600))
	if _, err := Restore(ctx, bad, path); err == nil {
		t.Fatal("restored a broken file")
	}

	kept, err := Restore(ctx, out, path)
	must(err)
	for file, users := range map[string]int{path: 1, kept: 2} {
		st, err := Open(file)
		must(err)
		got, err := st.Users(ctx)
		must(err)
		if len(got) != users {
			t.Errorf("%s: %d users, want %d", file, len(got), users)
		}
		active, err := st.ActiveSessions(ctx)
		must(err)
		if file == path && len(active) != 0 {
			t.Error("a restored session is still active")
		}
		must(st.Close())
	}
}
