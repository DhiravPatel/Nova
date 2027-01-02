package iam

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/iam/iamtest"
	"github.com/nova-desktop/nova/internal/rpc"
)

func (x *kit) unlockKey(b *iamtest.Browser, d *iamtest.Device) {
	x.t.Helper()
	var o LockOut
	b.Do(x.t, "iam.lock.get", nil, &o)
	raw, _ := json.Marshal(o.Passkey)
	b.Do(x.t, "iam.unlock", UnlockIn{Passkey: d.Sign(x.t, raw, b.Meta.Origin)}, nil)
}

func TestIAM07_T01_LockAndUnlockTheSameSession(t *testing.T) {
	x, b, d := ready(t)
	var before, after MeOut
	b.Do(t, "me.get", nil, &before)
	live := b.Meta
	live.Live = true
	shown := x.stream(core.Wish{Token: b.Token, Action: "events", Meta: live})

	b.Do(t, "iam.lock", nil, nil)
	// No data reaches a locked browser.
	for {
		_, err := shown.Recv()
		if err == nil {
			continue
		}
		if fault.From(err).Code != "LOCKED" {
			t.Fatalf("the stream ended with %v", err)
		}
		break
	}
	b.Refused(t, "LOCKED", "me.get", nil)
	b.Refused(t, "LOCKED", "iam.sessions.list", nil)
	b.Refused(t, "LOCKED", "tst.change", objectIn{"shop"})
	if _, err := x.stream(core.Wish{Token: b.Token, Action: "events", Meta: b.Meta}).Recv(); fault.From(err).Code != "LOCKED" {
		t.Fatalf("a new stream: %v", err)
	}
	b.Do(t, "iam.lock", nil, nil) // twice is once

	var o LockOut
	b.Do(t, "iam.lock.get", nil, &o)
	if !o.Locked || o.Why != "person" || o.Left != 3 || o.Alerts != nil || strings.Join(o.Methods, " ") != "passkey" {
		t.Fatalf("%+v", o)
	}
	// What was signed for something else does not open it.
	if _, err := b.Try("iam.unlock", UnlockIn{Passkey: d.Sign(t, x.challenge(b), b.Meta.Origin)}); err == nil {
		t.Fatal("a signature for the sign-in unlocked the screen")
	}
	x.unlockKey(b, d)
	b.Do(t, "me.get", nil, &after)
	if after.Session.ID != before.Session.ID {
		t.Fatal("unlocking made another session")
	}
	b.Refused(t, "IDENTITY", "tst.destroy", objectIn{"shop"}, "shop") // a fresh check does not outlive the lock
}

func TestIAM07_E2_ThreeFailuresEndTheSession(t *testing.T) {
	x, b, d := ready(t)
	x.app(b, func(a string) { x.confirmKey(b, d, a) })
	b.Do(t, "iam.lock", nil, nil)
	b.Refused(t, "IAM-UNLOCK-STRONG", "iam.unlock", UnlockIn{Password: secretWord})
	var wrong, over atomic.Int32
	var wg sync.WaitGroup
	for range 12 {
		q := *b
		wg.Go(func() {
			_, err := q.Try("iam.unlock", UnlockIn{Code: "000000"})
			switch fault.From(err).Code {
			case "IAM-05-E1":
				wrong.Add(1)
			case "IAM-07-E2", "SIGNED-OUT":
				over.Add(1)
			default:
				t.Errorf("%v", err)
			}
		})
	}
	wg.Wait()
	if wrong.Load() > 2 || over.Load() < 10 {
		t.Fatalf("%d wrong, %d over", wrong.Load(), over.Load())
	}
	b.Refused(t, "SIGNED-OUT", "iam.lock.get", nil)
	if x.one(`SELECT reason FROM iam_session WHERE state = 'ended' AND reason = 'locked'`) != "locked" {
		t.Fatal("the reason is missing")
	}
	if n := len(x.entries("iam.unlock", "refused")); n < 2 {
		t.Fatalf("%d entries in the audit log", n)
	}
}

func TestIAM07_T02_LocksByItself(t *testing.T) {
	x, b, d := ready(t)
	me := x.one(`SELECT person FROM iam_session LIMIT 1`)
	set := func(key, person string, v any) {
		t.Helper()
		if _, err := x.m.k.Settings.Set(context.Background(), me, person, key, v); err != nil {
			t.Fatal(err)
		}
	}
	set(lockAfter, me, 15)
	x.pass(14 * time.Minute)
	b.Do(t, "me.get", nil, nil)
	// What the page does by itself is no activity.
	quiet := *b
	quiet.Meta.Idle = true
	for range 17 {
		x.pass(time.Minute)
		_, _ = quiet.Try("me.get", nil)
	}
	quiet.Refused(t, "LOCKED", "me.get", nil)
	x.unlockKey(b, d) // although only time has locked it
	b.Do(t, "me.get", nil, nil)

	// The maximum of the server counts for those who chose never.
	set(lockAfter, me, 0)
	set(lockMost, "", 5)
	b.Refused(t, "IAM-LOCK-ALWAYS", "iam.lock.never", LockChoice{true})
	x.pass(7 * time.Minute)
	x.m.sweep(context.Background())
	if x.one(`SELECT locked_why FROM iam_session WHERE state = 'locked'`) != "idle" {
		t.Fatal("not locked")
	}
	set(lockMost, "", 0)
	x.unlockKey(b, d)
	set(lockAfter, me, 1)
	b.Do(t, "iam.lock.never", LockChoice{true}, nil)
	x.pass(time.Hour)
	b.Do(t, "me.get", nil, nil)
	c := iamtest.Tunnel(x.Kernel) // another browser of the same person is locked
	x.byKey(c, d)
	x.pass(time.Hour)
	c.Refused(t, "LOCKED", "me.get", nil)
}

func TestIAM07_T03_ADisplayOnlyShows(t *testing.T) {
	x, b, d := ready(t)
	me := x.one(`SELECT person FROM iam_session LIMIT 1`)
	if _, err := x.m.k.Settings.Set(context.Background(), me, me, lockAfter, 1); err != nil {
		t.Fatal(err)
	}
	b.Do(t, "iam.display.start", nil, nil)
	var out MeOut
	b.Do(t, "me.get", nil, &out)
	if !out.Session.Display || out.Session.Lock != 0 || len(out.Roles) != 1 || out.Roles[0] != "Viewer" {
		t.Fatalf("%+v", out)
	}
	for _, p := range out.Permissions {
		if p == "people.manage" || p == "access.policy" || p == "terminal.use" {
			t.Errorf("a display may %s", p)
		}
	}
	b.Refused(t, "DISPLAY", "tst.change", objectIn{"shop"})
	b.Refused(t, "NO-PERMISSION", "iam.limits.get", nil)
	b.Refused(t, "IAM-DISPLAY", "iam.lock", nil)
	x.pass(80 * 24 * time.Hour)
	b.Do(t, "me.get", nil, nil) // never locked, never idle
	x.pass(11 * 24 * time.Hour)
	b.Refused(t, "SIGNED-OUT", "me.get", nil)
	if x.exec(`UPDATE iam_session SET display = 0`) == nil && x.one(`SELECT count(*) FROM iam_session WHERE display = 1`) == "0" {
		t.Fatal("a display got its rights back")
	}
	_ = d
}

func TestIAM07_TransfersAreFinished(t *testing.T) {
	x, b, _ := ready(t)
	file := x.stream(core.Wish{Token: b.Token, Action: "events", Meta: b.Meta, After: new(int64)}) // not through the live channel
	if _, err := file.Recv(); err != nil {
		t.Fatal(err)
	}
	b.Do(t, "iam.lock", nil, nil)
	got := make(chan error, 1)
	go func() {
		for {
			if _, err := file.Recv(); err != nil {
				got <- err
				return
			}
		}
	}()
	select {
	case err := <-got:
		t.Fatalf("it was cut off: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	file.Close()
	if err := <-got; err == nil || errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
	_ = rpc.Request{}
}

func TestIAM08_T01_LimitsReachEverySession(t *testing.T) {
	x, b, d := ready(t)
	c := iamtest.Tunnel(x.Kernel)
	x.byKey(c, d)
	var l LimitsOut
	b.Do(t, "iam.limits.get", nil, &l)
	if l.Now.Tunnel != (Limit{720, 720}) || l.Now.Public != (Limit{120, 168}) || l.Recommended.Tunnel != l.Now.Tunnel || l.Mode != "tunnel" {
		t.Fatalf("%+v", l)
	}
	x.pass(30 * time.Minute)
	in := LimitsIn{Limits: l.Now}
	in.Tunnel.Idle = 20
	var look LimitsLook
	b.Do(t, "iam.limits.look", in, &look)
	if look.Ends != 1 || look.SignsOut {
		t.Fatalf("%+v", look)
	}
	b.Do(t, "iam.limits.set", in, nil)
	events := x.stream(core.Wish{Token: b.Token, Action: "events", Meta: b.Meta, After: new(int64)})
	c.Refused(t, "SIGNED-OUT", "me.get", nil)
	b.Do(t, "me.get", nil, nil)
	for {
		f, err := events.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(f.Message), "access.policy-changed") {
			break
		}
	}
	e := x.entries("iam.limits.set", "done")
	if b, _ := json.Marshal(e); len(e) != 1 || !strings.Contains(string(b), `"old"`) || !strings.Contains(string(b), `"new"`) {
		t.Fatalf("%v", e)
	}
}

func TestIAM08_E1_E2(t *testing.T) {
	x, b, _ := ready(t)
	var l LimitsOut
	b.Do(t, "iam.limits.get", nil, &l)
	x.pass(56*time.Minute + 30*time.Second)
	in := LimitsIn{Limits: l.Now}
	in.Tunnel = Limit{30, 1}
	if f := b.Refused(t, "IAM-08-E1", "iam.limits.set", in); f.Message != "This change signs you out in 3 minutes." {
		t.Fatal(f.Message)
	}
	in.Anyway = true
	b.Do(t, "iam.limits.set", in, nil)
	x.pass(4 * time.Minute)
	b.Refused(t, "SIGNED-OUT", "me.get", nil)

	_, b, _ = ready(t)
	in = LimitsIn{Limits: l.Now}
	in.Tunnel.Absolute = 91 * 24
	if f := b.Refused(t, "IAM-08-E2", "iam.limits.set", in); f.Data["field"] != "tunnel" {
		t.Fatal(f.Data)
	}
	in.Tunnel = Limit{121, 2}
	b.Refused(t, "SET-02-E1", "iam.limits.set", in)
	in.Tunnel = Limit{4, 2}
	b.Refused(t, "INVALID", "iam.limits.set", in)
	in = LimitsIn{Limits: l.Now}
	in.Roles = []RoleLimit{{"Nobody", Limit{30, 2}}}
	b.Refused(t, "INVALID", "iam.limits.set", in)
}

func TestIAM08_T03_Exceptions(t *testing.T) {
	x, b, _ := ready(t)
	vera := x.person("vera", "Viewer")
	v := iamtest.Tunnel(x.Kernel)
	x.password(v, "vera")
	var l LimitsOut
	b.Do(t, "iam.limits.get", nil, &l)
	in := LimitsIn{Limits: l.Now}
	in.Roles = []RoleLimit{{"Viewer", Limit{7 * 24 * 60, 90 * 24}}, {"Owner", Limit{30, 8}}}
	b.Do(t, "iam.limits.set", in, &l)
	if s := x.m.k.Settings.String(limitsByRole); s != "Viewer 7d 90d; Owner 30min 8h" || len(l.Now.Roles) != 2 {
		t.Fatal(s)
	}
	x.pass(31 * time.Minute)
	b.Refused(t, "SIGNED-OUT", "me.get", nil)
	x.pass(6 * 24 * time.Hour)
	v.Do(t, "me.get", nil, nil)
	v.Refused(t, "NO-PERMISSION", "iam.limits.set", in)
	_ = vera
}

func TestIAM08_T04_AClockThatNeverJumps(t *testing.T) {
	boot, up := "a", time.Hour
	old := uptime
	uptime = func() (string, time.Duration, bool) { return boot, up, true }
	t.Cleanup(func() { uptime = old })
	dir := t.TempDir()
	x := newKitIn(t, dir)
	x.person("dana", "Owner")
	b := iamtest.Tunnel(x.Kernel)
	x.password(b, "dana")
	x.set(20 * 24 * time.Hour)
	b.Do(t, "me.get", nil, nil)
	x.set(-40 * 24 * time.Hour)
	b.Do(t, "me.get", nil, nil)
	x.pass(13 * time.Hour)
	b.Refused(t, "SIGNED-OUT", "me.get", nil)
	// Also while NOVA itself starts again.
	x.password(b, "dana")
	at := x.m.steady()
	up += 13*time.Hour + 5*time.Minute
	x.m.now = func() time.Time { return time.Now().Add(1000 * time.Hour) }
	if err := x.m.startClock(context.Background()); err != nil {
		t.Fatal(err)
	}
	if d := x.m.steady() - at; d < 4*60_000 || d > 6*60_000 {
		t.Fatalf("the clock jumped by %d ms", d)
	}
	boot, up = "b", time.Minute
	x.m.now = func() time.Time { return time.Now().Add(-1000 * time.Hour) }
	if err := x.m.startClock(context.Background()); err != nil {
		t.Fatal(err)
	}
	if x.m.steady() < at {
		t.Fatal("the clock went back")
	}
}

// On encrypted ways the cookie is called "__Host-…". A session from before the
// update stays with its old cookie until it ends. A new one is never taken from
// it, because another name of the same domain could have planted it.
func TestIAM07_OldCookieOnlyForSessionsFromBefore(t *testing.T) {
	x, b, _ := ready(t)
	b.Do(t, "me.get", nil, nil)
	b.Meta.OldCookie = true
	b.Refused(t, "SIGNED-OUT", "me.get", nil)
	// As the update leaves the sessions that it finds.
	if _, err := x.m.k.Records.Exec(t.Context(), `UPDATE iam_session SET prefixed = 0`); err != nil {
		t.Fatal(err)
	}
	b.Do(t, "me.get", nil, nil)
	b.Do(t, "iam.sessions.list", nil, nil)
}
