package seal

import (
	"bytes"
	"testing"
)

func TestSealIsBoundToPurposeAndPlace(t *testing.T) {
	key := bytes.Repeat([]byte{7}, KeySize)
	a, err := New(key, "iam.totp")
	if err != nil {
		t.Fatal(err)
	}
	other, _ := New(key, "scr.value")
	s := a.Seal([]byte("secret"), "ab", "c")
	if v, err := a.Open(s, "ab", "c"); err != nil || string(v) != "secret" {
		t.Fatal(v, err)
	}
	if bytes.Contains(s, []byte("secret")) || bytes.Equal(s, a.Seal([]byte("secret"), "ab", "c")) {
		t.Fatal("not encrypted, or the same nonce twice")
	}
	for _, at := range [][]string{{"a", "bc"}, {"ab"}, {}, {"ab", "c", ""}} {
		if _, err := a.Open(s, at...); err != ErrOpen {
			t.Fatal("opened in a foreign place", at)
		}
	}
	if _, err := other.Open(s, "ab", "c"); err != ErrOpen {
		t.Fatal("opened for a foreign purpose")
	}
	for i := range s {
		x := bytes.Clone(s)
		x[i] ^= 1
		if _, err := a.Open(x, "ab", "c"); err != ErrOpen {
			t.Fatal("changed value was opened", i)
		}
	}
	for n := range len(s) {
		if _, err := a.Open(s[:n], "ab", "c"); err != ErrOpen {
			t.Fatal("shortened value was opened", n)
		}
	}
	if _, err := New(key[:31], "x"); err == nil {
		t.Fatal("short key accepted")
	}
}
