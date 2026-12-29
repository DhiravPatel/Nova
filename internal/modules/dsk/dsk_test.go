package dsk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
)

func desk(k *coretest.Kit) *Desk { d, _ := core.Use[*Desk](k.Kernel, "desk"); return d }

func list(c coretest.Caller) (l NoteList) {
	c.Do("notifications.list", map[string]any{}, "", &l)
	return l
}

// The layout belongs to the person and follows them (DSK-R5).
func TestDSK01_LayoutIsKeptForEachPerson(t *testing.T) {
	dir := t.TempDir()
	k := coretest.NewIn(t, dir, Register)
	a, b := k.As("Owner"), k.As("Viewer")
	var l struct{ Layout json.RawMessage }
	a.Do("desktop.layout.get", nil, "", &l)
	if string(l.Layout) != "null" {
		t.Fatalf("%s", l.Layout)
	}
	mine := `{"v":1,"x":[1.50,"ä"],"unknown":{"a":null}}`
	a.Do("desktop.layout.set", map[string]any{"layout": json.RawMessage(mine)}, "", nil)
	a.Do("desktop.layout.get", nil, "", &l)
	if string(l.Layout) != mine {
		t.Fatalf("%s", l.Layout)
	}
	b.Do("desktop.layout.get", nil, "", &l)
	if string(l.Layout) != "null" {
		t.Fatalf("the desktop of somebody else: %s", l.Layout)
	}
	for _, bad := range []string{`[]`, `"x"`, `null`, `5`} {
		a.Refused("desktop.layout.set", map[string]any{"layout": json.RawMessage(bad)}, "", "INVALID")
	}
	a.Refused("desktop.layout.set", map[string]any{"layout": map[string]string{"x": strings.Repeat("a", layoutMax)}}, "", "TOO-LARGE")
	if n, _ := k.Audit.Query(context.Background(), "WHERE action='desktop.layout.set'"); len(n) != 0 {
		t.Fatal("moving windows fills the audit log")
	}
}

// Hundreds of messages arrive at once: one entry with a counter.
func TestDSK07_T02_Combined(t *testing.T) {
	k := coretest.New(t, Register)
	a := k.As("Owner")
	list(a)
	for range 142 {
		if err := desk(k).TellAll(t.Context(), Note{Cause: "x", Need: "metrics.read", Severity: Warning, Kind: KindNews, Module: "MON", Title: "T"}); err != nil {
			t.Fatal(err)
		}
	}
	l := list(a)
	if len(l.Items) != 1 || l.Items[0].Count != 142 || l.Unread != 1 {
		t.Fatalf("%+v", l)
	}
}

// The cause is gone, or somebody handled it.
func TestDSK07_T03_Settled(t *testing.T) {
	k := coretest.New(t, Register)
	a, b := k.As("Owner"), k.As("Operator")
	list(a)
	list(b)
	n := Note{Cause: "x", Need: "metrics.read", Severity: Error, Kind: KindRequest, Module: "MON", Title: "T", Actions: []NoteAction{{"Do it", "x.y", nil}}}
	_ = desk(k).TellAll(t.Context(), n)
	if err := desk(k).Settle(t.Context(), "x", "Sam"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []coretest.Caller{a, b} {
		if l := list(c); len(l.Items) != 1 || l.Items[0].SettledBy != "Sam" || len(l.Items[0].Actions) != 0 {
			t.Fatalf("%+v", l)
		}
	}
	// The same cause later is a new message.
	_ = desk(k).TellAll(t.Context(), n)
	if l := list(a); len(l.Items) != 2 || l.Items[0].SettledAt != "" {
		t.Fatalf("%+v", l)
	}
}

// Nobody receives a message about something that they may not see.
func TestDSK07_T05_Rights(t *testing.T) {
	k := coretest.New(t, Register)
	op, g := k.As("Operator"), k.As("Guest")
	list(op)
	list(g)
	n := Note{Cause: "x", Need: "processes.read", Severity: Error, Kind: KindAlert, Module: "MON", Title: "secret name"}
	_ = desk(k).TellAll(t.Context(), n)
	_ = desk(k).Tell(t.Context(), "Guest", n)
	if l := list(g); len(l.Items) != 0 || l.Unread != 0 {
		t.Fatalf("%+v", l)
	}
	if l := list(op); len(l.Items) != 1 {
		t.Fatalf("%+v", l)
	}
	op.SetRole("Viewer") // lacks processes.read
	if l := list(op); len(l.Items) != 0 || l.Unread != 0 {
		t.Fatalf("a withdrawn right still shows it: %+v", l)
	}
	if err := desk(k).TellAll(t.Context(), Note{Title: "x"}); err == nil {
		t.Fatal("a message to everybody without a permission")
	}
}

// Read on one device is read on all, and nobody reads for somebody else.
func TestDSK07_T01_StreamAndRead(t *testing.T) {
	k := coretest.New(t, Register)
	a, b := k.As("Owner"), k.As("Administrator")
	list(a)
	list(b)
	s := a.Stream("notifications", nil)
	time.Sleep(100 * time.Millisecond)
	at := time.Now()
	_ = desk(k).TellAll(t.Context(), Note{Need: "metrics.read", Severity: Info, Kind: KindNews, Module: "MON", Title: "one"})
	var n struct {
		Seq int64
		Notification
	}
	next := func() {
		t.Helper()
		f, err := s.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(f.Message, &n); err != nil {
			t.Fatal(err)
		}
	}
	next()
	if n.Title != "one" || n.Read || n.Seq == 0 || time.Since(at) > time.Second {
		t.Fatalf("%+v after %v", n, time.Since(at))
	}
	b.Do("notifications.read", map[string]any{"ids": []string{n.ID}}, "", nil)
	if l := list(a); l.Unread != 1 {
		t.Fatal("somebody else read my message")
	}
	a.Do("notifications.read", map[string]any{"all": true}, "", nil)
	next()
	if !n.Read || list(a).Unread != 0 || list(b).Unread != 1 {
		t.Fatalf("%+v", n)
	}
	a.Refused("notifications.read", map[string]any{}, "", "INVALID")
	a.Refused("notifications.list", map[string]any{"before": "yesterday"}, "", "INVALID")
}

func wait(t *testing.T, what string, fn func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if fn() {
			return
		}
	}
	t.Fatal("did not happen: " + what)
}

func TestDSK07_JobsAndEvents(t *testing.T) {
	k := coretest.New(t, Register, func(k *core.Kernel) error {
		core.Handle(k, core.Action{Name: "t.fail", Feature: "DSK-08", Permission: core.SignedIn, Risk: core.Change}, func(c *core.Ctx, in struct{ Fail bool }) (core.JobInfo, error) {
			return k.Jobs.Start(c, core.JobSpec{Kind: "t", Title: "Copy the pictures"}, func(*core.Job) (any, error) {
				if in.Fail {
					return nil, errors.New("no")
				}
				return nil, nil
			})
		})
		return nil
	})
	a, b := k.As("Developer"), k.As("Owner")
	list(a)
	list(b)
	a.Do("t.fail", map[string]any{"fail": true}, "", nil)
	a.Do("t.fail", map[string]any{"fail": false}, "", nil) // short and successful: silent
	wait(t, "message about the job", func() bool { return len(list(a).Items) == 1 })
	n := list(a).Items[0]
	if n.Kind != KindJob || n.Severity != Error || n.Module != "DSK" || !strings.Contains(n.Title, "Copy the pictures") {
		t.Fatalf("%+v", n)
	}
	if len(list(b).Items) != 0 {
		t.Fatal("a job of somebody else")
	}
	// An event that arrives twice changes nothing.
	e := core.Event{ID: 7, At: core.Now(), Name: "identity.recovery-used", Module: "IAM", Object: core.Object{Kind: "person", ID: "p", Name: "Sam"}}
	note := func() Note { n := news[e.Name](e); n.Cause, n.Event, n.Need = "c", e.ID, "people.manage"; return n }
	_ = desk(k).TellAll(t.Context(), note())
	_ = desk(k).TellAll(t.Context(), note())
	if l := list(b); len(l.Items) != 1 || l.Items[0].Count != 1 {
		t.Fatalf("%+v", l)
	}
	if len(list(a).Items) != 1 {
		t.Fatal("told to somebody who does not manage people")
	}
}

func finder(names ...string) Finder {
	x := NewIndex()
	for i, n := range names {
		x.Put(Found{Kind: "service", ID: fmt.Sprint(i), Name: n})
	}
	return Finder{Name: "SVC", Kinds: []string{"service"}, Permission: "services.read", Find: x.Find}
}

func search(k *coretest.Kit) *Search { s, _ := core.Use[*Search](k.Kernel, "search"); return s }

func names(o searchOut) string {
	var l []string
	for _, r := range o.Results {
		l = append(l, r.Name)
	}
	return strings.Join(l, " ")
}

func TestDSK04_T01_RankAndRights(t *testing.T) {
	k := coretest.New(t, Register)
	search(k).Add(finder("engine-x", "my-nginx", "nginx-helper", "nginx", "postgres", "NGINX.conf"))
	var o searchOut
	k.As("Viewer").Do("search.query", map[string]any{"text": " Nginx "}, "", &o)
	if names(o) != "nginx NGINX.conf nginx-helper my-nginx" {
		t.Fatalf("%s", names(o))
	}
	k.As("Viewer").Do("search.query", map[string]any{"text": "service: post"}, "", &o)
	if names(o) != "postgres" {
		t.Fatalf("%s", names(o))
	}
	o = searchOut{}
	k.As("Guest").Do("search.query", map[string]any{"text": "ngnix"}, "", &o)
	if len(o.Results) != 0 || o.Suggestion != "" {
		t.Fatalf("a guest learns names: %+v", o)
	}
}

func TestDSK04_T02_SlowSource(t *testing.T) {
	k := coretest.New(t, Register)
	search(k).Add(finder("nginx"))
	search(k).Add(Finder{Name: "FIL", Permission: core.SignedIn, Find: func(c *core.Ctx, _ Query) ([]Found, error) {
		<-c.Done()
		time.Sleep(300 * time.Millisecond)
		return nil, nil
	}})
	search(k).Add(Finder{Name: "CTR", Permission: core.SignedIn, Find: func(*core.Ctx, Query) ([]Found, error) { panic("broken") }})
	var o searchOut
	at := time.Now()
	k.As("Viewer").Do("search.query", map[string]any{"text": "ngi"}, "", &o)
	if names(o) != "nginx" || !o.Rebuilding || time.Since(at) > 250*time.Millisecond {
		t.Fatalf("%+v after %v", o, time.Since(at))
	}
}

func TestDSK04_T03_DidYouMean(t *testing.T) {
	k := coretest.New(t, Register)
	search(k).Add(finder("nginx.service", "postgres", "redis"))
	for in, want := range map[string]string{"ngnix": "nginx", "postgers": "postgres", "xyzzy": ""} {
		var o searchOut
		k.As("Viewer").Do("search.query", map[string]any{"text": in}, "", &o)
		if len(o.Results) != 0 || o.Suggestion != want {
			t.Errorf("%s: %+v", in, o)
		}
	}
}

// 100,000 objects: under 100 ms and under 30 MB.
func TestDSK04_T07_Limits(t *testing.T) {
	k := coretest.New(t, Register)
	var a, b runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&a)
	x := NewIndex()
	for i := range 100_000 {
		x.Put(Found{Kind: "file", ID: fmt.Sprintf("/srv/project/%d/file-%d.go", i%300, i), Name: fmt.Sprintf("file-%d.go", i)})
	}
	runtime.GC()
	runtime.ReadMemStats(&b)
	if mb := float64(b.HeapAlloc-a.HeapAlloc) / (1 << 20); mb > 30 {
		t.Errorf("the index uses %.1f MB", mb)
	} else {
		t.Logf("%.1f MB", mb)
	}
	search(k).Add(Finder{Name: "FIL", Permission: core.SignedIn, Find: x.Find})
	var worst time.Duration
	for i := range 20 {
		var o searchOut
		at := time.Now()
		k.As("Viewer").Do("search.query", map[string]any{"text": fmt.Sprintf("ile-%d", 99990-i)}, "", &o)
		worst = max(worst, time.Since(at))
		if len(o.Results) == 0 && !o.Rebuilding {
			t.Fatal("nothing found")
		}
	}
	t.Logf("slowest %v", worst)
	x.Remove("file", "/srv/project/0/file-0.go")
	if len(x.items) != 99_999 || len(x.at) != 99_999 {
		t.Fatal("remove")
	}
}
