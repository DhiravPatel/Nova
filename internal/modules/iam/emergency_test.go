package iam

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/iam/iamtest"
)

// hooks is a module with two webhooks.
type hooks struct {
	off  map[string]bool
	fail bool
}

func (h *hooks) PauseAll(ctx context.Context) ([]core.Object, error) {
	if h.fail {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	h.off["a"], h.off["b"] = true, true
	return []core.Object{{Kind: "x", ID: "a", Name: "shop, live"}, {Kind: "x", ID: "b", Name: "blog, live"}}, nil
}

func (h *hooks) Release(_ context.Context, id string) error { delete(h.off, id); return nil }

func start(reason string) EmergencyIn { return EmergencyIn{Reason: reason} }

func (x *kit) emergency(b *iamtest.Browser, d *iamtest.Device, in EmergencyIn) (out EmergencyOut) {
	x.t.Helper()
	x.confirmKey(b, d, "iam.emergency.start")
	b.Do(x.t, "iam.emergency.start", in, &out, "everyone")
	return out
}

func TestIAM17_T01_OnlyTheActingPersonGoesOn(t *testing.T) {
	x, b, d := tokenKit(t)
	h := &hooks{off: map[string]bool{}}
	x.m.Pauses("webhook", h)
	made := x.token(b, d, TokenIn{Name: "build", Rights: []TokenRight{on("projects.run", "")}, Days: 30})
	prog := iamtest.Program(x.Kernel, made.Secret, "198.51.100.9")
	prog.Do(t, "me.get", nil, nil)
	other := iamtest.Tunnel(x.Kernel)
	x.byKey(other, d)
	eli := x.person("eli", "Administrator")
	e := iamtest.Tunnel(x.Kernel)
	x.password(e, "eli")

	// Without a fresh check, without the typed word and with unfitting values.
	b.Refused(t, "CONFIRM", "iam.emergency.start", start("A laptop was stolen."))
	x.pass(6 * time.Minute)
	b.Refused(t, "IDENTITY", "iam.emergency.start", start("A laptop was stolen."), "everyone")
	x.confirmKey(b, d, "iam.emergency.start")
	for field, in := range map[string]EmergencyIn{"reason": start(" "), "keep": {Reason: "A laptop was stolen.", Keep: "all"}, "tokens": {Reason: "A laptop was stolen.", Tokens: "delete"}} {
		if f := b.Refused(t, "INVALID", "iam.emergency.start", in, "everyone"); f.Data["field"] != field {
			t.Errorf("%s: %+v", field, f)
		}
		x.confirmKey(b, d, "iam.emergency.start")
	}

	began := time.Now()
	out := x.emergency(b, d, start("A laptop was stolen."))
	if time.Since(began) > 10*time.Second || out.Numbers != (EmergencyNumbers{Sessions: 2, People: 2, Tokens: 1, Others: 2}) || out.SignedOut || len(out.Left) != 0 {
		t.Fatalf("%+v", out)
	}
	b.Do(t, "me.get", nil, nil)
	other.Refused(t, "SIGNED-OUT", "me.get", nil)
	e.Refused(t, "SIGNED-OUT", "me.get", nil)
	prog.Refused(t, "TOKEN-PAUSED", "me.get", nil)
	if len(h.off) != 2 {
		t.Fatal("the webhooks go on")
	}
	// A password alone is not enough for anybody but an Owner.
	e2 := iamtest.Tunnel(x.Kernel)
	e2.Refused(t, "IAM-SECOND-FACTOR", "iam.password.sign-in", PasswordIn{Login: "eli", Password: secretWord})

	var s EmergencyState
	b.Do(t, "iam.emergency.get", nil, &s)
	if s.Now == nil || s.Now.Reason != "A laptop was stolen." || s.Now.By != "Dana" || !s.MayEnd || len(s.Paused) != 3 || s.Stopped == nil || s.Stopped.Message != "One integration stopped because its token is paused." {
		t.Fatalf("%+v %v", s, s.Stopped)
	}
	// Each thing is released by its own decision.
	x.confirmKey(b, d, "iam.emergency.release")
	for _, p := range s.Paused {
		wrong := p
		wrong.Name = "other"
		b.Refused(t, "NOT-FOUND", "iam.emergency.release", wrong)
		b.Do(t, "iam.emergency.release", p, nil)
		b.Refused(t, "NOT-FOUND", "iam.emergency.release", p)
	}
	prog.Do(t, "me.get", nil, nil)
	if len(h.off) != 0 {
		t.Fatal(h.off)
	}
	b.Do(t, "iam.emergency.end", nil, nil)
	x.password(e2, "eli")
	started := x.entries("iam.emergency.start", "done")
	if len(started) != 1 || !strings.Contains(string(started[0].Detail), "A laptop was stolen.") || !strings.Contains(string(started[0].Detail), `"sessions":2`) {
		t.Fatalf("%+v", started)
	}
	if n := len(x.entries("iam.emergency.release", "done")); n != 3 {
		t.Errorf("%d releases in the audit log", n)
	}
	_ = eli
}

func TestIAM17_T03_NothingIsKept(t *testing.T) {
	x, b, d := ready(t)
	out := x.emergency(b, d, EmergencyIn{Reason: "My own account was stolen.", Keep: "nothing", Tokens: "revoke"})
	if !out.SignedOut || b.Token != "" || x.one(`SELECT count(*) FROM iam_session WHERE state <> 'ended'`) != "0" {
		t.Fatalf("%+v", out)
	}
	x.byKey(b, d)
	var s EmergencyState
	b.Do(t, "iam.emergency.get", nil, &s)
	if s.Now == nil {
		t.Fatal("the emergency is over although nobody ended it")
	}
	// An Administrator cannot end it.
	x.confirmKey(b, d, "iam.emergency.end")
	x.person("eli", "Administrator")
	e := iamtest.Tunnel(x.Kernel)
	e.Refused(t, "IAM-SECOND-FACTOR", "iam.password.sign-in", PasswordIn{Login: "eli", Password: secretWord})
	b.Do(t, "iam.emergency.end", nil, nil)
	x.password(e, "eli")
	x.confirmPassword(e, "iam.emergency.end")
	e.Refused(t, "IAM-OWNER-ENDS", "iam.emergency.end", nil)
}

func TestIAM17_T05_PressedByMistake(t *testing.T) {
	x, b, d := tokenKit(t)
	h := &hooks{off: map[string]bool{}}
	x.m.Pauses("webhook", h)
	x.token(b, d, TokenIn{Name: "build", Rights: []TokenRight{on("projects.run", "")}, Days: 30})
	x.emergency(b, d, start("By mistake"))
	x.confirmKey(b, d, "iam.emergency.release-all")
	var all EndOut
	b.Do(t, "iam.emergency.release-all", nil, &all)
	if all.Ended != 3 || len(h.off) != 0 || x.one(`SELECT count(*) FROM iam_token WHERE state = 'paused'`) != "0" {
		t.Fatalf("%+v %v", all, h.off)
	}
	x.emergency(b, d, start("Again"))
	x.pass(11 * time.Minute)
	x.confirmKey(b, d, "iam.emergency.release-all")
	b.Refused(t, "IAM-RELEASE-ONE-BY-ONE", "iam.emergency.release-all", nil)
}

func TestIAM17_T07_Rights(t *testing.T) {
	x, _, _ := ready(t)
	x.person("eli", "Developer")
	e := iamtest.Tunnel(x.Kernel)
	x.password(e, "eli")
	for _, a := range []string{"get", "start", "release", "release-all", "end"} {
		e.Refused(t, "NO-PERMISSION", "iam.emergency."+a, nil)
	}
}

func TestIAM17_ProgramsCanStartIt(t *testing.T) {
	x, b, d := tokenKit(t)
	made := x.token(b, d, TokenIn{Name: "panic button", Rights: []TokenRight{on("access.emergency", "")}, Days: 30})
	x.token(b, d, TokenIn{Name: "build", Rights: []TokenRight{on("projects.run", "")}, Days: 30})
	prog := iamtest.Program(x.Kernel, made.Secret, "198.51.100.9")
	prog.Refused(t, "CONFIRM", "iam.emergency.start", start("From the script"))
	var out EmergencyOut
	prog.Do(t, "iam.emergency.start", start("From the script"), &out, "everyone")
	if out.Numbers.Tokens != 1 || out.Numbers.Sessions != 1 {
		t.Fatalf("%+v", out)
	}
	prog.Do(t, "iam.emergency.get", nil, nil)
	prog.Refused(t, "IAM-OWNER-ENDS", "iam.emergency.end", nil)
	b.Refused(t, "SIGNED-OUT", "me.get", nil)
}

func TestIAM17_SomethingDoesNotAnswer(t *testing.T) {
	if testing.Short() {
		t.Skip("waits eight seconds")
	}
	x, b, d := ready(t)
	good := &hooks{off: map[string]bool{}}
	x.m.Pauses("link", &hooks{fail: true})
	x.m.Pauses("webhook", good)
	out := x.emergency(b, d, start("A test"))
	if len(out.Left) != 1 || out.Left[0] != "link" || out.Numbers.Others != 2 {
		t.Fatalf("%+v", out)
	}
}

func TestIAM17_T08_TwoHundredSessions(t *testing.T) {
	x, b, d := ready(t)
	me := x.one(`SELECT person FROM iam_session LIMIT 1`)
	for i := range 200 {
		if err := x.exec(`INSERT INTO iam_session (id,token,person,state,method,device,ip,mode,stay,created_at,seen_at,born,active) VALUES (?,?,?,'active','passkey','x','','tunnel',0,?,?,?,?)`,
			fmt.Sprintf("s%d", i), digest(fmt.Sprint(i)), me, core.FormatTime(x.m.now()), core.FormatTime(x.m.now()), x.m.steady(), x.m.steady()); err != nil {
			t.Fatal(err)
		}
	}
	began := time.Now()
	if out := x.emergency(b, d, start("All at once")); out.Numbers.Sessions != 200 {
		t.Fatalf("%+v", out)
	}
	if s := time.Since(began); s > 10*time.Second {
		t.Fatal(s)
	}
}
