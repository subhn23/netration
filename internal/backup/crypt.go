// Package backup makes encrypted copies of the database and sends them off the
// server. The gateway holds only the public key, so it cannot read them back.
package backup

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"filippo.io/age"
	"filippo.io/age/armor"

	"netration/internal/store"
)

// NewKey returns a key file to give to the administrator, and the public key
// to keep. The key file works with the age program too.
func NewKey(now time.Time) (file, public string, err error) {
	id, err := age.GenerateX25519Identity()
	if err != nil {
		return "", "", err
	}
	public = id.Recipient().String()
	file = fmt.Sprintf("# NetRation backup key, created %s\n# Keep this safe and off the server. Without it the backups cannot be read.\n# public key: %s\n%s\n",
		now.UTC().Format(time.RFC3339), public, id)
	return file, public, nil
}

// Encrypt writes a current copy of the database at db to w, readable only with
// the private key for public. The output is text, so it can be shared anywhere.
func Encrypt(ctx context.Context, db, public string, w io.Writer) error {
	recipient, err := age.ParseX25519Recipient(public)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "netration-backup-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	plain := filepath.Join(dir, "copy.db")
	if err := store.Backup(ctx, db, plain); err != nil {
		return err
	}
	in, err := os.Open(plain)
	if err != nil {
		return err
	}
	defer in.Close()
	text := armor.NewWriter(w)
	enc, err := age.Encrypt(text, recipient)
	if err != nil {
		return err
	}
	if _, err := io.Copy(enc, in); err != nil {
		return err
	}
	return errors.Join(enc.Close(), text.Close())
}

// Encrypted reports whether the file at path is an encrypted backup.
func Encrypted(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	head := make([]byte, len(armor.Header))
	_, err = io.ReadFull(f, head)
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return false, nil
	}
	return string(head) == armor.Header, err
}

// Decrypt writes the database inside the backup at from to the new file to.
func Decrypt(from, keyFile, to string) (err error) {
	key, err := os.ReadFile(keyFile)
	if err != nil {
		return err
	}
	ids, err := age.ParseIdentities(bytes.NewReader(key))
	if err != nil {
		return fmt.Errorf("%s is not a backup key: %w", keyFile, err)
	}
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	plain, err := age.Decrypt(armor.NewReader(bufio.NewReader(in)), ids...)
	if err != nil {
		if strings.Contains(err.Error(), "no identity matched") {
			return errors.New("this key does not open that backup")
		}
		return err
	}
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			os.Remove(to)
		}
	}()
	_, err = io.Copy(out, plain)
	return errors.Join(err, out.Close())
}
