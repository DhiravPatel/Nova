package iam

import (
	"crypto/rand"
	"math/big"
	"strings"
)

// letters for codes that people read aloud and type: no I, L, O, U, 0 and 1.
const letters = "23456789ABCDEFGHJKMNPQRSTVWXYZ"

// NewCode returns random groups of four letters, 4.9 bits each.
func NewCode(groups int) string {
	var b strings.Builder
	max := big.NewInt(int64(len(letters)))
	for i := range groups * 4 {
		if i > 0 && i%4 == 0 {
			b.WriteByte('-')
		}
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			panic(err)
		}
		b.WriteByte(letters[n.Int64()])
	}
	return b.String()
}

// TidyCode accepts what people type: small letters, spaces and dashes. It
// returns "" if the rest cannot be a code with that many groups.
func TidyCode(s string, groups int) string {
	if len(s) > 100 {
		return ""
	}
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		switch {
		case r == '-' || r == ' ' || r == '\t' || r == '\u00a0' || r == '\u2013' || r == '\u2011' || r == '\n' || r == '\r':
		case r < 128 && strings.ContainsRune(letters, r):
			b.WriteRune(r)
		default:
			return ""
		}
	}
	if b.Len() != groups*4 {
		return ""
	}
	return b.String()
}
