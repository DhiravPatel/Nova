package ins

import (
	"database/sql"
	"encoding/json"
	"os"
	"os/user"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/iam"
	"github.com/nova-desktop/nova/internal/modules/iam/iamtest"
	"github.com/nova-desktop/nova/internal/modules/prm"
	"github.com/nova-desktop/nova/internal/ops"
)

const word = "river candle orbit 77"

func newKit(t *testing.T) (*coretest.Kit, string) { return newKitIn(t, t.TempDir()) }

func newKitIn(t *testing.T, dir string) (*coretest.Kit, string) {
	t.Helper()
	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	k := coretest.NewIn(t, dir, iam.Register, Register, prm.Register)
	ops.Handle(k.Helper, core.OpStartWorker, func(*ops.Call, core.StartWorker) (prm.Started, error) {
		return prm.Started{FullControl: []string{"sudo"}}, nil
	})
	return k, u.Username
}

func code(t *testing.T, k *coretest.Kit) string {
	t.Helper()
	var out CodeOut
	if err := iamtest.Console(t, k.Kernel, "ins.claim-code", CodeIn{Account: "robin", Address: "203.0.113.20", SSHPort: 2222}, &out); err != nil {
		t.Fatal(err)
	}
	return out.Code
}

// withKey fills the last page of the claim with a new passkey.
func withKey(t *testing.T, b *iamtest.Browser, code, account string) (FinishIn, *iamtest.Device) {
	t.Helper()
	var o struct {
		Flow    string
		Passkey json.RawMessage
	}
	b.Do(t, "ins.claim.passkey", KeyIn{code, "Dana", "dana"}, &o)
	d, raw := iamtest.Create(t, o.Passkey, b.Meta.Origin)
	return FinishIn{Code: code, Name: "Dana", Login: "dana", Account: account, Flow: o.Flow, Passkey: raw}, d
}

func claimed(t *testing.T) (*coretest.Kit, *iamtest.Browser, *iamtest.Device, string) {
	t.Helper()
	k, me := newKit(t)
	b := iamtest.Tunnel(k.Kernel)
	in, d := withKey(t, b, code(t, k), me)
	b.Do(t, "ins.claim.finish", in, nil)
	return k, b, d, me
}

func state(t *testing.T, k *coretest.Kit) (s string) {
	t.Helper()
	if err := k.DB().QueryRow(`SELECT state FROM ins_claim`).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func age(t *testing.T, k *coretest.Kit, by time.Duration) {
	t.Helper()
	now := time.Now().Add(-by)
	if _, err := k.Records.Exec(t.Context(), `UPDATE ins_claim SET created_at = ?, expires_at = ?`, core.FormatTime(now), core.FormatTime(now.Add(codeLife))); err != nil {
		t.Fatal(err)
	}
}

func TestINS05_T01_Claim(t *testing.T) {
	k, me := newKit(t)
	b := iamtest.Tunnel(k.Kernel)
	var h Hello
	if b.Do(t, "ins.hello", nil, &h); h.Claimed || h.SignedIn || h.Mode != "tunnel" || !h.Safe {
		t.Fatalf("%+v", h)
	}
	c := code(t, k)
	var begin BeginOut
	b.Do(t, "ins.claim.begin", codeIn{strings.ToLower(strings.ReplaceAll(c, "-", " "))}, &begin)
	if begin.Kind != "claim" || begin.Account != me || !begin.Passkeys {
		t.Fatalf("%+v", begin)
	}
	in, d := withKey(t, b, c, me)
	var out FinishOut
	b.Do(t, "ins.claim.finish", in, &out)
	if len(out.RecoveryCodes) != 10 || len(out.FullControl) == 0 || out.Password {
		t.Fatalf("%+v", out)
	}
	if b.Do(t, "ins.hello", nil, &h); !h.Claimed || !h.SignedIn {
		t.Fatalf("%+v", h)
	}
	var p struct{ Roles []string }
	if b.Do(t, "me.get", nil, &p); len(p.Roles) != 1 || p.Roles[0] != "Owner" {
		t.Fatalf("%+v", p)
	}
	// The passkey works for the next sign-in.
	again := iamtest.Tunnel(k.Kernel)
	var o json.RawMessage
	again.Do(t, "iam.passkey.challenge", nil, &o)
	again.Do(t, "iam.passkey.sign-in", iam.PasskeyIn{Passkey: d.Sign(t, o, again.Meta.Origin)}, nil)
	// T04: the page is dead for everybody else, and so is the command.
	other := iamtest.Tunnel(k.Kernel)
	for a, in := range map[string]any{"ins.claim.info": nil, "ins.claim.begin": codeIn{c}, "ins.claim.passkey": KeyIn{c, "Eve", "eve"}, "ins.claim.app": KeyIn{c, "Eve", "eve"}, "ins.claim.finish": in} {
		other.Refused(t, "INS-05-E3", a, in)
	}
	if f := fault.From(iamtest.Console(t, k.Kernel, "ins.claim-code", CodeIn{}, nil)); f.Code != "INS-05-E3" {
		t.Fatal(f)
	}
	// Only the console creates codes.
	if _, err := b.Try("ins.claim-code", CodeIn{}); err == nil {
		t.Fatal("a browser creates codes")
	}
	if _, err := b.Try("iam.recover", RecoverIn{}); err == nil {
		t.Fatal("a browser starts a recovery")
	}
}

func TestINS05_T02_AnOldCode(t *testing.T) {
	k, _ := newKit(t)
	b := iamtest.Tunnel(k.Kernel)
	// The clock is set back: a code from the future must not live for years.
	for _, by := range []time.Duration{codeLife + time.Second, -48 * time.Hour} {
		c := code(t, k)
		age(t, k, by)
		b.Refused(t, "INS-05-E1", "ins.claim.begin", codeIn{c})
		if s := state(t, k); s != "unclaimed" {
			t.Fatal(s)
		}
	}
	// A new code ends the former one.
	first, second := code(t, k), code(t, k)
	b.Refused(t, "INS-CODE-WRONG", "ins.claim.begin", codeIn{first})
	b.Do(t, "ins.claim.begin", codeIn{second}, nil)
}

func TestINS05_T03_FiveWrongCodes(t *testing.T) {
	k, me := newKit(t)
	c := code(t, k)
	b := iamtest.Tunnel(k.Kernel)
	in, _ := withKey(t, b, c, me)
	bad := strings.Repeat("2", 20)
	for left := 4; left > 0; left-- {
		if f := b.Refused(t, "INS-CODE-WRONG", "ins.claim.begin", codeIn{bad}); f.Data["left"] != left {
			t.Fatalf("%+v", f)
		}
	}
	b.Refused(t, "INS-05-E2", "ins.claim.begin", codeIn{bad})
	b.Refused(t, "INS-05-E1", "ins.claim.begin", codeIn{c})
	b.Refused(t, "INS-05-E1", "ins.claim.finish", in)
}

func TestINS05_ParallelGuessesAreCounted(t *testing.T) {
	k, _ := newKit(t)
	c := code(t, k)
	var wrong, gone atomic.Int32
	var wg sync.WaitGroup
	for range 40 {
		wg.Go(func() {
			_, err := iamtest.Tunnel(k.Kernel).Try("ins.claim.begin", codeIn{strings.Repeat("3", 20)})
			switch fault.From(err).Code {
			case "INS-CODE-WRONG":
				wrong.Add(1)
			case "INS-05-E1", "INS-05-E2":
				gone.Add(1)
			}
		})
	}
	wg.Wait()
	if wrong.Load() != 4 || gone.Load() != 36 {
		t.Fatal(wrong.Load(), gone.Load())
	}
	iamtest.Tunnel(k.Kernel).Refused(t, "INS-05-E1", "ins.claim.begin", codeIn{c})
}

func TestINS05_ParallelClaims(t *testing.T) {
	k, me := newKit(t)
	c := code(t, k)
	const n = 6
	var ins [n]FinishIn
	for i := range ins {
		ins[i], _ = withKey(t, iamtest.Tunnel(k.Kernel), c, me)
	}
	var won atomic.Int32
	var wg sync.WaitGroup
	for i := range ins {
		wg.Go(func() {
			b := iamtest.Tunnel(k.Kernel)
			_, err := b.Try("ins.claim.finish", ins[i])
			if err == nil {
				won.Add(1)
			} else if b.Token != "" {
				t.Error("a loser is signed in")
			}
		})
	}
	wg.Wait()
	var owners int
	if err := k.DB().QueryRow(`SELECT count(*) FROM iam_identity`).Scan(&owners); err != nil || owners != 1 || won.Load() != 1 {
		t.Fatal(owners, won.Load(), err)
	}
}

func TestINS05_T07_APublicAddressWithoutEncryption(t *testing.T) {
	k, _ := newKit(t)
	c := code(t, k)
	b := iamtest.Internet(k.Kernel, "198.51.100.4")
	b.Meta.TLS, b.Meta.Origin = false, "http://nova.example.com"
	b.Refused(t, "INS-UNSAFE", "ins.claim.begin", codeIn{c})
	var h Hello
	if b.Do(t, "ins.hello", nil, &h); h.Safe {
		t.Fatal("this page looks safe")
	}
}

func TestINS05_T08_UnfittingValues(t *testing.T) {
	k, me := newKit(t)
	c := code(t, k)
	b := iamtest.Tunnel(k.Kernel)
	for _, x := range []string{"", "abc", strings.Repeat("2", 21), strings.Repeat("é", 20), strings.Repeat("2", 5000)} {
		b.Refused(t, "INVALID", "ins.claim.begin", codeIn{x}) // costs no attempt
	}
	good, _ := withKey(t, b, c, me)
	for name, change := range map[string]func(*FinishIn){
		"no name":          func(i *FinishIn) { i.Name = "  " },
		"long name":        func(i *FinishIn) { i.Name = strings.Repeat("a", 61) },
		"login":            func(i *FinishIn) { i.Login = "a b" },
		"root":             func(i *FinishIn) { i.Account = "root" },
		"no account":       func(i *FinishIn) { i.Account = "" },
		"no method":        func(i *FinishIn) { i.Passkey, i.Flow = nil, "" },
		"only a password":  func(i *FinishIn) { i.Passkey, i.Password = nil, word },
		"short password":   func(i *FinishIn) { i.Password = "short" },
		"another's flow":   func(i *FinishIn) { i.Flow = core.NewID() },
		"an unknown field": nil,
	} {
		if change == nil {
			continue
		}
		in := good
		change(&in)
		if raw, err := b.Try("ins.claim.finish", in); err == nil {
			t.Fatalf("%s: %s", name, raw)
		}
		if s := state(t, k); s != "code-issued" || b.Token != "" {
			t.Fatal(name, s)
		}
	}
	// A passkey that was made on another page.
	bad, _ := withKey(t, b, c, me)
	evil := iamtest.Tunnel(k.Kernel)
	var o struct {
		Flow    string
		Passkey json.RawMessage
	}
	evil.Do(t, "ins.claim.passkey", KeyIn{c, "Dana", "dana"}, &o)
	_, bad.Passkey = iamtest.Create(t, o.Passkey, "http://evil.example")
	bad.Flow = o.Flow
	if _, err := b.Try("ins.claim.finish", bad); err == nil {
		t.Fatal("a foreign origin was accepted")
	}
	b.Do(t, "ins.claim.finish", good, nil)
}

func TestINS05_PasswordWithApp(t *testing.T) {
	k, me := newKit(t)
	c := code(t, k)
	b := iamtest.Tunnel(k.Kernel)
	b.Meta.Host, b.Meta.Origin = "127.0.0.1:8443", "http://127.0.0.1:8443" // no passkeys here
	var a iam.AppSetup
	b.Do(t, "ins.claim.app", KeyIn{c, "Dana", "dana"}, &a)
	in := FinishIn{Code: c, Name: "Dana", Login: "dana", Account: me, Password: word, App: a.ID, AppCode: "000000"}
	if now := iamtest.Code(t, a.Secret, time.Now()); now == "000000" {
		in.AppCode = "111111"
	}
	b.Refused(t, "IAM-03-E1", "ins.claim.finish", in)
	in.AppCode = iamtest.Code(t, a.Secret, time.Now())
	var out FinishOut
	if b.Do(t, "ins.claim.finish", in, &out); !out.Password || b.Token == "" {
		t.Fatalf("%+v", out)
	}
	// The secret is nowhere in the records as it is, and neither is a code.
	for _, s := range []string{a.Secret, strings.ReplaceAll(a.Secret, " ", ""), c, out.RecoveryCodes[0], word} {
		if inFiles(t, k.Dirs.State, s) {
			t.Fatal("a secret is stored as it is")
		}
	}
}

func inFiles(t *testing.T, dir, s string) bool {
	t.Helper()
	hit := false
	list, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range list {
		p := dir + "/" + e.Name()
		if e.IsDir() {
			hit = hit || inFiles(t, p, s)
			continue
		}
		if b, err := os.ReadFile(p); err == nil && strings.Contains(string(b), s) {
			hit = true
		}
	}
	return hit
}

func TestINS05_T11_Record(t *testing.T) {
	k, me := newKit(t)
	b := iamtest.Tunnel(k.Kernel)
	c := code(t, k)
	b.Refused(t, "INS-CODE-WRONG", "ins.claim.begin", codeIn{strings.Repeat("2", 20)})
	in, _ := withKey(t, b, c, me)
	b.Do(t, "ins.claim.finish", in, nil)
	rows, err := k.DB().Query(`SELECT * FROM audit WHERE action LIKE 'ins.claim%'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	all := ""
	for rows.Next() {
		v := make([]any, len(cols))
		p := make([]any, len(cols))
		for i := range v {
			p[i] = &v[i]
		}
		if err := rows.Scan(p...); err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(v)
		all += string(b) + "\n"
	}
	for _, want := range []string{"ins.claim-code", "ins.claim.finish", "passkey", me, "127.0.0.1", "INS-CODE-WRONG"} {
		if !strings.Contains(all, want) {
			t.Errorf("%q is missing in\n%s", want, all)
		}
	}
	if strings.Contains(all, c) || strings.Contains(all, strings.ReplaceAll(c, "-", "")) {
		t.Error("the code is in the audit log")
	}
}

// The database refuses what the life cycle does not name, whatever the code does.
func TestINS05_LifeCycleInTheDatabase(t *testing.T) {
	k, _ := newKit(t)
	bad := func(q string) {
		t.Helper()
		if _, err := k.Records.Exec(t.Context(), q); err == nil {
			t.Errorf("accepted: %s", q)
		}
	}
	bad(`UPDATE ins_claim SET state = 'claimed'`)
	bad(`UPDATE ins_claim SET state = 'code-issued'`)
	bad(`DELETE FROM ins_claim`)
	bad(`INSERT INTO ins_claim (id, state) VALUES (2, 'unclaimed')`)
	code(t, k)
	bad(`UPDATE ins_claim SET state = 'claimed', code = NULL`) // nobody owns it
	bad(`UPDATE ins_claim SET wrong = 6`)
	k2, _, _, _ := claimed(t)
	for _, q := range []string{`UPDATE ins_claim SET state = 'unclaimed'`, `UPDATE ins_claim SET code = x'00'`, `DELETE FROM iam_identity`, `DELETE FROM iam_right`, `UPDATE iam_right SET ended_at = 'now'`, `UPDATE iam_identity SET state = 'suspended'`} {
		if _, err := k2.Records.Exec(t.Context(), q); err == nil {
			t.Errorf("accepted: %s", q)
		}
	}
}

func recoverIn(k *coretest.Kit, ownership, out bool) RecoverIn {
	m, _ := core.Use[*iam.Module](k.Kernel, "iam")
	return RecoverIn{CodeIn: CodeIn{Account: "robin"}, Server: m.Server(core.Meta{}).Name, Ownership: ownership, SignOut: out, Reason: "lost phone"}
}

func TestIAM10_T01_Recover(t *testing.T) {
	k, b, d, me := claimed(t)
	id := func() (s string) {
		if err := k.DB().QueryRow(`SELECT id FROM iam_owner`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	before := id()
	in := recoverIn(k, false, true)
	in.Server = "another"
	if f := fault.From(iamtest.Console(t, k.Kernel, "iam.recover", in, nil)); f.Code != "IAM-10-E2" { // T03
		t.Fatal(f)
	}
	b.Do(t, "me.get", nil, nil) // nothing happened
	var out RecoverOut
	if err := iamtest.Console(t, k.Kernel, "iam.recover", recoverIn(k, false, true), &out); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Try("me.get", nil); err == nil {
		t.Fatal("the old session still works")
	}
	fresh := iamtest.Tunnel(k.Kernel)
	var o json.RawMessage
	fresh.Do(t, "iam.passkey.challenge", nil, &o)
	if _, err := fresh.Try("iam.passkey.sign-in", iam.PasskeyIn{Passkey: d.Sign(t, o, fresh.Meta.Origin)}); err == nil {
		t.Fatal("the old passkey still works")
	}
	var h Hello
	if fresh.Do(t, "ins.hello", nil, &h); !h.Claimed || !h.Reset {
		t.Fatalf("%+v", h)
	}
	var begin BeginOut
	fresh.Do(t, "ins.claim.begin", codeIn{out.Code}, &begin)
	if begin.Kind != "reset" || begin.Login != "dana" || !begin.KeepsPerson {
		t.Fatalf("%+v", begin)
	}
	// The code of a reset gives nobody another name.
	f, _ := withKey(t, fresh, out.Code, me)
	f.Name, f.Login = "Eve", "eve"
	fresh.Do(t, "ins.claim.finish", f, nil)
	if id() != before {
		t.Fatal("another person")
	}
	var login string
	if err := k.DB().QueryRow(`SELECT login FROM iam_identity`).Scan(&login); err != nil || login != "dana" {
		t.Fatal(login, err)
	}
	if s := state(t, k); s != "claimed" {
		t.Fatal(s)
	}
}

func TestIAM10_AnExpiredResetCanBeContinued(t *testing.T) {
	k, _, _, me := claimed(t)
	var out RecoverOut
	if err := iamtest.Console(t, k.Kernel, "iam.recover", recoverIn(k, true, true), &out); err != nil {
		t.Fatal(err)
	}
	age(t, k, codeLife)
	b := iamtest.Tunnel(k.Kernel)
	b.Refused(t, "INS-05-E1", "ins.claim.begin", codeIn{out.Code})
	if s := state(t, k); s != "reset-requested" {
		t.Fatal(s)
	}
	var next CodeOut
	if err := iamtest.Console(t, k.Kernel, "ins.claim-code", CodeIn{}, &next); err != nil || next.Kind != "reset" {
		t.Fatal(next, err)
	}
	in, _ := withKey(t, b, next.Code, me)
	b.Do(t, "ins.claim.finish", in, nil)
	b.Do(t, "me.get", nil, nil)
}

func TestIAM10_RecoverWithoutAnOwner(t *testing.T) {
	k, _ := newKit(t)
	if err := iamtest.Console(t, k.Kernel, "iam.recover", recoverIn(k, true, true), nil); err == nil {
		t.Fatal("a server without an owner was recovered")
	}
}

func TestINS05_T10_ARestartKeepsTheClaim(t *testing.T) {
	dir := t.TempDir()
	k, me := newKitIn(t, dir)
	b := iamtest.Tunnel(k.Kernel)
	in, _ := withKey(t, b, code(t, k), me)
	b.Do(t, "ins.claim.finish", in, nil)
	if err := k.Close(); err != nil {
		t.Fatal(err)
	}
	k2, _ := newKitIn(t, dir)
	b.K = k2.Kernel
	b.Do(t, "me.get", nil, nil)
	if s := state(t, k2); s != "claimed" {
		t.Fatal(s)
	}
}

func TestINS07_T01_Connection(t *testing.T) {
	k, b, _, me := claimed(t)
	var c Connection
	b.Do(t, "ins.connection.get", nil, &c)
	if c.Address != "203.0.113.20" || c.SSHPort != 2222 || c.Account != me || c.Port != 8443 || c.Mode != "tunnel" {
		t.Fatalf("%+v", c)
	}
	iamtest.Tunnel(k.Kernel).Refused(t, "SIGNED-OUT", "ins.connection.get", nil)
	i := CodeIn{Account: "a b", Address: "x; rm", SSHPort: 99999}
	if i.tidy(); i.Account != "" || i.Address != "" || i.SSHPort != 22 {
		t.Fatalf("%+v", i)
	}
}

func TestINS12_T01_Doctor(t *testing.T) {
	_, b, _, _ := claimed(t)
	var d DoctorOut
	b.Do(t, "ins.doctor.run", DoctorIn{Address: "https://203.0.113.9"}, &d)
	if len(d.Links) != 7 || d.First != "address" || d.Broken < 2 { // nothing listens here
		t.Fatalf("%+v", d)
	}
	b.Refused(t, "INVALID", "ins.doctor.run", DoctorIn{Address: strings.Repeat("a", 301)})
}

func TestINS14_Checklist(t *testing.T) {
	k, b, _, _ := claimed(t)
	var w Welcome
	if b.Do(t, "ins.welcome.get", nil, &w); w.Choice != "" || w.Team || w.Hidden || len(w.Done) != 0 {
		t.Fatalf("%+v", w)
	}
	b.Do(t, "ins.welcome.set", map[string]any{"choice": "sample", "done": []string{"open", "create"}}, nil)
	b.Do(t, "ins.welcome.set", map[string]any{"hidden": true}, nil)
	if b.Do(t, "ins.welcome.get", nil, &w); w.Choice != "sample" || strings.Join(w.Done, " ") != "create open" || !w.Hidden { // T05
		t.Fatalf("%+v", w)
	}
	for _, bad := range []map[string]any{{"choice": "x"}, {"done": []string{"fly"}}, {"done": []string{"open", "open"}}, {"project": strings.Repeat("a", 101)}} { // T06
		b.Refused(t, "INVALID", "ins.welcome.set", bad)
	}
	// T04: whoever comes later finds a shorter list.
	err := k.Tx(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE iam_identity SET created_at = '2999-01-01T00:00:00Z'`)
		if err == nil {
			_, err = tx.Exec(`INSERT INTO iam_identity (id,login,name,state,account,handle,created_at) VALUES ('first','ann','Ann','active','',?,'2000-01-01T00:00:00Z')`, iam.NewHandle())
		}
		if err == nil {
			_, err = tx.Exec(`INSERT INTO iam_right (id,person,role,scope,since,giver) VALUES ('g1','first','Owner','everything','now','test')`)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if b.Do(t, "ins.welcome.get", nil, &w); !w.Team {
		t.Fatalf("%+v", w)
	}
}
