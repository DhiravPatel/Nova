package dom

import (
	"encoding/json"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/preview/gate"
)

const home = "https://nova.example"

// browser is a wish from a page at NOVA's own address.
func (b *bed) browser(role, action string, in any, confirm string, out any) error {
	b.T.Helper()
	b.As(role)
	raw, _ := json.Marshal(in)
	res, err := b.Kit.Do(b.T.Context(), core.Wish{Token: role, Action: action, Input: raw, Confirm: core.Confirm{Object: confirm}, Meta: core.Meta{IP: netip.MustParseAddr("198.51.100.77"), Origin: home, Host: "nova.example", TLS: true, Public: true}})
	if err != nil || out == nil {
		return err
	}
	raw, _ = json.Marshal(res)
	return json.Unmarshal(raw, out)
}

func (b *bed) protect(a Address, more M) error {
	b.T.Helper()
	in := M{"id": a.ID, "name": a.Name, "roles": []string{}, "people": []string{}, "open": []string{}, "passName": false}
	for k, v := range more {
		in[k] = v
	}
	b.own.Confirmed()
	return b.browser("Owner", "domains.protection.set", in, a.Name, nil)
}

func (b *bed) asks(a Address, token string, program bool) gate.Verdict {
	b.T.Helper()
	v, err := b.m.askGate(b.T.Context(), gate.AskIn{Site: a.ID, Token: token, Program: program, Address: "203.0.113.1"})
	if err != nil {
		b.T.Fatal(err)
	}
	return v
}

// comes is the whole way of a person: a pass at NOVA, then the exchange.
func (b *bed) comes(role string, a Address, to string) (gate.Entered, error) {
	b.T.Helper()
	var out struct {
		URL string `json:"url"`
	}
	if err := b.browser(role, "domains.gate.pass", M{"site": a.ID, "to": to}, "", &out); err != nil {
		return gate.Entered{}, err
	}
	u, err := url.Parse(out.URL)
	if err != nil || u.Host != a.Name || u.Scheme != "https" {
		b.T.Fatal(out.URL, err)
	}
	return b.m.enter(b.T.Context(), gate.EnterIn{Site: a.ID, Pass: u.Query().Get("pass"), Address: "203.0.113.1"})
}

func TestDOM08_T01_T11_T12_People(t *testing.T) {
	b := start(t)
	a := b.connected("tool.example")
	if err := b.protect(a, M{"kind": "people", "roles": []string{"Viewer"}, "open": []string{"/health"}, "passName": true}); err != nil {
		t.Fatal(err)
	}
	if g := b.site(a.ID).Gate; g == nil || !g.PassName || !slices.Equal(g.Open, []string{"/health"}) {
		t.Fatalf("%+v", g)
	}
	if l := b.m.siteList(t.Context()); len(l.Sites) != 1 || l.Sites[0].Home != home || l.Sites[0].Kind != people || l.Traffic == nil {
		t.Fatalf("%+v", l)
	}
	if _, err := b.comes("Developer", a, "/"); fault.From(err).Code != "DOM-GATE-CLOSED" {
		t.Fatal(err)
	}
	e, err := b.comes("Viewer", a, "/board?x=1")
	if err != nil || e.To != "/board?x=1" {
		t.Fatal(e, err)
	}
	if v := b.asks(a, e.Token, false); !v.Pass || v.Name != coretest.Account || v.ForMs != 5000 {
		t.Fatalf("%+v", v)
	}
	if b.asks(a, e.Token, true).Pass || b.asks(a, "x", false).Pass || b.asks(a, "", false).Pass {
		t.Fatal("something else passes")
	}
	other := b.connected("other.example")
	if err := b.protect(other, M{"kind": "people", "roles": []string{"Viewer"}}); err != nil {
		t.Fatal(err)
	}
	if b.asks(other, e.Token, false).Pass {
		t.Fatal("the token works at another address")
	}
	// The right ends: at the next question nobody passes.
	b.As("Viewer").SetRole("Guest")
	if b.asks(a, e.Token, false).Pass {
		t.Fatal("still in after the role was taken")
	}
	b.As("Viewer").SetRole("Viewer")
	if !b.asks(a, e.Token, false).Pass {
		t.Fatal("out")
	}
	// The session at NOVA ends: so does the stay, and open passes with it.
	b.w.do(func() { b.w.dead["session-Viewer"] = true })
	if b.asks(a, e.Token, false).Pass {
		t.Fatal("still in after signing out")
	}
	b.As("Viewer").SignOut()
	b.until("the stay is gone", func() bool {
		n := 1
		_ = b.DB().QueryRow(`SELECT count(*) FROM dom_session`).Scan(&n)
		return n == 0
	})
	b.PlantValue("token", e.Token)
	b.NoLeaks()
}

func TestDOM08_PassIsForOneUse(t *testing.T) {
	b := start(t)
	a, c := b.connected("tool.example"), b.connected("two.example")
	for _, x := range []Address{a, c} {
		if err := b.protect(x, M{"kind": "people", "people": []string{"Owner"}}); err != nil {
			t.Fatal(err)
		}
	}
	pass := func() string {
		var out struct{ URL string }
		if err := b.browser("Owner", "domains.gate.pass", M{"site": a.ID, "to": "//evil.example"}, "", &out); err != nil {
			t.Fatal(err)
		}
		_, p, _ := strings.Cut(out.URL, "pass=")
		return p
	}
	enter := func(site, p string) (gate.Entered, error) {
		return b.m.enter(t.Context(), gate.EnterIn{Site: site, Pass: p, Address: "203.0.113.1"})
	}
	p := pass()
	if e, err := enter(a.ID, p); err != nil || e.To != "/" {
		t.Fatal(e, err)
	}
	if _, err := enter(a.ID, p); err == nil {
		t.Fatal("used twice")
	}
	if _, err := enter(c.ID, pass()); err == nil {
		t.Fatal("used at another address")
	}
	p = pass()
	b.w.pass(31 * time.Second)
	if _, err := enter(a.ID, p); err == nil {
		t.Fatal("too old")
	}
	// The gate hangs its mark behind #; without it nobody could come in.
	for in, want := range map[string]string{"/a?b=1": "/a?b=1", "/a#nova-begin=X": "/a#nova-begin=X", "": "/", "//x": "/", "/\\x": "/", "https://x": "/", "/a\r\nb": "/", "/.nova-gate/in?pass=x": "/", "/\tx": "/"} {
		if got := onSite(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

func TestDOM08_T04_T06_PasswordAndPrograms(t *testing.T) {
	dir, w := dirWithKey(t), newWorld(t)
	b := startIn(t, dir, w)
	a := b.connected("tool.example")
	word := b.Plant("gate-password")
	for what, in := range map[string]M{
		"kind": {"kind": "provider"}, "short": {"kind": "password", "password": "short"}, "known": {"kind": "password", "password": "password123"}, "none": {"kind": "password"},
		"nobody": {"kind": "people"}, "role": {"kind": "people", "roles": []string{"King"}}, "person": {"kind": "people", "people": []string{"ghost"}},
		"open": {"kind": "password", "password": word, "open": []string{"no path"}},
	} {
		if err := b.protect(a, in); err == nil {
			t.Errorf("%s was accepted", what)
		}
	}
	if err := b.protect(a, M{"kind": "password", "password": word}); err != nil {
		t.Fatal(err)
	}
	enter := func(p string) (gate.Entered, error) {
		return b.m.enter(t.Context(), gate.EnterIn{Site: a.ID, Password: p, Address: "203.0.113.1"})
	}
	e, err := enter(word)
	if err != nil || !b.asks(a, e.Token, false).Pass {
		t.Fatal(err)
	}
	for range 5 {
		if _, err := enter("wrong"); fault.From(err).Code != "DOM-GATE-REFUSED" {
			t.Fatal(err)
		}
	}
	if _, err := enter("wrong"); fault.From(err).Code != "IAM-WAIT" {
		t.Fatal("not slowed", err)
	}
	b.own.Confirmed()
	var made madeToken
	b.own.Do("domains.protection.token.make", M{"id": a.ID, "name": "Backup Job", "days": 30}, "", &made)
	if v := b.asks(a, made.Token, true); !v.Pass || v.Name != "program-backup-job" {
		t.Fatalf("%+v", v)
	}
	if b.asks(a, made.Token, false).Pass {
		t.Fatal("a token of a program is no stay")
	}
	_ = b.Close()
	b = startIn(t, dir, w)
	var l tokensOut
	b.own.Do("domains.protection.tokens", M{"id": a.ID}, "", &l)
	if len(l.Tokens) != 1 || l.Tokens[0].LastUsed == "" || !b.asks(a, made.Token, true).Pass || !b.asks(a, e.Token, false).Pass {
		t.Fatalf("%+v", l)
	}
	w.pass(8 * 24 * time.Hour)
	if b.asks(a, e.Token, false).Pass || !b.asks(a, made.Token, true).Pass {
		t.Fatal("after a week")
	}
	b.own.Do("domains.protection.token.end", M{"id": a.ID, "token": l.Tokens[0].ID}, "", nil)
	if b.asks(a, made.Token, true).Pass {
		t.Fatal("ended token passes")
	}
	// A new password ends all stays; without protection nothing is left.
	e, _ = enter(word)
	if err := b.protect(a, M{"kind": "password", "password": "another long word 7"}); err != nil || b.asks(a, e.Token, false).Pass {
		t.Fatal("old stay", err)
	}
	if err := b.protect(a, M{"kind": "none"}); err != nil || b.site(a.ID).Gate != nil {
		t.Fatal(err)
	}
	b.PlantValue("token", made.Token)
	b.PlantValue("token", e.Token)
	b.PlantValue("token", word)
	b.NoLeaks()
}

func TestDOM08_T02_T03_T05_WhatToKnow(t *testing.T) {
	b := start(t)
	a := b.connected("tool.example")
	b.w.do(func() { b.w.signIn[3000], b.w.wide = true, "0.0.0.0" })
	var l ProtectionLook
	raw, _ := json.Marshal(M{"id": a.ID, "kind": "people"})
	res, err := b.Kit.Do(t.Context(), core.Wish{Token: "Owner", Action: "domains.protection.look", Input: raw, Meta: core.Meta{IP: netip.MustParseAddr("127.0.0.1"), Origin: "http://localhost:8443", Host: "localhost:8443"}})
	if err != nil {
		t.Fatal(err)
	}
	l = res.(ProtectionLook)
	if !l.OwnSignIn || !l.Tunnel || !l.Able || len(l.SideDoors) != 1 || l.SideDoors[0] != (SideDoor{"0.0.0.0", 3000, "program"}) || !slices.Contains(l.Hints, "tunnel") {
		t.Fatalf("%+v", l)
	}
	b.w.leads("new.example", "203.0.113.200")
	var out addressOut
	b.own.Do("domains.connect", M{"name": "new.example", "www": "none", "target": M{"kind": "port", "port": 3000}}, "", &out)
	if err := b.protect(out.Address, M{"kind": "password", "password": "a long word 7"}); fault.From(err).Code != "DOM-08-E2" {
		t.Fatal(err)
	}
	b.w.do(func() { b.w.server.Can = []string{} })
	b.m.forgetEntrance()
	if err := b.protect(a, M{"kind": "password", "password": "a long word 7"}); fault.From(err).Code != "DOM-NO-GATE" {
		t.Fatal(err)
	}
	// Without a fresh identity check nothing is protected or opened.
	if err := b.browser("Administrator", "domains.protection.set", M{"id": a.ID, "name": a.Name, "kind": "none", "roles": []string{}, "people": []string{}, "open": []string{}, "passName": false}, a.Name, nil); fault.From(err).Code != "IDENTITY" {
		t.Fatal(err, "not asked for the identity")
	}
}
