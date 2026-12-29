package iam

import (
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/iam/iamtest"
)

func TestIAM01_T01_PasskeyOpensASession(t *testing.T) {
	x, _, d := ready(t)
	b := iamtest.Tunnel(x.Kernel)
	x.byKey(b, d)
	var me MeOut
	b.Do(t, "me.get", nil, &me)
	if me.Person.Name != "Dana" || me.Roles[0] != "Owner" || me.Session.ConfirmedUntil != "" || me.Server.Mode != "tunnel" {
		t.Fatalf("%+v", me)
	}
	if b.MaxAge != 0 {
		t.Fatal("without 'stay signed in' the cookie must end with the browser")
	}
	var out SignInOut
	b.Do(t, "iam.passkey.sign-in", PasskeyIn{Passkey: d.Sign(t, x.challenge(b), origin), Stay: true}, &out)
	if b.MaxAge != 30*24*time.Hour {
		t.Fatal(b.MaxAge)
	}
	if n := x.one(`SELECT count(*) FROM iam_session WHERE token IS NOT NULL AND length(token) = 32`); n != "2" {
		t.Fatalf("%s sessions; the one that was replaced must have ended", n)
	}
	if strings.Contains(x.one(`SELECT group_concat(hex(token)) FROM iam_session`), b.Token) {
		t.Fatal("the reference is stored in clear")
	}
}

func TestIAM01_T02_ForeignPasskeysAreRefused(t *testing.T) {
	x, _, d := ready(t)
	b := iamtest.Tunnel(x.Kernel)
	try := func(name, code string, change func(*iamtest.Device)) {
		t.Helper()
		e := *d
		change(&e)
		e.Count = d.Count + 1
		f := b.Refused(t, code, "iam.passkey.sign-in", PasskeyIn{Passkey: e.Sign(t, x.challenge(b), origin)})
		if b.Token != "" {
			t.Fatalf("%s: got a session with %+v", name, f)
		}
	}
	try("foreign page", "IAM-01-E1", func(e *iamtest.Device) { e.Origin = "http://localhost:9999" })
	try("foreign host", "IAM-01-E1", func(e *iamtest.Device) { e.Origin = "http://evil.example" })
	try("other relying party", "IAM-01-E1", func(e *iamtest.Device) { e.RPID = "evil.example" })
	try("nobody there", "IAM-01-E1", func(e *iamtest.Device) { e.Absent = true })
	try("not verified", "IAM-01-E1", func(e *iamtest.Device) { e.NoVerify = true })
	try("unknown passkey", "IAM-01-E1", func(e *iamtest.Device) { e.ID = make([]byte, 32) })
	try("unknown person", "IAM-01-E1", func(e *iamtest.Device) { e.Handle = make([]byte, 32) })
	other, _ := iamtest.Create(t, json.RawMessage(`{"challenge":"AAAA","rp":{"id":"localhost"},"user":{"id":"AAAA"}}`), origin)
	try("other key", "IAM-01-E1", func(e *iamtest.Device) { id, h := e.ID, e.Handle; *e = *other; e.ID, e.Handle = id, h })
	x.byKey(b, d) // the real one still works
	for _, raw := range []string{`null`, `{}`, `[]`, `"x"`, `{"id":"","response":{}}`, `{"a":"` + strings.Repeat("x", 40<<10) + `"}`} {
		b.Refused(t, "INVALID", "iam.passkey.sign-in", map[string]any{"passkey": json.RawMessage(raw)})
	}
}

func TestIAM01_T03_ChallengesAreShortAndSingleUse(t *testing.T) {
	x, owner, d := ready(t)
	b := iamtest.Tunnel(x.Kernel)
	late := d.Sign(t, x.challenge(b), origin)
	x.mono.Add(int64(challengeLife + time.Second))
	b.Refused(t, "IAM-01-E2", "iam.passkey.sign-in", PasskeyIn{Passkey: late})

	signed := d.Sign(t, x.challenge(b), origin)
	b.Do(t, "iam.passkey.sign-in", PasskeyIn{Passkey: signed}, nil)
	thief := iamtest.Tunnel(x.Kernel)
	thief.Refused(t, "IAM-01-E2", "iam.passkey.sign-in", PasskeyIn{Passkey: signed})
	x.set(-time.Hour) // a clock that goes back does not make it new
	thief.Refused(t, "IAM-01-E2", "iam.passkey.sign-in", PasskeyIn{Passkey: signed})
	x.set(time.Hour)

	thief.Refused(t, "IAM-01-E2", "iam.passkey.sign-in", PasskeyIn{Passkey: d.SignChallenge(t, strings.Repeat("A", 75), origin)})
	// A signature for an identity check is no sign-in, and the other way round.
	var o struct{ Passkey json.RawMessage }
	owner.Do(t, "iam.confirm.options", ConfirmOptionsIn{"tst.destroy"}, &o)
	thief.Refused(t, "IAM-01-E2", "iam.passkey.sign-in", PasskeyIn{Passkey: d.Sign(t, o.Passkey, origin)})
	owner.Refused(t, "IAM-01-E2", "iam.confirm", ConfirmIn{Action: "tst.destroy", Passkey: d.Sign(t, x.challenge(b), origin)})
	owner.Do(t, "iam.confirm.options", ConfirmOptionsIn{"tst.destroy"}, &o)
	owner.Refused(t, "IAM-01-E2", "iam.confirm", ConfirmIn{Action: "tst.critical", Passkey: d.Sign(t, o.Passkey, origin)})

	// Many at the same moment: one gets in.
	signed = d.Sign(t, x.challenge(b), origin)
	var in atomic.Int32
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			if _, err := iamtest.Tunnel(x.Kernel).Try("iam.passkey.sign-in", PasskeyIn{Passkey: signed}); err == nil {
				in.Add(1)
			}
		})
	}
	wg.Wait()
	if in.Load() != 1 {
		t.Fatalf("one signature opened %d sessions", in.Load())
	}
}

func TestIAM01_T04_ACopiedPasskeyIsBlocked(t *testing.T) {
	x, owner, d := ready(t)
	b := iamtest.Tunnel(x.Kernel)
	d.Count = 10
	x.byKey(b, d)
	d.Count = 3
	copied := iamtest.Tunnel(x.Kernel)
	copied.Refused(t, "IAM-01-E3", "iam.passkey.sign-in", PasskeyIn{Passkey: d.Sign(t, x.challenge(b), origin)})
	d.Count = 100 // the real one is blocked too, because nobody can tell them apart
	copied.Refused(t, "IAM-01-E3", "iam.passkey.sign-in", PasskeyIn{Passkey: d.Sign(t, x.challenge(b), origin)})
	var a AccountOut
	owner.Do(t, "iam.account.get", nil, &a)
	if !a.Passkeys[0].Blocked {
		t.Fatal("not marked")
	}
	if x.exec(`UPDATE iam_passkey SET blocked = 0`) == nil {
		t.Fatal("the database lets a blocked passkey live again")
	}
}

func TestIAM01_T05_SeveralPasskeys(t *testing.T) {
	x, b, first := ready(t)
	second := x.key(b, func(a string) { x.confirmKey(b, first, a) })
	var a AccountOut
	b.Do(t, "iam.account.get", nil, &a)
	if len(a.Passkeys) != 2 || !a.Passkeys[0].Here || a.Passkeys[1].Name != "Laptop" {
		t.Fatalf("%+v", a.Passkeys)
	}
	x.pass(10 * time.Minute)
	b.Refused(t, "IDENTITY", "iam.passkey.remove", idIn{a.Passkeys[0].ID})
	x.confirmKey(b, second, "iam.passkey.remove")
	b.Do(t, "iam.passkey.remove", idIn{a.Passkeys[0].ID}, nil)
	iamtest.Tunnel(x.Kernel).Refused(t, "IAM-01-E1", "iam.passkey.sign-in", PasskeyIn{Passkey: first.Sign(t, x.challenge(b), origin)})
	// The last strong method stays, and nobody else's can be reached.
	b.Refused(t, "IAM-LAST-METHOD", "iam.passkey.remove", idIn{a.Passkeys[1].ID})
	x.person("sam", "Developer")
	sam := iamtest.Tunnel(x.Kernel)
	x.password(sam, "sam")
	x.confirmPassword(sam, "iam.passkey.remove")
	sam.Refused(t, "NOT-FOUND", "iam.passkey.remove", idIn{a.Passkeys[1].ID})
	sam.Refused(t, "NOT-FOUND", "iam.passkey.rename", map[string]string{"id": a.Passkeys[1].ID, "name": "Mine"})
}

func TestIAM01_T07_ABareNumberHasNoPasskeys(t *testing.T) {
	x := newKit(t)
	b := iamtest.Tunnel(x.Kernel)
	for _, h := range []string{"127.0.0.1:8443", "[::1]:8443", "192.0.2.7", ""} {
		b.Meta.Host, b.Meta.Origin = h, "http://"+h
		b.Refused(t, "IAM-NO-PASSKEYS", "iam.passkey.challenge", nil)
	}
	// Plain http over an open address accepts no secret at all.
	p := iamtest.Internet(x.Kernel, "198.51.100.7")
	p.Meta.TLS = false
	p.Refused(t, "IAM-UNSAFE", "iam.password.sign-in", PasswordIn{Login: "dana", Password: secretWord})
	p.Refused(t, "IAM-UNSAFE", "iam.passkey.sign-in", map[string]any{"passkey": map[string]any{}})
	p.Refused(t, "IAM-UNSAFE", "iam.second-factor", SecondIn{Ticket: "x", Kind: "app", Code: "123456"})
}

func TestIAM01_T09_Record(t *testing.T) {
	x, _, d := ready(t)
	b := iamtest.Tunnel(x.Kernel)
	b.Refused(t, "IAM-02-E1", "iam.password.sign-in", PasswordIn{Login: "Typed-Secret", Password: "also-a-secret"})
	x.byKey(b, d)
	all := audit(t, x)
	if strings.Contains(all, "typed-secret") || strings.Contains(strings.ToLower(all), "also-a-secret") {
		t.Fatal("typed text is in the audit log")
	}
	for _, want := range []string{`"method":"passkey"`, `"reason":"credentials"`, "Chrome"} {
		if !strings.Contains(all, want) {
			t.Fatalf("%s is missing in\n%s", want, all)
		}
	}
}

func TestIAM02_T01_PasswordAndCode(t *testing.T) {
	x := newKit(t)
	x.person("dana", "Owner")
	setup := iamtest.Tunnel(x.Kernel)
	if out := x.password(setup, " DANA "); !out.Done { // letter case does not matter
		t.Fatal("not signed in")
	}
	secret := x.app(setup, func(a string) { x.confirmPassword(setup, a) })
	b := iamtest.Tunnel(x.Kernel)
	out := x.password(b, "dana")
	if out.Done || out.Need != "second-factor" || b.Token != "" || len(out.Methods) != 1 {
		t.Fatalf("%+v", out)
	}
	code := iamtest.Code(t, secret, x.m.now())
	b.Do(t, "iam.second-factor", SecondIn{Ticket: out.Ticket, Kind: "app", Code: code[:3] + " " + code[3:]}, &out)
	if !out.Done || b.Token == "" {
		t.Fatalf("%+v", out)
	}
	// The same code a second time, also with a new password step.
	c := iamtest.Tunnel(x.Kernel)
	again := x.password(c, "dana")
	c.Refused(t, "IAM-02-E2", "iam.second-factor", SecondIn{Ticket: again.Ticket, Kind: "app", Code: code})
	x.set(-90 * time.Second)
	x.set(90 * time.Second)
	c.Refused(t, "IAM-02-E2", "iam.second-factor", SecondIn{Ticket: again.Ticket, Kind: "app", Code: code})
}

func TestIAM02_T01_OneCodeInParallel(t *testing.T) {
	x := newKit(t)
	x.person("dana", "Owner")
	b := iamtest.Tunnel(x.Kernel)
	x.password(b, "dana")
	secret := x.app(b, func(a string) { x.confirmPassword(b, a) })
	ticket := x.password(iamtest.Tunnel(x.Kernel), "dana").Ticket
	code := iamtest.Code(t, secret, x.m.now())
	var in atomic.Int32
	var wg sync.WaitGroup
	for range 3 { // more would run into the pause
		wg.Go(func() {
			if _, err := iamtest.Tunnel(x.Kernel).Try("iam.second-factor", SecondIn{Ticket: ticket, Kind: "app", Code: code}); err == nil {
				in.Add(1)
			}
		})
	}
	wg.Wait()
	if in.Load() != 1 {
		t.Fatalf("%d sessions with one code", in.Load())
	}
}

// The smallest cost that OWASP names for Argon2id is 19 MiB with two passes,
// or the same work in another split; two at once have to fit into 1 GB.
func TestIAM02_CostOfAHash(t *testing.T) {
	if p := realPassword; p.memory*p.passes < 19<<10*2 || p.memory < 19<<10 || p.memory*atOnce > 128<<10 {
		t.Fatal(p)
	}
	if p := realRecovery; p.memory < 16<<10 {
		t.Fatal(p)
	}
}

func TestIAM02_T02_NothingRevealsWhoHasAnAccount(t *testing.T) {
	x := newKit(t)
	x.person("dana", "Owner")
	b := iamtest.Tunnel(x.Kernel)
	read := func(login string) *fault.Fault {
		return b.Refused(t, "IAM-02-E1", "iam.password.sign-in", PasswordIn{Login: login, Password: "wrong wrong wrong"})
	}
	if a, c := read("dana"), read("nobody"); a.Error() != c.Error() || a.Message != c.Message || len(a.Data) != len(c.Data) {
		t.Fatalf("%+v and %+v", a, c)
	}
	// The same number of attempts before the pause, and the same pause.
	count := func(login string) (n int, wait any) {
		b := iamtest.Internet(x.Kernel, "198.51.100.20")
		for {
			_, err := b.Try("iam.password.sign-in", PasswordIn{Login: login, Password: "wrong wrong wrong"})
			if f := fault.From(err); f.Code == "IAM-WAIT" {
				return n, f.Message
			}
			n++
		}
	}
	n1, w1 := count("dana")
	n2, w2 := count("somebody-else")
	if n1 != n2 || w1 != w2 || n1 != free {
		t.Fatal(n1, n2, w1, w2)
	}
	realHashes(t)
	// Time: the best of seven of both differs by less than half. The hash is the
	// same work; the bound is wide because the machine is shared.
	med := func(login string) time.Duration {
		var all []time.Duration
		for range 7 {
			x.pass(25 * time.Hour)
			at := time.Now()
			read(login)
			all = append(all, time.Since(at))
		}
		least := all[0]
		for _, d := range all {
			least = min(least, d)
		}
		return least
	}
	_, _ = b.Try("iam.password.sign-in", PasswordIn{Login: "dana", Password: secretWord}) // renews the small hash
	known, unknown := med("dana"), med("nobody")
	t.Logf("known name %v, unknown name %v", known, unknown)
	if known > 2*unknown || unknown > 2*known {
		t.Errorf("known %v, unknown %v", known, unknown)
	}
}

func TestIAM02_T04_SuspendedIsSaidOnlyAfterTheRightPassword(t *testing.T) {
	x := newKit(t)
	x.person("dana", "Owner")
	id := x.person("sam", "Developer")
	b := iamtest.Tunnel(x.Kernel)
	x.password(b, "sam")
	if err := x.exec(`UPDATE iam_identity SET state = 'suspended' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	b.Refused(t, "SIGNED-OUT", "me.get", nil) // the trigger has ended the session
	b.Refused(t, "IAM-02-E1", "iam.password.sign-in", PasswordIn{Login: "sam", Password: "wrong wrong wrong"})
	b.Refused(t, "IAM-02-E3", "iam.password.sign-in", PasswordIn{Login: "sam", Password: secretWord})
}

func TestIAM02_T05_ALeakedPasswordHasToGo(t *testing.T) {
	x := newKit(t)
	id := x.person("dana", "Owner")
	h, _ := x.m.hash.make(t.Context(), "password1234")
	if err := x.exec(`UPDATE iam_password SET hash = ? WHERE person = ?`, h, id); err != nil {
		t.Fatal(err)
	}
	if !leaked("password1234") {
		t.Skip("the list does not have it")
	}
	b := iamtest.Tunnel(x.Kernel)
	var out SignInOut
	b.Do(t, "iam.password.sign-in", PasswordIn{Login: "dana", Password: "password1234"}, &out)
	if !out.Done || out.Must != "password" {
		t.Fatalf("%+v", out)
	}
	var me MeOut
	b.Do(t, "me.get", nil, &me)
	if me.Must != "password" || len(me.Permissions) > 0 || len(me.Roles) > 0 {
		t.Fatalf("%+v", me)
	}
	b.Refused(t, "NO-PERMISSION", "iam.blocks.list", nil)
	b.Do(t, "iam.confirm", ConfirmIn{Action: "iam.password.set", Password: "password1234"}, nil)
	b.Refused(t, "IAM-11-E1", "iam.password.set", passwordSet{Password: "password12345", Repeat: "password12345"})
	b.Do(t, "iam.password.set", passwordSet{Password: "seven green lamps 4", Repeat: "seven green lamps 4"}, nil)
	b.Do(t, "iam.blocks.list", nil, nil)
}

func TestIAM02_T07_UnfittingValues(t *testing.T) {
	x := newKit(t)
	b := iamtest.Tunnel(x.Kernel)
	for _, in := range []PasswordIn{{"", "x", false}, {"dana", "", false}, {strings.Repeat("a", 300), "x", false}, {"dana", strings.Repeat("a", 257), false}} {
		b.Refused(t, "INVALID", "iam.password.sign-in", in)
	}
	for _, tk := range []string{"", ".", "AAAA.AAAA", strings.Repeat("A", 2000)} {
		b.Refused(t, "IAM-START-AGAIN", "iam.second-factor", SecondIn{Ticket: tk, Kind: "app", Code: "123456"})
	}
}

func TestIAM02_TicketsAreBound(t *testing.T) {
	x := newKit(t)
	id := x.person("dana", "Owner")
	b := iamtest.Tunnel(x.Kernel)
	x.password(b, "dana")
	secret := x.app(b, func(a string) { x.confirmPassword(b, a) })
	c := iamtest.Tunnel(x.Kernel)
	tk := x.password(c, "dana").Ticket
	send := func(b *iamtest.Browser, tk string) (string, error) {
		_, err := b.Try("iam.second-factor", SecondIn{Ticket: tk, Kind: "app", Code: iamtest.Code(t, secret, x.m.now())})
		if err == nil {
			return "", nil
		}
		return fault.From(err).Code, err
	}
	if got, _ := send(iamtest.Internet(x.Kernel, "198.51.100.1"), tk); got != "IAM-START-AGAIN" {
		t.Fatal("a ticket works at another address:", got)
	}
	x.mono.Add(int64(ticketLife + time.Second))
	if got, _ := send(c, tk); got != "IAM-START-AGAIN" {
		t.Fatal("old ticket:", got)
	}
	tk = x.password(c, "dana").Ticket
	h, _ := x.m.hash.make(t.Context(), "another word 99 here")
	if err := x.exec(`UPDATE iam_password SET hash = ? WHERE person = ?`, h, id); err != nil {
		t.Fatal(err)
	}
	if got, _ := send(c, tk); got != "IAM-START-AGAIN" {
		t.Fatal("ticket after a changed password:", got)
	}
}

func TestIAM02_APublicAddressNeedsASecondFactor(t *testing.T) {
	x := newKit(t)
	x.person("dana", "Owner")
	b := iamtest.Internet(x.Kernel, "198.51.100.9")
	b.Refused(t, "IAM-SECOND-FACTOR", "iam.password.sign-in", PasswordIn{Login: "dana", Password: secretWord})
	if b.Token != "" {
		t.Fatal("signed in")
	}
}

// audit returns the whole audit log as text.
func audit(t testing.TB, x *kit) string {
	t.Helper()
	list, err := x.Audit.Query(t.Context(), "ORDER BY seq")
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
