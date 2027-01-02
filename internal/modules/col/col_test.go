package col

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/prm"
	"github.com/nova-desktop/nova/internal/rpc"
)

type obj = map[string]any

// bench has two projects with one database each.
type bench struct {
	*coretest.Kit
	m    *Module
	mu   sync.Mutex
	gone map[string]bool
}

func project(id, name string) core.Object {
	return core.Object{Kind: "project", ID: id, Name: name, Project: id}
}

var things = map[string]core.Object{"project a": project("a", "shop"), "project b": project("b", "secret-plan"),
	"database da": {Kind: "database", ID: "da", Name: "orders", Project: "a"}, "app x": {Kind: "app", ID: "x", Name: "shop", Project: "a"}, "database db": {Kind: "database", ID: "db", Name: "hidden-data", Project: "b"}}

func (b *bench) All() []core.Object { return []core.Object{things["project a"], things["project b"]} }

func newBench(t *testing.T, also ...func(*core.Kernel) error) *bench {
	b := &bench{gone: map[string]bool{}}
	b.Kit = coretest.New(t, append([]func(*core.Kernel) error{func(k *core.Kernel) error {
		k.Provide("prj.where", b)
		for _, kind := range []string{"project", "database", "app"} {
			k.Locate(kind, func(_ context.Context, _ *core.Person, o core.Object) ([]core.Object, bool) {
				b.mu.Lock()
				defer b.mu.Unlock()
				x, ok := things[kind+" "+o.ID]
				return []core.Object{x}, ok && !b.gone[kind+" "+o.ID]
			})
		}
		return nil
	}, dsk.Register}, append(also, Register)...)...)
	b.m, _ = core.Use[*Module](b.Kernel, "col")
	b.Reaches(prm.Reach())
	return b
}

func (b *bench) who(id, role string, projects ...string) coretest.Caller {
	p := core.Person{ID: id, Name: strings.ToUpper(id[:1]) + id[1:], State: "active", Account: coretest.Account}
	for _, x := range projects {
		p.Grants = append(p.Grants, core.Grant{Role: role, Scope: core.Scope{Kind: core.ScopeProject, ID: x}})
	}
	if len(projects) == 0 || projects[0] == "" {
		p.Roles = []string{role}
		p.Grants = []core.Grant{{Role: role, Scope: core.Scope{Kind: core.ScopeEverything}}}
	}
	if _, err := b.Records.Exec(context.Background(), `INSERT OR IGNORE INTO dsk_person VALUES (?,'now')`, id); err != nil {
		b.T.Fatal(err)
	}
	return b.Person(p)
}

func (b *bench) notes(person string) string {
	rows, err := b.Volatile.Read().Query(`SELECT title || ' | ' || body FROM dsk_note WHERE person = ?`, person)
	if err != nil {
		b.T.Fatal(err)
	}
	defer rows.Close()
	out := ""
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		out += s + "\n"
	}
	return out
}

func TestCOL04_T01_T02_T05_Comments(t *testing.T) {
	b := newBench(t)
	sam, kim, leo := b.who("sam", "Developer", "a"), b.who("kim", "Viewer", "a"), b.who("leo", "Developer", "b")
	guest := b.who("gus", "Guest", "a")
	boss := b.who("ada", "Administrator")
	on := func(kind, id string, more obj) obj {
		o := obj{"kind": kind, "id": id}
		for k, v := range more {
			o[k] = v
		}
		return o
	}
	var x Comment
	sam.Do("comments.add", on("database", "da", obj{"text": "Look \x1b[31mhere\u202e @kim <b>now</b>", "mentions": []string{"kim"}}), "", &x)
	if x.Body != "Look [31mhere @kim <b>now</b>" || len(x.Mentions) != 1 || x.Object.Name != "orders" {
		t.Errorf("%+v", x)
	}
	if n := b.notes("kim"); !strings.Contains(n, "Sam mentioned you: orders") || strings.Contains(n, "now") {
		t.Errorf("%q", n)
	}
	// Hidden and unknown are the same answer, whatever is asked.
	for _, id := range []string{"db", "nothing"} {
		sam.Refused("comments.list", on("database", id, nil), "", "NOT-FOUND")
		sam.Refused("comments.add", on("database", id, obj{"text": "x"}), "", "NOT-FOUND")
		sam.Refused("comments.people", on("database", id, nil), "", "NOT-FOUND")
	}
	for _, kind := range []string{"", "server", "session", "nonsense"} {
		sam.Refused("comments.list", on(kind, "da", nil), "", "NOT-FOUND")
	}
	guest.Refused("comments.list", on("database", "da", nil), "", "NO-PERMISSION")
	// A mention of somebody who works elsewhere says the same as of nobody.
	f := sam.Refused("comments.add", on("database", "da", obj{"text": "x", "mentions": []string{"leo"}}), "", "INVALID")
	g := sam.Refused("comments.add", on("database", "da", obj{"text": "x", "mentions": []string{"nobody"}}), "", "INVALID")
	if f.Message != g.Message {
		t.Error("tells that Leo exists", f, g)
	}
	if f := boss.Refused("comments.add", on("database", "da", obj{"text": "x", "mentions": []string{"leo"}}), "", "COL-04-E1"); f.Message != "Leo cannot see this project." {
		t.Error(f.Message)
	}
	raw, _ := sam.Try("comments.people", on("database", "da", nil), "")
	if s := string(raw); !strings.Contains(s, "Kim") || strings.Contains(s, "Leo") || strings.Contains(s, "Gus") {
		t.Error(s)
	}
	// Values that do not fit.
	for _, in := range []obj{{"text": ""}, {"text": " \n\x07"}, {"text": strings.Repeat("ä", 5001)}, {"text": "x", "line": 3}, {"text": "x", "line": -1}} {
		sam.Refused("comments.add", on("database", "da", in), "", "INVALID")
	}
	sam.Do("comments.add", on("database", "da", obj{"text": strings.Repeat("ä", 5000)}), "", nil)
	// Secrets.
	secret := "ghp_" + strings.Repeat("aB3dE6gH9", 4)
	h := sam.Refused("comments.add", on("database", "da", obj{"text": "use " + secret}), "", "COL-SECRET")
	if s, _ := h.Data["hidden"].(string); s == "" || strings.Contains(s, secret) {
		t.Errorf("%q", s)
	}
	// Changing: only own ones, and only who is new is told.
	kim.Refused("comments.edit", obj{"id": x.ID, "text": "changed"}, "", "COL-NOT-YOURS")
	kim.Refused("comments.remove", obj{"id": x.ID}, "", "COL-NOT-YOURS")
	leo.Refused("comments.remove", obj{"id": x.ID}, "", "NOT-FOUND")
	leo.Refused("comments.done", obj{"id": x.ID, "done": true}, "", "NOT-FOUND")
	before := b.notes("kim")
	sam.Do("comments.edit", obj{"id": x.ID, "text": "changed", "mentions": []string{"kim"}}, "", nil)
	if b.notes("kim") != before {
		t.Error("told twice")
	}
	kim.Do("comments.done", obj{"id": x.ID, "done": true}, "", &x)
	if x.DoneBy != "Kim" {
		t.Errorf("%+v", x)
	}
	var out CommentsOut
	sam.Do("comments.project", obj{"project": "a"}, "", &out)
	if out.Open != 1 || len(out.Comments) != 1 {
		t.Errorf("%+v", out)
	}
	sam.Refused("comments.project", obj{"project": "b"}, "", "NOT-FOUND")
	guest.Refused("comments.project", obj{"project": "a"}, "", "NO-PERMISSION")
	// The object goes, its comments stay for those who could read them.
	b.mu.Lock()
	b.gone["database da"] = true
	b.mu.Unlock()
	sam.Do("comments.list", on("database", "da", nil), "", &out)
	if len(out.Comments) != 2 || !out.Comments[0].Gone {
		t.Errorf("%+v", out)
	}
	leo.Refused("comments.list", on("database", "da", nil), "", "NOT-FOUND")
	// A flood.
	code := ""
	for range 40 {
		if _, err := sam.Try("comments.add", on("project", "a", obj{"text": "again"}), ""); err != nil {
			code = err.Error()
		}
	}
	if !strings.Contains(code, "a lot") {
		t.Error("nobody stops a flood", code)
	}
}

// next reads the messages of a stream until one fits.
func next(t *testing.T, s *rpc.Call, ok func(Around) bool) Around {
	t.Helper()
	type r struct {
		raw json.RawMessage
		err error
	}
	end := time.After(8 * time.Second)
	for {
		ch := make(chan r, 1)
		go func() { f, err := s.Recv(); ch <- r{f.Message, err} }()
		select {
		case <-end:
			t.Fatal("no fitting message")
		case x := <-ch:
			if x.err != nil {
				t.Fatal(x.err)
			}
			var a Around
			if err := json.Unmarshal(x.raw, &a); err != nil {
				t.Fatal(err)
			}
			if ok(a) {
				return a
			}
		}
	}
}

func TestCOL06_T01_T02_T04_Activity(t *testing.T) {
	b := newBench(t)
	sam, leo, guest := b.who("sam", "Developer", "a"), b.who("leo", "Developer", "b"), b.who("gus", "Guest", "a")
	var out ActivityOut
	sam.Do("activity.list", obj{}, "", &out)
	if out.Empty == nil || out.Empty.Code != "COL-06-E1" || out.Longer != 30 {
		t.Errorf("%+v", out)
	}
	for range 4 {
		b.Emit("deployment.switched", core.Object{Kind: "app", ID: "x", Name: "shop\x1b[2J", Project: "a"}, core.Data{"by": "Sam"})
	}
	b.Emit("project.created", things["project b"], core.Data{"by": "Leo"})
	b.Emit("project.stopped", things["project a"], core.Data{"reason": "crash"})
	b.Emit("project.member-changed", things["project a"], core.Data{"by": "Sam", "name": "Kim", "role": "Viewer"})
	b.EmitTo("leo", "project.deleted", things["project a"], core.Data{"by": "Leo"})
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		n := 0
		if _ = b.DB().QueryRow(`SELECT count(*) FROM col_activity`).Scan(&n); n == 7 {
			break
		}
	}
	says := func(c coretest.Caller, in obj) string {
		t.Helper()
		out = ActivityOut{}
		c.Do("activity.list", in, "", &out)
		s := []string{}
		for _, e := range out.Entries {
			s = append(s, e.Says)
		}
		return strings.Join(s, "; ")
	}
	if s := says(sam, obj{}); s != "Sam added Kim to “shop” as Viewer; Sam released “shop[2J” four times" {
		t.Error(s)
	}
	if s := says(sam, obj{"all": true}); !strings.Contains(s, "“shop” stopped") || strings.Contains(s, "secret") {
		t.Error(s)
	}
	if s := says(sam, obj{"all": true, "people": true}); strings.Contains(s, "stopped") {
		t.Error(s)
	}
	if s := says(leo, obj{"all": true}); s != "Leo created the project “secret-plan”" {
		t.Error(s)
	}
	if s := says(guest, obj{"all": true}); strings.Contains(s, "Sam") || strings.Contains(s, "Kim") {
		t.Error("a guest learns who works here:", s)
	}
	sam.Refused("activity.list", obj{"project": "b"}, "", "NOT-FOUND")
	sam.Refused("activity.list", obj{"days": 91}, "", "INVALID")
	// The weekly message, once.
	sam.Do("activity.weekly", obj{"on": true}, "", nil)
	b.m.week(context.Background())
	b.m.week(context.Background())
	if n := b.notes("sam"); strings.Count(n, "Your week") != 1 || !strings.Contains(n, "four times") || strings.Contains(n, "secret-plan") {
		t.Errorf("%q", n)
	}
	if n := b.notes("leo"); n != "" {
		t.Errorf("%q", n)
	}
}

func TestCOL01_T01_T03_T04_Presence(t *testing.T) {
	b := newBench(t)
	sam, kim, leo := b.who("sam", "Developer", "a"), b.who("kim", "Viewer", "a"), b.who("leo", "Developer", "b")
	guest := b.who("gus", "Guest", "a")
	watch := func(c coretest.Caller, w string) *rpc.Call {
		s := c.Stream("presence.watch", obj{"window": w})
		t.Cleanup(func() { s.Close() })
		return s
	}
	find := func(a Around, name string) *Here {
		for i := range a.People {
			if a.People[i].Name == name {
				return &a.People[i]
			}
		}
		return nil
	}
	ks, ls, gs := watch(kim, "1"), watch(leo, "1"), watch(guest, "1")
	s1, s2 := watch(sam, "1"), watch(sam, "2") // two windows, one person
	next(t, s2, func(Around) bool { return true })
	next(t, s1, func(Around) bool { return true })
	sam.Do("presence.open", obj{"window": "1", "open": []obj{{"kind": "database", "id": "da", "name": "a lie"}, {"kind": "database", "id": "db"}, {"kind": "nonsense", "id": "x"}}}, "", nil)
	sam.Do("presence.open", obj{"window": "2", "open": []obj{{"kind": "project", "id": "a"}, {"kind": "database", "id": "da"}}}, "", nil)
	a := next(t, ks, func(a Around) bool { h := find(a, "Sam"); return h != nil && len(h.Open) == 2 })
	if h := find(a, "Sam"); h.Open[0].Name != "orders" || find(a, "Leo") != nil || find(a, "Gus") == nil || !find(a, "Gus").Guest {
		t.Errorf("%+v", a)
	}
	if a := next(t, ls, func(a Around) bool { return find(a, "Leo") != nil }); len(a.People) != 1 {
		t.Errorf("Leo learns %+v", a)
	}
	if a := next(t, gs, func(a Around) bool { return find(a, "Gus") != nil }); len(a.People) != 1 {
		t.Errorf("the guest learns %+v", a)
	}
	// Invisible.
	sam.Refused("presence.set", obj{"state": "gone"}, "", "INVALID")
	sam.Do("presence.set", obj{"state": "invisible"}, "", nil)
	next(t, ks, func(a Around) bool { return find(a, "Sam") == nil })
	// Except while changing production.
	hold := make(chan struct{})
	b.Provide("server.look", func() core.Data { return core.Data{"production": true} })
	c, err := b.ForPerson(context.Background(), "sam", "projects.start", "PRJ-04")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Jobs.Start(c, core.JobSpec{Kind: "projects.start", Title: "x", Object: things["project a"]}, func(j *core.Job) (any, error) {
		<-hold
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	a = next(t, ks, func(a Around) bool { return find(a, "Sam") != nil })
	if h := find(a, "Sam"); len(h.Changing) != 1 || len(h.Open) != 0 {
		t.Errorf("%+v", h)
	}
	close(hold)
	next(t, ks, func(a Around) bool { return find(a, "Sam") == nil })
	sam.Do("presence.set", obj{"state": "present"}, "", nil)
	next(t, ks, func(a Around) bool { return find(a, "Sam") != nil })
	// A right that is taken away counts on the open stream.
	b.who("kim", "Viewer", "b")
	next(t, ks, func(a Around) bool { return find(a, "Sam") == nil })
	b.who("kim", "Viewer", "a")
	next(t, ks, func(a Around) bool { return find(a, "Sam") != nil })
	// Windows that close, and the switch of the server.
	sam.SignOut()
	next(t, ks, func(a Around) bool { return find(a, "Sam") == nil })
	if _, err := b.Settings.Set(context.Background(), "ada", "", setPresence, false); err != nil {
		t.Fatal(err)
	}
	a = next(t, ks, func(a Around) bool { return a.Off })
	if a.Why == nil || a.Why.Code != "COL-01-E1" || len(a.People) != 1 {
		t.Errorf("%+v", a)
	}
}
