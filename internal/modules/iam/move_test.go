package iam

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/modules/iam/iamtest"
)

const newHome = "https://nova.example.com"

// keyAt registers a passkey through a personal link.
func (x *kit) keyAt(b *iamtest.Browser, link string) *iamtest.Device {
	x.t.Helper()
	token := link[strings.LastIndex(link, "/")+1:]
	var o struct {
		Flow    string
		Passkey json.RawMessage
	}
	b.Do(x.t, "iam.move.begin", moveLinkIn{token}, &o)
	d, raw := iamtest.Create(x.t, o.Passkey, b.Meta.Origin)
	b.Do(x.t, "iam.move.finish", moveDone{Token: token, Flow: o.Flow, Name: "Laptop at home", Passkey: raw}, nil)
	return d
}

func (x *kit) confirmApp(b *iamtest.Browser, secret, action string) {
	x.t.Helper()
	x.pass(time.Minute)
	b.Do(x.t, "iam.confirm", ConfirmIn{Action: action, Code: iamtest.Code(x.t, secret, x.m.now())}, nil)
}

// keyOnly is a person whose only way in is a passkey for the old address.
func (x *kit) keyOnly(login, role string) (*iamtest.Browser, *iamtest.Device) {
	x.t.Helper()
	x.person(login, role)
	b := iamtest.Tunnel(x.Kernel)
	x.password(b, login)
	d := x.key(b, func(a string) { x.confirmPassword(b, a) })
	return b, d
}

func (x *kit) moving(b *iamtest.Browser) *MoveState {
	x.t.Helper()
	var out struct{ Move *MoveState }
	b.Do(x.t, "iam.move.get", nil, &out)
	return out.Move
}

func TestIAM16_T01_NobodyIsLockedOut(t *testing.T) {
	x, b, d := ready(t)
	eb, ed := x.keyOnly("eli", "Developer")
	x.person("fay", "Viewer") // has a password only, so nothing changes
	if x.moving(b) != nil {
		t.Fatal("a move that nobody started")
	}
	x.confirmKey(b, d, "iam.move.mine")
	b.Refused(t, "IAM-NO-MOVE", "iam.move.mine", nil)

	s, err := x.m.StartMove(t.Context(), MoveIn{Origin: newHome, Old: []string{"localhost"}, By: "Dana"})
	if err != nil || s.Missing != 2 || len(s.People) != 2 || !s.Passkeys || s.Ask != "next" {
		t.Fatalf("%+v %v", s, err)
	}
	if err := x.m.FinishMove(t.Context(), []string{"localhost"}, false); err == nil || !strings.Contains(err.Error(), "Two people have not registered") {
		t.Fatal(err)
	}
	// The next sign-in at the old address asks.
	var in SignInOut
	eb.Do(t, "iam.passkey.sign-in", PasskeyIn{Passkey: ed.Sign(t, x.challenge(eb), eb.Meta.Origin)}, &in)
	if in.Move == nil || in.Move.Host != "nova.example.com" {
		t.Fatalf("%+v", in)
	}
	x.confirmKey(eb, ed, "iam.move.mine")
	var link MoveLink
	eb.Do(t, "iam.move.mine", nil, &link)
	if !strings.HasPrefix(link.URL, newHome+"/#/move/") || link.Name != "Eli" {
		t.Fatalf("%+v", link)
	}
	if p := x.moving(b); p.People[1].State != "invited" {
		t.Fatalf("%+v", p)
	}
	token := link.URL[strings.LastIndex(link.URL, "/")+1:]
	eb.Refused(t, "IAM-OTHER-ADDRESS", "iam.move.look", moveLinkIn{token})
	n := iamtest.Internet(x.Kernel, "198.51.100.4")
	var l MoveLook
	n.Do(t, "iam.move.look", moveLinkIn{token}, &l)
	if l.Name != "Eli" || !l.Passkeys || l.Host != "nova.example.com" {
		t.Fatalf("%+v", l)
	}
	nd := x.keyAt(n, link.URL)
	n.Do(t, "me.get", nil, nil)
	n.Refused(t, "IAM-16-E2", "iam.move.look", moveLinkIn{token})
	x.byKey(n, nd)
	x.byKey(eb, ed) // the old one still works

	// The Owner does not wait for himself and continues.
	s = x.moving(b)
	if s.Missing != 1 || s.Late == nil || s.Late.Message != "One person has not registered on the new address yet." {
		t.Fatalf("%+v %v", s, s.Late)
	}
	if err := x.m.FinishMove(t.Context(), []string{"localhost"}, true); err != nil {
		t.Fatal(err)
	}
	var a AccountOut
	n.Do(t, "iam.account.get", nil, &a)
	if len(a.Passkeys) != 2 || a.Passkeys[0].Host != "localhost" || a.Passkeys[1].Host != "nova.example.com" {
		t.Fatalf("%+v", a.Passkeys)
	}
	x.pass(6 * 24 * time.Hour)
	x.m.sweep(t.Context())
	if c := x.one(`SELECT count(*) FROM iam_passkey`); c != "3" {
		t.Fatal(c)
	}
	x.pass(25 * time.Hour)
	x.m.sweep(t.Context())
	// Eli's old one is gone. Dana's stays, because it is the last.
	if c := x.one(`SELECT group_concat(host) FROM (SELECT host FROM iam_passkey ORDER BY host)`); c != "localhost,nova.example.com" {
		t.Fatal(c)
	}
	if x.one(`SELECT count(*) FROM iam_move_link WHERE state = 'used'`) != "1" {
		t.Fatal("the link is not used up")
	}
}

func TestIAM16_T03_LinksWorkOnceAndForADay(t *testing.T) {
	x, b, d := ready(t)
	x.keyOnly("eli", "Developer")
	eli := x.one(`SELECT id FROM iam_identity WHERE login = 'eli'`)
	if _, err := x.m.StartMove(t.Context(), MoveIn{Origin: newHome, Old: []string{"localhost"}, Ask: "now"}); err != nil {
		t.Fatal(err)
	}
	invite := func() string {
		x.confirmKey(b, d, "iam.move.invite")
		var l MoveLink
		b.Do(t, "iam.move.invite", map[string]string{"person": eli}, &l)
		return l.URL[strings.LastIndex(l.URL, "/")+1:]
	}
	n := iamtest.Internet(x.Kernel, "198.51.100.4")
	first, second := invite(), invite()
	n.Refused(t, "IAM-16-E2", "iam.move.look", moveLinkIn{first})
	n.Refused(t, "IAM-16-E2", "iam.move.look", moveLinkIn{"short"})
	n.Refused(t, "IAM-16-E2", "iam.move.begin", moveLinkIn{strings.Repeat("a", 43)})
	n.Do(t, "iam.move.look", moveLinkIn{second}, nil)
	if c := x.one(`SELECT count(*) FROM iam_move_link WHERE token IN (?,?)`, first, second); c != "0" {
		t.Fatal("the records hold the link itself")
	}
	x.pass(24*time.Hour + time.Second)
	n.Refused(t, "IAM-16-E2", "iam.move.look", moveLinkIn{second})
	x.byKey(b, d)
	third := invite()
	if err := x.m.FinishMove(t.Context(), []string{"localhost"}, true); err != nil {
		t.Fatal(err)
	}
	// It can also be used after the switch, and a new one can be made.
	n.Do(t, "iam.move.look", moveLinkIn{third}, nil)
	fourth := invite()
	n.Refused(t, "IAM-16-E2", "iam.move.look", moveLinkIn{third})
	x.keyAt(n, "/"+fourth)

	// Someone with fewer rights makes no link for others, and nobody for an Owner.
	g := iamtest.Tunnel(x.Kernel)
	x.person("gil", "Administrator")
	x.password(g, "gil")
	gil := x.app(g, func(a string) { x.confirmPassword(g, a) })
	dana := x.one(`SELECT id FROM iam_identity WHERE login = 'dana'`)
	x.confirmApp(g, gil, "iam.move.invite")
	g.Refused(t, "IAM-MORE-RIGHTS", "iam.move.invite", map[string]string{"person": dana})
}

func TestIAM16_T05_ABareNumber(t *testing.T) {
	x, b, d := ready(t)
	if _, err := x.m.StartMove(t.Context(), MoveIn{Origin: "https://203.0.113.9", Old: []string{"localhost"}}); err != nil {
		t.Fatal(err)
	}
	if s := x.moving(b); s.Passkeys {
		t.Fatalf("%+v", s)
	}
	// Dana has a password but no app, so the passkey was the only strong way.
	x.confirmKey(b, d, "iam.move.mine")
	var link MoveLink
	b.Do(t, "iam.move.mine", nil, &link)
	token := link.URL[strings.LastIndex(link.URL, "/")+1:]
	n := iamtest.Internet(x.Kernel, "198.51.100.4")
	n.Meta.Host, n.Meta.Origin = "203.0.113.9", "https://203.0.113.9"
	var l MoveLook
	n.Do(t, "iam.move.look", moveLinkIn{token}, &l)
	if l.Passkeys || !l.Password {
		t.Fatalf("%+v", l)
	}
	var o moveBegun
	n.Do(t, "iam.move.begin", moveLinkIn{token}, &o)
	if o.App == nil || o.Passkey != nil {
		t.Fatalf("%+v", o)
	}
	n.Refused(t, "IAM-03-E1", "iam.move.finish", moveDone{Token: token, Code: "000000"})
	n.Do(t, "iam.move.finish", moveDone{Token: token, Code: iamtest.Code(t, o.App.Secret, x.m.now())}, nil)
	n.Do(t, "me.get", nil, nil)
	if s := x.moving(b); s.Missing != 0 || s.Late != nil {
		t.Fatalf("%+v", s)
	}
	if err := x.m.FinishMove(t.Context(), nil, false); err != nil {
		t.Fatal(err)
	}
}

func TestIAM16_T06_UnfittingValues(t *testing.T) {
	x, _, _ := ready(t)
	for _, in := range []MoveIn{{Origin: "http://nova.example.com"}, {Origin: "https://"}, {Origin: newHome + "/x"}, {Origin: "https://a:b@nova.example.com"}, {Origin: newHome, Ask: "later"}} {
		if _, err := x.m.StartMove(t.Context(), in); err == nil {
			t.Errorf("accepted: %+v", in)
		}
	}
	if err := x.m.FinishMove(t.Context(), nil, true); err == nil {
		t.Error("finished without a move")
	}
	if _, err := x.m.StartMove(t.Context(), MoveIn{Origin: newHome}); err != nil {
		t.Fatal(err)
	}
	if err := x.m.StopMove(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s, err := x.m.Moving(t.Context()); err != nil || s != nil {
		t.Fatalf("%+v %v", s, err)
	}
}
