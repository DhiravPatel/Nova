package modules

import (
	"database/sql"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/guard"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	web "github.com/nova-desktop/nova/internal/helper/entrance/api"
	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	"github.com/nova-desktop/nova/internal/modules/alr"
	"github.com/nova-desktop/nova/internal/modules/bkp/plans"
	"github.com/nova-desktop/nova/internal/modules/dep"
	"github.com/nova-desktop/nova/internal/modules/mon/procs"
	"github.com/nova-desktop/nova/internal/modules/prm"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/fil"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	files "github.com/nova-desktop/nova/internal/worker/scr"
)

// This file calls every action of NOVA as a person who holds every right, but
// only on project A, with inputs that lead to project B (PRM-R1, PRM-05). It
// fails for an action without a line in prm/reach.go, for a field that could
// name an object and is named nowhere, and for whatever lets something of B
// through.

type M = map[string]any

// Everything of project B has this in its name, identity and path, so that a
// trace of it in an answer can be found.
const mark = "zebra"

type land struct {
	*coretest.Kit
	home string
	a, b map[string]string // kind: identity of a thing in project A and B
}

func seed(t *testing.T, k *coretest.Kit, home, name string) map[string]string {
	t.Helper()
	dir := filepath.Join(home, name)
	if err := os.MkdirAll(filepath.Join(dir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "src", name+".txt"), []byte("text of "+name), 0o644); err != nil {
		t.Fatal(err)
	}
	id := func(s string) string { return name + "-" + s }
	now, later := core.Now(), core.FormatTime(time.Now().Add(time.Hour))
	text := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if err := os.WriteFile(filepath.Join(dir, "src", "old-"+name), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("KEY=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := k.Tx(t.Context(), func(tx *sql.Tx) error {
		for _, x := range []struct {
			q    string
			args []any
		}{
			{`INSERT INTO prj_projects VALUES (?,?,?,?,'someone','folder','','','','ready','',1,0,0,1,'',?,?)`, []any{id("project"), name, dir, coretest.Account, now, now}},
			{`INSERT INTO prj_parts VALUES (?,'web',0,'{"id":"web","name":"web","command":"x","port":true}',0,0)`, []any{id("project")}},
			{`INSERT INTO prj_ports VALUES (?,?,'web')`, []any{port(name), id("project")}},
			{`INSERT INTO prj_variables VALUES (?,'development',?,1,'value',0,?,'someone')`, []any{id("project"), strings.ToUpper(name) + "_MODE", now}},
			{`INSERT INTO scr_secrets (id,project,env,name,kind,origin,owner,note,ends,hidden,off,version,created_at,changed_at,used_at) VALUES (?,?,'development',?,'text','person','someone','','',0,0,1,?,?,'')`, []any{id("secret"), id("project"), strings.ToUpper(name) + "_KEY", now, now}},
			{`INSERT INTO dbs_connections (id,name,project,label,detail,secret,person,at) VALUES (?,?,?,'production','{"kind":"postgresql","host":"127.0.0.1","port":1,"database":"x","user":"x"}','','someone',?)`, []any{id("database"), id("database"), id("project"), now}},
			{`INSERT INTO dbs_saved (id,connection,project,visible,person,version,detail,at) VALUES (?,?,?,'project','someone',1,?,?)`, []any{id("query"), id("database"), id("project"), text(M{"name": id("query"), "inputs": []any{}, "text": "select 1"}), now}},
			{`INSERT INTO dbs_restored VALUES (?,?,'beside',?,?,'')`, []any{id("restored"), id("database"), text(M{"id": id("restored"), "database": id("database"), "state": "beside", "original": name, "other": id("other"), "notes": []any{}}), now}},
			{`INSERT INTO dom_address VALUES (?,'ready',?)`, []any{id("address"), text(M{"id": id("address"), "names": []string{name + ".example.org"}, "project": id("project"), "state": "ready", "routes": []any{M{"id": "r", "path": "/", "target": M{"kind": "folder", "folder": dir}, "more": []any{}}}, "at": now})}},
			{`INSERT INTO dom_name VALUES (?,?)`, []any{name + ".example.org", id("address")}},
			{`INSERT INTO dep_apps VALUES (?,?,?,?,?)`, []any{id("app"), id("project"), id("app"), text(dep.App{ID: id("app"), Name: id("app"), Project: id("project"), Account: coretest.Account, CreatedAt: now}), now}},
			{`INSERT INTO dep_envs VALUES (?,'production',0,?)`, []any{id("app"), text(dep.Env{Name: "production", Label: "Production"})}},
			{`INSERT INTO dep_releases VALUES (?,?,'c0','built',?,?)`, []any{id("release"), id("app"), now, text(dep.Release{ID: id("release"), App: id("app"), State: "built", CreatedAt: now})}},
			{`INSERT INTO dep_runs VALUES (?,?,'production',?,'release','worked','someone',?,?,?)`, []any{id("run"), id("app"), id("release"), now, now, text(dep.Run{ID: id("run"), App: id("app"), Env: "production", Release: id("release"), State: "worked", StartedAt: now, EndedAt: now, Steps: []dep.Step{}})}},
			{`INSERT INTO alr_alert VALUES (?,'container-restarts-in-a-loop','open','warning',?,'','',0,?)`, []any{id("alert"), now, text(alr.Alert{ID: id("alert"), Rule: "container-restarts-in-a-loop", State: "open", Severity: "warning", Title: id("alert"), Began: now, Opened: now, Object: core.Object{Kind: "project", ID: id("project"), Name: name, Project: id("project")}})}},
			{`INSERT INTO bkp_plans VALUES (?,?,?,'someone',?,'','','')`, []any{id("plan"), id("plan"), text(plans.Plan{ID: id("plan"), Name: id("plan"), Projects: []string{id("project")}, Every: "day"}), now}},
			{`INSERT INTO bkp_copies VALUES (?,?,'complete',?,?)`, []any{id("copy"), id("plan"), now, text(plans.Copy{ID: id("copy"), Name: id("copy"), Plan: id("plan"), State: "complete", At: now, Parts: []plans.Part{{Kind: "project", ID: id("project"), Name: name, Dir: safefs.Name(dir), Project: id("project")}}})}},
			{`INSERT INTO fil_uploads VALUES (?,'one',?,'ask',1,1,?,?,'open','')`, []any{id("upload"), dir, now, now}},
			{`INSERT INTO mon_check VALUES (?,?,'web',?,0,'',300,?,0,1,'someone',?,'')`, []any{id("check"), id("check"), "https://" + name + ".example.org/", id("project"), now}},
			{`INSERT INTO alr_own VALUES (?,1,?,?,'someone',0)`, []any{id("rule"), text(alr.Own{ID: id("rule"), Name: id("rule"), Condition: "above", Value: "project.mem:" + id("project"), Threshold: 1e9, ForSeconds: 300, Severity: "warning", Missing: "quiet", First: "Look", Title: id("rule"), Object: core.Object{Kind: "project", ID: id("project"), Name: name, Project: id("project")}, Version: 1, At: now}), now}},
			{`INSERT INTO aut_schedules VALUES (?,?,'someone','','',?)`, []any{id("schedule"), id("project"), text(M{"id": id("schedule"), "name": id("schedule"), "project": id("project"), "owner": "someone", "paused": true, "when": "0 3 * * *", "zone": "UTC", "missed": "never", "created": now, "changed": now, "what": M{"kind": "command", "command": "true", "dir": "", "vars": []any{}}, "limits": M{"seconds": 60, "overlap": "skip", "priority": "normal", "keepDays": 30, "keepMb": 10}})}},
			{`INSERT INTO rbk_snippets (id,owner,visible,project,name,body,version,changed_at) VALUES (?,'someone','project',?,?,?,1,?)`, []any{id("snippet"), id("project"), id("snippet"), text(M{"purpose": id("snippet"), "command": "ls " + dir, "blanks": []any{}}), now}},
			{`INSERT INTO trm_profiles (id,person,project,name,body,version,changed_at) VALUES (?,'someone',?,?,?,1,?)`, []any{id("profile"), id("project"), id("profile"), text(M{"folder": dir, "env": []any{}}), now}},
			{`INSERT INTO app_installed VALUES (?,?,'ready',?)`, []any{id("store-app"), id("project"), text(M{"id": id("store-app"), "name": id("store-app"), "project": id("project"), "state": "ready", "engine": "docker", "stack": id("store-app"), "version": "1", "volumes": M{}, "copies": []any{}, "skipped": []any{}, "follow": "tell", "entry": M{"id": "wiki", "name": "Wiki"}})}},
			{`INSERT INTO col_comment (id,kind,object,name,project,line,anchor,body,person,by_name,at) VALUES (?,'project',?,?,?,0,'',?,'someone','Someone',?)`, []any{id("comment"), id("project"), name, id("project"), "about " + name, now}},
			{`INSERT INTO alr_window VALUES (?,?,?)`, []any{id("window"), text(alr.Window{ID: id("window"), For: "project", Target: core.Object{Kind: "project", ID: id("project"), Name: name, Project: id("project")}, From: now, Until: later, End: later, Reason: id("window"), By: "Someone", Kept: []alr.Kept{}}), later}},
		} {
			if _, err := tx.Exec(x.q, x.args...); err != nil {
				t.Errorf("%s: %v", x.q, err)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{"file": filepath.Join(dir, "src"), "tree": filepath.Join(dir, "src"), "container": "docker/" + id("container"), "backup-plan": id("plan"), "copy": id("copy"), "service": name + ".service", "name": name}
	for _, s := range []string{"project", "secret", "database", "query", "address", "app", "release", "run", "alert", "upload", "restored", "check", "rule", "window", "schedule", "snippet", "profile", "store-app", "comment"} {
		out[s] = id(s)
	}
	return out
}

func port(name string) int { return 39000 + len(name) }

// play stands for the other parts: they tell of both projects.
func (x *land) play() {
	x.yard() // reach_ctr_test.go
	var doors []ports.Entry
	for _, n := range []string{"shop", mark} {
		doors = append(doors, ports.Entry{Port: port(n), Addresses: []string{"127.0.0.1"}, UID: 1, Account: coretest.Account, ID: port(n), Start: 1, Program: n + "-server", Line: n, Certain: true, Unit: procs.Unit{Kind: "session", ID: "s"}})
	}
	ops.Handle(x.Worker, "prv.ports", func(*ops.Call, struct{}) (M, error) { return M{"uid": 1, "entries": doors}, nil })
	ops.Handle(x.Helper, "prv.ports", func(*ops.Call, struct{}) ([]ports.Entry, error) { return doors, nil })
	ops.Handle(x.Helper, web.OpLook, func(*ops.Call, struct{}) (web.Look, error) {
		return web.Look{Servers: []web.Server{}, Holders: []web.Holder{{Port: 80, Program: "traefik"}}, Offers: []string{}}, nil
	})
	ops.Handle(x.Helper, logapi.OpSources, func(*ops.Call, struct{}) ([]logapi.Source, error) {
		return []logapi.Source{{Kind: logapi.Service, Name: mark + ".service"}, {Kind: logapi.File, Name: "/var/log/" + mark}}, nil
	})
	ops.Handle(x.Broker, api.OpDbLook, func(*ops.Call, api.DbLookIn) (out []api.DbFound, _ error) {
		for _, n := range []string{"shop", mark} {
			out = append(out, api.DbFound{Ref: api.Ref{Engine: api.Docker, ID: strings.Repeat(n[1:2], 64), Name: n + "-db"}, Image: "postgres", Kind: "postgresql", Running: true, Inside: 5432, Ports: []api.Port{}, Inner: []string{}, Folder: filepath.Join(x.home, n), Mounts: []api.Mount{}, Access: []string{}})
		}
		return out, nil
	})
}

func engine(r *ops.Registry, home string) {
	ops.Handle(r, api.OpLook, func(*ops.Call, struct{}) ([]api.Engine, error) {
		return []api.Engine{{Kind: api.Docker, Name: "Docker", State: api.Works, Version: "29", API: "1.52", Weak: []string{}, Missing: []string{}}}, nil
	})
	ops.Handle(r, api.OpList, func(*ops.Call, api.ListIn) (out api.ListOut, _ error) {
		for _, n := range []string{"shop", mark} {
			out.Containers = append(out.Containers, api.Container{Engine: api.Docker, ID: strings.Repeat(n[:1], 64), Name: n + "-container", Image: n, Folder: filepath.Join(home, n), Status: "running", CreatedAt: core.Now(), Ports: []api.Port{}, Findings: []guard.Finding{}})
		}
		return out, nil
	})
	ops.Stream(r, api.OpEvents, func(c *ops.Call, in api.EventsIn, st *rpc.Stream) error {
		if in.Since == 0 {
			_ = st.Send(api.Event{Action: "connected"})
			<-c.Done()
		}
		return nil
	})
}

func newLand(t *testing.T) *land {
	t.Helper()
	dir := t.TempDir()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home = filepath.Join(home, "work")
	x := &land{home: home}
	// The first start makes the tables, the second reads what was put there.
	first := coretest.NewIn(t, dir, Register)
	x.a, x.b = seed(t, first, home, "shop"), seed(t, first, home, mark)
	if _, err := first.Records.Exec(t.Context(), `INSERT INTO ctr_engine VALUES ('docker','full',?,'someone')`, core.Now()); err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	x.Kit = coretest.NewIn(t, dir, func(k *core.Kernel) error {
		people := k.IDs // the test decides who asks, not IAM
		err := Register(k)
		k.IDs = people
		return err
	})
	engine(x.Broker, home)
	x.play()
	files.Register(x.Worker)
	fil.NewFor(safefs.Name(filepath.Join(t.TempDir(), "home"))).Register(x.Worker)
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, ok := x.Places(t.Context(), nil, core.Object{Kind: "container", ID: x.b["container"]}); ok {
			return x
		}
		if time.Now().After(end) {
			t.Fatal("the containers were not found")
		}
	}
}

// one holds every right on project A and nothing else.
func (x *land) one() coretest.Caller {
	return x.Person(core.Person{ID: "one", Name: "One", Account: coretest.Account, Grants: []core.Grant{{ID: "g", Role: "Owner", Scope: core.Scope{Kind: core.ScopeProject, ID: x.a["project"]}}}})
}

// input builds an input whose fields in at lead to the given things.
func input(t *testing.T, ty reflect.Type, at []string, ids map[string]string) M {
	t.Helper()
	in := M{}
	for _, a := range at {
		kind, field, _ := strings.Cut(a, ":")
		field, env, _ := strings.Cut(field, "@")
		id := ids[strings.TrimSuffix(kind, "*")]
		if id == "" {
			t.Fatalf("the test has no %s", kind)
		}
		if env != "" {
			in[env] = "production"
		}
		base, below, joined := strings.Cut(field, "/")
		put(t, in, ty, strings.Split(base, "."), id)
		if joined {
			put(t, in, ty, strings.Split(below, "."), ids["name"]+".txt")
		}
	}
	return in
}

func put(t *testing.T, in M, ty reflect.Type, path []string, id string) {
	t.Helper()
	f, ok := fieldOf(ty, path[0])
	if !ok {
		t.Fatalf("no field %q in %s", path[0], ty)
	}
	list := f.Kind() == reflect.Slice
	if list {
		f = f.Elem()
	}
	for f.Kind() == reflect.Pointer {
		f = f.Elem()
	}
	var v any = id
	switch {
	case len(path) > 1:
		below := M{}
		put(t, below, f, path[1:], id)
		v = below
	case f.Kind() == reflect.Struct:
		v = M{"id": id}
	}
	if list {
		v = []any{v}
	}
	in[path[0]] = v
}

type field struct {
	name string
	ty   reflect.Type
}

// fields are those of the JSON form, embedded structures included.
func fields(ty reflect.Type) (out []field) {
	for ty.Kind() == reflect.Pointer {
		ty = ty.Elem()
	}
	if ty.Kind() != reflect.Struct {
		return nil
	}
	for i := range ty.NumField() {
		f := ty.Field(i)
		n, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		switch {
		case n == "-" || !f.IsExported() && !f.Anonymous:
		case f.Anonymous && n == "":
			out = append(out, fields(f.Type)...)
		case n == "":
			out = append(out, field{f.Name, f.Type})
		default:
			out = append(out, field{n, f.Type})
		}
	}
	return out
}

func fieldOf(ty reflect.Type, name string) (reflect.Type, bool) {
	for _, f := range fields(ty) {
		if f.name == name {
			return f.ty, true
		}
	}
	return nil, false
}

func refused(err error) bool {
	if err == nil {
		return false
	}
	c := fault.From(err).Code
	return c == "NO-PERMISSION" || c == "NOT-FOUND"
}

// TestPRM05_EveryActionHasALine: the table names every action and no other.
func TestPRM05_EveryActionHasALine(t *testing.T) {
	k := coretest.New(t, Register)
	known := map[string]bool{}
	for _, a := range k.Actions() {
		known[a.Name] = true
		if _, ok := k.ReachOf(a.Name); !ok && a.Permission != core.Public && a.Permission != core.Local {
			t.Errorf("%s has no line in prm/reach.go", a.Name)
		}
	}
	for n := range rest {
		if !known[n] {
			t.Errorf("the table of this test names %s, which does not exist", n)
		}
	}
	for n := range prm.Reach() {
		if !known[n] {
			t.Errorf("prm/reach.go names %s, which does not exist", n)
		}
	}
}

// TestPRM05_EveryField: whoever adds a field to an input has to say whether it
// leads to an object.
func TestPRM05_EveryField(t *testing.T) {
	k := coretest.New(t, Register)
	in := k.Inputs()
	seen := map[string]bool{}
	for _, a := range k.Actions() {
		r, ok := k.ReachOf(a.Name)
		if !ok || r.Mode == core.ReachServer {
			continue
		}
		at := map[string]bool{}
		for _, s := range r.At {
			_, f, _ := strings.Cut(s, ":")
			f, env, _ := strings.Cut(f, "@")
			base, _, _ := strings.Cut(f, "/")
			at[strings.Split(base, ".")[0]], at[env] = true, true
			if _, below, ok := strings.Cut(f, "/"); ok {
				at[strings.Split(below, ".")[0]] = true
			}
		}
		for _, f := range fields(in[a.Name]) {
			if at[f.name] || !names(f.ty, 0) {
				continue
			}
			key := a.Name + " " + f.name
			if inside[key] != "" {
				seen[key] = true
				continue
			}
			if plain[f.name] || rest[a.Name] != nil || cross[a.Name] != nil {
				continue
			}
			t.Errorf("%s: may the field %q (%s) name an object? Add it to At in prm/reach.go, or say here why not.", a.Name, f.name, f.ty)
		}
	}
	for key := range inside {
		if !seen[key] {
			t.Errorf("not needed any more: %s", key)
		}
	}
}

// names tells whether a type has room for the name of an object.
func names(ty reflect.Type, deep int) bool {
	switch ty.Kind() {
	case reflect.String:
		return true
	case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
		if ty == reflect.TypeFor[json.RawMessage]() {
			return true
		}
		return names(ty.Elem(), deep+1)
	case reflect.Struct:
		return deep < 6 && slices.ContainsFunc(fields(ty), func(f field) bool { return names(f.ty, deep+1) })
	}
	return ty.Kind() == reflect.Interface
}

// TestPRM05_T02_EveryAction calls all of them.
func TestPRM05_T02_EveryAction(t *testing.T) {
	x := newLand(t)
	one, boss := x.one(), x.As("Owner")
	var gone struct{ Entries []filapi.TrashRef }
	boss.Do("files.trash", M{"paths": []string{x.b["file"] + "/old-" + mark}}, "", &gone)
	x.b["trashed"], x.b["root"] = gone.Entries[0].ID, string(gone.Entries[0].Root)
	person, err := x.IDs.Person(t.Context(), "one")
	if err != nil {
		t.Fatal(err)
	}
	inputs := x.Inputs()
	for _, a := range x.Actions() {
		if a.Permission == core.Public || a.Permission == core.Local {
			continue
		}
		r, _ := x.ReachOf(a.Name)
		call := func(c coretest.Caller, in M, sure string) (string, error) {
			if !a.Streams() {
				out, err := c.Try(a.Name, in, sure)
				if err != nil && fault.From(err).Code == "CONFIRM" {
					sure, _ = fault.From(err).Data["object"].(string)
					out, err = c.Try(a.Name, in, sure)
				}
				return string(out), err
			}
			return listen(c.Stream(a.Name, in))
		}
		no := func(what string, in M) {
			t.Helper()
			out, err := call(one, in, "")
			if !refused(err) {
				t.Errorf("%s with %s: %v %.200s", a.Name, what, err, out)
			} else if s := err.Error(); strings.Contains(s, mark) {
				t.Errorf("%s with %s says too much: %s", a.Name, what, s)
			}
		}
		if r.Mode == core.ReachServer {
			no("the whole server", input(t, inputs[a.Name], r.At, x.b))
			continue
		}
		if len(r.At) > 0 {
			good := input(t, inputs[a.Name], r.At, x.a)
			b, _ := json.Marshal(good)
			service := strings.HasPrefix(r.At[0], "service:") // there is no systemd here
			if d, _, err := x.Explain(t.Context(), person, a.Name, b); !service && (err != nil || !d.Allowed) {
				t.Errorf("%s is closed in the own project too: %+v %v", a.Name, d, err)
			}
			for i, s := range r.At {
				in := maps.Clone(good)
				for k, v := range input(t, inputs[a.Name], []string{s}, x.b) {
					in[k] = v
				}
				no(r.At[i]+" of B", in)
				if r.Mode == core.ReachAt {
					no("only "+r.At[i], input(t, inputs[a.Name], []string{s}, x.b))
				}
			}
		}
		for _, in := range cross[a.Name] {
			out, err := call(one.Confirmed(), x.fill(in), "")
			// domains.routes.look answers with a list of problems.
			if err == nil && !strings.Contains(out, `"order":[],"problems":[{"code":`) {
				t.Errorf("%s was carried out with something of B: %v %.300s", a.Name, in, out)
			} else if err != nil && !slices.Contains([]string{"NOT-FOUND", "INVALID", "NO-PERMISSION"}, fault.From(err).Code) {
				t.Errorf("%s with something of B: %v", a.Name, err)
			}
		}
		if r.Mode == core.ReachAt {
			no("nothing", M{})
			continue
		}
		l, ok := rest[a.Name]
		if !ok {
			t.Errorf("%s decides itself: say in the table of this test how it is tried", a.Name)
		}
		for _, y := range l {
			if y.why != "" {
				continue
			}
			in := x.fill(y.in)
			if y.no {
				no("its input", in)
				continue
			}
			out, err := call(one, in, y.sure)
			if strings.Contains(strings.ToLower(out), mark) || err != nil && strings.Contains(strings.ToLower(err.Error()), mark) {
				at := strings.Index(strings.ToLower(out), mark)
				t.Errorf("%s shows something of B: %.300s %v", a.Name, out[max(at-150, 0):], err)
			}
			if err != nil && y.fails == "" {
				t.Errorf("%s: %v", a.Name, err)
			}
			if y.fails != "" {
				if f := fault.From(err); err == nil || f.Code != y.fails {
					t.Errorf("%s: %v, expected %s", a.Name, err, y.fails)
				}
				continue
			}
			if !strings.Contains(out, y.want) {
				t.Errorf("%s: %.300s, expected %s", a.Name, out, y.want)
			}
			// The answer is only worth something if there is something to see.
			if y.empty == "" {
				if out, err := call(boss, in, y.sure); err != nil || !strings.Contains(strings.ToLower(out), mark) {
					t.Errorf("%s has nothing to hide, so it proves nothing: %.300s %v", a.Name, out, err)
				}
			}
		}
	}
}

// TestPRM05_Events: news about B are no news for a person of A.
func TestPRM05_Events(t *testing.T) {
	x := newLand(t)
	s := x.one().Stream("events", struct{}{})
	time.Sleep(100 * time.Millisecond)
	for _, ids := range []map[string]string{x.b, x.a} {
		at := func(kind string) core.Object {
			return core.Object{Kind: kind, ID: ids[kind], Name: ids["name"], Project: ids["project"]}
		}
		x.Emit("project.started", at("project"), nil) // projects have a stream of their own
		x.Emit("container.state-changed", at("container"), nil)
		x.Emit("alert.escalated", at("alert"), nil)
	}
	x.Emit("service.failed", core.Object{Kind: "service", ID: mark, Name: mark}, nil)
	out, err := listen(s)
	if err != nil || strings.Contains(out, mark) || strings.Count(out, `"shop"`) != 2 {
		t.Fatal(err, out)
	}
}

// listen collects what a stream says at its beginning.
func listen(c *rpc.Call) (string, error) {
	stop := time.AfterFunc(5*time.Second, c.Close)
	defer stop.Stop()
	defer c.Close()
	var out strings.Builder
	for {
		f, err := c.Recv()
		if err != nil {
			if out.Len() == 0 && (refused(err) || fault.From(err).Code == "LOG-01-E1") {
				return "", err
			}
			return out.String(), nil
		}
		out.Write(f.Message)
		stop.Reset(300 * time.Millisecond)
	}
}

// fill puts identities in: @kind is a thing of B, %kind one of A.
func (x *land) fill(in M) M {
	b, _ := json.Marshal(in)
	s := string(b)
	for k, v := range x.b {
		s = strings.ReplaceAll(s, "@"+k, v)
	}
	for k, v := range x.a {
		s = strings.ReplaceAll(s, "%"+k, v)
	}
	out := M{}
	_ = json.Unmarshal([]byte(s), &out)
	return out
}

// try is one call of an action that decides itself what a person may see.
// Without more words, the answer of the limited person must not have a trace of
// B in it, and that of the owner must have one.
type try struct {
	in    M
	no    bool   // it has to be refused
	sure  string // the name that is confirmed
	fails string // the code of an answer that has nothing to do with rights
	want  string // what the answer has to have in it
	empty string // why the owner sees nothing of B either
	why   string // why it is not called here, and what proves it instead
}

func deny(in M) []try       { return []try{{in: in, no: true}} }
func mine(why string) []try { return []try{{why: why}} }
func same(why string) []try { return []try{{empty: why}} }

var look = []try{{}}

const byPerson = "the records are read by the person who asks; tested in the module"

const labels = "of a person, or of a project whose files they may read: TestFIL16_LabelsOfAProject"

var rest = map[string][]try{
	"alerts":                      {{want: `"open":1`, empty: "it only counts"}},
	"alerts.overview":             look,
	"alerts.rules":                same("the rules are the same everywhere"),
	"apps.list":                   look,
	"apps.watch":                  look,
	"backups.browse":              deny(M{"copy": "@copy", "kind": "project", "id": "@project"}),
	"backups.copies":              {{}, {in: M{"copy": "@copy"}}},
	"backups.database.copies":     deny(M{"connection": "@database"}),
	"backups.database.fetch":      mine("the pass is random and belongs to a person"),
	"backups.history":             {{in: M{"path": "@file"}, empty: "without the key of the copies nothing is found; the same function as for backups.browse decides"}},
	"backups.overview":            look,
	"backups.restore.files":       deny(M{"copy": "@copy", "name": "x", "kind": "project", "id": "@project", "paths": []string{"src"}, "how": "beside"}),
	"backups.tests":               deny(M{"plan": "@backup-plan"}),
	"backups.view":                deny(M{"copy": "@copy", "kind": "project", "id": "@project", "path": "src/zebra.txt"}),
	"containers.describe":         mine("it reads what an image of the registry or the engine says about itself; containers and projects are not named"),
	"containers.engines":          same("the engines are the same everywhere"),
	"containers.guard":            same("no container of this test has a finding"),
	"containers.judge":            deny(M{"engine": "docker", "project": "@project", "plan": M{"name": "x", "image": "example/x:1"}}),
	"containers.kept":             same("nothing was changed in this test"),
	"containers.list":             look,
	"containers.live":             look,
	"containers.pause":            mine("the kernel asks for each target, and nothing happens without one"),
	"containers.removed":          same("nothing was removed in this test"),
	"containers.restart":          mine("the kernel asks for each target, and nothing happens without one"),
	"containers.start":            mine("the kernel asks for each target, and nothing happens without one"),
	"containers.stop":             mine("the kernel asks for each target, and nothing happens without one"),
	"containers.unpause":          mine("the kernel asks for each target, and nothing happens without one"),
	"databases.find":              look,
	"databases.history.clear":     mine(byPerson),
	"databases.import.rejected":   mine(byPerson),
	"databases.offer":             same("what can be installed is the same everywhere"),
	"databases.overview":          look,
	"databases.saved":             look,
	"databases.take":              mine("it takes a line of text apart"),
	"databases.window.close":      mine(byPerson),
	"desktop.layout.get":          mine(byPerson),
	"desktop.layout.set":          mine(byPerson),
	"domains.check":               {{in: M{"name": "zebra.example.org", "project": "%project"}, fails: "PART-UNAVAILABLE"}},
	"domains.connect":             mine("see cross"),
	"domains.gate.pass":           deny(M{"site": "zebra.example.org", "to": "/"}),
	"domains.overview":            look,
	"domains.targets":             look,
	"editor.draft.discard":        mine(byPerson),
	"editor.draft.restore":        mine(byPerson),
	"editor.draft.store":          mine(byPerson),
	"editor.draft.text":           mine(byPerson),
	"editor.drafts":               mine(byPerson),
	"editor.prefs":                mine(byPerson),
	"editor.setPrefs":             mine(byPerson),
	"events":                      mine("TestPRM05_Events"),
	"files.favourite.add":         deny(M{"path": "@file"}),
	"files.favourite.remove":      mine(byPerson),
	"files.favourite.update":      mine(byPerson + "; a new path is asked for like that of files.favourite.add"),
	"files.label.items":           mine(labels),
	"files.label.remove":          mine(labels),
	"files.label.save":            deny(M{"name": "x", "colour": "red", "project": "@project"}),
	"files.label.set":             mine(labels),
	"files.labelled":              deny(M{"path": "@file"}),
	"files.marks":                 look,
	"files.owners":                same("the accounts of the server, which everybody on it can read"),
	"files.places":                same("the folders of the own account and the disks"),
	"files.prefs":                 mine(byPerson),
	"files.prefs.set":             mine(byPerson),
	"files.recent.add":            deny(M{"path": "@file"}),
	"files.recent.clear":          mine(byPerson),
	"files.recent.pause":          mine(byPerson),
	"files.rights.back":           mine(byPerson),
	"files.rights.history":        mine(byPerson),
	"files.transfer.continue":     mine(byPerson),
	"files.transfer.discard":      mine(byPerson),
	"files.transfer.unfinished":   mine(byPerson),
	"files.trash.empty":           {{in: M{"entries": []M{{"id": "@trashed", "root": "@root"}}}, no: true}},
	"files.trash.list":            look,
	"files.trash.restore":         {{in: M{"entries": []M{{"id": "@trashed", "root": "@root"}}}, no: true}},
	"files.undo":                  mine(byPerson),
	"files.undo.list":             mine(byPerson),
	"git.address":                 mine("it takes an address apart"),
	"git.author":                  mine(byPerson),
	"git.author.set":              mine(byPerson),
	"git.forget":                  mine(byPerson),
	"git.host":                    mine("keys of other computers, for the own account"),
	"git.host.trust":              mine("keys of other computers, for the own account"),
	"git.keys":                    mine("the own account"),
	"iam.account.get":             mine(byPerson),
	"iam.app.begin":               mine(byPerson),
	"iam.app.finish":              mine(byPerson),
	"iam.app.remove":              mine(byPerson),
	"iam.confirm":                 mine(byPerson),
	"iam.confirm.options":         mine(byPerson),
	"iam.passkey.begin":           mine(byPerson),
	"iam.passkey.finish":          mine(byPerson),
	"iam.passkey.remove":          mine(byPerson),
	"iam.passkey.rename":          mine(byPerson),
	"iam.password.remove":         mine(byPerson),
	"iam.password.set":            mine(byPerson),
	"iam.recovery.create":         mine(byPerson),
	"iam.recovery.saved":          mine(byPerson),
	"iam.sessions.end":            deny(M{"what": "all", "person": "Viewer", "name": "Viewer", "reason": "test"}),
	"iam.sessions.list":           deny(M{"person": "Viewer"}),
	"iam.signOut":                 mine(byPerson),
	"ins.connection.get":          mine("the address of the server"),
	"ins.doctor.run":              mine("the address of the server"),
	"ins.welcome.get":             mine(byPerson),
	"ins.welcome.set":             mine(byPerson),
	"jobs":                        mine(byPerson),
	"jobs.get":                    mine(byPerson),
	"jobs.list":                   mine(byPerson),
	"jobs.stop":                   mine(byPerson),
	"logs.follow":                 {{in: M{"kind": "service", "name": "@service"}, no: true}, {in: M{"kind": "file", "name": "/var/log/zebra"}, no: true}},
	"logs.sources":                look,
	"logs.list":                   look,
	"logs.view":                   {{in: M{"sources": []string{"program:@project/main"}}, fails: "LOG-01-E1"}, {in: M{"sources": []string{"project:@project"}}, fails: "LOG-01-E1"}, {in: M{"sources": []string{"journal"}}, fails: "LOG-01-E1"}, {in: M{"sources": []string{"path:@file"}}, fails: "LOG-01-E1"}},
	"logs.search":                 {{in: M{"sources": []string{"program:@project/main"}}, fails: "LOG-01-E1"}, {in: M{"sources": []string{"project:@project"}}, fails: "LOG-01-E1"}, {in: M{"sources": []string{"service:@service"}}, fails: "LOG-01-E1"}},
	"logs.entry":                  deny(M{"source": "program:@project/main", "pos": "1"}),
	"logs.format":                 deny(M{"source": "program:@project/main"}),
	"logs.source.set":             deny(M{"key": "program:@project/main", "zone": "UTC"}),
	"logs.errors":                 same("the collector has found nothing in this test; the rights are tested in the module: TestPRM05_LogCenter"),
	"logs.errors.get":             deny(M{"id": "none"}),
	"logs.errors.set":             deny(M{"ids": []string{"none"}, "state": "seen"}),
	"logs.errors.split":           deny(M{"id": "none", "split": true}),
	"logs.errors.tell":            mine(byPerson),
	"logs.errors.tell.set":        mine(byPerson),
	"logs.views":                  same("no view was saved in this test: TestPRM05_LogCenter in the module"),
	"logs.views.open":             deny(M{"id": "none"}),
	"logs.views.versions":         deny(M{"id": "none"}),
	"logs.views.save":             {{in: M{"name": "x", "sources": []string{"program:@project/main"}}, fails: "INVALID"}},
	"logs.views.back":             deny(M{"id": "none", "version": 1}),
	"logs.views.remove":           deny(M{"id": "none"}),
	"logs.views.restore":          deny(M{"id": "none"}),
	"logs.files.find":             deny(M{}),
	"logs.files.look":             deny(M{"path": "@file"}),
	"logs.files.add":              deny(M{"path": "@file", "name": "x"}),
	"logs.files.change":           deny(M{"id": "none", "name": "x"}),
	"logs.files.remove":           deny(M{"id": "none"}),
	"logs.files.restore":          deny(M{"id": "none"}),
	"logs.storage":                deny(M{}),
	"logs.storage.noisy":          deny(M{"key": "journal"}),
	"logs.storage.rule":           deny(M{"key": "journal"}),
	"me.get":                      mine(byPerson),
	"mon.program.end":             {{in: M{"id": 1, "start": 1, "name": "init", "how": "ask"}, fails: "MON-03-E1"}},
	"mon.program.priority":        {{in: M{"id": 1, "start": 1, "name": "init", "how": "lower"}, fails: "MON-03-E1"}},
	"mon.programs":                mine("it reads /proc: TestPRM05_Programs in mon"),
	"network.places":              mine("it lists containers like containers.list: TestNET02_T03_FromAContainer in net"),
	"notifications":               mine(byPerson),
	"notifications.list":          mine(byPerson),
	"notifications.read":          mine(byPerson),
	"ports.exposed":               mine("each port is shown like in ports.list: TestPRV08_T05_T06_ModesAndRights in prv"),
	"ports.holder":                {{in: M{"port": port(mark), "project": "@project"}, no: true}},
	"ports.list":                  {{in: M{"show": "all"}, want: `"closed":"foreign"`}},
	"ports.release":               {{in: M{"port": port(mark), "id": port(mark), "start": 1, "name": mark + "-server"}, sure: mark + "-server", fails: "PRV-06-E2"}},
	"ports.watch":                 {{in: M{"show": "all"}}},
	"previews.border.report":      mine(byPerson),
	"previews.border.start":       mine(byPerson),
	"previews.border.touch":       mine(byPerson),
	"previews.close":              mine(byPerson),
	"previews.list":               mine(byPerson),
	"previews.open":               mine("ports.list calls the port of B “foreign”, and previews.open asks the same function"),
	"previews.name.get":           mine("the public name of the server"),
	"previews.share":              mine("it asks the same function as previews.open: TestPRV03_T08_Rights in prv"),
	"previews.share.end":          deny(M{"id": "none"}),
	"previews.share.extend":       mine("it finds only what may be ended: TestPRV03_T08_Rights in prv"),
	"previews.share.look":         mine("it asks the same function as previews.share"),
	"previews.share.pass":         mine("shared with all members: TestPRV03_T05_Members in prv"),
	"previews.shared":             mine("shared with all members: TestPRV03_T05_Members in prv"),
	"previews.shares":             mine("the own ones and those of projects with the right: TestPRV03_T08_Rights in prv"),
	"previews.separation":         mine("a property of the server without names"),
	"prm.ownership.accept":        mine("offered to one person: TestPRM13"),
	"prm.ownership.decline":       mine("offered to one person: TestPRM13"),
	"prm.ownership.get":           mine("offered to one person: TestPRM13"),
	"prm.ownership.withdraw":      mine("offered by one person: TestPRM13"),
	"prm.person.get":              deny(M{"person": "Viewer"}),
	"prm.raise.end":               mine(byPerson),
	"prm.raise.get":               mine(byPerson),
	"prm.request.make":            deny(M{"permission": "projects.run", "object": M{"kind": "project", "id": "@project"}, "hours": 8, "reason": "I want to start it"}),
	"prm.request.remind":          mine(byPerson),
	"prm.request.withdraw":        mine(byPerson),
	"prm.requests.list":           mine(byPerson),
	"prm.roles.list":              mine("the roles are the same everywhere"),
	"prm.why":                     deny(M{"person": "Viewer", "permission": "projects.run"}),
	"projects.list":               look,
	"projects.ports":              look,
	"projects.watch":              look,
	"search.query":                {{in: M{"text": "zebra"}}},
	"secrets.list":                look,
	"services.list":               mine("it needs systemd: TestPRM05_Services in svc"),
	"services.watch":              mine("it needs systemd: TestPRM05_Services in svc"),
	"settings.history":            mine("values of the server need settings.read there"),
	"settings.list":               mine("values of the server need settings.read there"),
	"settings.personal.set":       mine(byPerson),
	"terminal.arrangement.remove": mine(byPerson),
	"terminal.arrangement.save":   mine(byPerson),
	"terminal.arrangements":       mine(byPerson),
	"terminal.attach":             mine(byPerson),
	"terminal.choices":            mine(byPerson),
	"terminal.close":              mine(byPerson),
	"terminal.end":                mine(byPerson),
	"terminal.list":               mine(byPerson),
	"terminal.open":               mine("both places are asked by the kernel"),
	"terminal.picture":            mine(byPerson),
	"terminal.rename":             mine(byPerson),
	"terminal.setPrefs":           mine(byPerson),
}

// cross are inputs whose first object lies in A and another one in B.
var cross = map[string][]M{
	"backups.restore.project": {{"project": "%project", "copy": "@copy", "name": "@copy", "as": "place", "files": true}},
	"databases.copies.back":   {{"connection": "%database", "copy": "@restored"}},
	"databases.import.back":   {{"connection": "%database", "copy": "@restored"}},
	"domains.routes.look":     targets(M{"id": "%address"}),
	"domains.routes.set":      targets(M{"id": "%address", "name": "shop.example.org"}),
	"domains.connect":         targets(M{"name": "new.example.org", "project": "%project"}),
	"releases.back":           {{"app": "%app", "name": "%app", "env": "production", "release": "@release"}},
	"releases.back.plan":      {{"app": "%app", "env": "production", "release": "@release"}},
	"releases.compare":        {{"app": "%app", "a": "%release", "b": "@release"}, {"app": "%app", "a": "@release", "b": "%release"}},
	"releases.output":         {{"app": "%app", "env": "production", "release": "@release"}},
	"secrets.look":            {{"project": "%project", "env": "development", "file": "../zebra/.env"}},
	"secrets.import":          {{"project": "%project", "env": "development", "file": "../zebra/.env", "version": "x"}},
	"projects.variables.file": {{"project": "%project", "env": "development", "file": "../zebra/.env.example"}},
	"apps.look":               {{"project": "%project", "dir": "../zebra"}},
	"apps.create":             {{"project": "%project", "name": "x", "plan": M{"style": "folder", "method": "automatic", "dir": "../zebra", "start": "x"}, "env": M{"name": "production"}}},
}

func targets(in M) (out []M) {
	for _, t := range []M{
		{"kind": "app", "project": "@project", "service": "web"},
		{"kind": "container", "container": "@container", "port": 80},
		{"kind": "folder", "folder": "@file"},
		{"kind": "release", "app": "@app", "env": "production"},
	} {
		x := maps.Clone(in)
		if _, ok := in["id"]; ok {
			x["routes"] = []M{{"id": "r", "path": "/", "target": t, "more": []any{}}}
		} else {
			x["target"] = t
		}
		out = append(out, x)
	}
	return out
}

// plain are names of fields that never lead to an object, in every action.
var plain = func() map[string]bool {
	out := map[string]bool{}
	for _, n := range strings.Fields(`
		access action address after allow anyway as askBeforePasting automaticSaving back badLines base before build ca canary changes chart
		checks checksPaused choice client code colour column columns commit conflict data description done edits email encoding ends env envs exists expect
		extensions filter filters fingerprint flow form format framework grant group harmless headers host how ids inputs inside keepFor key keys kind
		label lang language leaveOut level levels line lineEnds make manager map mark message mode name names newName note notice only parts part
		passkey password pattern period permission pick point reason redirects repeat result results rights runsAs schema scope scripts search
		settings sha256 sheet shell show since size sort speed step strategy sum table tables tabs template test text tidy tls tunnel type
		under undo user until url value values variable version view visible visitors watch what where window trigger`) {
		out[n] = true
	}
	return out
}()

const (
	word     = "words of the person, or the name of the thing that At names already"
	relative = "a path below the folder that At names; the worker refuses to leave it"
	ofIt     = "a part of the thing that At names; it is looked for only there"
)

// inside are fields that could lead to an object and do not.
var inside = map[string]string{
	"apps.database.set database":         word,
	"apps.delete to":                     "an address that visitors are sent to",
	"apps.edit plan":                     relative,
	"apps.edit database":                 word,
	"apps.env.compare a":                 ofIt,
	"apps.env.compare b":                 ofIt,
	"apps.host.set secret":               "the value of the access, not its name",
	"apps.start to":                      "an address that visitors are sent to",
	"apps.stop to":                       "an address that visitors are sent to",
	"backups.database.file copy":         ofIt,
	"backups.database.file database":     "a name inside of the database server",
	"backups.database.restore copy":      ofIt,
	"backups.database.restore database":  "a name inside of the database server",
	"backups.database.exchange to":       "a name inside of the database server",
	"containers.change engine":           ofIt,
	"containers.change plan":             "the guard of the broker compares its volumes, networks and folders with the project",
	"containers.change ifFails":          "a choice",
	"containers.change.back engine":      ofIt,
	"containers.create engine":           "the engine, not a container in it",
	"containers.create plan":             "the guard of the broker compares its volumes, networks and folders with the project",
	"containers.changes engine":          ofIt,
	"containers.describe engine":         "the engine, not a container in it",
	"containers.describe image":          "an image of a registry",
	"containers.describe project":        "only repeats what the form knows; it is not used",
	"containers.health engine":           ofIt,
	"containers.health.set check":        "runs inside of the container that At names",
	"containers.health.set engine":       ofIt,
	"containers.health.set rule":         "numbers and a choice",
	"containers.health.try check":        "runs inside of the container that At names",
	"containers.health.try engine":       ofIt,
	"containers.history engine":          ofIt,
	"containers.holds engine":            ofIt,
	"containers.inspect engine":          ofIt,
	"containers.judge engine":            "the engine, not a container in it",
	"containers.judge id":                "the container is checked in the module: TestCTR05_JudgeOnlyWhatIsSeen",
	"containers.judge plan":              "the guard of the broker compares its volumes, networks and folders with the project",
	"containers.judge project":           "tried above",
	"containers.kept container":          "the list is narrowed in the module; an unknown one gives an empty list",
	"containers.limits engine":           ofIt,
	"containers.limits.back engine":      ofIt,
	"containers.logs from":               "a place in the log",
	"containers.needs engine":            ofIt,
	"containers.plan engine":             ofIt,
	"containers.remove volumes":          "only volumes of the containers that At names",
	"containers.reveal engine":           ofIt,
	"containers.save engine":             ofIt,
	"containers.shell id":                "the door: random, for one session and one minute",
	"containers.shell.open engine":       ofIt,
	"databases.account.remove to":        ofIt,
	"databases.admit database":           ofIt,
	"databases.connect database":         "a name inside of a database server, with its own password",
	"databases.export.file file":         relative,
	"databases.import file":              "an upload; it is read by the person who asks",
	"databases.import.look file":         "an upload; it is read by the person who asks",
	"databases.query pass":               "random, for one person and one connection",
	"databases.test database":            "a name inside of a database server, with its own password",
	"domains.protection.set open":        "paths of the address",
	"domains.protection.set people":      "who may see the site; it gives them nothing in NOVA",
	"domains.protection.set roles":       "who may see the site; it gives them nothing in NOVA",
	"domains.protection.token.end token": ofIt,
	"domains.redirects.set add":          "addresses that visitors are sent to",
	"domains.redirects.set all":          "addresses that visitors are sent to",
	"domains.redirects.set remove":       ofIt,
	"domains.redirects.set token":        ofIt,
	"editor.save draft":                  "a draft; it is read by the person who asks",
	"files.checksum kinds":               "names of methods",
	"files.rights file":                  "numbers of permissions",
	"files.rights folder":                "numbers of permissions",
	"files.rights owner":                 "an account of the server",
	"files.rights.plan account":          "an account of the server",
	"files.rights.plan file":             "numbers of permissions",
	"files.rights.plan folder":           "numbers of permissions",
	"files.rights.plan owner":            "an account of the server",
	"files.search include":               "endings; they only narrow the list",
	"files.search kinds":                 "kinds of files",
	"files.search owner":                 "an account; it only narrows the list",
	"files.upload.check paths":           relative,
	"files.upload.finish path":           relative,
	"files.upload.piece path":            relative,
	"files.upload.state paths":           relative,
	"git.commit files":                   relative,
	"git.diff from":                      relative,
	"git.diff path":                      relative,
	"git.discard files":                  relative,
	"git.ignore path":                    relative,
	"projects.dependencies.install plan": "what the person has seen before",
	"projects.dependencies.plan plan":    "what the person has seen before",
	"releases.hook id":                   "random; the signature of the message decides",
	"releases.list person":               "it only narrows the list",
	"releases.list from":                 "a day",
	"releases.list to":                   "a day",
	"releases.promote from":              ofIt,
	"secrets.assign target":              ofIt,
	"secrets.file-back id":               ofIt,
	"secrets.store use":                  ofIt,
}
