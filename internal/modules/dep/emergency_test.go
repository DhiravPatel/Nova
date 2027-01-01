package dep

import (
	"testing"
	"time"
)

// IAM-17: messages of a code host start nothing until somebody releases them.
func TestIAM17_WebhooksStop(t *testing.T) {
	b := start(t)
	a := b.app(nil)
	b.release(a, "test", head(b), nil)
	o := b.trigger(a, M{"how": "message"})
	time.Sleep(time.Second) // the first look is over
	w := webhooks{b.m}
	l, err := w.PauseAll(t.Context())
	if err != nil || len(l) != 1 || l[0].Name != a.Name+", test" {
		t.Fatalf("%+v %v", l, err)
	}
	two := b.version("two", "")
	b.message(o.Address, o.Secret, b.push(two))
	time.Sleep(700 * time.Millisecond)
	b.sees(a, "test", "one")
	if again, err := w.PauseAll(t.Context()); err != nil || len(again) != 0 {
		t.Fatalf("%+v %v", again, err)
	}
	if err := w.Release(t.Context(), l[0].ID); err != nil {
		t.Fatal(err)
	}
	b.message(o.Address, o.Secret, b.push(two))
	b.until("the release begins", func() bool { r := b.get(a.ID).Envs[0].Run; return r != nil && r.Origin == "push" })
	if err := w.Release(t.Context(), "gone"); err != nil {
		t.Fatal(err)
	}
}
