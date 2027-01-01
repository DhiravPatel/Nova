package ctr

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/guard"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/prm"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
)

// maker is the part of the Engine Broker that makes and removes containers,
// on top of sim. Whether its words are right is tested in internal/broker.
type maker struct {
	*sim
	mu      sync.Mutex
	plans   map[string]api.Plan
	seen    []api.MakeIn
	dries   []api.ReplaceIn
	find    []guard.Finding
	verdict string
	crit    bool
	holds   api.HoldsOut
	sick    bool // new containers end at once
	n       int
	removed []api.RemoveIn
	shells  []api.ShellIn
	open    chan struct{}
	image   api.ImageFacts
}

func (s *maker) mark(id string, p api.Plan) *api.Container {
	x := &api.Container{Engine: api.Docker, ID: id, Name: p.Name, Image: p.Image, Status: "running", StartedAt: core.Now(), CreatedAt: core.Now(), LogDriver: "json-file", StopTimeout: 10, Ports: []api.Port{}, Findings: s.find, Mark: "m1", MemoryLimit: p.Memory, CPULimit: p.CPUs}
	if s.sick {
		x.Status, x.ExitCode, x.Restarts = "restarting", 1, 2
	}
	s.sim.mu.Lock()
	defer s.sim.mu.Unlock()
	s.rows[id] = x
	s.plans[id] = p
	return x
}

func (s *maker) next() string { s.n++; return fmt.Sprintf("%064x", 0xabc000+s.n) }

func (s *maker) rename(id, name, status string) bool {
	s.sim.mu.Lock()
	defer s.sim.mu.Unlock()
	x := s.rows[id]
	if x == nil {
		return false
	}
	x.Name = name
	if status != "" {
		x.Status = status
	}
	return true
}

func (s *maker) register(r *ops.Registry) {
	ops.Handle(r, api.OpDescribe, func(*ops.Call, api.DescribeIn) (api.ImageFacts, error) { return s.image, nil })
	ops.Stream(r, api.OpFetch, func(_ *ops.Call, in api.DescribeIn, st *rpc.Stream) error {
		if strings.Contains(in.Image, "missing") {
			return fault.New(404, "CTR-IMAGE-ABSENT", "This image does not exist.", "Look at its name.")
		}
		_ = st.Send(api.FetchStep{Done: 1, Total: 2})
		return st.Send(api.FetchStep{Image: &s.image})
	})
	judge := func(p api.Plan) (out api.MakeOut) {
		out = api.MakeOut{Findings: s.find, Mark: "m1", Verdict: s.verdict, Critical: s.crit, Lost: []string{}, Volumes: []string{}, Image: "sha256:1"}
		if out.Findings == nil {
			out.Findings = []guard.Finding{}
		}
		out.Lost = append(out.Lost, unconnected(s.image.Folders, p.Mounts)...)
		return out
	}
	ops.Handle(r, api.OpMake, func(_ *ops.Call, in api.MakeIn) (api.MakeOut, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.seen = append(s.seen, in)
		out := judge(in.Plan)
		s.sim.mu.Lock()
		for _, x := range s.rows {
			out.NameTaken = out.NameTaken || x.Name == in.Plan.Name
		}
		s.sim.mu.Unlock()
		if in.Dry {
			return out, nil
		}
		x := s.mark(s.next(), in.Plan)
		out.Ref = api.Ref{Engine: x.Engine, ID: x.ID, Name: x.Name}
		return out, nil
	})
	ops.Handle(r, api.OpPlan, func(_ *ops.Call, in api.PlanIn) (api.PlanOut, error) {
		s.sim.mu.Lock()
		defer s.sim.mu.Unlock()
		return api.PlanOut{Plan: s.plans[in.ID], Image: s.image, Sharing: []string{}}, nil
	})
	ops.Handle(r, api.OpReplace, func(_ *ops.Call, in api.ReplaceIn) (out api.ReplaceOut, _ error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		out = api.ReplaceOut{MakeOut: judge(in.Plan), Diffs: []api.Diff{}, Running: true, Policy: api.Restart{Name: "always"}, OldMark: "m0"}
		s.sim.mu.Lock()
		old := s.plans[in.ID]
		s.sim.mu.Unlock()
		if old.Memory != in.Plan.Memory {
			out.Diffs = append(out.Diffs, api.Diff{Field: "memory", Before: fmt.Sprint(old.Memory), After: fmt.Sprint(in.Plan.Memory)})
		}
		if old.Check.Kind != in.Plan.Check.Kind {
			out.Diffs = append(out.Diffs, api.Diff{Field: "check", Before: old.Check.Kind, After: in.Plan.Check.Kind})
		}
		if in.Dry {
			s.dries = append(s.dries, in)
			return out, nil
		}
		name := in.Name + api.KeptEnd + in.ID[:12]
		s.rename(in.ID, name, "exited")
		x := s.mark(s.next(), in.Plan)
		out.Ref, out.Old = api.Ref{Engine: x.Engine, ID: x.ID, Name: in.Name}, api.Ref{Engine: in.Engine, ID: in.ID, Name: name}
		return out, nil
	})
	ops.Handle(r, api.OpSwap, func(_ *ops.Call, in api.SwapIn) (out api.SwapOut, _ error) {
		out.Log = []string{"cannot start"}
		if in.Drop {
			s.sim.mu.Lock()
			delete(s.rows, in.Now.ID)
			s.sim.mu.Unlock()
		} else {
			out.Kept = &api.Ref{Engine: in.Now.Engine, ID: in.Now.ID, Name: in.Name + api.KeptEnd + in.Now.ID[:12]}
			s.rename(in.Now.ID, out.Kept.Name, "exited")
		}
		s.rename(in.Old.ID, in.Name, "running")
		out.Ref = api.Ref{Engine: in.Old.Engine, ID: in.Old.ID, Name: in.Name}
		return out, nil
	})
	ops.Handle(r, api.OpLimits, func(_ *ops.Call, in api.LimitsIn) (out api.LimitsOut, _ error) {
		s.sim.mu.Lock()
		defer s.sim.mu.Unlock()
		x := s.rows[in.ID]
		out.Before = api.Limits{Memory: x.MemoryLimit, CPUs: x.CPULimit}
		if in.Memory != nil {
			x.MemoryLimit = *in.Memory
		}
		if in.CPUs != nil {
			x.CPULimit = *in.CPUs
		}
		out.After = api.Limits{Memory: x.MemoryLimit, CPUs: x.CPULimit}
		return out, nil
	})
	ops.Handle(r, api.OpHolds, func(*ops.Call, api.Ref) (api.HoldsOut, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		h := s.holds
		for _, l := range []*[]string{&h.Some, &h.Sharing} {
			if *l == nil {
				*l = []string{}
			}
		}
		h.Volumes = append([]api.Held{}, h.Volumes...)
		return h, nil
	})
	ops.Handle(r, api.OpRemove, func(_ *ops.Call, in api.RemoveIn) (out api.RemoveOut, err error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.removed = append(s.removed, in)
		s.sim.mu.Lock()
		defer s.sim.mu.Unlock()
		if s.rows[in.ID] == nil {
			return out, fault.Spec("CTR-06-E1")
		}
		delete(s.rows, in.ID)
		out = api.RemoveOut{Plan: s.plans[in.ID], Removed: append([]string{}, in.Volumes...), Kept: []string{}}
		for _, v := range s.holds.Volumes {
			if !slices.Contains(in.Volumes, v.Name) {
				out.Kept = append(out.Kept, v.Name)
			}
		}
		s.tell(in.ID, "destroy")
		return out, nil
	})
	ops.Stream(r, api.OpTry, func(_ *ops.Call, in api.TryIn, st *rpc.Stream) error {
		for i := range in.Times {
			_ = st.Send(api.TryStep{N: i + 1, Good: true, TookMs: 5})
		}
		return st.Send(api.TryStep{Over: true, Good: true})
	})
	ops.Stream(r, api.OpShell, func(c *ops.Call, in api.ShellIn, st *rpc.Stream) error {
		s.mu.Lock()
		s.shells = append(s.shells, in)
		s.mu.Unlock()
		_ = st.Send(api.ShellInfo{ID: "x", State: "running"})
		select {
		case <-s.open:
		case <-c.Done():
		}
		return nil
	})
}

func making(t *testing.T) (*coretest.Kit, *Module, *maker) {
	t.Helper()
	k, m, s := setup(t)
	x := &maker{sim: s, plans: map[string]api.Plan{}, open: make(chan struct{})}
	x.image = api.ImageFacts{Name: "docker.io/library/redis:7", Present: true, Ports: []api.PlanPort{}, Folders: []string{}, Variables: []api.PlanVariable{}, Users: []string{}, Command: []string{}, Entrypoint: []string{}, Digest: "redis@sha256:abc"}
	x.register(k.Broker)
	connect(k, "full")
	return k, m, x
}

func wish(name string) api.Plan {
	return api.Plan{Name: name, Image: "redis:7", Variables: []api.PlanVariable{}, Ports: []api.PlanPort{}, Mounts: []api.PlanMount{}, Networks: []string{}, Memory: 256 * mib, Restart: api.RestartStopped, Check: api.PlanCheck{Kind: api.CheckImage}}
}

func start(k *coretest.Kit, who coretest.Caller, action string, in any, name string) core.JobInfo {
	k.T.Helper()
	var j core.JobInfo
	who.Do(action, in, name, &j)
	return k.WaitJob(j.ID)
}

func good(t *testing.T, j core.JobInfo) {
	t.Helper()
	if j.State != "succeeded" {
		t.Fatalf("%s: %+v", j.State, j.Error)
	}
}

func bad(t *testing.T, j core.JobInfo, code string) *fault.Fault {
	t.Helper()
	if j.State != "failed" || j.Error == nil || j.Error.Code != code {
		t.Fatalf("%s %+v instead of %s", j.State, j.Error, code)
	}
	return j.Error
}

func (s *maker) put(c, name string, p api.Plan) api.Ref {
	p.Name = name
	s.mark(id(c), p)
	return ref(c, name)
}

func audit(k *coretest.Kit, action, phase string) string {
	k.T.Helper()
	l, err := k.Audit.Query(context.Background(), `WHERE action=? AND phase=?`, action, phase)
	if err != nil {
		k.T.Fatal(err)
	}
	b, _ := json.Marshal(l)
	return string(b)
}

func TestCTR05_T01_Create(t *testing.T) {
	k, m, s := making(t)
	in := CreateIn{Engine: api.Docker, Plan: wish("cache")}
	in.Plan.Variables = []api.PlanVariable{{Name: "TOKEN", Value: k.Plant("token"), Secret: true}}
	k.As("Viewer").Refused("containers.create", in, "cache", "NO-PERMISSION")
	k.As("Owner").Refused("containers.create", in, "cache", "IDENTITY")
	o := k.As("Owner").Confirmed()
	o.Refused("containers.create", in, "other", "CONFIRM")
	good(t, start(k, o, "containers.create", in, "cache"))
	w := s.seen[len(s.seen)-1]
	if w.Dry || !w.Who.Admin || w.Plan.LogMB != 10 || w.Plan.Variables[0].Value == "" {
		t.Errorf("%+v", w)
	}
	if a := audit(k, "containers.create", "done"); !strings.Contains(a, "redis@sha256:abc") || !strings.Contains(a, "TOKEN") {
		t.Error(a)
	}
	if len(m.health) != 0 {
		t.Error("an administrator gets no limit that was not asked for")
	}
	// E3 with a free name.
	o = k.As("Owner").Confirmed()
	if f := o.Refused("containers.create", in, "cache", "CTR-05-E3"); f.Data["free"] != "cache-2" {
		t.Errorf("%+v", f.Data)
	}
	// A place with data that nobody connected.
	s.image.Folders = []string{"/data"}
	in.Plan.Name = "cache2"
	if f := o.Refused("containers.create", in, "cache2", "CTR-05-E2"); fmt.Sprint(f.Data["folders"]) != "[/data]" {
		t.Errorf("%+v", f.Data)
	}
	in.Plan.Mounts = []api.PlanMount{{Kind: "volume", Source: "cache2-data", Target: "/data"}}
	in.Plan.Image = "missing:1"
	bad(t, start(k, k.As("Owner").Confirmed(), "containers.create", in, "cache2"), "CTR-IMAGE-ABSENT")
	in.Plan.Image = "redis:7"
	s.sick = true
	if f := bad(t, start(k, k.As("Owner").Confirmed(), "containers.create", in, "cache2"), "CTR-04-E2"); f.Data["container"] == nil {
		t.Errorf("%+v", f.Data)
	}
	k.NoLeaks()
}

func TestCTR05_T02_GuardAndPlaces(t *testing.T) {
	k, _, s := making(t)
	in := CreateIn{Engine: api.Docker, Plan: wish("root")}
	// Without a project only the right over the whole server helps.
	dev := k.Person(core.Person{ID: "dev", Name: "Dev", Grants: []core.Grant{{ID: "g", Role: "Developer", Scope: core.Scope{Kind: core.ScopeProject, ID: "p1"}}}}).Confirmed()
	if _, err := dev.Try("containers.create", in, "root"); err == nil {
		t.Error("a container without a project")
	}
	in.Project = "p2"
	if _, err := dev.Try("containers.create", in, "root"); err == nil {
		t.Error("a container in a foreign project")
	}
	in.Project = ""
	s.find = []guard.Finding{{Rule: "privileged", Setting: "privileged", Others: guard.Refused, Admins: guard.Asks}}
	s.verdict, s.crit = "asks", true
	if f := k.As("Owner").Confirmed().Refused("containers.create", in, "root", "CTR-GUARD-ASKS"); f.Data["critical"] != true {
		t.Errorf("%+v", f.Data)
	}
	s.verdict = "refused"
	if f := k.As("Developer").Confirmed().Refused("containers.create", in, "root", "CTR-05-E1"); f.Data["findings"] == nil {
		t.Errorf("%+v", f.Data)
	}
	// With a reason it is made, and the exception is written down.
	s.verdict, in.Reason = "", "It watches the hardware"
	good(t, start(k, k.As("Owner").Confirmed(), "containers.create", in, "root"))
	if w := s.seen[len(s.seen)-1]; !w.Who.Reason || !w.Who.Critical {
		t.Errorf("%+v", w.Who)
	}
	var g guardOut
	k.As("Owner").Do("containers.guard", struct{}{}, "", &g)
	if b, _ := json.Marshal(g); !strings.Contains(string(b), "It watches the hardware") {
		t.Errorf("%s", b)
	}
	// A secret of no project.
	in = CreateIn{Engine: api.Docker, Plan: wish("x")}
	in.Plan.Variables = []api.PlanVariable{{Name: "A", From: "B"}}
	s.find = nil
	if _, err := k.As("Owner").Confirmed().Try("containers.create", in, "x"); err == nil {
		t.Error("a secret without a project")
	}
}

// What is different tells how a container is set up, so the form answers only
// about containers that the person may change.
func TestCTR05_JudgeOnlyWhatIsSeen(t *testing.T) {
	k, _, _ := making(t)
	made := start(k, k.As("Owner").Confirmed(), "containers.create", CreateIn{Engine: api.Docker, Plan: wish("private")}, "private")
	good(t, made)
	var ref createOut
	if b, _ := json.Marshal(made.Result); json.Unmarshal(b, &ref) != nil || ref.ID == "" {
		t.Fatalf("%+v", made)
	}
	k.Reaches(prm.Reach())
	in := JudgeIn{CreateIn: CreateIn{Engine: api.Docker, Plan: wish("private")}, ID: ref.ID}
	k.As("Owner").Do("containers.judge", in, "", nil)
	dev := k.Person(core.Person{ID: "dev", Name: "Dev", Grants: []core.Grant{{ID: "g", Role: "Developer", Scope: core.Scope{Kind: core.ScopeProject, ID: "p1"}}}})
	in.Project = "p1" // the own project opens the action, not the container
	dev.Refused("containers.judge", in, "", "NOT-FOUND")
	in.Plan.Name = "guessed" // another name must not tell the right one
	dev.Refused("containers.judge", in, "", "NOT-FOUND")
	in.ID = strings.Repeat("0", 64)
	dev.Refused("containers.judge", in, "", "NOT-FOUND")
}

func TestCTR05_T03_RestartsOfOthersAreLimited(t *testing.T) {
	k, m, _ := making(t)
	good(t, start(k, k.As("Developer").Confirmed(), "containers.create", CreateIn{Engine: api.Docker, Plan: wish("web")}, "web"))
	if x := m.health["docker/web"]; x.Do != doLimited || x.Times != 5 {
		t.Errorf("%+v", m.health)
	}
	var out Judged
	k.As("Developer").Do("containers.judge", JudgeIn{CreateIn: CreateIn{Engine: api.Docker, Plan: wish("web")}}, "", &out)
	if !out.Taken || out.Free != "web-2" || !strings.Contains(out.Compose, `image: "redis:7"`) || out.Findings == nil || out.Diffs == nil {
		t.Errorf("%+v", out)
	}
}

func TestCTR10_T01_ChangeKeepAndBack(t *testing.T) {
	k, m, s := making(t)
	r := s.put("a", "web", wish("web"))
	in := ChangeIn{Ref: r, Plan: wish("web")}
	k.As("Viewer").Refused("containers.change", in, "web", "NO-PERMISSION")
	o := k.As("Owner")
	o.Refused("containers.change", in, "web", "CTR-NOTHING-NEW")
	in.Plan.Memory = 512 * mib
	o.Refused("containers.change", in, "", "CONFIRM")
	// E2: files inside.
	s.holds = api.HoldsOut{Files: 3, Some: []string{"/srv/a", "/srv/b", "/opt/c"}}
	if f := o.Refused("containers.change", in, "web", "CTR-10-E2"); f.Message != "3 files changed inside would be lost." {
		t.Error(f.Message)
	}
	in.Plan.Mounts = []api.PlanMount{{Kind: "volume", Source: "v", Target: "/srv", Fill: true}}
	o.Refused("containers.change", in, "web", "CTR-10-E2")
	s.holds = api.HoldsOut{}
	good(t, start(k, o, "containers.change", in, "web"))
	var kept []KeptView
	o.Do("containers.kept", struct{}{}, "", &kept)
	if len(kept) != 1 || kept[0].Old.ID != r.ID || kept[0].Diffs[0].Field != "memory" || kept[0].Trying {
		t.Fatalf("%+v", kept)
	}
	if d := time.Until(core.ParseTime(kept[0].Until)); d < 23*time.Hour || d > 25*time.Hour {
		t.Error(d)
	}
	// Kept ones do not count as running containers and cannot be used.
	if _, err := o.Try("containers.start", ActIn{Targets: []api.Ref{kept[0].Old}}, ""); err == nil {
		t.Error("a kept container was started beside its successor")
	}
	now := kept[0].Container
	good(t, start(k, o, "containers.change.back", backIn{now}, "web"))
	o.Do("containers.kept", struct{}{}, "", &kept)
	if len(kept) != 1 || kept[0].Container.ID != r.ID || kept[0].Old.ID != now.ID || kept[0].Diffs[0].After != fmt.Sprint(256*mib) {
		t.Fatalf("%+v", kept)
	}
	// Its time is over.
	if _, err := m.k.Records.Exec(t.Context(), `UPDATE ctr_kept SET until='2000-01-01T00:00:00Z'`); err != nil {
		t.Fatal(err)
	}
	m.sweep(t.Context())
	o.Do("containers.kept", struct{}{}, "", &kept)
	if len(kept) != 0 || len(s.removed) != 1 || s.removed[0].ID != now.ID || len(s.removed[0].Volumes) != 0 {
		t.Errorf("%+v %+v", kept, s.removed)
	}
}

func TestCTR10_T02_SickOneGoesBack(t *testing.T) {
	k, _, s := making(t)
	r := s.put("a", "web", wish("web"))
	in := ChangeIn{Ref: r, Plan: wish("web")}
	in.Plan.Memory = 512 * mib
	s.sick = true
	f := bad(t, start(k, k.As("Owner"), "containers.change", in, "web"), "CTR-10-E1")
	if fmt.Sprint(f.Data["log"]) != "[cannot start]" || f.Data["oldLog"] == nil {
		t.Errorf("%+v", f.Data)
	}
	s.sim.mu.Lock()
	if x := s.rows[r.ID]; x.Name != "web" || x.Status != "running" || len(s.rows) != 1 {
		t.Errorf("%+v", s.rows)
	}
	s.sim.mu.Unlock()
	// Leaving the new one is possible.
	in.IfFails = goNowhere
	bad(t, start(k, k.As("Owner"), "containers.change", in, "web"), "CTR-04-E2")
	var kept []KeptView
	k.As("Owner").Do("containers.kept", struct{}{}, "", &kept)
	if len(kept) != 1 || kept[0].Trying {
		t.Errorf("%+v", kept)
	}
}

// A loss of power between the exchange and its end.
func TestCTR10_T03_GoesOnAfterRestart(t *testing.T) {
	k, m, s := making(t)
	old := s.put("a", "web"+api.KeptEnd+strings.Repeat("a", 12), wish("web"))
	s.sick = true
	now := s.put("b", "web", wish("web"))
	tr := trial{id: "t1", engine: api.Docker, name: "web", now: now.ID, old: old, mark: "m0", runs: true, diffs: []api.Diff{}, person: "One"}
	if err := m.putTrial(t.Context(), &tr); err != nil {
		t.Fatal(err)
	}
	m.resumeTrials(t.Context())
	s.sim.mu.Lock()
	defer s.sim.mu.Unlock()
	if x := s.rows[old.ID]; x.Name != "web" || x.Status != "running" || s.rows[now.ID] != nil {
		t.Errorf("%+v", s.rows)
	}
	if l, err := m.trials(t.Context(), ``); err != nil || len(l) != 0 {
		t.Error(l, err)
	}
	_ = k
}

func TestCTR10_T04_WhatIsDecidedElsewhere(t *testing.T) {
	k, _, s := making(t)
	r := s.put("a", "shop-web", wish("shop-web"))
	in := ChangeIn{Ref: r, Plan: wish("shop-web")}
	in.Plan.Memory = 1 << 30
	set := func(fn func(x *api.Container)) {
		s.sim.mu.Lock()
		fn(s.rows[r.ID])
		s.tell(r.ID, "update")
		s.sim.mu.Unlock()
	}
	w := watch(t, k)
	set(func(x *api.Container) { x.Project, x.Service, x.Folder = "shop", "web", "/srv/shop" })
	w.until("stack", func() bool { return w.rows["shop-web"].Service == "web" })
	if f := k.As("Owner").Refused("containers.change", in, "shop-web", "CTR-IN-STACK"); f.Data["stack"] == nil {
		t.Errorf("%+v", f.Data)
	}
	set(func(x *api.Container) { x.Project, x.Service, x.Tool = "", "", "Coolify" })
	w.until("tool", func() bool { return w.rows["shop-web"].Tool != "" })
	k.As("Owner").Refused("containers.change", in, "shop-web", "CTR-OTHER-TOOL")
	k.As("Owner").Confirmed().Refused("containers.remove", RemoveIn{Targets: []api.Ref{r}, Stop: true}, "shop-web", "CTR-OTHER-TOOL")
}

func TestCTR10_T05_NoRightsThroughAChange(t *testing.T) {
	k, _, s := making(t)
	r := s.put("a", "web", wish("web"))
	in := ChangeIn{Ref: r, Plan: wish("web"), Reason: "because I want it"}
	in.Plan.Privileged, in.Plan.Memory = true, 1<<30
	s.find = []guard.Finding{{Rule: "privileged", Others: guard.Refused, Admins: guard.Asks}}
	s.verdict, s.crit = "asks", true
	k.As("Owner").Refused("containers.change", in, "web", "CTR-GUARD-CRITICAL")
	if w := s.dries[len(s.dries)-1].Who; w.Critical {
		t.Error("a change was passed on as if the identity had been checked")
	}
}

func TestCTR09_T01_Limits(t *testing.T) {
	k, m, s := making(t)
	r := s.put("a", "db", wish("db"))
	m.use = func() map[string]Need { return map[string]Need{r.ID: {CPU: 50, Memory: 420 * mib}} }
	o := k.As("Owner")
	low, high, cpus := int64(256*mib), int64(1<<30), 1.5
	k.As("Viewer").Refused("containers.limits", LimitsIn{Ref: r, Memory: &high}, "db", "NO-PERMISSION")
	f := o.Refused("containers.limits", LimitsIn{Ref: r, Memory: &low}, "db", "CTR-09-E1")
	if f.Message != "It uses 420 MB now. A limit of 256 MB would stop it." || fmt.Sprint(f.Data["suggest"]) != fmt.Sprint(640*mib) {
		t.Errorf("%+v", f)
	}
	o.Refused("containers.limits", LimitsIn{Ref: r}, "db", "INVALID")
	var out api.LimitsOut
	o.Do("containers.limits", LimitsIn{Ref: r, Memory: &high, CPUs: &cpus}, "db", &out)
	if out.Before.Memory != 256*mib || out.After.CPUs != 1.5 {
		t.Errorf("%+v", out)
	}
	for range 3 {
		m.measure(t.Context())
	}
	at := time.Now().Truncate(bucket)
	for i := range 8 {
		if _, err := k.Volatile.Exec(t.Context(), `INSERT INTO ctr_need VALUES (?,?,20,80,?)`, r.ID, at.Add(-time.Duration(i+1)*bucket).Unix(), 300*mib); err != nil {
			t.Fatal(err)
		}
	}
	var n NeedsOut
	o.Do("containers.needs", r, "", &n)
	if len(n.Points) != 9 || n.PeakMemory != 420*mib || n.SuggestMemory != 640*mib || n.PeakCPU != 0.8 || n.SuggestCPUs != 1.25 || n.Before == nil || n.Before.Memory != 256*mib || n.Now == nil {
		t.Errorf("%+v", n)
	}
	o.Refused("containers.limits.back", backIn{r}, "db", "CTR-09-E1") // it needs more by now
	m.use = func() map[string]Need { return nil }
	o.Do("containers.limits.back", backIn{r}, "db", &out)
	if out.After.Memory != 256*mib {
		t.Errorf("%+v", out)
	}
	o.Refused("containers.limits.back", backIn{r}, "db", "CTR-NO-WAY-BACK")
	if a := audit(k, "containers.limits", "done"); !strings.Contains(a, "before") || !strings.Contains(a, "1073741824") {
		t.Error(a)
	}
}

func TestCTR09_Suggestions(t *testing.T) {
	for _, x := range [][2]int64{{0, 0}, {1 * mib, 32 * mib}, {100 * mib, 160 * mib}, {420 * mib, 640 * mib}, {2000 * mib, 3072 * mib}, {4000 * mib, 6144 * mib}} {
		if n := suggestMemory(x[0]); n != x[1] {
			t.Errorf("%d MB: %d MB", x[0]/mib, n/mib)
		}
	}
	if suggestCPUs(0.01) != 0.25 || suggestCPUs(1) != 1.5 {
		t.Error(suggestCPUs(1))
	}
	if !startsOnce("docker.io/library/postgres:16") || startsOnce("redis:7") {
		t.Error("programs that size themselves")
	}
}

func TestCTR11_T01_Remove(t *testing.T) {
	k, _, s := making(t)
	p := wish("web")
	r, r2 := s.put("a", "web", p), s.put("b", "proxy", wish("proxy"))
	s.holds = api.HoldsOut{Inside: 1_200_000_000, Files: 7, Some: []string{"/x"}, Volumes: []api.Held{{Name: "web-data", Target: "/data", Size: 5, Users: []string{"proxy"}}, {Name: "cache", Target: "/c", Size: -1, Users: []string{}}}}
	o := k.As("Owner").Confirmed()
	in := RemoveIn{Targets: []api.Ref{r}}
	k.As("Developer").Confirmed().Refused("containers.remove", RemoveIn{}, "0 containers", "INVALID")
	o.Refused("containers.remove", in, "web", "CTR-RUNS")
	in.Stop = true
	if f := o.Refused("containers.remove", in, "web", "CTR-11-E1"); f.Message != "This container holds 1.2 GB that exist nowhere else." {
		t.Error(f.Message)
	}
	in.Lose, in.Volumes = true, []string{"somebody-elses"}
	o.Refused("containers.remove", in, "web", "INVALID")
	s.holds.Sharing = []string{"proxy"}
	in.Volumes = []string{"cache"}
	if f := o.Refused("containers.remove", in, "web", "CTR-11-E2"); f.Message != `"proxy" shares the network of this container.` {
		t.Error(f.Message)
	}
	s.holds.Sharing = nil
	var h HoldsOut
	o.Do("containers.holds", r, "", &h)
	if len(h.Volumes) != 2 || h.Volumes[0].Users[0] != "proxy" || h.Addresses == nil {
		t.Errorf("%+v", h)
	}
	good(t, start(k, o, "containers.remove", in, "web"))
	if x := s.removed[0]; !slices.Equal(x.Volumes, []string{"cache"}) || !x.Stop {
		t.Errorf("%+v", x)
	}
	var l []RemovedView
	o.Do("containers.removed", struct{}{}, "", &l)
	if len(l) != 1 || l[0].Name != "web" || l[0].Plan.Image != "redis:7" || !slices.Equal(l[0].Kept, []string{"web-data"}) || !slices.Equal(l[0].Removed, []string{"cache"}) {
		t.Errorf("%+v", l)
	}
	_ = r2
}

func TestCTR11_T02_ManyAndTheirVolume(t *testing.T) {
	k, _, s := making(t)
	a, b := s.put("a", "one", wish("one")), s.put("b", "two", wish("two"))
	s.holds = api.HoldsOut{Volumes: []api.Held{{Name: "shared", Users: []string{"one", "two"}}}}
	good(t, start(k, k.As("Owner").Confirmed(), "containers.remove", RemoveIn{Targets: []api.Ref{a, b}, Stop: true, Volumes: []string{"shared"}}, "2 containers"))
	if len(s.removed) != 2 || len(s.removed[0].Volumes) != 0 || !slices.Equal(s.removed[1].Volumes, []string{"shared"}) {
		t.Errorf("the last one takes it along: %+v", s.removed)
	}
}

func TestCTR08_T01_Shell(t *testing.T) {
	k, _, s := making(t)
	r := s.put("a", "web", wish("web"))
	in := ShellIn{Ref: r}
	k.As("Viewer").Refused("containers.shell.open", in, "web", "NO-PERMISSION")
	k.As("Owner").Refused("containers.shell.open", in, "web", "IDENTITY")
	o := k.As("Owner").Confirmed()
	o.Confirmed().Refused("containers.shell.open", ShellIn{Ref: r, User: "postgres"}, "web", "INVALID")
	o.Confirmed().Refused("containers.shell.open", ShellIn{Ref: r, Helper: true}, "web", "CTR-SHELL-REASON")
	dev := k.As("Developer").Confirmed()
	if _, err := dev.Try("containers.shell.open", ShellIn{Ref: r, Helper: true, Reason: "to look at it"}, "web"); err == nil {
		t.Error("a helper container without administrator rights")
	}
	var d shellDoor
	o.Confirmed().Do("containers.shell.open", in, "web", &d)
	through := ShellStream{ID: d.Door, Cols: 80, Rows: 24}
	// The door belongs to one session and opens once.
	if _, err := k.As("Administrator").Stream("containers.shell", through).Result(); err == nil {
		t.Error("another session went through the door")
	}
	o.Confirmed().Do("containers.shell.open", ShellIn{Ref: r, User: "root"}, "web", &d)
	through.ID = d.Door
	c := o.Stream("containers.shell", through)
	if f, err := c.Recv(); err != nil || !strings.Contains(string(f.Message), "running") {
		t.Fatal(err)
	}
	if !s.shells[0].Root || s.shells[0].Cols != 80 {
		t.Errorf("%+v", s.shells)
	}
	if _, err := o.Stream("containers.shell", through).Result(); err == nil {
		t.Error("the door opened twice")
	}
	close(s.open)
	if _, err := c.Result(); err != nil {
		t.Error(err)
	}
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if a := audit(k, "containers.shell", "done"); strings.Contains(a, `"seconds"`) && strings.Contains(a, `"root"`) {
			break
		} else if time.Now().After(end) {
			t.Fatal("no record of the end: " + a)
		}
	}
	s.sim.mu.Lock()
	s.rows[r.ID].Status = "exited"
	s.tell(r.ID, "die")
	s.sim.mu.Unlock()
	w := watch(t, k)
	w.until("end", func() bool { return w.rows["web"].Status == "exited" })
	o.Confirmed().Refused("containers.shell.open", in, "web", "CTR-NOT-RUNNING")
}

func TestCTR25_T01_RuleAndCheck(t *testing.T) {
	k, m, s := making(t)
	r := s.put("a", "web", wish("web"))
	o := k.As("Owner")
	check := api.PlanCheck{Kind: api.CheckPort, Port: 6379, EverySec: 30, TimeoutSec: 30, Failures: 3}
	in := HealthIn{Ref: r, Check: &check, Rule: Rule{Do: doLimited, Times: 2, Minutes: 10}}
	k.As("Viewer").Refused("containers.health.set", in, "web", "NO-PERMISSION")
	o.Refused("containers.health.set", HealthIn{Ref: r, Rule: Rule{Do: "explode"}}, "web", "INVALID")
	o.Refused("containers.health.set", HealthIn{Ref: r, Rule: Rule{Do: doLimited}}, "web", "INVALID")
	k.As("Developer").Refused("containers.health.set", HealthIn{Ref: r, Rule: Rule{Do: doRestart}}, "web", "INVALID")
	var set healthSet
	o.Do("containers.health.set", in, "web", &set)
	if set.Job != nil || set.Rule.Pending == nil {
		t.Errorf("%+v", set)
	}
	var h HealthOut
	o.Do("containers.health", r, "", &h)
	if h.Rule.Pending == nil || h.Rule.Times != 2 || h.Check.Kind != api.CheckImage {
		t.Errorf("%+v", h)
	}
	// Unhealthy: twice started again, then stopped.
	w := watch(t, k)
	w.until("row", func() bool { return w.rows["web"].ID == r.ID })
	sick := func() {
		s.change(r.ID, "health_status", func(x *api.Container) { x.Health = "unhealthy" })
		w.state("web", Unhealthy)
	}
	well := func() {
		s.change(r.ID, "health_status", func(x *api.Container) { x.Health = "healthy" })
		w.state("web", Healthy)
	}
	wait := func(want ...string) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); !slices.Equal(s.done(), want); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("%q instead of %q", s.done(), want)
			}
		}
	}
	quiet := func() { // the last restart was long ago
		m.mu.Lock()
		for i := range m.again["docker/web"] {
			m.again["docker/web"][i] = m.again["docker/web"][i].Add(-2 * time.Minute)
		}
		m.mu.Unlock()
	}
	sick()
	wait("restart web")
	well()
	quiet()
	sick()
	wait("restart web", "restart web")
	well()
	quiet()
	sick()
	wait("restart web", "restart web", "stop web")
	// The next change brings the check, and nothing waits any more.
	change := ChangeIn{Ref: r, Plan: wish("web")}
	change.Plan.Check = check
	good(t, start(k, o, "containers.change", change, "web"))
	if x := m.health["docker/web"]; x.Pending != nil || x.Times != 2 {
		t.Errorf("%+v", x)
	}
	// Ten runs of a check.
	var steps int
	c := o.Stream("containers.health.try", TryIn{Ref: currentRef(s, "web"), Check: check})
	for {
		if _, err := c.Recv(); err != nil {
			break
		}
		steps++
	}
	if steps != 11 {
		t.Error(steps)
	}
}

func currentRef(s *maker, name string) api.Ref {
	s.sim.mu.Lock()
	defer s.sim.mu.Unlock()
	for x := range maps.Values(s.rows) {
		if x.Name == name {
			return api.Ref{Engine: x.Engine, ID: x.ID, Name: name}
		}
	}
	return api.Ref{}
}
