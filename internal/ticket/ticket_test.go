package ticket

import (
	"crypto/ed25519"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func setup(t *testing.T) (*Issuer, *Verifier) {
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return NewIssuer(key), NewVerifier(pub, "worker", "asha")
}

var good = Claims{Audience: "worker", Op: "files.list", Account: "asha", Person: "p1"}

func TestAcceptsOnce(t *testing.T) {
	i, v := setup(t)
	tok, _ := i.Issue(good, []byte(`{}`))
	var ok atomic.Int32
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			if _, err := v.Verify(tok, "files.list", []byte(`{}`)); err == nil {
				ok.Add(1)
			}
		})
	}
	wg.Wait()
	if ok.Load() != 1 {
		t.Fatalf("accepted %d times, want exactly once", ok.Load())
	}
}

func TestRefusals(t *testing.T) {
	i, v := setup(t)
	other, _ := setup(t)
	issue := func(i *Issuer, f func(*Claims)) string {
		c := good
		f(&c)
		s, err := i.Issue(c, []byte(`{"a":1}`))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	same := func(*Claims) {}
	late := *i
	late.now = func() time.Time { return time.Now().Add(-Lifetime) }
	early := *i
	early.now = func() time.Time { return time.Now().Add(time.Minute) }
	valid := issue(i, same)
	body, sig, _ := strings.Cut(valid, ".")
	flipped := "A"
	if sig[0] == 'A' {
		flipped = "B"
	}
	cases := map[string]struct{ tok, op, params string }{
		"other audience":  {issue(i, func(c *Claims) { c.Audience = "helper" }), "files.list", `{"a":1}`},
		"other account":   {issue(i, func(c *Claims) { c.Account = "root" }), "files.list", `{"a":1}`},
		"other operation": {valid, "files.delete", `{"a":1}`},
		"other values":    {valid, "files.list", `{"a":2}`},
		"other key":       {issue(other, same), "files.list", `{"a":1}`},
		"expired":         {issue(&late, same), "files.list", `{"a":1}`},
		"from the future": {issue(&early, same), "files.list", `{"a":1}`},
		"spoiled":         {body + "." + flipped + sig[1:], "files.list", `{"a":1}`},
		"empty":           {"", "files.list", `{"a":1}`},
		"dot":             {".", "files.list", `{"a":1}`},
	}
	for name, c := range cases {
		if _, err := v.Verify(c.tok, c.op, []byte(c.params)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := v.Verify(valid, "files.list", []byte(`{"a":1}`)); err != nil {
		t.Errorf("refusals must not use up a valid ticket: %v", err)
	}
}

func FuzzVerify(f *testing.F) {
	pub, _, _ := ed25519.GenerateKey(nil)
	v := NewVerifier(pub, "worker", "asha")
	f.Add("a.b", "op", []byte("{}"))
	f.Fuzz(func(t *testing.T, tok, op string, p []byte) {
		if _, err := v.Verify(tok, op, p); err == nil {
			t.Fatal("accepted a ticket nobody signed")
		}
	})
}
