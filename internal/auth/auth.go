// Package auth hashes and verifies passwords with argon2id.
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"strings"

	"golang.org/x/crypto/argon2"
)

const (
	memoryKiB = 19 * 1024
	passes    = 2
	threads   = 1
	keyLen    = 32
	prefix    = "argon2id$"

	MinPasswordLen = 8
)

// slots bounds concurrent hashing so a burst of logins cannot exhaust memory.
var slots = make(chan struct{}, 4)

func key(password string, salt []byte) []byte {
	slots <- struct{}{}
	defer func() { <-slots }()
	return argon2.IDKey([]byte(password), salt, passes, memoryKiB, threads, keyLen)
}

// Hash returns an encoded salted hash of password.
func Hash(password string) (string, error) {
	if len(password) < MinPasswordLen {
		return "", errors.New("password must be at least 8 characters")
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	enc := base64.RawStdEncoding
	return prefix + enc.EncodeToString(salt) + "$" + enc.EncodeToString(key(password, salt)), nil
}

// Verify reports whether password matches encoded.
func Verify(encoded, password string) bool {
	rest, ok := strings.CutPrefix(encoded, prefix)
	if !ok {
		return false
	}
	saltText, sumText, ok := strings.Cut(rest, "$")
	if !ok {
		return false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(saltText)
	sum, err2 := base64.RawStdEncoding.DecodeString(sumText)
	if err1 != nil || err2 != nil {
		return false
	}
	return subtle.ConstantTimeCompare(key(password, salt), sum) == 1
}
