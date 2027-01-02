package pkg

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/pkg/pkgapi"
	helper "github.com/nova-desktop/nova/internal/helper/svc"
	"github.com/nova-desktop/nova/internal/modules/alr"
	"github.com/nova-desktop/nova/internal/modules/mon/procs"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
	"github.com/nova-desktop/nova/internal/ops"
)

// stand is a Privileged Helper that remembers what it was asked for.
type stand struct {
	mu      sync.Mutex
	look    pkgapi.Look
	plan    pkgapi.Plan
	refresh pkgapi.Refreshed
	end     func(*pkgapi.Run) // what becomes of a run; nil: it goes on
	refuse  error
	applied []pkgapi.ApplyIn
	sources []pkgapi.SourceIn
	again   []string // restarted services
	restart string   // what systemd says
}

type bench struct {
	*coretest.Kit
	h *stand
	m *Module

	mu     sync.Mutex
	events []core.Event
}

// project makes one service a part of “shop”.
type project struct{}

func (project) Label(u procs.Unit) (string, string, string, bool) {
	if u.Name == "nova-part-shop.service" {
		return "shop", "p1", "shop", true
	}
	return "", "", "", false
}

// people still know somebody after a restart of Core.
type people struct{ core.Identities }

func (p people) Person(ctx context.Context, id string) (*core.Person, error) {
	if x, err := p.Identities.Person(ctx, id); err == nil {
		return x, nil
	}
	return &core.Person{ID: id, Name: id, Account: coretest.Account, State: "active", Roles: []string{id}}, nil
}

func setup(t *testing.T, more ...func(*core.Kernel) error) *bench { return in(t, t.TempDir(), more...) }

func in(t *testing.T, dir string, more ...func(*core.Kernel) error) *bench {
	b := &bench{h: &stand{restart: "done", look: pkgapi.Look{State: &pkgapi.State{Family: pkgapi.Apt, System: "Ubuntu 24.04 LTS", ListsAt: time.Now(), Auto: pkgapi.Auto{Package: "unattended-upgrades"}}, Running: &pkgapi.Running{}}}}
	b.Kit = coretest.NewIn(t, dir, append([]func(*core.Kernel) error{func(k *core.Kernel) error {
		m, err := register(k)
		if err != nil {
			return err
		}
		b.m = m
		k.IDs = people{k.IDs}
		m.step, m.watch = 5*time.Millisecond, 10*time.Millisecond
		m.offset = 2 * time.Hour // nothing begins by itself
		m.unit = func(context.Context, string) (*units.Unit, error) {
			return &units.Unit{Active: "active", Sub: "running"}, nil
		}
		k.Provide("prj.labels", project{})
		k.On("*", func(_ context.Context, e core.Event) {
			b.mu.Lock()
			defer b.mu.Unlock()
			b.events = append(b.events, e)
		})
		return nil
	}}, more...)...)
	if err := os.MkdirAll(pkgapi.Dir(b.Dirs), 0o755); err != nil {
		t.Fatal(err)
	}
	h := b.h
	ops.Handle(b.Helper, pkgapi.OpLook, func(_ *ops.Call, _ pkgapi.LookIn) (pkgapi.Look, error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.look, nil
	})
	ops.Handle(b.Helper, pkgapi.OpRefresh, func(*ops.Call, struct{}) (pkgapi.Refreshed, error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.refresh, nil
	})
	ops.Handle(b.Helper, pkgapi.OpPreview, func(_ *ops.Call, in pkgapi.PreviewIn) (pkgapi.Plan, error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		p := h.plan
		p.ID, p.Do, p.Made = "0123456789abcdef01234567", in.Do, time.Now()
		return p, nil
	})
	ops.Handle(b.Helper, pkgapi.OpApply, func(_ *ops.Call, in pkgapi.ApplyIn) (pkgapi.Run, error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.refuse != nil {
			return pkgapi.Run{}, h.refuse
		}
		h.applied = append(h.applied, in)
		p := h.plan
		p.Do = in.Do
		r := pkgapi.Run{ID: core.NewID(), Do: in.Do, Plan: p, Wish: in, Phase: pkgapi.Waiting, Started: time.Now(), Changed: time.Now()}
		if err := pkgapi.Save(b.Dirs, &r); err != nil {
			return r, err
		}
		if h.end != nil {
			next := r
			h.end(&next)
			if next.Result != "" {
				next.Phase, next.Ended = pkgapi.Over, time.Now()
			}
			go func() { time.Sleep(20 * time.Millisecond); _ = pkgapi.Save(b.Dirs, &next) }()
		}
		return r, nil
	})
	ops.Handle(b.Helper, pkgapi.OpSourceAdd, func(_ *ops.Call, in pkgapi.SourceIn) (pkgapi.SourceOut, error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.refuse != nil {
			return pkgapi.SourceOut{}, h.refuse
		}
		h.sources = append(h.sources, in)
		return pkgapi.SourceOut{Source: pkgapi.Source{ID: "s1", Name: in.Name, Address: in.Address, On: true, Limited: !in.Everything}}, nil
	})
	ops.Handle(b.Helper, pkgapi.OpSourceRemove, func(_ *ops.Call, in pkgapi.SourceRef) (pkgapi.SourceOut, error) {
		return pkgapi.SourceOut{Source: pkgapi.Source{ID: in.ID, Name: "Example"}}, nil
	})
	ops.Handle(b.Helper, "svc.control", func(_ *ops.Call, in helper.Control) (helper.Done, error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.again = append(h.again, in.Unit)
		return helper.Done{Unit: in.Unit, Result: h.restart}, nil
	})
	return b
}

// with changes or reads the helper while it may be at work.
func (b *bench) with(fn func(*stand)) {
	b.h.mu.Lock()
	defer b.h.mu.Unlock()
	fn(b.h)
}

// source is the n-th one that the helper was asked to add.
func (b *bench) source(n int) pkgapi.SourceIn {
	b.h.mu.Lock()
	defer b.h.mu.Unlock()
	return b.h.sources[n]
}

// As passes what a test has set on to the helper, which runs beside it.
func (b *bench) As(role string) coretest.Caller {
	b.h.mu.Lock()
	defer b.h.mu.Unlock()
	return b.Kit.As(role)
}

func (b *bench) admin() coretest.Caller { return b.As("Administrator").Confirmed() }

func (b *bench) event(name string) core.Data {
	b.T.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		b.mu.Lock()
		i := slices.IndexFunc(b.events, func(e core.Event) bool { return e.Name == name })
		if i >= 0 {
			defer b.mu.Unlock()
			var d core.Data
			raw, _ := json.Marshal(b.events[i].Data)
			_ = json.Unmarshal(raw, &d)
			return d
		}
		b.mu.Unlock()
	}
	b.T.Fatal("no event ", name)
	return nil
}

func part(name, from, to string) pkgapi.Part {
	return pkgapi.Part{Name: name, From: from, To: to, Asked: true, Returns: from != ""}
}

func worked(r *pkgapi.Run) {
	r.Result = pkgapi.Worked
	r.Parts = slices.Concat(r.Plan.Install, r.Plan.Update, r.Plan.Remove)
	for i := range r.Parts {
		if slices.ContainsFunc(r.Plan.Remove, func(p pkgapi.Part) bool { return p.Name == r.Parts[i].Name }) {
			r.Parts[i].To = ""
		}
	}
}

func ask(do string, names ...string) pkgapi.PreviewIn {
	in := pkgapi.PreviewIn{Do: do}
	for _, n := range names {
		in.Packages = append(in.Packages, pkgapi.Exact{Name: n})
	}
	return in
}

type wish struct {
	Plan    string `json:"plan"`
	Name    string `json:"name"`
	Anyway  bool   `json:"anyway,omitempty"`
	Restore string `json:"restore,omitempty"`
	Set     string `json:"settings,omitempty"`
}

func TestPKG01_T01_T04_Install(t *testing.T) {
	b := setup(t)
	b.h.plan = pkgapi.Plan{Install: []pkgapi.Part{part("nginx", "", "1.24")}, Free: 1 << 40, Services: []pkgapi.Brings{{Package: "nginx", Service: "nginx", Ports: []int{80}}}}
	b.h.end = func(r *pkgapi.Run) {
		worked(r)
		r.Brought = []pkgapi.NewService{{Name: "nginx.service", Held: true}}
	}
	var p Preview
	b.As("Viewer").Do("packages.preview", ask("install", "nginx"), "", &p)
	if p.Confirm != "nginx" || p.Problem != nil || len(p.Services) != 1 {
		t.Fatalf("%+v", p)
	}
	w := wish{Plan: p.ID, Name: "nginx"}
	b.As("Administrator").Refused("packages.install", w, "nginx", "IDENTITY")
	b.admin().Refused("packages.install", w, "apache2", "CONFIRM")
	b.admin().Refused("packages.install", wish{Plan: p.ID, Name: "apache2"}, "apache2", "INVALID")
	var j core.JobInfo
	b.admin().Do("packages.install", w, "nginx", &j)
	if i := b.WaitJob(j.ID); i.State != "succeeded" {
		t.Fatalf("%+v", i)
	}
	if !b.h.applied[0].Hold || b.h.applied[0].Removes {
		t.Errorf("new services have to wait: %+v", b.h.applied)
	}
	if d := b.event("package.installed"); d["count"] != float64(1) {
		t.Errorf("%+v", d)
	}
	var l []RunInfo
	b.As("Viewer").Do("packages.history", struct{}{}, "", &l)
	if len(l) != 1 || l[0].Result != pkgapi.Worked || l[0].Brought[0].Name != "nginx.service" {
		t.Errorf("%+v", l)
	}
}

func TestPKG01_T02_Removes(t *testing.T) {
	b := setup(t)
	b.h.end = worked
	b.h.plan = pkgapi.Plan{Install: []pkgapi.Part{part("exim4", "", "4")}, Remove: []pkgapi.Part{part("mail-server", "1", "")}, Free: 1 << 40}
	var p Preview
	b.admin().Do("packages.preview", ask("install", "exim4"), "", &p)
	if p.Confirm != "mail-server" || p.Problem == nil || p.Problem.Code != "PKG-01-E1" || p.Problem.Message != "Installing this would remove “mail-server”." {
		t.Fatalf("%+v", p)
	}
	b.admin().Refused("packages.install", wish{Plan: p.ID, Name: "exim4"}, "exim4", "INVALID")
	var j core.JobInfo
	b.admin().Do("packages.install", wish{Plan: p.ID, Name: "mail-server"}, "mail-server", &j)
	b.WaitJob(j.ID)
	if !b.h.applied[0].Removes {
		t.Error("the removal was not confirmed to the helper")
	}
}

func TestPKG01_T03_T05_Search(t *testing.T) {
	b := setup(t)
	b.h.look.Found = []pkgapi.Found{{Name: "nodejs", Version: "18"}, {Name: "tool", Foreign: true}}
	b.h.refresh = pkgapi.Refreshed{Sources: 4, Silent: []pkgapi.Silent{{Address: "https://x stable", Why: "no-answer"}}}
	var f Refreshed
	b.As("Viewer").Do("packages.refresh", struct{}{}, "", &f)
	if f.Problem == nil || f.Problem.Message != "One of 4 package sources does not answer." {
		t.Errorf("%+v", f.Problem)
	}
	var r Results
	b.As("Viewer").Do("packages.search", map[string]any{"text": "node language"}, "", &r)
	if len(r.List) != 1 || r.Foreign != 1 || r.List[0].Newer != "runtimes" || r.Quiet == nil {
		t.Errorf("%+v", r)
	}
	b.As("Viewer").Do("packages.search", map[string]any{"text": "node", "from": "all"}, "", &r)
	if len(r.List) != 2 {
		t.Errorf("%+v", r)
	}
	for _, in := range []map[string]any{{"text": "x"}, {"text": "a;b"}, {"text": "$(x)"}, {"text": "a b c d e f g h i"}, {"text": "node", "from": "nowhere"}, {"text": strings.Repeat("x", 101)}} {
		b.As("Viewer").Refused("packages.search", in, "", "INVALID")
	}
}

func TestWords(t *testing.T) {
	for q, want := range map[string]string{"picture converter": "imagemagick", "convert images": "imagemagick", "text editor": "nano", "a tool for disk usage": "ncdu"} {
		if !slices.Contains(byWords(strings.Fields(q)), want) {
			t.Errorf("%s does not find %s: %v", q, want, byWords(strings.Fields(q)))
		}
	}
	if l := byWords([]string{"xylophone"}); len(l) != 0 {
		t.Error(l)
	}
	for _, x := range wanted {
		for n := range strings.FieldsSeq(x.names) {
			if !pkgapi.ValidName(n) {
				t.Error(n)
			}
		}
	}
}

func TestPKG02_Remove(t *testing.T) {
	b := setup(t)
	b.h.end = worked
	shop := pkgapi.User{Kind: "personal", Name: "nova-part-shop.service", UID: 1000}
	b.h.plan = pkgapi.Plan{Remove: []pkgapi.Part{part("libvips42", "8", "")}, Users: []pkgapi.User{shop}, Left: []pkgapi.Folder{{Path: "/var/lib/x", Size: 5}}, Parents: []pkgapi.Parent{{Name: "vips-tools", Of: "libvips42"}}}
	var p Preview
	b.admin().Do("packages.preview", ask("remove", "libvips42"), "", &p)
	if p.Problem == nil || p.Problem.Code != "PKG-02-E1" || p.Problem.Message != "“shop” uses this package." || p.Uses[0].Project != "p1" || len(p.Left) != 1 || len(p.Parents) != 1 {
		t.Fatalf("%+v %+v", p, p.Problem)
	}
	w := wish{Plan: p.ID, Name: "libvips42"}
	b.admin().Refused("packages.remove", w, "libvips42", "PKG-02-E1")
	b.admin().Refused("packages.install", w, "libvips42", "INVALID") // another step
	w.Anyway = true
	var j core.JobInfo
	b.admin().Do("packages.remove", w, "libvips42", &j)
	if i := b.WaitJob(j.ID); i.State != "succeeded" {
		t.Fatalf("%+v", i)
	}
	if d := b.event("package.removed"); d["settings"] != true {
		t.Errorf("%+v", d)
	}
	b.h.refuse = fault.Spec("PKG-02-E2")
	b.admin().Do("packages.preview", ask("remove", "libvips42"), "", &p)
	b.admin().Refused("packages.remove", w, "libvips42", "PKG-02-E2")
}

func TestPKG03_Updates(t *testing.T) {
	b := setup(t)
	b.h.look.Updates = []pkgapi.Update{{Name: "vim", Kind: pkgapi.Version}, {Name: "zlib", Kind: pkgapi.Repair, Waits: "steps"}, {Name: "openssl", Kind: pkgapi.Security}, {Name: "linux-image-generic", Kind: pkgapi.Security, Severity: "important", Kernel: true}}
	b.h.look.Running = &pkgapi.Running{Users: map[string][]pkgapi.User{"openssl": {{Kind: "personal", Name: "nova-part-shop.service"}, {Kind: "service", Name: "nginx.service"}}}}
	var u Updates
	b.As("Viewer").Do("packages.updates", updatesIn{}, "", &u)
	if len(u.List) != 2 || u.Security != 2 || u.List[0].Name != "linux-image-generic" || !u.List[0].Server || u.List[1].Uses[0].Title != "shop" || len(u.Projects) != 1 {
		t.Fatalf("%+v", u)
	}
	b.As("Viewer").Do("packages.updates", updatesIn{Show: "all"}, "", &u)
	if len(u.List) != 4 || u.List[2].Name != "zlib" || u.List[2].Waits != "steps" {
		t.Errorf("%+v", u.List)
	}
	b.As("Viewer").Do("packages.updates", updatesIn{Show: "project", Project: "p1"}, "", &u)
	if len(u.List) != 1 || u.List[0].Name != "openssl" {
		t.Errorf("%+v", u.List)
	}
	for _, in := range []updatesIn{{Show: "some"}, {Show: "project"}, {Show: "all", Project: "p1"}} {
		b.As("Viewer").Refused("packages.updates", in, "", "INVALID")
	}
	b.As("Administrator").Do("packages.refresh", struct{}{}, "", nil)
	if d := b.event("update.available"); d["security"] != float64(2) || d["first"] != "linux-image-generic" {
		t.Errorf("%+v", d)
	}
}

func TestPKG03_T02_OldLists(t *testing.T) {
	b := setup(t)
	b.h.look.State.ListsAt = time.Now().Add(-6*24*time.Hour - time.Hour)
	b.h.refresh = pkgapi.Refreshed{Sources: 2, Silent: []pkgapi.Silent{{Address: "a", Why: "no-answer"}, {Address: "b", Why: "no-answer"}}}
	b.As("Administrator").Do("packages.refresh", struct{}{}, "", nil)
	var o Overview
	b.As("Viewer").Do("packages.overview", struct{}{}, "", &o)
	if o.Lists == nil || o.Lists.Message != "The lists are 6 days old, because the sources do not answer." {
		t.Errorf("%+v", o.Lists)
	}
}

func TestPKG04_Update(t *testing.T) {
	b := setup(t)
	b.h.plan = pkgapi.Plan{Update: []pkgapi.Part{part("openssl", "3.0.1", "3.0.2"), part("php", "8.2", "8.3")}, Free: 1 << 40}
	svc := func(n string) pkgapi.Stale { return pkgapi.Stale{User: pkgapi.User{Kind: "service", Name: n}} }
	b.h.look.Running = &pkgapi.Running{Stale: []pkgapi.Stale{svc("nginx.service"), svc("cron.service"), svc("dbus.service"), svc("ssh.service")}}
	b.h.end = worked
	var p Preview
	b.admin().Do("packages.preview", ask("update", "openssl", "php"), "", &p)
	if p.Restore.Returns != 2 || p.Restore.Updates != 2 || p.Restore.Copies {
		t.Errorf("%+v", p.Restore)
	}
	w := wish{Plan: p.ID, Name: "openssl, php"}
	for _, bad := range []wish{{Restore: "cloud"}, {Restore: "copies"}, {Set: "ask"}} {
		bad.Plan, bad.Name = w.Plan, w.Name
		b.admin().Refused("packages.update", bad, w.Name, "INVALID")
	}
	var j core.JobInfo
	b.admin().Do("packages.update", w, w.Name, &j)
	i := b.WaitJob(j.ID)
	var d Done
	if err := json.Unmarshal(i.Result, &d); err != nil || i.State != "succeeded" {
		t.Fatalf("%+v %v", i, err)
	}
	// What nobody notices first, vital ones not at all.
	if !slices.Equal(b.h.again, []string{"cron.service", "nginx.service"}) || !slices.Equal(d.Restarted, b.h.again) || len(d.Later) != 2 {
		t.Errorf("%v %+v", b.h.again, d)
	}
	if e := b.event("update.finished"); e["result"] != pkgapi.Worked {
		t.Errorf("%+v", e)
	}
}

// PKG-04-T14: while an update restarts things, their alerts wait, and only theirs.
func TestPKG04_T14_QuietWhileItRuns(t *testing.T) {
	b := setup(t, alr.Register)
	b.h.plan = pkgapi.Plan{Update: []pkgapi.Part{part("openssl", "3.0.1", "3.0.2")}, Free: 1 << 40,
		Users: []pkgapi.User{{Kind: "service", Name: "nginx.service"}, {Kind: "personal", Name: "nova-part-shop.service"}}}
	type window struct {
		Open    bool          `json:"open"`
		Key     string        `json:"key"`
		By      string        `json:"by"`
		Objects []core.Object `json:"objects"`
	}
	open := func() (l []window) {
		t.Helper()
		b.admin().Do("alerts.windows", struct{}{}, "", &l)
		return slices.DeleteFunc(l, func(w window) bool { return !w.Open })
	}
	want := []core.Object{{Kind: "service", ID: "nginx.service"}, {Kind: "project", ID: "p1"}}
	// The run does not end before the quiet time was seen.
	over := make(chan struct{})
	b.h.end = func(r *pkgapi.Run) {
		go func() {
			<-over
			time.Sleep(50 * time.Millisecond) // the bench writes its own record first
			x := *r
			worked(&x)
			x.Phase, x.Ended = pkgapi.Over, time.Now()
			_ = pkgapi.Save(b.Dirs, &x)
		}()
	}
	var p Preview
	b.admin().Do("packages.preview", ask("update", "openssl"), "", &p)
	var j core.JobInfo
	b.admin().Do("packages.update", wish{Plan: p.ID, Name: "openssl"}, "openssl", &j)
	var l []window
	for range 200 {
		if l = open(); len(l) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(l) != 1 || l[0].Key != "packages" || l[0].By == "" || !slices.Equal(l[0].Objects, want) {
		t.Errorf("no fitting quiet time: %+v", l)
	}
	close(over)
	if i := b.WaitJob(j.ID); i.State != "succeeded" {
		t.Fatalf("%+v", i)
	}
	if l = open(); len(l) != 0 {
		t.Errorf("it goes on: %+v", l)
	}
}

// PKG-04-T02, and the offer to go back.
func TestPKG04_T02_ServiceBroken(t *testing.T) {
	b := setup(t)
	b.h.plan = pkgapi.Plan{Update: []pkgapi.Part{part("php", "8.2", "8.3")}, Free: 1 << 40}
	b.h.end = func(r *pkgapi.Run) { worked(r); r.Result, r.Broken = pkgapi.Partly, []string{"php.service"} }
	var p Preview
	b.admin().Do("packages.preview", ask("update", "php"), "", &p)
	var j core.JobInfo
	b.admin().Do("packages.update", wish{Plan: p.ID, Name: "php"}, "php", &j)
	b.WaitJob(j.ID)
	var o Overview
	b.As("Viewer").Do("packages.overview", struct{}{}, "", &o)
	if len(o.Run.Broken) != 1 || o.Run.Broken[0].Problem.Message != "“php” did not start after the update." || !slices.Equal(o.Run.Broken[0].Back, []pkgapi.Exact{{Name: "php", Version: "8.2"}}) {
		t.Errorf("%+v", o.Run.Broken)
	}
}

func TestPKG04_T03_Unfinished(t *testing.T) {
	b := setup(t)
	b.h.look.State.Half = []string{"php"}
	var o Overview
	b.As("Viewer").Do("packages.overview", struct{}{}, "", &o)
	if o.Unfinished == nil || o.Unfinished.Code != "PKG-04-E2" {
		t.Fatalf("%+v", o)
	}
	b.h.end = worked
	var j core.JobInfo
	b.admin().Do("packages.finish", struct{}{}, "last installation", &j)
	if i := b.WaitJob(j.ID); i.State != "succeeded" || b.h.applied[0].Do != pkgapi.Finish {
		t.Errorf("%+v", i)
	}
}

func TestPKG04_T04_NoRoom(t *testing.T) {
	b := setup(t)
	b.h.plan = pkgapi.Plan{Update: []pkgapi.Part{part("php", "8.2", "8.3")}, Download: 300_000_000, Disk: 547_571_200, Free: 400_000_000}
	var p Preview
	b.admin().Do("packages.preview", ask("update", "php"), "", &p)
	if p.Problem == nil || p.Problem.Message != "The update needs 900 MB, and 400 MB are free." {
		t.Errorf("%+v", p.Problem)
	}
}

// PKG-04-T05 and T09: the run goes on while Core restarts, and is followed
// again. Its end is told once.
func TestPKG04_T05_SurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	b := in(t, dir)
	b.h.plan = pkgapi.Plan{Update: []pkgapi.Part{part("php", "8.2", "8.3")}, Free: 1 << 40}
	var p Preview
	b.admin().Do("packages.preview", ask("update", "php"), "", &p)
	var j core.JobInfo
	b.admin().Do("packages.update", wish{Plan: p.ID, Name: "php"}, "php", &j)
	b.admin().Do("packages.preview", ask("update", "php"), "", &p)
	b.admin().Refused("packages.update", wish{Plan: p.ID, Name: "php"}, "php", "PKG-BUSY") // PKG-R4
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	r, err := pkgapi.Load(b.Dirs)
	if err != nil {
		t.Fatal(err)
	}
	worked(r)
	r.Phase, r.Ended = pkgapi.Over, time.Now()
	if err := pkgapi.Save(b.Dirs, r); err != nil {
		t.Fatal(err)
	}
	b = in(t, dir)
	if i := b.WaitJob(j.ID); i.State != "succeeded" {
		t.Fatalf("%+v %+v", i, i.Error)
	}
	b.event("update.finished")
	b.m.settle(t.Context())
	b.mu.Lock()
	defer b.mu.Unlock()
	if n := len(slices.DeleteFunc(slices.Clone(b.events), func(e core.Event) bool { return e.Name != "update.finished" })); n != 1 {
		t.Errorf("told %d times", n)
	}
}

func TestPKG05_Automatic(t *testing.T) {
	b := setup(t)
	b.h.end = worked
	b.h.plan = pkgapi.Plan{Install: []pkgapi.Part{part("vim", "", "9")}, Free: 1 << 40}
	var p Preview
	b.admin().Do("packages.preview", ask("install", "vim"), "", &p)
	b.admin().Refused("packages.automatic", wish{Plan: p.ID, Name: "vim"}, "vim", "INVALID")
	b.with(func(h *stand) { h.plan.Install = []pkgapi.Part{part("unattended-upgrades", "", "9")} })
	b.admin().Do("packages.preview", ask("install", "unattended-upgrades"), "", &p)
	var j core.JobInfo
	b.admin().Do("packages.automatic", wish{Plan: p.ID, Name: p.Confirm}, p.Confirm, &j)
	if i := b.WaitJob(j.ID); i.State != "succeeded" {
		t.Errorf("%+v", i)
	}
	// The system's own runs are seen: the first look only remembers.
	auto := func(at time.Time, last []string, failed string) {
		b.with(func(h *stand) {
			st := *h.look.State
			st.Auto.LastAt, st.Auto.Last, st.Auto.Failed = at, last, failed
			h.look.State = &st
		})
	}
	c := b.System(t.Context(), "packages.refresh", "PKG-03")
	auto(time.Now().Add(-24*time.Hour), []string{"php"}, "")
	b.m.observe(c)
	auto(time.Now(), []string{"php"}, "disk")
	b.m.observe(c)
	if d := b.event("update.automatic-run"); d["result"] != "failed" || d["cause"] != "disk" {
		t.Errorf("%+v", d)
	}
	var o Overview
	b.As("Viewer").Do("packages.overview", struct{}{}, "", &o)
	if o.AutoProblem == nil || o.AutoProblem.Message != "The last automatic updates failed: the disk is full." {
		t.Errorf("%+v", o.AutoProblem)
	}
}

// PKG-05-T04 and chapter 7.5: two weeks.
func TestPKG05_T04_Overdue(t *testing.T) {
	b := setup(t)
	b.h.look.Running = &pkgapi.Running{Kernel: "6.8.0-1-generic", Installed: "6.8.0-2-generic"}
	var r Restarts
	b.As("Viewer").Do("packages.restarts", showIn{}, "", &r)
	if !r.Server || r.Since == "" {
		t.Fatalf("%+v", r)
	}
	b.event("restart.required")
	b.m.updatesAt = time.Now()
	for days, want := range map[int]int{13: 0, 15: 1} {
		b.m.now = func() time.Time { return time.Now().Add(time.Duration(days) * 24 * time.Hour) }
		if l, err := b.m.conditions(t.Context()); err != nil || len(l) != want {
			t.Errorf("%d days: %+v %v", days, l, err)
		}
	}
	b.m.now = time.Now
	b.with(func(h *stand) { h.look.Running = &pkgapi.Running{} })
	b.As("Viewer").Do("packages.restarts", showIn{}, "", &r)
	if r.Server || b.m.fact(t.Context(), factDue) != "" {
		t.Error("still due")
	}
}

func TestPKG06_Restarts(t *testing.T) {
	b := setup(t)
	s := func(kind, name string) pkgapi.Stale {
		return pkgapi.Stale{User: pkgapi.User{Kind: kind, Name: name}, Account: "robin"}
	}
	b.h.look.Running = &pkgapi.Running{Stale: []pkgapi.Stale{s("session", "session-1.scope"), s("service", "nginx.service"), s("service", "dbus.service"), s("container", "docker-x.scope"), s("service", "cron.service"), s("service", "ssh.service")}}
	var r Restarts
	b.As("Viewer").Do("packages.restarts", showIn{}, "", &r)
	by := map[string]Stale{}
	for _, x := range r.List {
		by[x.Name] = x
	}
	if r.List[0].Name != "cron.service" || by["dbus.service"].Problem.Code != "PKG-06-E1" || !by["nginx.service"].Alone || by["ssh.service"].Vital != units.SSH || by["session-1.scope"].Alone || by["session-1.scope"].Account != "robin" {
		t.Errorf("%+v", r.List)
	}
	b.As("Viewer").Do("packages.restarts", showIn{"containers"}, "", &r)
	if len(r.List) != 1 {
		t.Errorf("%+v", r.List)
	}
	b.As("Viewer").Refused("packages.restarts", showIn{"some"}, "", "INVALID")
	op := b.As("Operator")
	op.Refused("packages.renew", againIn{[]string{"dbus.service"}}, "dbus", "PKG-06-E1")
	op.Refused("packages.renew", againIn{[]string{"ssh.service"}}, "ssh", "SVC-02-E3")
	op.Refused("packages.renew", againIn{[]string{"other.service"}}, "other", "INVALID")
	op.Refused("packages.renew", againIn{}, nobody, "INVALID")
	b.As("Viewer").Refused("packages.renew", againIn{[]string{"cron.service"}}, "cron", "NO-PERMISSION")
	b.with(func(h *stand) { h.restart = "failed" })
	var j core.JobInfo
	op.Do("packages.renew", againIn{[]string{"nginx.service", "cron.service"}}, "nginx, cron", &j)
	i := b.WaitJob(j.ID)
	var d Renewed
	if err := json.Unmarshal(i.Result, &d); err != nil || i.State != "failed" || !slices.Equal(d.Failed, []string{"cron.service"}) || !slices.Equal(d.Left, []string{"nginx.service"}) {
		t.Errorf("%+v %+v", i, d)
	}
}

func TestPKG08_Sources(t *testing.T) {
	b := setup(t)
	b.h.look.Sources = []pkgapi.Source{{ID: "s0", Name: "Ubuntu", On: true, Own: true}, {ID: "s1", Name: "Example", On: true, Names: []string{"nodejs"}, Warnings: []string{"key-expired"}}}
	var l Sources
	b.As("Viewer").Do("packages.sources", struct{}{}, "", &l)
	if l.Unsafe != 1 || l.List[1].Problem.Message != "The key of “Example” has expired." || l.List[1].Others[0].Newer != "runtimes" {
		t.Errorf("%+v", l)
	}
	in := addIn{Name: "Vendor", Address: "https://apt.example.com", Suites: []string{"stable"}, Parts: []string{"main"}, Key: "k", Print: "AB"}
	b.admin().Do("packages.source-add", in, "Vendor", nil)
	if b.source(0).Everything {
		t.Error("a source may only replace its own packages from the start")
	}
	if d := b.event("package.source-added"); d["limited"] != true || d["key"] != "AB" {
		t.Errorf("%+v", d)
	}
	in.Replace = "some"
	b.admin().Refused("packages.source-add", in, "Vendor", "INVALID")
	b.admin().Refused("packages.source-remove", sourceIn{"s1", "Other"}, "Other", "INVALID")
	b.admin().Do("packages.source-remove", sourceIn{"s1", "Example"}, "Example", nil)
	b.admin().Do("packages.source-restore", sourceIn{"s1", "Example"}, "Example", nil)
	if b.source(1).Back != "s1" {
		t.Errorf("%+v", b.source(1))
	}
	b.As("Viewer").Refused("packages.read-key", keyIn{"no key"}, "", "PKG-KEY")
	in.Replace, b.h.refuse = "", fault.Spec("PKG-08-E2")
	b.admin().Refused("packages.source-add", in, "Vendor", "PKG-08-E2")
}

// T07 of PKG-01, 02, 05 and 08, T08 of PKG-04, T06 of PKG-03 and 06.
func TestRights(t *testing.T) {
	b := setup(t)
	w := wish{Plan: "x", Name: "x"}
	for action, in := range map[string]any{"packages.install": w, "packages.update": w, "packages.remove": w, "packages.automatic": w, "packages.finish": struct{}{}, "packages.source-add": addIn{Name: "x"}, "packages.source-remove": sourceIn{"x", "x"}} {
		b.As("Developer").Confirmed().Refused(action, in, "x", "NO-PERMISSION")
	}
	for _, a := range []string{"packages.overview", "packages.updates", "packages.restarts", "packages.installed", "packages.sources", "packages.history"} {
		b.As("Guest").Refused(a, struct{}{}, "", "NO-PERMISSION")
	}
}
