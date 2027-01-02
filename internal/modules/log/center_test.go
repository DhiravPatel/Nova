package logs_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	"github.com/nova-desktop/nova/internal/logline/scan"
	logs "github.com/nova-desktop/nova/internal/modules/log"
	"github.com/nova-desktop/nova/internal/modules/prm"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

type M = map[string]any

// place tells the Log Center about two projects.
type place struct{ dir string }

func (p place) All() []core.Object {
	return []core.Object{{Kind: "project", ID: "shop", Name: "Shop", Project: "shop"}, {Kind: "project", ID: "zebra", Name: "Zebra", Project: "zebra"}}
}
func (p place) Folder(id string) string { return filepath.Join(p.dir, id) }
func (p place) Of(path string) (core.Object, bool) {
	for _, o := range p.All() {
		if strings.HasPrefix(path, p.Folder(o.ID)+"/") {
			return o, true
		}
	}
	return core.Object{}, false
}

// center is a server whose logs are files in a folder: the helper, the worker
// and the containers all read them with the real reader.
type center struct {
	*coretest.Kit
	dir string
	mu  sync.Mutex
	ran int // searches
}

func (x *center) file(kind, name string) string {
	return filepath.Join(x.dir, kind, strings.NewReplacer("/", "_", ":", "_").Replace(name)+".log")
}

func (x *center) lister(p string) (scan.Lister, string) {
	d, base := filepath.Split(p)
	return func() ([]scan.File, error) {
		h, err := os.Open(d)
		if err != nil {
			return nil, err
		}
		defer h.Close()
		return scan.Gather(h, func(n string) (*os.File, error) { return os.Open(filepath.Join(d, n)) }, base, 0)
	}, base
}

func (x *center) at(t logapi.Target) string {
	switch t.Kind {
	case logapi.Added:
		return t.Name
	case logapi.Path:
		return string(t.Path)
	}
	return x.file(t.Kind, t.Name)
}

func (x *center) search(ctx context.Context, in logapi.SearchIn, s *rpc.Stream) error {
	x.mu.Lock()
	x.ran++
	x.mu.Unlock()
	for i, t := range in.Targets {
		r, err := logapi.Reader(t)
		if err != nil {
			return err
		}
		q, err := scan.New(in.Query, in.Hide.Redactor(), r, i, time.Now().Add(time.Duration(in.Seconds)*time.Second), func(p scan.Part) error { return s.Send(p) })
		if err != nil {
			return err
		}
		list, base := x.lister(x.at(t))
		zone, _ := scan.ZoneBy(t.Zone)
		done := make(chan error)
		go func() { done <- q.Run(ctx, list, base, zone, t.After) }()
		if err := <-done; err != nil {
			return err
		}
	}
	return nil
}

func (x *center) follow(ctx context.Context, p string, in logapi.Place, s *rpc.Stream) error {
	list, base := x.lister(p)
	zone, _ := scan.ZoneBy(in.Zone)
	next, stop, err := scan.Follow(ctx, list, base, scan.Place{Lines: in.Lines, Limit: in.Limit, At: max(in.At, in.Since), Zone: zone, Named: true})
	if err != nil {
		return fault.NotFound()
	}
	defer stop()
	if err := pump(ctx, next, s); !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

func (x *center) around(p string, in logapi.AroundIn) (logapi.AroundOut, error) {
	list, _ := x.lister(p)
	l, i, err := scan.Beside(list, in.Pos, in.Before, in.Behind, in.Full)
	if err != nil {
		return logapi.AroundOut{}, fault.NotFound()
	}
	return logapi.AroundOut{Lines: scan.Clear(in.Hide, l), At: i}, nil
}

func (x *center) look(in logapi.LookIn) (logapi.Look, error) {
	list, base := x.lister(in.Name)
	f, err := scan.Inspect(list, base, in.Hide)
	if err != nil {
		if fault.From(err).Code == "INTERNAL" {
			err = fault.NotFound()
		}
		return logapi.Look{}, err
	}
	return logapi.LookOf(f), nil
}

func (x *center) write(kind, name string, lines ...string) {
	p := x.file(kind, name)
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		x.T.Fatal(err)
	}
	defer f.Close()
	for _, l := range lines {
		if l[0] != '2' {
			l = time.Now().UTC().Format("2006-01-02T15:04:05.000Z ") + l
		}
		fmt.Fprintln(f, l)
	}
}

// boxes are the containers of two projects.
type boxes struct{ x *center }

func (b boxes) LogItems() []logs.Item {
	out := []logs.Item{}
	for _, p := range []string{"shop", "zebra"} {
		out = append(out, logs.Item{Kind: "container", ID: "docker/" + p + "-web", Name: p + "-web", At: core.Object{Kind: "container", ID: "docker/" + p + "-web", Name: p + "-web", Project: p}, Running: true, Needs: []string{"containers.logs"}})
	}
	return out
}

func (b boxes) LogSource(c *core.Ctx, id string) (logs.Source, error) {
	return logs.Source{Name: id, Open: func(p logapi.Place) (*rpc.Call, error) {
		return core.Open(c, c.Broker(), "test.follow", logapi.FollowIn{Name: id, Place: p})
	}}, nil
}

func (b boxes) LogSearch(c *core.Ctx, id string, in logs.SearchAsk) (*rpc.Call, error) {
	t := in.Target(logapi.Target{Kind: "container", Name: id})
	t.Hide = in.Hide
	return core.Open(c, c.Broker(), "test.search", t)
}

func (b boxes) LogAround(c *core.Ctx, id string, in logapi.AroundIn) (logapi.AroundOut, error) {
	in.Kind, in.Name = "container", id
	return core.Call[logapi.AroundOut](c, c.Broker(), "test.around", in)
}

func newCenter(t *testing.T, more ...func(*core.Kernel) error) *center {
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	x := &center{dir: dir}
	x.Kit = coretest.New(t, append(more, logs.Register, func(k *core.Kernel) error {
		k.Provide("prj.where", place{dir})
		k.Provide("logs.containers", logs.Origin(boxes{x}))
		k.Locate("container", func(_ context.Context, _ *core.Person, o core.Object) ([]core.Object, bool) {
			for _, i := range (boxes{x}).LogItems() {
				if i.ID == o.ID {
					return []core.Object{i.At}, true
				}
			}
			return nil, false
		})
		k.Locate("project", func(_ context.Context, _ *core.Person, o core.Object) ([]core.Object, bool) {
			o.Project = o.ID
			return []core.Object{o}, true
		})
		k.Locate("file", func(_ context.Context, _ *core.Person, o core.Object) ([]core.Object, bool) {
			if p, ok := (place{dir}).Of(o.ID); ok {
				o.Project = p.ID
			}
			return []core.Object{o}, true
		})
		return nil
	})...)
	x.Reaches(prm.Reach())
	ops.Handle(x.Helper, logapi.OpSources, func(*ops.Call, struct{}) ([]logapi.Source, error) {
		return []logapi.Source{{Kind: logapi.Kernel}, {Kind: logapi.Journal, Size: 5 << 30}, {Kind: logapi.Service, Name: "app.service"}, {Kind: logapi.File, Name: "nginx/error.log", Path: "/var/log/nginx/error.log", Size: 100}}, nil
	})
	search := func(c *ops.Call, in logapi.SearchIn, s *rpc.Stream) error { return x.search(c, in, s) }
	follow := func(c *ops.Call, in logapi.FollowIn, s *rpc.Stream) error {
		kind := in.Kind
		if kind == "" {
			kind = "container"
		}
		return x.follow(c, x.at(logapi.Target{Kind: kind, Name: in.Name}), in.Place, s)
	}
	around := func(_ *ops.Call, in logapi.AroundIn) (logapi.AroundOut, error) { return x.around(x.at(in.Target), in) }
	ops.Stream(x.Helper, logapi.OpSearch, search)
	ops.Stream(x.Helper, logapi.OpFollow, follow)
	ops.Handle(x.Helper, logapi.OpAround, around)
	ops.Handle(x.Helper, logapi.OpLook, func(_ *ops.Call, in logapi.LookIn) (logapi.Look, error) { return x.look(in) })
	ops.Stream(x.Broker, "test.search", search)
	ops.Stream(x.Broker, "test.follow", follow)
	ops.Handle(x.Broker, "test.around", around)
	ops.Stream(x.Worker, logapi.OpSearch, func(c *ops.Call, in logapi.SearchIn, s *rpc.Stream) error {
		if len(in.Hide.Prints)+len(in.Hide.Own) > 0 {
			t.Error("a worker got the rules for secrets")
		}
		return x.search(c, in, s)
	})
	ops.Stream(x.Worker, logapi.OpFollow, func(c *ops.Call, in logapi.FileIn, s *rpc.Stream) error {
		return x.follow(c, string(in.Path), in.Place, s)
	})
	ops.Handle(x.Worker, logapi.OpAround, around)
	ops.Handle(x.Worker, logapi.OpLook, func(_ *ops.Call, in logapi.LookIn) (logapi.Look, error) {
		if strings.Contains(in.Name, "closed") {
			return logapi.Look{}, fault.New(403, "FIL-DENIED", "No.", "")
		}
		return x.look(in)
	})
	ops.Handle(x.Worker, logapi.OpFind, func(_ *ops.Call, in logapi.FindIn) ([]logapi.Candidate, error) {
		out := []logapi.Candidate{{Path: "/var/log/other.log"}}
		for _, f := range in.Folders {
			out = append(out, logapi.Candidate{Path: string(f) + "/x.log", Growing: true})
		}
		return out, nil
	})
	x.write(logapi.Journal, "", "started")
	x.write(logapi.Service, "app.service", "started")
	x.write(logapi.File, "nginx/error.log", "started")
	x.write("container", "docker/shop-web", "INFO shop is ready", "ERROR shop: no card for user 17")
	x.write("container", "docker/zebra-web", "INFO zebra is ready", "ERROR zebra: nothing left")
	return x
}

// limited is a person who develops only the project shop.
func (x *center) limited(role string) coretest.Caller {
	return x.Person(core.Person{ID: "limited-" + role, Name: "Limited", Account: coretest.Account, Grants: []core.Grant{{ID: "g", Role: role, Scope: core.Scope{Kind: core.ScopeProject, ID: "shop"}}}})
}

func (x *center) find(c coretest.Caller, in M) logs.Found {
	x.T.Helper()
	call := c.Stream("logs.search", in)
	defer call.Close()
	for {
		f, err := call.Recv()
		if err != nil {
			x.T.Fatal(err)
		}
		var m logs.Found
		if err := json.Unmarshal(f.Message, &m); err != nil {
			x.T.Fatal(err)
		}
		if m.Done {
			return m
		}
	}
}

func refusedStream(c coretest.Caller, action string, in M) *fault.Fault {
	call := c.Stream(action, in)
	defer call.Close()
	_, err := call.Recv()
	return fault.From(err)
}

func TestLOG01_T01_OneView(t *testing.T) {
	x := newCenter(t)
	x.write(logapi.File, "nginx/error.log", "path=/a status=200", "path=/b status=200", "path=/c status=404")
	call := x.As("Owner").Stream("logs.view", M{"sources": []string{"container:docker/shop-web", "file:nginx/error.log", "container:docker/gone", "service:app.service"}, "last": 3600, "columns": []string{"status"}})
	defer call.Close()
	first := next(t, call)
	if len(first.Unread) != 1 || first.Unread[0].Key != "container:docker/gone" || first.Unread[0].Fault.Code != "LOG-01-E1" {
		t.Fatalf("%+v", first)
	}
	m := next(t, call)
	if !m.Live || len(m.Entries) != 7 || len(m.Keys) != 3 || !slices.IsSortedFunc(m.Entries, func(a, b logs.Entry) int { return strings.Compare(a.At, b.At) }) {
		t.Fatalf("%+v", m)
	}
	x.write(logapi.File, "nginx/error.log", "password=hunter2hunter2 status=500")
	m = next(t, call)
	if e := m.Entries[0]; e.Source != 1 || strings.Contains(e.Text, "hunter") || e.Fields["status"] != "500" || e.Pos == "" {
		t.Errorf("%+v", e)
	} else {
		var d logs.EntryOut
		x.As("Owner").Do("logs.entry", M{"source": "file:nginx/error.log", "pos": e.Pos, "before": 1, "after": 5}, "", &d)
		if len(d.Entries) != 2 || d.At != 1 || strings.Contains(d.Entries[1].Text, "hunter") || d.Entries[1].Text != e.Text {
			t.Errorf("%+v", d)
		}
	}
}

// Another program writes times without a zone, and one has a wrong clock.
func TestLOG01_T04_Order(t *testing.T) {
	x := newCenter(t)
	now := time.Now().UTC().Truncate(time.Second)
	at := func(d time.Duration, s string) string { return now.Add(d).Format("2006-01-02T15:04:05.000Z ") + s }
	x.write(logapi.Service, "a.service", at(-60*time.Second, "a1"), at(-61*time.Second, "a2"), at(-50*time.Second, "a3"))
	x.write(logapi.Service, "b.service", at(-60*time.Second, "b1"), "2"+"999-01-01T00:00:00Z b2", at(-55*time.Second, "b3"))
	call := x.As("Owner").Stream("logs.view", M{"sources": []string{"service:a.service", "service:b.service"}, "last": 3600})
	defer call.Close()
	var got []string
	for _, e := range next(t, call).Entries {
		f := strings.Fields(e.Text)
		got = append(got, f[len(f)-1])
	}
	if strings.Join(got, " ") != "a1 a2 b1 b2 b3 a3" {
		t.Error(got)
	}
}

func TestLOG03_T01_Search(t *testing.T) {
	x := newCenter(t)
	all := []string{"container:docker/shop-web", "container:docker/zebra-web", "journal", "service:app.service"}
	f := x.find(x.As("Owner"), M{"sources": all, "text": "no card", "last": 3600})
	if f.Found != 1 || len(f.Hits) != 1 || f.Hits[0].Source != 0 || len(f.Sources) != 4 || f.From == "" || len(f.Bars) != 1 || f.Bars[0].Errors != 1 {
		t.Errorf("%+v", f)
	}
	if f = x.find(x.As("Owner"), M{"sources": all, "text": "ready -zebra"}); f.Found != 1 {
		t.Errorf("%+v", f)
	}
	for text, code := range map[string]string{"/(/": "INVALID", strings.Repeat("a", 3000): "INVALID"} {
		if r := refusedStream(x.As("Owner"), "logs.search", M{"sources": all, "text": text}); r.Code != code {
			t.Errorf("%.10s: %v", text, r)
		}
	}
	// Equal searches share their result, others do not.
	x.mu.Lock()
	before := x.ran
	x.mu.Unlock()
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() { x.find(x.As("Owner"), M{"sources": []string{"journal"}, "text": "started", "last": 300}) })
	}
	wg.Wait()
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.ran != before+1 {
		t.Errorf("%d searches instead of one", x.ran-before)
	}
}

// Nobody learns anything about sources outside of their rights.
func TestPRM05_LogCenter(t *testing.T) {
	x := newCenter(t)
	dev := x.limited("Developer")
	var l struct{ Sources []logs.Listed }
	dev.Do("logs.list", M{}, "", &l)
	if len(l.Sources) != 1 || l.Sources[0].Key != "container:docker/shop-web" {
		t.Errorf("%+v", l)
	}
	mixed := []string{"container:docker/shop-web", "container:docker/zebra-web", "project:zebra", "journal"}
	f := x.find(dev, M{"sources": mixed, "text": "ready"})
	raw, _ := json.Marshal(f)
	if f.Found != 1 || len(f.Sources) != 1 || len(f.Unread) != 3 || strings.Contains(string(raw), "zebra is") || strings.Contains(string(raw), `"name":"zebra`) {
		t.Errorf("%s", raw)
	}
	for _, s := range mixed[1:] {
		if r := refusedStream(dev, "logs.view", M{"sources": []string{s}}); r.Code != "LOG-01-E1" {
			t.Errorf("%s: %v", s, r)
		}
		if r := refusedStream(dev, "logs.search", M{"sources": []string{s}}); r.Code != "LOG-01-E1" {
			t.Errorf("%s: %v", s, r)
		}
	}
	dev.Refused("logs.entry", M{"source": "container:docker/zebra-web", "pos": "docker_zebra-web.log:0"}, "", "NOT-FOUND")
	dev.Refused("logs.format", M{"source": "container:docker/zebra-web"}, "", "NOT-FOUND")

	// Groups, their numbers and single ones.
	logs.Collect(x.Kernel)
	var e logs.ErrorsOut
	x.As("Owner").Do("logs.errors", M{}, "", &e)
	if len(e.Groups) != 2 || e.Counts["open"] != 2 {
		t.Fatalf("%+v", e)
	}
	zebra := ""
	for _, g := range e.Groups {
		if g.Project == "zebra" {
			zebra = g.ID
		}
	}
	dev.Do("logs.errors", M{}, "", &e)
	if len(e.Groups) != 1 || e.Groups[0].Project != "shop" || e.Counts["open"] != 1 {
		t.Errorf("%+v", e)
	}
	for action, in := range map[string]M{"logs.errors.get": {"id": zebra}, "logs.errors.set": {"ids": []string{zebra}, "state": "solved"}, "logs.errors.split": {"id": zebra, "split": true}} {
		dev.Refused(action, in, "", "NOT-FOUND")
	}

	// A view that somebody shares shows no more than the own rights.
	var v logs.SavedView
	x.As("Owner").Do("logs.views.save", M{"name": "Both", "sources": []string{"container:docker/shop-web", "container:docker/zebra-web"}, "project": "shop", "last": 3600}, "Both", &v)
	var o logs.ViewOpenOut
	dev.Do("logs.views.open", M{"id": v.ID}, "", &o)
	if len(o.Lost) != 1 || o.Lost[0].Name != "" || o.Lost[0].Fault.Code != "LOG-06-E1" {
		t.Errorf("%+v", o.Lost)
	}
	x.As("Owner").Do("logs.views.save", M{"name": "Zebra", "sources": []string{"container:docker/zebra-web"}, "project": "zebra", "last": 3600}, "Zebra", &v)
	dev.Refused("logs.views.open", M{"id": v.ID}, "", "NOT-FOUND")
	var vs logs.ViewsOut
	dev.Do("logs.views", M{}, "", &vs)
	if len(vs.Views) != 1 {
		t.Errorf("%+v", vs)
	}

	// Managing logs is a right on the whole server; a part of it gives nothing.
	admin := x.limited("Administrator")
	admin.Refused("logs.files.add", M{"path": filepath.Join(x.dir, "shop", "x.log"), "name": "x", "project": "shop"}, "x", "NO-PERMISSION")
	admin.Refused("logs.files.look", M{"path": "/var/log/syslog", "helper": true}, "", "NO-PERMISSION")
	admin.Refused("logs.files.find", M{}, "", "NO-PERMISSION")
	// The right ends: the stream ends too.
	call := dev.Stream("logs.view", M{"sources": []string{"container:docker/shop-web"}})
	defer call.Close()
	next(t, call)
	x.Person(core.Person{ID: "limited-Developer", Name: "Limited", Account: coretest.Account})
	if _, err := call.Recv(); err == nil {
		t.Error("the stream goes on without the right")
	}
}

func TestLOG04_Formats(t *testing.T) {
	x := newCenter(t)
	o := x.As("Owner")
	for i := range 40 {
		x.write(logapi.Service, "web.service", fmt.Sprintf(`2026-12-27T10:00:%02dZ level=info msg="request" path=/api/%d status=200`, i, i))
	}
	x.write(logapi.Service, "web.service", "2026-12-27T10:01:00Z something else")
	var f logs.FormatOut
	o.Do("logs.format", M{"source": "service:web.service"}, "", &f)
	if f.Format != "pairs" || f.Example == nil || f.Of < 40 {
		t.Errorf("%+v", f)
	}
	own := `path=(?P<path>\S+) status=(?P<status>\d+)`
	o.Do("logs.format", M{"source": "service:web.service", "own": own}, "", &f)
	if f.Warning == nil || f.Warning.Code != "LOG-04-E1" || len(f.Not) != 1 || f.Fits != 40 {
		t.Errorf("%+v", f)
	}
	for _, bad := range []string{"(", "abc", "(?P<a>" + strings.Repeat("a", 2000) + ")"} {
		o.Refused("logs.source.set", M{"key": "service:web.service", "own": bad}, "", "INVALID")
	}
	o.Refused("logs.source.set", M{"key": "service:web.service", "zone": "../../etc"}, "", "INVALID")
	o.Do("logs.source.set", M{"key": "service:web.service", "own": own, "zone": "Europe/Berlin"}, "", nil)
	if r := x.find(o, M{"sources": []string{"service:web.service"}, "text": "status:200 path:/api/7"}); r.Found != 1 {
		t.Errorf("%+v", r)
	}
	o.Do("logs.source.set", M{"key": "service:web.service", "format": "", "zone": ""}, "", nil)
	x.As("Viewer").Refused("logs.source.set", M{"key": "service:web.service", "zone": "UTC"}, "", "NO-PERMISSION")
}

func TestLOG05_Life(t *testing.T) {
	x := newCenter(t)
	o := x.As("Owner")
	var seen []core.Event
	var mu sync.Mutex
	x.On("error.new", func(_ context.Context, e core.Event) { mu.Lock(); seen = append(seen, e); mu.Unlock() })
	events := func() int { mu.Lock(); defer mu.Unlock(); return len(seen) }
	logs.Collect(x.Kernel)
	if events() != 0 {
		t.Error("the first look tells about the past")
	}
	list := func() (e logs.ErrorsOut) { o.Do("logs.errors", M{"project": "shop"}, "", &e); return e }
	g := list().Groups[0]
	if g.Count != 1 || g.State != "open" || g.SourceName != "shop-web" || g.ProjectName != "Shop" {
		t.Errorf("%+v", g)
	}
	x.write("container", "docker/shop-web", "ERROR shop: no card for user 18", "ERROR shop: no card for user 19", "ERROR shop: password=hunter2hunter2 is wrong")
	x.write("container", "docker/zebra-web", "ERROR shop: no card for user 20")
	logs.Collect(x.Kernel)
	logs.Collect(x.Kernel)
	l := list().Groups
	if len(l) != 2 {
		t.Fatalf("%+v", l)
	}
	raw, _ := json.Marshal(l)
	if strings.Contains(string(raw), "hunter") {
		t.Error("a secret in a group")
	}
	// The same error in another project is another group.
	waitFor(t, func() bool { return events() == 2 })
	i := slices.IndexFunc(l, func(y *logs.ErrorGroup) bool { return y.ID == g.ID })
	if l[i].Count != 3 || l[i].Hours[23]+l[i].Hours[22] != 3 {
		t.Errorf("%+v", l[i])
	}
	var d logs.ErrorOut
	o.Do("logs.errors.get", M{"id": g.ID}, "", &d)
	if len(d.Samples) != 3 || d.Samples[0].Pos == "" {
		t.Errorf("%+v", d)
	}
	o.Do("logs.errors.set", M{"ids": []string{g.ID}, "state": "solved"}, "", nil)
	// It comes back later.
	if _, err := x.Records.Exec(t.Context(), `UPDATE log_group SET solved_at=?`, core.FormatTime(time.Now().Add(-time.Hour))); err != nil {
		t.Fatal(err)
	}
	x.write("container", "docker/shop-web", "ERROR shop: no card for user 21")
	logs.Collect(x.Kernel)
	waitFor(t, func() bool { return events() == 3 })
	mu.Lock()
	if seen[2].Data["returned"] != true {
		t.Errorf("%+v", seen[2])
	}
	mu.Unlock()
	o.Do("logs.errors", M{"state": "open", "text": "no card"}, "", &d)
	if e := list(); e.Counts["open"] != 2 {
		t.Errorf("%+v", e)
	}
	o.Do("logs.errors.split", M{"id": g.ID, "split": true}, "", nil)
	x.write("container", "docker/shop-web", "ERROR shop: no card for user 22")
	logs.Collect(x.Kernel)
	if n := len(list().Groups); n != 3 {
		t.Error("not divided:", n)
	}
	o.Refused("logs.errors.set", M{"ids": []string{g.ID}, "state": "gone"}, "", "INVALID")
	var tell logs.Tell
	o.Do("logs.errors.tell", M{}, "", &tell)
	if !tell.New || !tell.Returned || tell.Many {
		t.Errorf("%+v", tell)
	}
	o.Do("logs.errors.tell.set", M{"new": false, "returned": true, "many": true}, "", nil)
	if o.Do("logs.errors.tell", M{}, "", &tell); tell.New || !tell.Many {
		t.Errorf("%+v", tell)
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for range 100 {
		if ok() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("it did not happen")
}

func TestLOG06_Views(t *testing.T) {
	x := newCenter(t)
	o, dev := x.As("Owner"), x.limited("Developer")
	in := M{"name": "Cards", "sources": []string{"container:docker/shop-web"}, "text": "card", "last": 3600, "project": "shop", "home": true}
	var v logs.SavedView
	o.Do("logs.views.save", in, "Cards", &v)
	if v.Version != 1 || !v.Home || !v.Mine || v.Was != nil {
		t.Errorf("%+v", v)
	}
	id := v.ID
	in["id"], in["text"] = id, "no card"
	o.Do("logs.views.save", in, "Cards", &v)
	if v.ID != id || v.Version != 2 {
		t.Errorf("%+v", v)
	}
	dev.Refused("logs.views.save", in, "Cards", "LOG-VIEW-OTHER")
	dev.Refused("logs.views.remove", M{"id": id}, "", "LOG-VIEW-OTHER")
	var vs []logs.ViewVersion
	o.Do("logs.views.versions", M{"id": id}, "", &vs)
	if len(vs) != 2 || vs[1].Text != "card" {
		t.Errorf("%+v", vs)
	}
	o.Do("logs.views.back", M{"id": id, "version": 1}, "", &v)
	if v.Text != "card" || v.Version != 3 {
		t.Errorf("%+v", v)
	}
	o.Do("logs.views.remove", M{"id": id}, "", nil)
	o.Refused("logs.views.open", M{"id": id}, "", "NOT-FOUND")
	if l, err := x.Audit.Query(t.Context(), `WHERE action='logs.views.remove' AND object_kind='log-view' AND object_id=?`, id); err != nil || len(l) != 1 {
		t.Errorf("its history does not know that it was removed: %v %v", l, err)
	}
	o.Do("logs.views.restore", M{"id": id}, "", nil)
	var open logs.ViewOpenOut
	dev.Do("logs.views.open", M{"id": id}, "", &open)
	if open.ID != id || len(open.Lost) != 0 {
		t.Errorf("%+v", open)
	}
	// LOG-06-T: a secret, a wrong search and a foreign source are refused.
	for _, bad := range []M{{"name": "x", "sources": []string{"journal"}, "text": "password=hunter2hunter2"}, {"name": "", "sources": []string{"journal"}}, {"name": "x", "sources": []string{}}, {"name": "x", "sources": []string{"journal"}, "text": "/(/"},
		{"name": "x", "sources": []string{"container:docker/none"}}, {"name": "x", "sources": []string{"journal"}, "home": true}, {"name": "x", "sources": []string{"journal"}, "project": "none"}} {
		if _, err := o.Try("logs.views.save", bad, "x"); fault.From(err).Code != "INVALID" && fault.From(err).Code != "LOG-VIEW-SECRET" {
			t.Errorf("%v: %v", bad, err)
		}
	}
}

func TestLOG07_Files(t *testing.T) {
	x := newCenter(t)
	o := x.As("Owner")
	dir := filepath.Join(x.dir, "shop", "logs")
	_ = os.MkdirAll(dir, 0o700)
	p := filepath.Join(dir, "app.log")
	_ = os.WriteFile(p, []byte("2026-12-27T10:00:00Z INFO hello\n"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "closed.log"), []byte("2026-12-27T10:00:00Z INFO closed\n"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "data.log"), []byte("\x00\x01"), 0o600)
	var l logs.LookOut
	o.Do("logs.files.look", M{"path": p}, "", &l)
	if l.Project != "shop" || l.Name != "app.log" || len(l.Sample) != 1 {
		t.Errorf("%+v", l)
	}
	if f := o.Refused("logs.files.add", M{"path": filepath.Join(dir, "closed.log"), "name": "Closed"}, "Closed", "LOG-07-E1"); f.Data["helper"] != true {
		t.Errorf("%+v", f)
	}
	o.Refused("logs.files.add", M{"path": filepath.Join(dir, "data.log"), "name": "Data"}, "Data", "LOG-NO-TEXT")
	for _, bad := range []M{{"path": "x.log", "name": "x"}, {"path": dir + "/../app.log", "name": "x"}, {"path": "/srv/*/a.log", "name": "x"}, {"path": p, "name": " "}, {"path": p, "name": "x", "age": 5}, {"path": p, "name": "x", "project": "none"}} {
		if _, err := o.Try("logs.files.add", bad, "x"); fault.From(err).Code != "INVALID" {
			t.Errorf("%v: %v", bad, err)
		}
	}
	var a logs.Added
	o.Do("logs.files.add", M{"path": filepath.Join(dir, "closed.log"), "name": "Closed", "helper": true, "project": "shop"}, "Closed", &a)
	o.Do("logs.files.add", M{"path": p, "name": "App", "project": "shop"}, "App", &a)
	o.Refused("logs.files.add", M{"path": p, "name": "App"}, "App", "LOG-HAVE")
	dev := x.limited("Developer")
	if f := x.find(dev, M{"sources": []string{"added:" + a.ID}, "text": "hello"}); f.Found != 1 {
		t.Errorf("%+v", f)
	}
	dev.Refused("logs.files.remove", M{"id": a.ID}, "", "NO-PERMISSION")
	o.Do("logs.files.change", M{"id": a.ID, "name": "App", "project": "zebra"}, "", nil)
	if r := refusedStream(dev, "logs.view", M{"sources": []string{"added:" + a.ID}}); r.Code != "LOG-01-E1" {
		t.Error("it is in another project now:", r)
	}
	o.Do("logs.files.remove", M{"id": a.ID}, "", nil)
	if _, err := os.Stat(p); err != nil {
		t.Error("the file is gone")
	}
	o.Do("logs.files.restore", M{"id": a.ID}, "", nil)
	// A file of a person beside the sources.
	if f := x.find(o, M{"sources": []string{"path:" + safefs.Name(p).Wire()}, "text": "hello"}); f.Found != 1 {
		t.Errorf("%+v", f)
	}
}

func TestLOG08_Storage(t *testing.T) {
	x := newCenter(t)
	o := x.As("Owner")
	flood := make(chan core.Event, 5)
	x.On("log.source-flooding", func(_ context.Context, e core.Event) { flood <- e })
	if _, err := x.Settings.Set(t.Context(), "", "", "log.size-for-each-source", 10); err != nil {
		t.Fatal(err)
	}
	logs.Collect(x.Kernel)
	long := strings.Repeat("debug noise ", 80)
	var l []string
	for i := range 4000 {
		l = append(l, fmt.Sprintf("DEBUG %d %s", i, long))
	}
	x.write(logapi.File, "nginx/error.log", l...)
	logs.Collect(x.Kernel)
	select {
	case e := <-flood:
		if e.Data["key"] != "file:nginx/error.log" {
			t.Errorf("%+v", e)
		}
	case <-time.After(5 * time.Second):
		t.Error("no word about the flood")
	}
	var s logs.StorageOut
	o.Do("logs.storage", M{}, "", &s)
	i := slices.IndexFunc(s.Sources, func(y logs.Stored) bool { return y.Key == "file:nginx/error.log" })
	if i != 0 || !s.Sources[0].Flood || s.Sources[0].Day < 3<<20 || s.Limit != 10<<20 {
		t.Errorf("%+v", s)
	}
	if j := slices.IndexFunc(s.Sources, func(y logs.Stored) bool { return y.Key == "journal" }); j < 0 || !s.Sources[j].Above {
		t.Errorf("%+v", s)
	}
	var n logs.NoisyOut
	o.Do("logs.storage.noisy", M{"key": "file:nginx/error.log"}, "", &n)
	if len(n.Messages) == 0 || n.Messages[0].Count != 4000 || n.Messages[0].Share < 0.99 {
		t.Errorf("%+v", n)
	}
	var r logs.RuleOut
	o.Do("logs.storage.rule", M{"key": "file:nginx/error.log"}, "", &r)
	if r.Path != "/etc/logrotate.d/nova-error" || !strings.Contains(r.Text, `"/var/log/nginx/error.log" {`) || !strings.Contains(r.Text, "copytruncate") {
		t.Errorf("%+v", r)
	}
	o.Do("logs.source.set", M{"key": "file:nginx/error.log", "kept": true}, "", nil)
	o.Refused("logs.storage.rule", M{"key": "file:nginx/error.log"}, "", "LOG-KEPT")
	x.As("Viewer").Refused("logs.storage", M{}, "", "NO-PERMISSION")
}
