package dep

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/release/hook"
)

func (b *bench) trigger(a *AppView, t M) TriggerOut {
	b.T.Helper()
	x := M{"when": "push", "branch": "main", "paths": []string{}, "how": "ask"}
	for k, v := range t {
		x[k] = v
	}
	var o TriggerOut
	b.Dev.Do("apps.triggers.set", M{"app": a.ID, "env": "test", "trigger": x}, "", &o)
	return o
}

// message sends what a code host would send, without a session.
func (b *bench) message(address, secret string, body M) {
	b.T.Helper()
	x, _ := json.Marshal(body)
	h := hmac.New(sha256.New, []byte(secret))
	h.Write(x)
	in, _ := json.Marshal(hook.In{ID: address[strings.LastIndex(address, "/")+1:], Body: x, Headers: hook.Headers{Type: "application/json", GitHub: "push", Signature: "sha256=" + hex.EncodeToString(h.Sum(nil))}})
	if _, err := b.Do(context.Background(), core.Wish{Action: hook.Action, Input: in}); err != nil {
		b.T.Errorf("the host learns something: %v", err)
	}
}

func (b *bench) push(commit string) M {
	r := b.code.URL + "/shop.git"
	return M{"ref": "refs/heads/main", "after": commit, "before": strings.Repeat("1", 40), "commits": []M{{"id": commit, "message": "x", "added": []string{"page.txt"}, "modified": []string{}, "removed": []string{}}},
		"repository": M{"full_name": "shop", "clone_url": r, "html_url": strings.TrimSuffix(r, ".git"), "ssh_url": "", "url": r}}
}

// DEP-03-T01, T04, T08, T09: a push is enough, only the newest counts.
func TestDEP03_Ask(t *testing.T) {
	b := start(t)
	a := b.app(nil)
	b.release(a, "test", head(b), nil)
	b.trigger(a, nil)
	soon := func() { b.m.askSoon(a.ID, "test") }
	b.until("the first look", func() bool {
		b.m.mu.RLock()
		defer b.m.mu.RUnlock()
		q := b.m.turns[a.ID+"/test"]
		return q != nil && !q.busy
	})
	b.sees(a, "test", "one") // what was there before is not released

	b.version("two", "")
	b.version("three", "")
	want := b.version("four", "")
	b.until("the newest is live", func() bool { soon(); return strings.HasPrefix(b.visit(a, "test"), "four") })
	b.until("it is recorded", func() bool { r := b.get(a.ID).Envs[0].Run; return r != nil && r.SwitchedAt != "" })
	d := b.detail(b.get(a.ID).Envs[0].Run.ID)
	if d.Origin != "push" || d.Release.Commit != want || len(d.Skipped) != 2 || d.Person != "" {
		t.Errorf("%+v", d)
	}
	// Paused with one switch.
	b.Dev.Do("apps.triggers.pause", M{"app": a.ID, "env": "test", "paused": true}, "", nil)
	b.version("five", "")
	soon()
	time.Sleep(700 * time.Millisecond)
	b.sees(a, "test", "four")
	b.Dev.Do("apps.triggers.pause", M{"app": a.ID, "env": "test", "paused": false}, "", nil)
	b.until("it goes on", func() bool { soon(); return strings.HasPrefix(b.visit(a, "test"), "five") })
	b.until("it is recorded", func() bool { r := b.get(a.ID).Envs[0].Run; return r != nil && r.State == runWatching })

	// Going back freezes the automatic releases, or the bad one would return.
	var o StartOut
	b.sure("releases.back", M{"app": a.ID, "name": "Shop", "env": "test"}, "Shop", &o)
	b.ended(o)
	if e := b.get(a.ID).Envs[0]; e.Frozen == nil || e.Frozen.Why != "back" {
		t.Errorf("%+v", e.Frozen)
	}
	b.version("six", "")
	soon()
	time.Sleep(700 * time.Millisecond)
	b.sees(a, "test", "four")

	// DEP-03-T05: the branch is rewritten.
	b.Dev.Do("apps.triggers.pause", M{"app": a.ID, "env": "test", "frozen": false}, "", nil)
	b.Put("shop/page.txt", "again")
	git(t, b.repo, "checkout", "-q", "--orphan", "other")
	git(t, b.repo, "branch", "-q", "-D", "main")
	git(t, b.repo, "branch", "-q", "-m", "main")
	b.commit("A new beginning")
	b.until("the present state is live", func() bool { soon(); return strings.HasPrefix(b.visit(a, "test"), "again") })
	b.until("it is recorded", func() bool { r := b.get(a.ID).Envs[0].Run; return r != nil && r.State == runWatching })
	if r := b.get(a.ID).Envs[0].Run; !contains(r.Warnings, "jump") {
		t.Errorf("%+v", r.Warnings)
	}
}

// DEP-03-T03, T08: messages of the host.
func TestDEP03_Messages(t *testing.T) {
	b := start(t)
	a := b.app(nil)
	b.release(a, "test", head(b), nil)
	o := b.trigger(a, M{"how": "message"})
	if !strings.HasPrefix(o.Address, "https://test.example.org/.well-known/nova-hook/") || len(o.Secret) < 30 {
		t.Fatalf("%+v", o)
	}
	b.PlantValue("signature", o.Secret)
	time.Sleep(time.Second) // the first look is over, the next one comes in minutes
	two := b.version("two", "")
	for range 10 {
		b.message(o.Address, "wrong-secret-wrong-secret", b.push(two))
	}
	other := b.push(two)
	other["repository"] = M{"full_name": "evil/shop", "clone_url": "https://example.org/evil/shop.git", "html_url": "https://example.org/evil/shop"}
	b.message(o.Address, o.Secret, other)
	b.message("https://x/"+core.NewID(), o.Secret, b.push(two))
	time.Sleep(600 * time.Millisecond)
	b.sees(a, "test", "one")
	tr := b.get(a.ID).Envs[0].Trigger
	if tr.Refused != 11 || len(tr.Refusals) != 10 || tr.Refusals[0].Why != "repository" || tr.Refusals[1].Why != "signature" {
		t.Errorf("%+v", tr)
	}
	from := time.Now()
	b.message(o.Address, o.Secret, b.push(two))
	b.until("the release begins", func() bool { r := b.get(a.ID).Envs[0].Run; return r != nil && r.Origin == "push" })
	if d := time.Since(from); d > 5*time.Second {
		t.Errorf("it began after %s", d)
	}
	b.until("it is live", func() bool { return strings.HasPrefix(b.visit(a, "test"), "two") })
	if b.get(a.ID).Envs[0].Trigger.SeenAt == "" {
		t.Error("no message was seen")
	}
	b.NoLeaks()

	// DEP-03-T02: without an address nobody can send a message.
	b.door.mu.Lock()
	b.door.names = map[string]string{}
	b.door.mu.Unlock()
	if o = b.trigger(a, M{"how": "message"}); o.App.Envs[0].Trigger.How != "ask" || o.App.Envs[0].Trigger.Problem == nil || o.App.Envs[0].Trigger.Problem.Code != "DEP-03-E1" {
		t.Errorf("%+v", o.App.Envs[0].Trigger)
	}
	b.Dev.Refused("apps.triggers.set", M{"app": a.ID, "env": "test", "trigger": M{"when": "push", "branch": "nowhere", "paths": []string{}, "how": "ask"}}, "", "DEP-NO-BRANCH")
	b.Dev.Refused("apps.triggers.set", M{"app": a.ID, "env": "test", "trigger": M{"when": "checks", "branch": "main", "paths": []string{}, "how": "ask"}}, "", "DEP-HOST-ACCESS")
}

// New tags, and folders that do not matter.
func TestDEP03_TagsAndPaths(t *testing.T) {
	b := start(t)
	a := b.app(nil)
	b.release(a, "test", head(b), nil)
	b.trigger(a, M{"when": "tag", "tags": "v*"})
	b.version("two", "")
	git(t, b.repo, "tag", "nightly")
	git(t, b.repo, "tag", "v2")
	git(t, b.repo, "push", "-q", b.host, "nightly", "v2")
	soon := func() { b.m.askSoon(a.ID, "test") }
	b.until("the tag is live", func() bool { soon(); return strings.HasPrefix(b.visit(a, "test"), "two") })
	b.until("it is recorded", func() bool { r := b.get(a.ID).Envs[0].Run; return r != nil && r.State == runWatching })
	if r := b.get(a.ID).Envs[0].Run; r.Origin != "tag" || r.Release.Ref != "v2" {
		t.Errorf("%+v", r.Release)
	}
	b.trigger(a, M{"paths": []string{"web"}})
	b.version("three", "")
	for range 5 {
		soon()
		time.Sleep(200 * time.Millisecond)
	}
	b.sees(a, "test", "two")
	b.Put("shop/web/x", "1")
	b.commit("In the folder")
	b.until("the folder counts", func() bool { soon(); return strings.HasPrefix(b.visit(a, "test"), "three") })
}

// DEP-06, DEP-15: the log and the history.
func TestDEP15_History(t *testing.T) {
	b := start(t)
	b.value("MAIL_KEY", "alpha", "test")
	a := b.app(nil)
	one := b.release(a, "test", head(b), nil)
	b.value("MAIL_KEY", "beta", "test")
	two := b.release(a, "test", b.version("two", ""), nil)
	bad := b.failed(a, "test", b.version("bad", "ends"), "DEP-PROGRAM-ENDED")
	list := func(in M) []string {
		in["app"] = a.ID
		var o Runs
		b.Dev.Do("releases.list", in, "", &o)
		ids := []string{}
		for _, r := range o.Runs {
			ids = append(ids, r.ID)
		}
		return ids
	}
	for _, x := range []struct {
		in   M
		want []string
	}{
		{M{}, []string{bad.ID, two.ID, one.ID}},
		{M{"result": "failed"}, []string{bad.ID}},
		{M{"search": "page tw"}, []string{two.ID}},
		{M{"search": one.Release.Commit[:8]}, []string{one.ID}},
		{M{"search": "%"}, []string{}},
		{M{"limit": 1, "after": bad.ID}, []string{two.ID}},
		{M{"to": one.StartedAt}, []string{one.ID}},
		{M{"person": "nobody"}, []string{}},
	} {
		if got := list(x.in); fmt.Sprint(got) != fmt.Sprint(x.want) {
			t.Errorf("%v: %v, expected %v", x.in, got, x.want)
		}
	}
	b.Dev.Refused("releases.list", M{"app": a.ID, "result": "perhaps"}, "", "INVALID")
	var c Compared
	b.Dev.Do("releases.compare", M{"app": a.ID, "a": one.Release.ID, "b": two.Release.ID}, "", &c)
	if len(c.Commits.Commits) != 1 || len(c.Variables) != 1 || c.Variables[0] != (SettingChange{"MAIL_KEY", "value"}) || !contains(c.Files, "page.txt") {
		t.Errorf("%+v", c)
	}
	x, _ := json.Marshal(c)
	if strings.Contains(string(x), "beta") {
		t.Error("a value is shown")
	}

	read := func(in M) (lines []LogLine, steps map[string]string) {
		in["run"], steps = bad.ID, map[string]string{}
		call := b.Dev.Stream("releases.log", in)
		for {
			f, err := call.Recv()
			if err != nil {
				return lines, steps
			}
			var g logMsg
			_ = json.Unmarshal(f.Message, &g)
			lines = append(lines, g.Lines...)
			if g.Step != nil {
				steps[g.Step.ID] = g.Step.State
			}
		}
	}
	all, steps := read(M{})
	if len(all) < 8 || steps["check"] != stepFailed || steps["switch"] != stepSkipped {
		t.Errorf("%d %v", len(all), steps)
	}
	for i := range all {
		if all[i].N != int64(i+1) {
			t.Fatalf("line %d has the number %d", i+1, all[i].N)
		}
	}
	if l, _ := read(M{"after": all[3].N}); len(l) != len(all)-4 {
		t.Errorf("%d lines behind the fourth of %d", len(l), len(all))
	}
	if l, _ := read(M{"only": "errors"}); len(l) == 0 || !strings.Contains(l[0].Text, "Cannot find module") {
		t.Errorf("%+v", l)
	}
	if l, s := read(M{"only": "steps"}); len(l) != 0 || len(s) != len(bad.Steps) {
		t.Errorf("%+v %v", l, s)
	}
	b.As("Guest").Refused("releases.get", M{"run": bad.ID}, "", "NO-PERMISSION") // DEP-06-T04
}

// DEP-06-T02: the end of an endless log is kept.
func TestDEP06_T02_Long(t *testing.T) {
	b := start(t)
	k, err := b.m.openBook(core.NewID())
	if err != nil {
		t.Fatal(err)
	}
	k.begin("build")
	text := strings.Repeat("x", 15000)
	for range 5000 { // 75 MB
		k.say("%s", text)
	}
	k.say("the last words")
	n, cut, cause := k.end()
	size, last := 0, LogLine{}
	_ = k.read(context.Background(), "", 0, func(l LogLine) bool { size += len(l.Text); last = l; return true })
	if n != 5001 || !cut || size < 40<<20 || size > stepMax+pieceMax || last.Text != "the last words" || cause.Text != "the last words" {
		t.Errorf("%d %v %d %q", n, cut, size, last.Text)
	}
}
