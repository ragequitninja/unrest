package dest

import (
	"crypto/rand"
	"strings"
)

// keyAlphabet leaves out 0, 1, I and O, which are read for each other, and
// has 32 symbols, so each is 5 random bits.
const keyAlphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"

// keyLen symbols make a 160-bit key, written in groups of four.
const keyLen = 32

func newKey() string {
	b := make([]byte, keyLen)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = keyAlphabet[b[i]%32]
	}
	return group(string(b))
}

// isMade reports whether key is one newKey made.
func isMade(key string) bool {
	plain := strings.ReplaceAll(key, " ", "")
	return len(plain) == keyLen && strings.Trim(plain, keyAlphabet) == "" && group(plain) == key
}

func group(s string) string {
	var g []string
	for i := 0; i < len(s); i += 4 {
		g = append(g, s[i:i+4])
	}
	return strings.Join(g, " ")
}

// keyGuesses are the passwords to try for what the owner typed: a made key
// written as it is made, whatever its spaces and case, then the text as
// typed, for a passphrase of their own.
func keyGuesses(typed string) []string {
	typed = strings.TrimSpace(typed)
	plain := strings.ToUpper(strings.Join(strings.Fields(typed), ""))
	if len(plain) != keyLen || strings.Trim(plain, keyAlphabet) != "" {
		return []string{typed}
	}
	if made := group(plain); made != typed {
		return []string{made, typed}
	}
	return []string{typed}
}
