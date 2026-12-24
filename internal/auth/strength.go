package auth

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// common holds the words most often found at the heart of guessed passwords.
var common = set(`password passwd passw pass qwerty qwertyui qwertyuiop asdfgh asdfghjkl zxcvbn zxcvbnm qazwsx
	qazwsxedc qwertyqwerty passwordpassword welcome welcomeback letmein iloveyou sunshine princess
	football cricket baseball monkey dragon master superman batman trustno starwars whatever freedom shadow
	michael jennifer computer internet network wireless netration admin administrator adminadmin root toor
	changeme changepassword default guest user test testing secret login hello india bharat krishna ganesh
	abc abcd abcdef company office server router`)

func set(words string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(words) {
		m[w] = true
	}
	return m
}

// runs are strings whose slices, either way round, are typed without thought.
var runs = []string{
	"01234567890123456789", "abcdefghijklmnopqrstuvwxyz",
	"qwertyuiopasdfghjklzxcvbnm", "1qaz2wsx3edc4rfv5tgb6yhn", "1q2w3e4r5t6y7u8i9o0p",
}

var leet = strings.NewReplacer("@", "a", "0", "o", "1", "i", "$", "s", "3", "e", "5", "s", "!", "i")

var errGuessable = errors.New("this password is too easy to guess: it is a common word or pattern")

// Check says why password should not be chosen by the named user, or returns
// nil. It asks for length and unpredictability, not for particular kinds of
// character, and it sends the password nowhere.
func Check(password, username string, minLen int) error {
	if len(password) < minLen {
		return fmt.Errorf("the password needs at least %d characters", minLen)
	}
	p := strings.ToLower(password)
	name := strings.ToLower(strings.TrimSpace(username))
	if len(name) >= 3 && strings.Contains(p, name) && len(p)-len(name) < 8 {
		return errors.New("the password must not be built on the username")
	}
	distinct := map[rune]bool{}
	for _, r := range p {
		distinct[r] = true
	}
	if len(distinct) < 5 {
		return errors.New("the password repeats too few characters")
	}
	if len(p) < 12 && strings.IndexFunc(p, func(r rune) bool { return !unicode.IsDigit(r) }) < 0 {
		return errors.New("a password of only digits needs at least 12 of them")
	}
	for _, run := range runs {
		if strings.Contains(run, p) || strings.Contains(reverse(run), p) {
			return errGuessable
		}
	}
	// "P@ssw0rd2024!" is "password" with the usual dressing.
	notLetter := func(r rune) bool { return !unicode.IsLetter(r) }
	core := strings.TrimFunc(p, notLetter)
	for _, c := range []string{p, core, leet.Replace(p), strings.TrimFunc(leet.Replace(core), notLetter)} {
		if common[c] {
			return errGuessable
		}
	}
	return nil
}

func reverse(s string) string {
	b := []byte(s)
	for i, j := 0, len(b)-1; i < j; i, j = i+1, j-1 {
		b[i], b[j] = b[j], b[i]
	}
	return string(b)
}
