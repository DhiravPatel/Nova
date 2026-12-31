package iam

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"sort"
	"strings"
)

// leakedList holds the first five bytes of the SHA-256 of frequent leaked
// passwords in lower case, sorted. Made by tools/leaked. Nothing is ever sent
// anywhere to check a password.
//
//go:embed data/leaked.bin
var leakedList []byte

// Leaked is leaked for other modules that store passwords.
func Leaked(password string) bool { return simple(password) || leaked(password) }

// leaked reports whether a password is on the list, also with a different
// case. 40 bits give a false alarm for one password in several millions.
func leaked(password string) bool {
	h := sha256.Sum256([]byte(strings.ToLower(password)))
	n := len(leakedList) / 5
	i := sort.Search(n, func(i int) bool { return bytes.Compare(leakedList[i*5:i*5+5], h[:5]) >= 0 })
	return i < n && bytes.Equal(leakedList[i*5:i*5+5], h[:5])
}

// simple finds passwords that no list needs to name: one or two characters
// repeated, or a run along the alphabet or the digits.
func simple(password string) bool {
	r := []rune(strings.ToLower(password))
	kinds := map[rune]bool{}
	runs := 0
	for i, c := range r {
		kinds[c] = true
		if i > 0 && (c-r[i-1] == 1 || c-r[i-1] == -1 || c == r[i-1]) {
			runs++
		}
	}
	return len(kinds) < 4 || runs >= len(r)-2
}
