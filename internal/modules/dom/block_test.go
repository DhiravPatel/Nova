package dom

import (
	"testing"

	"github.com/nova-desktop/nova/internal/entrance"
)

// SEC-10-T10: one path is refused at the web server, and everything else of
// the address stays as it is.
func TestSEC10_T10_OnePathIsRefused(t *testing.T) {
	b := start(t)
	a := b.connected("shop.example.com")
	p := Paths{b.m}
	c := b.system()
	before := len(b.site(a.ID).Routes)
	at, err := p.Block(c, "m1", "https://shop.example.com/.env?x=1")
	if err != nil || at != "shop.example.com" {
		t.Fatal(at, err)
	}
	s := b.site(a.ID)
	if len(s.Routes) != before+1 {
		t.Fatalf("%+v", s.Routes)
	}
	for url, kind := range map[string]string{"https://shop.example.com/.env": entrance.Gone, "https://shop.example.com/.envx": entrance.Ports, "https://shop.example.com/": entrance.Ports} {
		w, err := entrance.Match(s, url)
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		for _, r := range s.Routes {
			if r.ID == w.Rule {
				got = r.Target.Kind
			}
		}
		if got != kind {
			t.Errorf("%s: %s, expected %s", url, got, kind)
		}
	}
	if p.Blocked()["m1"] != "shop.example.com" {
		t.Errorf("%v", p.Blocked())
	}
	// Twice is once, and what has a rule of its own or is not NOVA's stays.
	n := b.version()
	if at, err = p.Block(c, "m1", "https://shop.example.com/.env"); err != nil || at == "" || b.version() != n {
		t.Error(at, err, b.version(), n)
	}
	for _, x := range []string{"https://shop.example.com/.env", "https://other.example.com/.env", "https://shop.example.com/", "https://shop.example.com/a*b", "https://shop.example.com/x/", "::", ""} {
		if at, err = p.Block(c, "m2", x); err != nil || at != "" {
			t.Errorf("%s: %q %v", x, at, err)
		}
	}
	// It stands in the list of routes, where people can keep or remove it.
	if r := b.address(a.ID).Routes; len(r) != before+1 || r[len(r)-1].Target.Kind != closed || r[len(r)-1].Seen.Label != "Closed (410)" {
		t.Errorf("%+v", r)
	}
	if err := p.Unblock(c, "m1"); err != nil || len(b.site(a.ID).Routes) != before || len(p.Blocked()) != 0 {
		t.Fatal(err, b.site(a.ID).Routes)
	}
	if err := p.Unblock(c, "m1"); err != nil {
		t.Error(err)
	}
}
