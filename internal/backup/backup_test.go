package backup

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"netration/internal/store"
)

func TestParse(t *testing.T) {
	good := "[box]\ntype = sftp\nhost = h\nuser = u\npass = p\nhost_key = ssh-ed25519 AAAA\n[g]\ntype=drive\ntoken={\"a\":\"b=c\"}\nfolder = /x/y/\n"
	list, err := Parse(good)
	if err != nil || len(list) != 2 || list[1].Folder != "x/y" || list[1].option("token") != `{"a":"b=c"}` {
		t.Fatalf("%+v %v", list, err)
	}
	if again, err := Parse(format(list)); err != nil || format(again) != format(list) {
		t.Fatalf("does not round trip: %v", err)
	}
	for _, bad := range []string{
		"type = drive",
		"[a]\ntype = local",
		"[a]\ntype = alias\nremote = /etc",
		"[a]\ntype = sftp\nhost=h\nuser=u\npass=p", // no host key
		"[a]\ntype = sftp\nhost=h\nuser=u\npass=p\nhost_key=k v\nssh = sh -c id",
		"[a]\ntype = webdav\nbearer_token_command = id",
		"[a]\ntype = drive\nservice_account_file = /etc/passwd",
		"[a]\ntype = drive\nfolder = ../x",
		"[a b]\ntype = drive",
		"[a]\ntype = drive\n[a]\ntype = drive",
	} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestEncryptAndUpload(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db := filepath.Join(dir, "live.db")
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	key, public, err := NewKey(time.Now())
	must(err)
	other, _, err := NewKey(time.Now())
	must(err)
	keyFile, otherFile := filepath.Join(dir, "key.txt"), filepath.Join(dir, "other.txt")
	must(os.WriteFile(keyFile, []byte(key), 0o600))
	must(os.WriteFile(otherFile, []byte(other), 0o600))

	file := filepath.Join(dir, Name(time.Now(), ".age"))
	f, err := os.Create(file)
	must(err)
	must(Encrypt(ctx, db, public, f))
	must(f.Close())
	if ok, err := Encrypted(file); !ok || err != nil {
		t.Fatal("not encrypted", err)
	}
	if ok, _ := Encrypted(db); ok {
		t.Fatal("plain database reported as encrypted")
	}
	plain := filepath.Join(dir, "plain.db")
	if Decrypt(file, otherFile, plain) == nil {
		t.Fatal("another key opened the backup")
	}
	must(Decrypt(file, keyFile, plain))
	if data, _ := os.ReadFile(plain); !strings.HasPrefix(string(data), "SQLite format 3") {
		t.Fatal("not a database")
	}

	// A pretend rclone that copies into a folder and renews the token.
	sent := filepath.Join(dir, "sent")
	must(os.Mkdir(sent, 0o700))
	script := filepath.Join(dir, "rclone")
	must(os.WriteFile(script, []byte(`#!/bin/sh
config=$2; shift 6
case $config$1 in *rclone.confcopyto)
	grep -q '^\[broken\]' "$config" && { echo "no route to host" >&2; exit 1; }
	cp "$2" '`+sent+`'/
	sed 's/^token = old$/token = renewed/' "$config" >"$config.n" && mv "$config.n" "$config" ;;
*lsf) ls '`+sent+`' ;;
*deletefile) rm '`+sent+`'/"${2##*/}" ;;
esac
`), 0o700))
	r := &Runner{Store: st, DB: db, Rclone: script}
	_, err = r.Add(ctx, "[broken]\ntype = drive\ntoken = old\n[good]\ntype = dropbox\ntoken = old\n")
	must(err)
	for i := range remoteKeep {
		must(os.WriteFile(filepath.Join(sent, Name(time.Unix(int64(i), 0), ".age")), nil, 0o600))
	}
	if r.Upload(ctx, db) == nil {
		t.Fatal("uploaded an unencrypted database")
	}
	if err := r.Upload(ctx, file); err == nil || !strings.Contains(err.Error(), "no route to host") {
		t.Fatalf("upload: %v", err)
	}
	status, err := r.Statuses(ctx)
	must(err)
	if status["broken"].Error == "" || status["good"].Error != "" || status["good"].Succeeded.IsZero() {
		t.Errorf("status: %+v", status)
	}
	list, err := r.Destinations(ctx)
	must(err)
	if list[1].option("token") != "renewed" || list[0].option("token") != "old" {
		t.Error("renewed token not kept")
	}
	left, _ := os.ReadDir(sent)
	if len(left) != remoteKeep {
		t.Errorf("%d backups kept", len(left))
	}
}
