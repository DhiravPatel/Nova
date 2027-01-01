package iam

import (
	"bytes"
	"database/sql"
	"encoding/base32"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/iam/iamtest"
)

// The table of RFC 6238, appendix B, for SHA-1, shortened to six digits.
func TestIAM03_CodesOfTheStandard(t *testing.T) {
	secret := []byte("12345678901234567890")
	for at, want := range map[int64]string{59: "287082", 1111111109: "081804", 1111111111: "050471", 1234567890: "005924", 2000000000: "279037", 20000000000: "353130"} {
		if got := totpCode(secret, stepOf(time.Unix(at, 0))); got != want {
			t.Errorf("%d: %s, wanted %s", at, got, want)
		}
	}
}

func TestIAM03_T01_SetUpAnApp(t *testing.T) {
	x := newKit(t)
	id := x.person("dana", "Owner")
	b := iamtest.Tunnel(x.Kernel)
	x.password(b, "dana")
	b.Refused(t, "IDENTITY", "iam.app.begin", nameIn{"Phone"})
	x.confirmPassword(b, "iam.app.begin")
	var s AppSetup
	b.Do(t, "iam.app.begin", nameIn{"Phone"}, &s)
	if len(s.Picture) < 21 || !strings.HasPrefix(s.URI, "otpauth://totp/NOVA") {
		t.Fatalf("%+v", s)
	}
	// Not active before the first code: the password still opens a session.
	if out := x.password(iamtest.Tunnel(x.Kernel), "dana"); !out.Done {
		t.Fatal("an app that was never proved is asked for")
	}
	// T07: sealed in the records, bound to its row.
	raw, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ReplaceAll(s.Secret, " ", ""))
	if err != nil {
		t.Fatal(err)
	}
	var sealed []byte
	if err := x.m.k.DB().QueryRow(`SELECT secret FROM iam_totp`).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, raw) {
		t.Fatal("the secret is stored in clear")
	}
	if _, err := x.m.box.Open(sealed, "another-row", id); err == nil {
		t.Fatal("the secret opens in another row")
	}
	b.Do(t, "iam.app.finish", appDone{s.ID, iamtest.Code(t, s.Secret, x.m.now())}, nil)
	if out := x.password(iamtest.Tunnel(x.Kernel), "dana"); out.Done {
		t.Fatal("the app is not asked for")
	}
	if strings.Contains(audit(t, x), strings.ReplaceAll(s.Secret, " ", "")) {
		t.Fatal("the secret is in the audit log") // T09
	}
}

func TestIAM03_T02_WrongCodeAndClock(t *testing.T) {
	x := newKit(t)
	x.person("dana", "Owner")
	b := iamtest.Tunnel(x.Kernel)
	x.password(b, "dana")
	x.confirmPassword(b, "iam.app.begin")
	var s AppSetup
	b.Do(t, "iam.app.begin", nameIn{}, &s)
	f := b.Refused(t, "IAM-03-E1", "iam.app.finish", appDone{s.ID, iamtest.Code(t, s.Secret, x.m.now().Add(-2*time.Minute))})
	if f.Data["clockOffsetSeconds"] != int64(-120) {
		t.Fatalf("%v", f.Data)
	}
	b.Refused(t, "INVALID", "iam.app.finish", appDone{s.ID, "12345"})
	b.Do(t, "iam.app.finish", appDone{s.ID, iamtest.Code(t, s.Secret, x.m.now())}, nil) // the secret stayed
}

func TestIAM03_T03_UnfinishedSetUpIsForgotten(t *testing.T) {
	x := newKit(t)
	x.person("dana", "Owner")
	b := iamtest.Tunnel(x.Kernel)
	x.password(b, "dana")
	x.confirmPassword(b, "iam.app.begin")
	var s AppSetup
	b.Do(t, "iam.app.begin", nameIn{}, &s)
	x.pass(11 * time.Minute)
	b.Refused(t, "IAM-03-E2", "iam.app.finish", appDone{s.ID, iamtest.Code(t, s.Secret, x.m.now())})
	x.m.sweep(t.Context())
	if n := x.one(`SELECT count(*) FROM iam_totp`); n != "0" {
		t.Fatal("the secret stayed")
	}
}

func TestIAM03_T07_FiveAppsAtMost(t *testing.T) {
	x, b, d := ready(t)
	for range 5 {
		x.app(b, func(a string) { x.confirmKey(b, d, a) })
	}
	x.confirmKey(b, d, "iam.app.begin")
	b.Refused(t, "IAM-TOO-MANY-APPS", "iam.app.begin", nameIn{"Six"})
	b.Refused(t, "INVALID", "iam.app.begin", nameIn{strings.Repeat("x", 41)})
	b.Refused(t, "INVALID", "iam.app.begin", nameIn{"evil\u202egnp"})
}

func (x *kit) codes(b *iamtest.Browser) []string {
	x.t.Helper()
	var c codesOut
	b.Do(x.t, "iam.recovery.create", nil, &c)
	return c.Codes
}

func TestIAM04_T01_RecoveryCodes(t *testing.T) {
	x, b, d := ready(t)
	x.confirmKey(b, d, "iam.recovery.create")
	list := x.codes(b)
	if len(list) != 10 || len(TidyCode(list[0], recoveryGroups)) != 12 {
		t.Fatal(list)
	}
	b.Refused(t, "IAM-04-E2", "iam.recovery.saved", codeIn{"AAAA-AAAA-AAAA"}) // T03
	b.Refused(t, "IAM-04-E2", "iam.recovery.saved", codeIn{"no"})
	var s RecoveryState
	b.Do(t, "iam.recovery.saved", codeIn{" " + strings.ToLower(list[4]) + " "}, &s)
	if !s.Saved || s.Left != 10 {
		t.Fatalf("%+v", s)
	}
	c := iamtest.Tunnel(x.Kernel)
	out := x.password(c, "dana")
	c.Do(t, "iam.second-factor", SecondIn{Ticket: out.Ticket, Kind: "recovery", Code: list[4]}, &out)
	if out.RecoveryLeft == nil || *out.RecoveryLeft != 9 {
		t.Fatalf("%+v", out)
	}
	c = iamtest.Tunnel(x.Kernel)
	out = x.password(c, "dana")
	c.Refused(t, "IAM-02-E2", "iam.second-factor", SecondIn{Ticket: out.Ticket, Kind: "recovery", Code: list[4]})
	// T07: a new set stops the old one at once.
	fresh := x.codes(b)
	c.Refused(t, "IAM-02-E2", "iam.second-factor", SecondIn{Ticket: out.Ticket, Kind: "recovery", Code: list[5]})
	c.Do(t, "iam.second-factor", SecondIn{Ticket: out.Ticket, Kind: "recovery", Code: fresh[0]}, nil)
	// T09, and nothing readable at rest.
	all := audit(t, x)
	for _, code := range append(list, fresh...) {
		if strings.Contains(all, code) || strings.Contains(all, TidyCode(code, 3)) {
			t.Fatal("a code is in the audit log")
		}
	}
	if x.exec(`UPDATE iam_recovery SET used_at = '' WHERE used_at <> ''`) == nil {
		t.Fatal("the database lets a used code live again")
	}
}

func TestIAM04_T07_OneCodeInParallel(t *testing.T) {
	x, b, d := ready(t)
	x.confirmKey(b, d, "iam.recovery.create")
	code := x.codes(b)[0]
	ticket := x.password(iamtest.Tunnel(x.Kernel), "dana").Ticket
	var in atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		c := iamtest.Tunnel(x.Kernel)
		c.Meta.Device = b.Meta.Device // a known browser waits less
		wg.Go(func() {
			if _, err := c.Try("iam.second-factor", SecondIn{Ticket: ticket, Kind: "recovery", Code: code}); err == nil {
				in.Add(1)
			}
		})
	}
	wg.Wait()
	if in.Load() != 1 {
		t.Fatalf("%d sessions with one code", in.Load())
	}
}

func TestIAM04_T05_AllCodesUsed(t *testing.T) {
	x, b, d := ready(t)
	secret := x.app(b, func(a string) { x.confirmKey(b, d, a) })
	x.confirmKey(b, d, "iam.recovery.create")
	x.codes(b)
	if err := x.exec(`UPDATE iam_recovery SET used_at = 'now'`); err != nil {
		t.Fatal(err)
	}
	c := iamtest.Tunnel(x.Kernel)
	out := x.password(c, "dana")
	if len(out.Methods) != 1 || out.Methods[0] != "app" {
		t.Fatalf("%+v", out)
	}
	c.Do(t, "iam.second-factor", SecondIn{Ticket: out.Ticket, Kind: "app", Code: iamtest.Code(t, secret, x.m.now())}, nil)
}

func TestIAM05_T01_AFreshCheck(t *testing.T) {
	x, b, d := ready(t)
	thing := objectIn{"shop"}
	b.Refused(t, "IDENTITY", "tst.destroy", thing, "shop")
	x.confirmKey(b, d, "tst.destroy")
	b.Do(t, "tst.destroy", thing, nil, "shop")
	b.Do(t, "tst.other", thing, nil, "shop") // T06: one check covers two of the class Destroy
	b.Refused(t, "IDENTITY", "tst.critical", thing, "shop")
	x.confirmKey(b, d, "tst.critical")
	b.Refused(t, "IDENTITY", "tst.critical2", thing, "shop") // named another one
	b.Do(t, "tst.critical", thing, nil, "shop")
	b.Refused(t, "IDENTITY", "tst.critical", thing, "shop") // used up
	b.Refused(t, "IDENTITY", "tst.destroy", thing, "shop")
	x.confirmKey(b, d, "tst.destroy")
	x.pass(5*time.Minute + time.Second)
	b.Refused(t, "IDENTITY", "tst.destroy", thing, "shop")
	if !strings.Contains(audit(t, x), `"for":"tst.critical"`) {
		t.Fatal("the check is not in the audit log") // T09
	}
}

func TestIAM05_T06_OneCheckIsNotTwoCriticalActions(t *testing.T) {
	x, b, d := ready(t)
	x.confirmKey(b, d, "tst.critical")
	var wg sync.WaitGroup
	for range 10 {
		c := *b
		wg.Go(func() { _, _ = c.Try("tst.critical", objectIn{"shop"}, "shop") })
	}
	wg.Wait()
	if n := x.runs.Load(); n != 1 {
		t.Fatalf("one check allowed %d critical actions", n)
	}
}

func TestIAM05_T07_OnlyThisAction(t *testing.T) {
	_, b, d := ready(t)
	var o struct{ Passkey json.RawMessage }
	b.Do(t, "iam.confirm.options", ConfirmOptionsIn{"tst.destroy"}, &o)
	b.Do(t, "iam.confirm", ConfirmIn{Action: "tst.destroy", Once: true, Passkey: d.Sign(t, o.Passkey, origin)}, nil)
	b.Do(t, "tst.destroy", objectIn{"shop"}, nil, "shop")
	b.Refused(t, "IDENTITY", "tst.destroy", objectIn{"shop"}, "shop")
	b.Refused(t, "INVALID", "iam.confirm", ConfirmIn{Action: "tst.destroy"})
	b.Refused(t, "INVALID", "iam.confirm", ConfirmIn{Action: "tst.destroy", Code: "123456", Password: "x"})
	b.Refused(t, "INVALID", "iam.confirm", ConfirmIn{Action: "no.such", Code: "123456"})
}

func TestIAM05_T03_NoStrongMethod(t *testing.T) {
	x := newKit(t)
	x.person("dana", "Owner")
	b := iamtest.Tunnel(x.Kernel)
	x.password(b, "dana")
	b.Refused(t, "IAM-05-E2", "iam.confirm.options", ConfirmOptionsIn{"tst.destroy"})
	b.Refused(t, "IAM-05-E2", "iam.confirm", ConfirmIn{Action: "tst.destroy", Password: secretWord})
	// The password alone opens only small changes, also if it was given for one.
	x.confirmPassword(b, "tst.change")
	b.Do(t, "tst.change", objectIn{"shop"}, nil)
	b.Refused(t, "IDENTITY", "tst.destroy", objectIn{"shop"}, "shop")
}

func TestIAM05_T04_ThreeFailuresLockTheSession(t *testing.T) {
	x, b, d := ready(t)
	x.app(b, func(a string) { x.confirmKey(b, d, a) })
	if f := b.Refused(t, "IAM-05-E1", "iam.confirm", ConfirmIn{Action: "tst.destroy", Code: "000000"}); f.Data["left"] != 2 {
		t.Fatalf("%v", f.Data)
	}
	b.Refused(t, "IAM-05-E1", "iam.confirm", ConfirmIn{Action: "tst.destroy", Code: "000000"})
	b.Refused(t, "IAM-05-E3", "iam.confirm", ConfirmIn{Action: "tst.destroy", Code: "000000"})
	b.Refused(t, "SIGNED-OUT", "me.get", nil)
	// Many at once do not get more than three tries.
	c := iamtest.Tunnel(x.Kernel)
	x.byKey(c, d)
	var wrong atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		q := *c
		wg.Go(func() {
			if _, err := q.Try("iam.confirm", ConfirmIn{Action: "tst.destroy", Code: "000000"}); fault.From(err).Code == "IAM-05-E1" {
				wrong.Add(1)
			}
		})
	}
	wg.Wait()
	if wrong.Load() > 2 {
		t.Fatalf("%d answers", wrong.Load())
	}
	if x.exec(`UPDATE iam_session SET state = 'active' WHERE state = 'locked'`) == nil {
		t.Fatal("the database lets a locked session go on")
	}
}

func TestIAM05_T08_TheProofStaysWhereItWasGiven(t *testing.T) {
	x, b, d := ready(t)
	x.confirmKey(b, d, "tst.destroy")
	c := iamtest.Tunnel(x.Kernel)
	x.byKey(c, d)
	c.Refused(t, "IDENTITY", "tst.destroy", objectIn{"shop"}, "shop") // another session of the same person
	b.Do(t, "tst.destroy", objectIn{"shop"}, nil, "shop")
	x.set(-time.Hour) // a clock that goes back must not lengthen it
	b.Refused(t, "IDENTITY", "tst.destroy", objectIn{"shop"}, "shop")
	x.set(time.Hour)
	b.Do(t, "tst.destroy", objectIn{"shop"}, nil, "shop")
	x.set(6 * time.Minute)
	b.Refused(t, "IDENTITY", "tst.destroy", objectIn{"shop"}, "shop")
}

func TestIAM06_T01_EndSessions(t *testing.T) {
	x, b, d := ready(t)
	second, third := iamtest.Tunnel(x.Kernel), iamtest.Tunnel(x.Kernel)
	x.byKey(second, d)
	x.byKey(third, d)
	var list []SessionOut
	b.Do(t, "iam.sessions.list", nil, &list)
	if len(list) != 3 {
		t.Fatalf("%+v", list)
	}
	for _, s := range list {
		if s.Current != (s.Method == "password") || !strings.Contains(s.Device, "Chrome") {
			t.Fatalf("%+v", s)
		}
		if !s.Current {
			b.Refused(t, "CONFIRM", "iam.sessions.end", EndIn{What: "one", ID: s.ID, Name: s.Device})
			b.Do(t, "iam.sessions.end", EndIn{What: "one", ID: s.ID, Name: s.Device, Reason: "lost"}, nil, s.Device)
			break
		}
	}
	x.byKey(second, d)
	var out EndOut
	b.Do(t, "iam.sessions.end", EndIn{What: "others"}, &out, "all other sessions")
	if out.Ended < 1 {
		t.Fatal(out)
	}
	second.Refused(t, "SIGNED-OUT", "me.get", nil)
	third.Refused(t, "SIGNED-OUT", "me.get", nil)
	b.Do(t, "me.get", nil, nil)
	b.Do(t, "iam.sessions.end", EndIn{What: "all"}, nil, "all sessions")
	b.Refused(t, "SIGNED-OUT", "me.get", nil)
}

func TestIAM06_T03_MoreRights(t *testing.T) {
	x, owner, _ := ready(t)
	x.person("alex", "Administrator")
	dev := x.person("sam", "Developer")
	admin, sam := iamtest.Tunnel(x.Kernel), iamtest.Tunnel(x.Kernel)
	x.password(admin, "alex")
	x.password(sam, "sam")
	dana := x.one(`SELECT id FROM iam_identity WHERE login = 'dana'`)
	admin.Refused(t, "IAM-06-E2", "iam.sessions.end", EndIn{What: "all", Person: dana}, "all sessions")
	if _, err := sam.Try("iam.sessions.list", SessionsIn{Person: dana}); err == nil {
		t.Fatal("a Developer sees the sessions of the Owner")
	}
	if _, err := sam.Try("iam.sessions.end", EndIn{What: "all", Person: dana}, "all sessions"); err == nil {
		t.Fatal("a Developer ends the sessions of the Owner")
	}
	owner.Do(t, "me.get", nil, nil)
	admin.Do(t, "iam.sessions.end", EndIn{What: "all", Person: dev}, nil, "all sessions")
	sam.Refused(t, "SIGNED-OUT", "me.get", nil)
}

func TestIAM06_Limits(t *testing.T) {
	x, _, d := ready(t)
	b, stay := iamtest.Tunnel(x.Kernel), iamtest.Tunnel(x.Kernel)
	x.byKey(b, d)
	stay.Do(t, "iam.passkey.sign-in", PasskeyIn{Passkey: d.Sign(t, x.challenge(stay), origin), Stay: true}, nil)
	x.pass(11 * time.Hour)
	b.Do(t, "me.get", nil, nil)
	x.pass(11 * time.Hour)
	b.Do(t, "me.get", nil, nil) // activity counts
	x.pass(12*time.Hour + time.Minute)
	b.Refused(t, "SIGNED-OUT", "me.get", nil)
	stay.Do(t, "me.get", nil, nil)
	for range 29 { // activity never lengthens the absolute limit
		x.pass(24 * time.Hour)
		_, _ = stay.Try("me.get", nil)
	}
	stay.Refused(t, "SIGNED-OUT", "me.get", nil)
	x.m.sweep(t.Context())
	if n := x.one(`SELECT count(*) FROM iam_session WHERE state <> 'ended'`); n != "0" {
		t.Fatalf("%s sessions are still open", n)
	}
}

func TestIAM06_ActivityIsWrittenOnceAMinute(t *testing.T) {
	x, b, _ := ready(t)
	x.pass(2 * time.Minute)
	b.Do(t, "me.get", nil, nil)
	seen := x.one(`SELECT seen_at FROM iam_session WHERE state = 'active' ORDER BY created_at LIMIT 1`)
	for range 20 {
		b.Do(t, "me.get", nil, nil)
	}
	if now := x.one(`SELECT seen_at FROM iam_session WHERE state = 'active' ORDER BY created_at LIMIT 1`); now != seen {
		t.Fatal("written again")
	}
}

func TestIAM06_Fixation(t *testing.T) {
	x, _, d := ready(t)
	b := iamtest.Tunnel(x.Kernel)
	planted := newToken()
	b.Token = planted
	x.byKey(b, d)
	if b.Token == planted || len(b.Token) != 43 {
		t.Fatal(b.Token)
	}
	victim := iamtest.Tunnel(x.Kernel)
	victim.Token = planted
	victim.Refused(t, "SIGNED-OUT", "me.get", nil)
	before := *b
	x.byKey(b, d) // signing in again ends the earlier session of this browser
	before.Refused(t, "SIGNED-OUT", "me.get", nil)
	// A reference from the tunnel is worth nothing on an open address.
	away := iamtest.Internet(x.Kernel, "198.51.100.3")
	away.Token = b.Token
	away.Refused(t, "SIGNED-OUT", "me.get", nil)
	last := b.Token
	b.Do(t, "iam.signOut", nil, nil)
	b.Token = last
	b.Refused(t, "SIGNED-OUT", "me.get", nil)
	for _, bad := range []string{"", " ", strings.Repeat("x", 200), "' OR 1=1 --"} {
		b.Token = bad
		b.Refused(t, "SIGNED-OUT", "me.get", nil)
	}
}

func TestIAM11_T01_ChangeThePassword(t *testing.T) {
	x, b, d := ready(t)
	other := iamtest.Tunnel(x.Kernel)
	x.byKey(other, d)
	in := passwordSet{Password: "seven green lamps 4", Repeat: "seven green lamps 4"}
	x.confirmKey(b, d, "tst.destroy")
	x.pass(6 * time.Minute)
	b.Refused(t, "IDENTITY", "iam.password.set", in)
	x.confirmKey(b, d, "iam.password.set")
	b.Refused(t, "IAM-11-E2", "iam.password.set", passwordSet{Password: in.Password, Repeat: "x"})
	for p, code := range map[string]string{"short": "INVALID", "password1234": "IAM-11-E1", "aaaaaaaaaaaaaaa": "IAM-11-E1", "abcdefghijklmnop": "IAM-11-E1", "danadanadana1": "INVALID", secretWord: "INVALID", strings.Repeat("ab7 ", 65): "INVALID"} {
		b.Refused(t, code, "iam.password.set", passwordSet{Password: p, Repeat: p})
	}
	var out passwordDone
	b.Do(t, "iam.password.set", in, &out)
	if out.Ended != 1 {
		t.Fatal(out)
	}
	other.Refused(t, "SIGNED-OUT", "me.get", nil)
	b.Do(t, "me.get", nil, nil)
	b.Refused(t, "IAM-02-E1", "iam.password.sign-in", PasswordIn{Login: "dana", Password: secretWord})
	// T05
	b.Do(t, "iam.password.remove", nil, nil)
	b.Refused(t, "IAM-02-E1", "iam.password.sign-in", PasswordIn{Login: "dana", Password: in.Password})
	x.person("sam", "Developer")
	sam := iamtest.Tunnel(x.Kernel)
	x.password(sam, "sam")
	x.confirmPassword(sam, "iam.password.remove")
	sam.Refused(t, "IAM-LAST-METHOD", "iam.password.remove", nil)
}

func TestIAM10_NeverWithoutAnOwner(t *testing.T) {
	x := newKit(t)
	id := x.person("dana", "Owner")
	for _, q := range []string{
		`UPDATE iam_identity SET state = 'suspended'`, `DELETE FROM iam_right`, `UPDATE iam_right SET ended_at = 'now'`, `DELETE FROM iam_identity`,
		`UPDATE iam_right SET role = 'Viewer'`, `UPDATE iam_identity SET state = 'removed'`,
	} {
		if err := x.exec(q); err == nil {
			t.Errorf("the database allows %q", q)
		}
	}
	second := x.person("alex", "Owner")
	// Both at the same moment: one of the two has to fail.
	var ok atomic.Int32
	var wg sync.WaitGroup
	for _, p := range []string{id, second} {
		wg.Go(func() {
			if x.exec(`UPDATE iam_right SET ended_at = 'now' WHERE person = ? AND role = 'Owner' AND ended_at = ''`, p) == nil {
				ok.Add(1)
			}
		})
	}
	wg.Wait()
	if n := x.one(`SELECT count(*) FROM iam_owner`); ok.Load() != 1 || n != "1" {
		t.Fatalf("%d removed, %s Owners left", ok.Load(), n)
	}
}

func TestIAM_AnOwnerNeedsAStrongMethod(t *testing.T) {
	x := newKit(t)
	err := x.m.k.Tx(t.Context(), func(tx *sql.Tx) error {
		_, err := x.m.StoreOwner(tx, NewOwner{Name: "D", Login: "d", Handle: NewHandle(), Account: "d", Hash: "x"})
		return err
	})
	if err == nil {
		t.Fatal("an Owner with a password alone")
	}
}
