package dep

import (
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/modules/dom"
)

// DEP-04-T01, DEP-05-T01, DEP-07-T01, DEP-08-T01, DEP-10-T01, DEP-10-T09: a
// release, a second one without a failed request, and the way back.
func TestDEP07_NormalCase(t *testing.T) {
	b := start(t)
	b.secret("PAY_KEY", "test")
	a := b.app(nil)
	if a.State != "new" || len(a.Envs) != 1 {
		t.Fatalf("%+v", a)
	}
	one := git(t, b.repo, "rev-parse", "HEAD")
	d := b.release(a, "test", one, M{"reason": "the beginning"})
	b.sees(a, "test", "one")
	if d.State != runWatching || d.Release.State != live || d.Reason != "the beginning" || d.step("build-make").State != stepDone || d.step("watch").State != stepRunning {
		t.Errorf("%+v", d)
	}

	// Somebody visits all the time while the next version arrives.
	stop, failed := make(chan struct{}), make(chan []string)
	go func() {
		bad := []string{}
		for {
			select {
			case <-stop:
				failed <- bad
				return
			default:
				if s := b.visit(a, "test"); !strings.HasPrefix(s, "one") && !strings.HasPrefix(s, "two") {
					bad = append(bad, s)
				}
			}
		}
	}()
	two := b.version("two", "")
	d2 := b.release(a, "test", two, nil)
	b.sees(a, "test", "two")
	close(stop)
	if bad := <-failed; len(bad) > 0 {
		t.Errorf("%d visitors saw a failure, the first one %q", len(bad), bad[0])
	}
	if len(d2.Changes) != 1 || d2.Changes[0].Subject != "Page two" || d2.Former == nil || d2.Former.ID != d.Release.ID || d2.Former.State != standby {
		t.Errorf("%+v %+v", d2.Changes, d2.Former)
	}
	if n := b.running(a.ID); n != 2 {
		t.Errorf("%d programs, the former one should wait", n)
	}
	if x := b.detail(d.ID); x.State != runDone {
		t.Errorf("the first run is %s", x.State)
	}

	// Back within seconds, and forward again.
	var p BackPlan
	b.Dev.Do("releases.back.plan", M{"app": a.ID, "env": "test"}, "", &p)
	if p.Release == nil || p.Release.ID != d.Release.ID || len(p.Lost) != 1 || len(p.Back) != 1 {
		t.Fatalf("%+v", p)
	}
	from := time.Now()
	var o StartOut
	b.sure("releases.back", M{"app": a.ID, "name": "Shop", "env": "test"}, "Shop", &o)
	x := b.ended(o)
	if x.State != runDone || !x.AsksReason || x.step("start").State != stepSkipped {
		t.Errorf("%+v\n%s", x, b.log(x.ID))
	}
	if d := time.Since(from); d > 5*time.Second {
		t.Errorf("going back took %s", d)
	}
	b.sees(a, "test", "one")
	b.Dev.Do("releases.reason", M{"run": x.ID, "reason": "The new page was wrong."}, "", nil)
	if x = b.detail(x.ID); x.Reason != "The new page was wrong." || x.AsksReason {
		t.Errorf("%+v", x)
	}
	b.sure("releases.back", M{"app": a.ID, "name": "Shop", "env": "test", "release": d2.Release.ID}, "Shop", &o)
	b.ended(o)
	b.sees(a, "test", "two")
	// DEP-R4: the program had the secret, and its log only shows that there is one.
	if l := b.output(a, "test"); !strings.Contains(l, "version two key") {
		t.Errorf("%q", l)
	}
	b.NoLeaks()
}

// failed releases a version that must not reach anybody.
func (b *bench) failed(a *AppView, env, commit, code string) *RunDetail {
	b.T.Helper()
	d := b.ended(b.begin(a, env, commit, nil))
	if d.code() != code || d.State != runFailed || d.SwitchedAt != "" {
		b.T.Fatalf("expected %s: %+v\n%s", code, d, b.log(d.ID))
	}
	return d
}

// DEP-R1: whatever is wrong with the new version, visitors keep the old one,
// nothing of the new one runs on, and the reason is said.
func TestDEP08_Failures(t *testing.T) {
	b := start(t)
	a := b.app(M{"health": M{"row": 1, "withinSec": 10}})
	b.release(a, "test", git(t, b.repo, "rev-parse", "HEAD"), nil)
	say := func(d *RunDetail) string { return d.Error.(map[string]any)["message"].(string) }

	// DEP-08-T02
	d := b.failed(a, "test", b.version("two", "redirects"), "DEP-08-E1")
	if say(d) != "The check was redirected to /login." || d.Release.State != rejected {
		t.Errorf("%+v", d)
	}
	// DEP-08-T03
	b.failed(a, "test", b.version("two", "no-database"), "DEP-08-E2")
	// The program ends by itself; its last words are in the log.
	d = b.failed(a, "test", b.version("two", "ends"), "DEP-PROGRAM-ENDED")
	if c := d.step("check").Cause; c == nil || c.Key != "module" {
		t.Errorf("%+v\n%s", c, b.log(d.ID))
	}
	b.sees(a, "test", "one")
	if n := b.running(a.ID); n != 1 {
		t.Errorf("%d programs run", n)
	}
	if v := b.get(a.ID); v.Envs[0].Live == nil || v.Envs[0].Last.State != runFailed || v.State != "live" {
		t.Errorf("%+v", v.Envs[0])
	}
	// DEP-08-T09: checks are paused with a reason.
	b.Dev.Refused("apps.edit", M{"app": a.ID, "checksPaused": M{"on": true, "reason": " "}}, "", "INVALID")
	b.Dev.Do("apps.edit", M{"app": a.ID, "checksPaused": M{"on": true, "reason": "The host of the payment service is away."}}, "", nil)
	b.release(a, "test", b.version("three", "sick"), nil)
	b.sees(a, "test", "three")
}

// DEP-01-T02: the real port is named. DEP-08-T01: until healthy it waits.
func TestDEP01_T02_Port(t *testing.T) {
	b := start(t)
	a := b.app(nil)
	d := b.failed(a, "test", b.version("two", "elsewhere"), "DEP-01-E1")
	e := d.Error.(map[string]any)["data"].(map[string]any)
	// Only Linux tells where a program listens.
	if l, _ := e["real"].([]any); len(l) != 1 && runtime.GOOS == "linux" {
		t.Errorf("%+v", d.Error)
	}
	if b.running(a.ID) != 0 || len(b.door.history) != 0 {
		t.Error("something is left")
	}
}

// DEP-05: a failing step, the finished result, nothing of the server.
func TestDEP05_Build(t *testing.T) {
	b := start(t)
	b.secret("PAY_KEY", "test")
	p := plan()
	p["steps"] = []M{{"id": "look", "title": "Look around", "command": "env > made.txt; cat made.txt"}, {"id": "make", "title": "Make it", "command": "test ! -e broken || { echo 'error TS2304: Cannot find name'; exit 2; }"}}
	a := b.app(M{"plan": p})
	b.Put("shop/broken", "1")
	bad := b.commit("Broken")
	d := b.failed(a, "test", bad, "DEP-BUILD-FAILED")
	if s := d.step("build-make"); s.State != stepFailed || s.Cause == nil || s.Cause.Key != "types" || d.step("build-look").State != stepDone || d.step("store").State != stepSkipped {
		t.Errorf("%+v", d.Steps)
	}
	if strings.Contains(b.log(d.ID), "PAY_KEY") {
		t.Error("the build knows the name of a secret that was not named for it")
	}
	git(t, b.repo, "rm", "-q", "broken")
	good := b.commit("Repaired")
	one := b.release(a, "test", good, nil)
	// DEP-05-T05: the same commit is not built again.
	b.env(a, M{"env": "production", "new": true})
	b.secret("PAY_KEY", "production")
	b.address(a.ID, "production")
	two := b.release(a, "production", good, nil)
	if two.Release.ID != one.Release.ID || two.step("build-make").State != stepSkipped {
		t.Errorf("%+v", two)
	}
	b.sees(a, "production", "one")
	b.NoLeaks()
}

// DEP-04-T02, DEP-R3, DEP-04-T05: one release at a time, and stopping one.
func TestDEP04_OneAtATime(t *testing.T) {
	b := start(t)
	p := plan()
	p["steps"] = []M{{"id": "make", "title": "Make it", "command": "test ! -e slow || { echo waiting; sleep 30; }"}}
	a := b.app(M{"plan": p})
	b.release(a, "test", git(t, b.repo, "rev-parse", "HEAD"), nil)
	b.Put("shop/slow", "1")
	slow := b.commit("Slow")
	o := b.begin(a, "test", slow, nil)
	f := b.As("Administrator").Confirmed().Refused("releases.start", M{"app": a.ID, "name": "Shop", "env": "test", "version": M{"kind": "commit", "value": slow}}, "Shop", "DEP-04-E1")
	if f.Message != "Developer is releasing this application right now." || f.Data["run"] != o.Run {
		t.Errorf("%+v", f)
	}
	b.until("the build runs", func() bool { return strings.Contains(b.log(o.Run), "waiting") })
	if v := b.get(a.ID); v.Envs[0].Run == nil || v.Envs[0].Run.ID != o.Run {
		t.Errorf("%+v", v.Envs[0].Run)
	}
	b.Dev.Do("releases.stop", M{"run": o.Run}, "", nil)
	d := b.ended(o)
	if d.State != runStopped || d.Error != nil {
		t.Errorf("%+v", d)
	}
	b.sees(a, "test", "one")
	b.Dev.Refused("releases.stop", M{"run": o.Run}, "", "DEP-SWITCHED")
}

// DEP-07-T02 and the strategy "stop then start": visitors see a notice for a
// moment, and a failure brings the old version back.
func TestDEP07_StopThenStart(t *testing.T) {
	b := start(t)
	a := b.app(nil)
	b.release(a, "test", git(t, b.repo, "rev-parse", "HEAD"), nil)
	b.m.measure = func() (int, int, bool) { return 1000, 10, true }
	two := b.version("two", "")
	b.Dev.Confirmed().Refused("releases.start", M{"app": a.ID, "name": "Shop", "env": "test", "version": M{"kind": "commit", "value": two}}, "Shop", "DEP-07-E1")
	d := b.release(a, "test", two, M{"short": true})
	b.sees(a, "test", "two")
	if h := b.door.history; len(h) != 3 || h[1].Notice == nil || len(h[2].Ways) != 1 {
		t.Errorf("%+v", h)
	}
	if n := b.running(a.ID); n != 1 {
		t.Errorf("%d programs", n)
	}
	_ = d
	b.env(a, M{"env": "test", "strategy": "stop"})
	b.failed(a, "test", b.version("three", "ends"), "DEP-PROGRAM-ENDED")
	b.until("the old version is back", func() bool { return strings.HasPrefix(b.visit(a, "test"), "two") })
}

// DEP-07-T03: errors rise while some visitors try the new version.
func TestDEP07_T03_Trial(t *testing.T) {
	b := start(t)
	a := b.app(nil)
	b.release(a, "test", git(t, b.repo, "rev-parse", "HEAD"), nil)
	b.env(a, M{"env": "test", "trial": 10})
	old := b.door.now(a.ID, "test").Ways[0].Port
	b.door.mu.Lock()
	b.door.numbers = func(port int) dom.Numbers {
		if port == old || port == 0 {
			return dom.Numbers{Requests: 1000, Errors: 1}
		}
		return dom.Numbers{Requests: 100, Errors: 4}
	}
	b.door.mu.Unlock()
	d := b.failed(a, "test", b.version("two", ""), "DEP-07-E2")
	if m := d.Error.(map[string]any)["message"]; m != "Errors rose from 0.1 to 4.0 percent, so visitors were moved back." {
		t.Error(m)
	}
	var w []dom.ServedWay
	for _, s := range b.door.history {
		if len(s.Ways) == 2 {
			w = s.Ways
		}
	}
	if len(w) != 2 || w[0].Weight != 90 || w[1].Weight != 10 {
		t.Errorf("%+v", w)
	}
	b.sees(a, "test", "one")
	if b.running(a.ID) != 2 {
		t.Error("the new version does not wait for a look")
	}
	b.door.mu.Lock()
	b.door.numbers = func(int) dom.Numbers { return dom.Numbers{Requests: 300, Errors: 0} }
	b.door.mu.Unlock()
	b.release(a, "test", b.version("three", ""), nil)
	b.sees(a, "test", "three")
}

// The entrance refuses: nothing has changed.
func TestDEP07_EntranceRefuses(t *testing.T) {
	b := start(t)
	a := b.app(nil)
	b.release(a, "test", git(t, b.repo, "rev-parse", "HEAD"), nil)
	b.door.mu.Lock()
	b.door.refuse = errNo
	b.door.mu.Unlock()
	d := b.ended(b.begin(a, "test", b.version("two", ""), nil))
	if d.State != runFailed || d.SwitchedAt != "" {
		t.Errorf("%+v", d)
	}
	b.sees(a, "test", "one")
	if v := b.get(a.ID); v.Envs[0].Live.Subject != "first" || b.running(a.ID) != 1 {
		t.Errorf("%+v", v.Envs[0].Live)
	}
}

// DEP-10-T02, T03: what was cleaned up, and a secret of that time.
func TestDEP10_Failures(t *testing.T) {
	b := start(t)
	id, _ := b.secret("PAY_KEY", "test")
	a := b.app(nil)
	one := b.release(a, "test", git(t, b.repo, "rev-parse", "HEAD"), nil)
	b.release(a, "test", b.version("two", ""), nil)
	b.release(a, "test", b.version("three", ""), nil)
	b.Dev.Confirmed().Do("secrets.delete", M{"secret": id, "name": "PAY_KEY"}, "PAY_KEY", nil)
	var p BackPlan
	b.Dev.Do("releases.back.plan", M{"app": a.ID, "env": "test", "release": one.Release.ID}, "", &p)
	if len(p.Settings) != 1 || p.Settings[0] != (SettingChange{"PAY_KEY", "gone"}) || len(p.Lost) != 2 {
		t.Errorf("%+v", p)
	}
	in := M{"app": a.ID, "name": "Shop", "env": "test", "release": one.Release.ID}
	var o StartOut
	b.sure("releases.back", in, "Shop", &o)
	if d := b.ended(o); d.code() != "DEP-10-E2" {
		t.Errorf("%+v", d)
	}
	b.sees(a, "test", "three")
	in["settings"] = "today"
	b.sure("releases.back", in, "Shop", &o)
	b.ended(o)
	b.sees(a, "test", "one")
}
