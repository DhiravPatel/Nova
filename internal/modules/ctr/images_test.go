package ctr

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/looker"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/aut"
	"github.com/nova-desktop/nova/internal/modules/prj"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/rpc"
)

func TestCTR12_T01_Fetch(t *testing.T) {
	k, _, y := yardOf(t)
	o := k.As("Owner")
	y.hub["redis:7"] = sum(1)
	j := start(k, o, "images.pull", PullIn{Engine: api.Docker, Image: "redis:7"}, "")
	good(t, j)
	if p := decode[api.Pulled](t, j.Result); p.Digest != "redis@"+sum(1) {
		t.Errorf("%+v", p)
	}
	if a := audit(k, "images.pull", "done"); !strings.Contains(a, sum(1)) {
		t.Error(a)
	}
	// One letter away from a famous name.
	y.hub["rediss:7"] = sum(2)
	if f := o.Refused("images.pull", PullIn{Engine: api.Docker, Image: "rediss:7"}, "", "CTR-IMAGE-ALIKE"); f.Data["alike"] != "redis" {
		t.Errorf("%+v", f)
	}
	good(t, start(k, o, "images.pull", PullIn{Engine: api.Docker, Image: "rediss:7", Sure: true}, ""))
	for image, want := range map[string]string{"ngimx": "nginx", "someone/postgras": "postgres", "nginx": "", "node": "", "code": "", "nodee": "node", "ghcr.io/x/ngimx": "", "bitnami/redis": ""} {
		if _, alike := origin(image); alike != want {
			t.Errorf("%s: %q", image, alike)
		}
	}
	bad(t, start(k, o, "images.pull", PullIn{Engine: api.Docker, Image: "gone:1"}, ""), "CTR-PULL-ABSENT")
	// Images belong to the whole server, so a right in one project is not
	// enough. Naming a project only chooses the access to the registry.
	of(k, "Developer", "p1").Refused("images.pull", PullIn{Engine: api.Docker, Image: "redis:7", Project: "p1"}, "", "NO-PERMISSION")
	dev := k.As("Developer")
	good(t, start(k, dev, "images.pull", PullIn{Engine: api.Docker, Image: "redis:7", Project: "p1"}, ""))
	if _, err := dev.Try("images.pull", PullIn{Engine: api.Docker, Image: "redis:7", Project: "p9"}, ""); err == nil {
		t.Error("fetched for a project that does not exist")
	}
}

func TestCTR14_T01_ListAndRemove(t *testing.T) {
	k, _, y := yardOf(t)
	x := y.add("a", "shop-web", "shop", "web")
	x.Folder = "/srv/shop"
	k.As("Viewer").Do("containers.list", struct{}{}, "", nil)
	watch(t, k).state("shop-web", Running)
	y.images = []api.Image{{ID: sum(1), Names: []string{"nginx:1"}, Digests: []string{}, Users: []api.User{{Ref: ref("a", "shop-web"), Running: true}}}, {ID: sum(2), Names: []string{"secret:1"}, Digests: []string{}, Users: []api.User{}},
		{ID: sum(3), Names: []string{"shop:1"}, Digests: []string{}, Users: []api.User{}, Labels: map[string]string{api.LabelProject: "p1"}}}
	var l imagesOut
	k.As("Viewer").Do("images.list", EngineIn{api.Docker}, "", &l)
	if len(l.Images) != 3 || !l.Whole || l.Total != 7 {
		t.Errorf("%+v", l)
	}
	dev := of(k, "Developer", "p1")
	dev.Do("images.list", EngineIn{api.Docker}, "", &l)
	if len(l.Images) != 2 || l.Whole || l.Total != 0 {
		t.Errorf("%+v", l)
	}
	of(k, "Developer", "p2").Do("images.list", EngineIn{api.Docker}, "", &l)
	if len(l.Images) != 0 {
		t.Errorf("%+v", l)
	}
	in := ImageRemoveIn{ImageRef{api.Docker, sum(2), "secret:1"}, []string{"secret:1"}}
	if _, err := dev.Try("images.remove", in, ""); err == nil {
		t.Error("an image of the server was removed with a right in one project")
	}
	var out api.DropOut
	k.As("Owner").Do("images.remove", in, "", &out)
	if out.Freed != 5 || fmt.Sprint(y.drops) != "["+sum(2)+"]" {
		t.Errorf("%+v %v", out, y.drops)
	}
}

// project is the folder of p1 for builds.
type project struct{}

func (project) Find(_ *core.Ctx, id string) (p prj.ReleasePlace, err error) {
	if id != "p1" {
		return p, fault.NotFound()
	}
	return prj.ReleasePlace{ID: id, Name: "Shop", Account: "tester", Dir: "/srv/shop"}, nil
}

func TestCTR13_T01_Build(t *testing.T) {
	k, m, y := yardOf(t, func(k *core.Kernel) error { k.Provide("prj.releases", project{}); return nil })
	ops.Handle(k.Worker, release.OpCommits, func(*ops.Call, release.CommitsIn) (release.Commits, error) {
		return release.Commits{Commit: strings.Repeat("c", 40), Commits: []release.CommitInfo{}, Files: []string{}}, nil
	})
	ops.Stream(k.Worker, release.OpSource, func(_ *ops.Call, in release.SourceIn, s *rpc.Stream) error {
		_, err := io.WriteString(s, "files of "+in.Commit[:3])
		return err
	})
	ops.Handle(k.Worker, release.OpLook, func(*ops.Call, release.LookIn) (release.Look, error) {
		return release.Look{Repository: true, Branch: "main", Apps: []release.LookApp{{Choices: []release.Choice{{Plan: release.Plan{Method: release.File, File: "Dockerfile"}}, {Plan: release.Plan{Method: "node"}}}}}, Deployed: []string{}}, nil
	})
	dev := of(k, "Developer", "p1")
	var look BuildLooked
	dev.Do("images.build.look", ProjectIn{"p1"}, "", &look)
	if len(look.Files) != 1 || look.Files[0].File != "Dockerfile" || look.Branch != "main" {
		t.Errorf("%+v", look)
	}
	in := ImageBuildIn{Engine: api.Docker, Project: "p1", Name: "shop:2", File: "Dockerfile"}
	j := start(k, dev, "images.build", in, "")
	good(t, j)
	out := decode[ImageBuilt](t, j.Result)
	if out.ID != sum(9) || len(out.Steps) != 1 || out.Steps[0].Title != "[1/2] RUN make" || out.Steps[0].Lines[0].Text != "ok" {
		t.Errorf("%+v", out)
	}
	b := y.builds[0]
	if y.source != "files of ccc" || b.Size != 12 || b.Labels[api.LabelProject] != "p1" || b.MemoryMB < 256 || b.LimitSec != 1800 || len(b.Secrets) != 0 {
		t.Errorf("%q %+v", y.source, b)
	}
	if a := audit(k, "images.build", "done"); !strings.Contains(a, `"commit"`) {
		t.Error(a)
	}
	// E1: the steps come back with the fault, so that the failing one opens.
	y.built = fault.Spec("CTR-13-E1")
	j = start(k, dev, "images.build", in, "")
	bad(t, j, "CTR-13-E1")
	if out := decode[ImageBuilt](t, j.Result); len(out.Steps) != 1 || out.Steps[0].Code != 2 {
		t.Errorf("%+v", out)
	}
	in.Secrets = []string{"NPM_TOKEN"}
	dev.Refused("images.build", in, "", "CTR-SECRET")
	in.Secrets = nil
	in.Project = "p2"
	if _, err := dev.Try("images.build", in, ""); err == nil {
		t.Error("built for another project")
	}
	_ = m
}

// running puts a container with an image of a registry into the yard.
func (y *yard) running(c, name, image string, n int, p api.Plan) api.Ref {
	p.Image = image
	r := y.put(c, name, p)
	y.sim.mu.Lock()
	y.rows[r.ID].CheckKind = "image"
	y.sim.mu.Unlock()
	repo, _, _ := split(image)
	y.images = append(y.images, api.Image{ID: sum(n), Names: []string{image}, Digests: []string{repo + "@" + sum(n)}, Users: []api.User{{Ref: r, Running: true}}})
	return r
}

func TestCTR16_T01_LookForNewer(t *testing.T) {
	k, m, y := yardOf(t)
	y.hub = map[string]string{"redis:7": sum(11), "caddy:2.8.1": sum(2), "caddy:2.8.2": sum(21), "caddy:2.8.4": sum(22), "caddy:2.9.0": sum(23), "caddy:3.0.0": sum(24), "slow:1": "down"}
	a := y.running("a", "cache", "redis:7", 1, wish("cache"))
	b := y.running("b", "web", "caddy:2.8.1", 2, wish("web"))
	y.running("c", "slow", "slow:1", 3, wish("slow"))
	y.put("d", "own", wish("own")) // built here: no registry knows it
	o := k.As("Owner")
	w := watch(t, k)
	w.until("all are seen", func() bool { return len(w.rows) == 4 })
	var out newerOut
	o.Do("images.newer.check", struct{}{}, "", &out)
	of := func(name string) Newer {
		i := slices.IndexFunc(out.Containers, func(n Newer) bool { return n.Name == name })
		if i < 0 {
			t.Fatalf("%s: %+v", name, out.Containers)
		}
		return out.Containers[i]
	}
	if n := of("cache"); n.Kind != "same" || n.Digest != sum(11) || n.Have != sum(1) || n.Large != "" {
		t.Errorf("%+v", n)
	}
	if n := of("web"); n.Kind != "fixes" || n.Target != "caddy:2.8.4" || n.Large != "caddy:3.0.0" {
		t.Errorf("%+v", n)
	}
	if n := of("slow"); n.Fault != "CTR-PULL-UNREACHABLE" || n.Target != "" {
		t.Errorf("%+v", n)
	}
	if len(out.Containers) != 3 {
		t.Errorf("%+v", out.Containers)
	}
	// At most twice a day.
	n := len(y.asked)
	o.Do("images.newer.check", struct{}{}, "", nil)
	if len(y.asked) != n {
		t.Error("the registries were asked again")
	}
	if len(y.pulls) != 0 {
		t.Error("something was fetched")
	}
	// Small versions count, if somebody wants that.
	o.Do("images.follow", FollowIn{b, Follow{followSmall, howTell, 3, 5}}, "", nil)
	o.Do("images.newer.check", struct{}{}, "", &out)
	if n := of("web"); n.Kind != "small" || n.Target != "caddy:2.9.0" {
		t.Errorf("%+v", n)
	}
	for _, f := range []Follow{{"all", howTell, 3, 5}, {followFixes, "always", 3, 5}, {followFixes, howTell, 3, 3}, {followFixes, howWindow, -1, 5}, {followFixes, howWindow, 1, 25}} {
		if _, err := o.Try("images.follow", FollowIn{a, f}, ""); err == nil {
			t.Errorf("%+v was accepted", f)
		}
	}
	_ = m
}

func TestCTR16_T02_UpdateAndBack(t *testing.T) {
	k, m, y := yardOf(t)
	y.hub = map[string]string{"caddy:2.8.1": sum(2), "caddy:2.8.2": sum(21)}
	r := y.running("b", "web", "caddy:2.8.1", 2, wish("web"))
	o := k.As("Owner")
	w := watch(t, k)
	w.state("web", Running)
	in := UpdateIn{Targets: []api.Ref{r}}
	o.Refused("images.update", in, "web", "CTR-NOTHING-NEWER")
	o.Do("images.newer.check", struct{}{}, "", nil)
	k.As("Viewer").Refused("images.update", in, "web", "NO-PERMISSION")
	o.Refused("images.update", in, "", "CONFIRM")
	j := start(k, o, "images.update", in, "web")
	good(t, j)
	u := decode[[]Updated](t, j.Result)
	if len(u) != 1 || u[0].Result != "updated" || u[0].Before != "caddy:2.8.1@"+sum(2) || u[0].After != "caddy:2.8.2@"+sum(21) || len(u[0].Copies) != 0 {
		t.Fatalf("%+v", u)
	}
	var l updatesOut
	w.until("the new one runs", func() bool { return w.rows["web"].ID != r.ID && w.rows["web"].ID != "" })
	o.Do("images.updates", struct{}{}, "", &l)
	if len(l.Updates) != 1 || !l.Updates[0].Back || l.Updates[0].By == "" {
		t.Fatalf("%+v", l)
	}
	now := api.Ref{Engine: api.Docker, ID: l.Updates[0].Container, Name: "web"}
	good(t, start(k, o, "images.update.back", UpdateBackIn{Ref: now, Update: l.Updates[0].ID}, "web"))
	if p := y.pulls[len(y.pulls)-1]; p.Image != "caddy:2.8.1@"+sum(2) {
		t.Errorf("%+v", p)
	}
	// What somebody took back is not offered again.
	all, err := m.newer(t.Context())
	if err != nil || len(all) != 1 || all[0].skip != sum(21) {
		t.Errorf("%+v %v", all, err)
	}
}

func TestCTR16_T03_ReversedAndSkipped(t *testing.T) {
	k, m, y := yardOf(t)
	y.hub = map[string]string{"caddy:2.8.1": sum(2), "caddy:2.8.2": sum(21)}
	r := y.running("b", "web", "caddy:2.8.1", 2, wish("web"))
	watch(t, k).state("web", Running)
	o := k.As("Owner")
	o.Do("images.newer.check", struct{}{}, "", nil)
	y.sick = true
	f := bad(t, start(k, o, "images.update", UpdateIn{Targets: []api.Ref{r}}, "web"), "CTR-16-E1")
	if !strings.Contains(f.Message, "“web” runs the earlier version again") || fmt.Sprint(f.Data["log"]) != "[cannot start]" {
		t.Errorf("%+v", f)
	}
	all, _ := m.newer(t.Context())
	if len(all) != 1 || !all[0].Skipped {
		t.Errorf("%+v", all)
	}
	// Skipped: the time window does not try it again.
	o.Do("images.follow", FollowIn{r, Follow{followFixes, howWindow, 0, 24}}, "", nil)
	n := len(y.pulls)
	m.updateRegularly(t.Context(), time.Now())
	time.Sleep(50 * time.Millisecond)
	if y.lock()(); len(y.pulls) != n {
		t.Error("a skipped version was fetched")
	}
}

func TestCTR16_T04_Databases(t *testing.T) {
	k, m, y := yardOf(t)
	y.hub = map[string]string{"postgres:16.1": sum(2), "postgres:16.2": sum(21), "postgres:17.0": sum(22), "postgres:latest": sum(23)}
	p := wish("db")
	p.Mounts = []api.PlanMount{{Kind: "volume", Source: "dbdata", Target: "/var/lib/postgresql/data"}, {Kind: "folder", Source: "/srv/x", Target: "/x"}}
	r := y.running("b", "db", "postgres:16.1", 2, p)
	y.image.Variables = []api.PlanVariable{{Name: "PG_MAJOR", Value: "16"}}
	watch(t, k).state("db", Running)
	o := k.As("Owner")
	// E2: by its number, and if only the image itself says it.
	if f := o.Refused("images.update", UpdateIn{Targets: []api.Ref{r}, To: "postgres:17.0", Large: true}, "db", "CTR-16-E2"); f.Next == "" {
		t.Errorf("%+v", f)
	}
	o.Refused("images.update", UpdateIn{Targets: []api.Ref{r}, To: "evil/postgres:16.2"}, "db", "INVALID")
	good(t, start(k, o, "images.update", UpdateIn{Targets: []api.Ref{r}, To: "postgres:16.2"}, "db"))
	if len(y.copies) != 1 || y.copies[0].Name != "dbdata" || !strings.HasPrefix(y.copies[0].To, "dbdata-before-") {
		t.Errorf("%+v", y.copies)
	}
	if a := y.done(); len(a) == 0 || a[0] != "stop db" {
		t.Errorf("the copy needs a stopped database: %v", a)
	}
	// Going back with the data of that time.
	l, err := m.updates(t.Context(), ``)
	if err != nil || len(l) != 1 || !l[0].Back {
		t.Fatalf("%+v %v", l, err)
	}
	now := api.Ref{Engine: api.Docker, ID: l[0].Container, Name: "db"}
	good(t, start(k, o, "images.update.back", UpdateBackIn{Ref: now, Update: l[0].ID, Data: true}, "db"))
	used := ""
	for range 200 { // the watch hears about the new container a moment later
		m.every(func(r *Row) {
			if r.Name == "db" {
				unlock := y.lock()
				used = y.plans[r.ID].Mounts[0].Source
				unlock()
			}
		})
		if used == y.copies[0].To {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if used != y.copies[0].To {
		t.Errorf("%q", used)
	}
	// After 30 days the copies go, and only those.
	if _, err := k.Records.Exec(t.Context(), `UPDATE ctr_update SET at='2000-01-01T00:00:00Z'`); err != nil {
		t.Fatal(err)
	}
	m.forgetUpdates(t.Context())
	if fmt.Sprint(y.drops) != "["+y.copies[0].To+"]" {
		t.Errorf("%v", y.drops)
	}
}

func TestCTR16_T05_InTheWindow(t *testing.T) {
	k, m, y := yardOf(t)
	y.hub = map[string]string{"caddy:2.8.1": sum(2), "caddy:2.8.2": sum(21)}
	p := wish("web")
	p.Mounts = []api.PlanMount{{Kind: "volume", Source: "webdata", Target: "/data"}}
	r := y.running("b", "web", "caddy:2.8.1", 2, p)
	w := watch(t, k)
	w.state("web", Running)
	o := k.As("Owner")
	o.Do("images.newer.check", struct{}{}, "", nil)
	o.Do("images.follow", FollowIn{r, Follow{followFixes, howWindow, 3, 5}}, "", nil)
	at := func(h int) time.Time { return time.Date(2027, 1, 2, h, 30, 0, 0, time.Local) }
	o.Do("images.newer.check", struct{}{}, "", nil)
	m.updateRegularly(t.Context(), at(6))
	if len(y.pulls) != 0 {
		t.Error("outside of the window")
	}
	m.updateRegularly(t.Context(), at(4))
	w.until("it was updated", func() bool { return w.rows["web"].ID != r.ID && w.rows["web"].State == Running })
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if l, err := m.updates(t.Context(), ``); err != nil || time.Now().After(end) {
			t.Fatal("no record", err)
		} else if len(l) == 1 {
			if l[0].By != "NOVA" || l[0].Result != "updated" || l[0].Copies["webdata"] == "" {
				t.Errorf("%+v", l[0])
			}
			break
		}
	}
	// Without a health check nobody would see that it does not work.
	n := y.put("c", "plain", wish("plain"))
	o.Refused("images.follow", FollowIn{n, Follow{followFixes, howWindow, 3, 5}}, "", "CTR-UPDATE-CHECK")
	for _, x := range []struct {
		hour, from, to int
		want           bool
	}{{3, 3, 5, true}, {5, 3, 5, false}, {23, 22, 4, true}, {2, 22, 4, true}, {4, 22, 4, false}} {
		if within(x.hour, x.from, x.to) != x.want {
			t.Errorf("%+v", x)
		}
	}
}

func TestVersions(t *testing.T) {
	for tag, want := range map[string]string{"1.2.3": "1.2.4", "v1.2.3-alpine": "v1.2.4-alpine", "16.2-bookworm": "16.3-bookworm", "7": "8"} {
		v, ok := versionOf(tag)
		if !ok || v.String() != tag || v.next(len(v.n)-1, 1).String() != want {
			t.Errorf("%s: %+v", tag, v)
		}
	}
	for _, tag := range []string{"latest", "", "20250101", "alpine", "1.2.3.4x/..", "99999999999999999999"} {
		if v, ok := versionOf(tag); ok && tag != "1.2.3.4x/.." {
			t.Errorf("%s: %+v", tag, v)
		}
	}
	if line("mysql", "8.0.36") != "8.0" || line("postgresql", "16.2") != "16" || line("redis", "") != "" {
		t.Error("lines of databases")
	}
}

func TestCTR18_T01_Volumes(t *testing.T) {
	k, _, y := yardOf(t)
	y.volumes = []api.Volume{vol("pg", "p1"), vol("blog", "p2"), vol(strings.Repeat("a", 64), "")}
	y.volumes[1].Users = []api.User{{Ref: ref("a", "blog"), Running: true}}
	y.sizes = map[string]int64{"pg": 4e9, "blog": 5}
	y.seen = map[string]looker.Seen{"pg": {Kind: "postgresql", Major: "16", Files: 900, Names: []string{}}, strings.Repeat("a", 64): {Empty: true, Sure: true, Names: []string{}}}
	o := k.As("Owner")
	var l volumesOut
	o.Do("volumes.list", EngineIn{api.Docker}, "", &l)
	if !l.Counting || l.Volumes[0].Size != -1 {
		t.Errorf("%+v", l)
	}
	for end := time.Now().Add(5 * time.Second); l.Counting && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		o.Do("volumes.list", EngineIn{api.Docker}, "", &l)
	}
	i := slices.IndexFunc(l.Volumes, func(v VolumeView) bool { return v.Name == "pg" })
	if v := l.Volumes[i]; v.Size != 4e9 || v.SizedAt == "" || v.Seen == nil || v.Seen.Kind != "postgresql" || v.InProject != "p1" {
		t.Errorf("%+v", v)
	}
	dev := of(k, "Developer", "p1")
	dev.Do("volumes.list", EngineIn{api.Docker}, "", &l)
	if len(l.Volumes) != 1 || l.Volumes[0].Name != "pg" {
		t.Errorf("%+v", l)
	}
	pg := VolumeRef{api.Docker, "pg"}
	dev.Do("volumes.label", VolumeLabelIn{pg, "Customers"}, "", nil)
	if _, err := dev.Try("volumes.label", VolumeLabelIn{VolumeRef{api.Docker, "blog"}, "x"}, ""); err == nil {
		t.Error("a volume of another project got a label")
	}
	// E1, E2, and the typed name.
	k.As("Administrator").Refused("volumes.remove", VolumeRemoveIn{VolumeRef: pg}, "pg", "IDENTITY")
	o = k.As("Owner").Confirmed()
	o.Refused("volumes.remove", VolumeRemoveIn{VolumeRef: pg}, "", "CONFIRM")
	o.Refused("volumes.remove", VolumeRemoveIn{VolumeRef: VolumeRef{api.Docker, "blog"}}, "blog", "CTR-18-E1")
	if f := o.Refused("volumes.remove", VolumeRemoveIn{VolumeRef: pg}, "pg", "CTR-18-E2"); f.Message != "This volume is unused but holds 4 GB that look like a database." {
		t.Error(f.Message)
	}
	if len(y.drops) != 0 {
		t.Fatal(y.drops)
	}
	k.As("Owner").Confirmed().Do("volumes.remove", VolumeRemoveIn{pg, true}, "pg", nil)
	empty := VolumeRef{api.Docker, strings.Repeat("a", 64)}
	k.As("Owner").Confirmed().Do("volumes.remove", VolumeRemoveIn{VolumeRef: empty}, empty.Name, nil)
	if len(y.drops) != 2 {
		t.Errorf("%v", y.drops)
	}
	if a := audit(k, "volumes.remove", "done"); !strings.Contains(a, "4000000000") {
		t.Error(a)
	}
	o.Refused("volumes.copy", VolumeCopyIn{VolumeRef: VolumeRef{api.Docker, "blog"}, To: "two"}, "", "CTR-VOLUME-RUNNING")
	good(t, start(k, o, "volumes.copy", VolumeCopyIn{VolumeRef: VolumeRef{api.Docker, "blog"}, To: "two", Running: true}, ""))
	o.Do("volumes.create", VolumeCreateIn{VolumeRef: VolumeRef{api.Docker, "new"}, Project: "p1", Label: "New"}, "", nil)
	if _, err := dev.Try("volumes.create", VolumeCreateIn{VolumeRef: VolumeRef{api.Docker, "other"}, Project: "p2"}, ""); err == nil {
		t.Error("a volume for another project")
	}
}

func TestCTR19_T01_LookInside(t *testing.T) {
	k, _, y := yardOf(t)
	y.volumes = []api.Volume{vol("pg", "p1")}
	dev, v := of(k, "Developer", "p1"), VolumeRef{api.Docker, "pg"}
	k.As("Operator").Refused("volumes.files", VolumeFilesIn{VolumePath: VolumePath{v, "/"}}, "", "NO-PERMISSION")
	var out api.FilesOut
	dev.Do("volumes.files", VolumeFilesIn{VolumePath: VolumePath{v, "/"}}, "", &out)
	if len(out.Entries) != 1 || y.files[0].Write || y.files[0].Op != "list" {
		t.Errorf("%+v %+v", out, y.files)
	}
	dev.Do("volumes.files.change", VolumeChangeIn{VolumePath{v, "/a.txt"}, "rename", "/b.txt"}, "", nil)
	if x := y.files[1]; !x.Write || x.Op != "rename" || x.To != "/b.txt" {
		t.Errorf("%+v", x)
	}
	dev.Do("volumes.files.change", VolumeChangeIn{VolumePath{v, "/a.txt"}, "undo", "abc"}, "", nil)
	if x := y.files[2]; x.Op != "undo" || x.Version != "abc" || x.To != "" {
		t.Errorf("the mark of the removal does not arrive: %+v", x)
	}
	if a := audit(k, "volumes.files.change", "done"); !strings.Contains(a, "/a.txt") {
		t.Error(a)
	}
	for _, do := range []string{"", "list", "chmod", "../x"} {
		if _, err := dev.Try("volumes.files.change", VolumeChangeIn{VolumePath{v, "/a"}, do, ""}, ""); err == nil {
			t.Errorf("%q was done", do)
		}
	}
	var text VolumeText
	dev.Do("volumes.files.text", VolumePath{v, "/sub/a.txt"}, "", &text)
	if text.Text != "hello" || text.Version != "v1" || !strings.Contains(audit(k, "volumes.files.text", "done"), "/sub/a.txt") {
		t.Errorf("%+v", text)
	}
	dev.Refused("volumes.files.text", VolumePath{v, "/image.bin"}, "", "CTR-NOT-TEXT")
	k.As("Operator").Refused("volumes.files.text", VolumePath{v, "/a.txt"}, "", "NO-PERMISSION")
	of(k, "Developer", "p2").Refused("volumes.files.text", VolumePath{v, "/a.txt"}, "", "NOT-FOUND")
	s := dev.Stream("volumes.files.read", VolumePath{v, "/sub/a.txt"})
	f, err := s.Recv()
	if err != nil || !strings.Contains(string(f.Message), `"name":"a.txt","size":5`) {
		t.Fatalf("%s %v", f.Message, err)
	}
	if b, err := io.ReadAll(s.Reader()); string(b) != "hello" || err != nil {
		t.Errorf("%q %v", b, err)
	}
	two := of(k, "Developer", "p2")
	if _, err := two.Try("volumes.files", VolumeFilesIn{VolumePath: VolumePath{v, "/"}}, ""); err == nil {
		t.Error("files of another project")
	}
	if _, err := two.Stream("volumes.files.read", VolumePath{v, "/a.txt"}).Recv(); err == nil {
		t.Error("a file of another project")
	}
}

func TestCTR20_T01_Networks(t *testing.T) {
	k, _, y := yardOf(t)
	a := y.add("a", "web", "shop", "web")
	a.Folder = "/srv/shop"
	y.add("b", "blog", "blog", "web").Folder = "/srv/blog"
	w := watch(t, k)
	w.until("both are seen", func() bool { return len(w.rows) == 2 })
	member := func(c, n string) api.Member {
		return api.Member{User: api.User{Ref: ref(c, n), Running: true}, Aliases: []string{}, Ports: []int{}}
	}
	y.nets = []api.Net{{ID: "n1", Name: "app", Ranges: []string{}, Owner: "p1", Members: []api.Member{member("a", "web")}}, {ID: "n2", Name: "bridge", Common: true, Ranges: []string{}, Members: []api.Member{member("a", "web"), member("b", "blog")}},
		{ID: "n3", Name: "idle", Ranges: []string{}, Members: []api.Member{}}}
	dev := of(k, "Developer", "p1")
	var l networksOut
	dev.Do("networks.list", EngineIn{api.Docker}, "", &l)
	if len(l.Networks) != 2 || len(l.Networks[1].Members) != 1 {
		t.Errorf("%+v", l)
	}
	net := func(id, name string) NetRef { return NetRef{api.NetRef{Engine: api.Docker, ID: id, Name: name}} }
	if f := dev.Refused("networks.remove", net("n1", "app"), "", "CTR-20-E2"); f.Message != "1 container is connected." {
		t.Error(f.Message)
	}
	k.As("Owner").Do("networks.remove", net("n3", "idle"), "", nil)
	dev.Do("networks.leave", JoinIn{NetRef: net("n1", "app"), Container: ref("a", "web")}, "", nil)
	if len(y.joins) != 1 || !y.joins[0].Leave || y.joins[0].Who.Admin {
		t.Errorf("%+v", y.joins)
	}
	for _, x := range []JoinIn{{NetRef: net("n1", "app"), Container: ref("b", "blog")}, {NetRef: net("n2", "bridge"), Container: ref("a", "web")}, {NetRef: net("n1", "other"), Container: ref("a", "web")}} {
		if _, err := dev.Try("networks.join", x, ""); err == nil {
			t.Errorf("%+v", x)
		}
	}
	dev.Do("networks.create", NetCreateIn{Engine: api.Docker, Name: "two", Project: "p1"}, "", nil)
	if a := audit(k, "networks.create", "done"); !strings.Contains(a, "members") {
		t.Error(a)
	}
	var out api.NetTestOut
	k.As("Owner").Do("networks.test", NetTestIn{From: ref("a", "web"), To: ref("b", "blog"), Port: 80}, "", &out)
	if len(out.Steps) != 1 {
		t.Errorf("%+v", out)
	}
	if _, err := dev.Try("networks.test", NetTestIn{From: ref("a", "web"), To: ref("b", "blog"), Port: 80}, ""); err == nil {
		t.Error("a container of another project was tried")
	}
}

func TestCTR24_T01_CleanUp(t *testing.T) {
	k, m, y := yardOf(t)
	y.put("a", "old", wish("old"))
	y.spare = []api.Spare{{Kind: api.CleanContainers, ID: id("a"), Name: "old", Why: "stopped"}, {Kind: api.CleanImages, ID: sum(1), Name: "nginx:1", Size: 50, Why: "no-container"}, {Kind: api.CleanVolumes, ID: "data", Name: "data", Size: 9, Why: "no-container"}}
	choice := func(i int) api.Choice { s := y.spare[i]; return api.Choice{Kind: s.Kind, ID: s.ID, Name: s.Name} }
	var l cleanLookOut
	k.As("Owner").Do("clean.look", CleanLookIn{api.Docker, 7}, "", &l)
	if len(l.Items) != 3 || l.Nothing || !l.Items[2].Data {
		t.Errorf("%+v", l)
	}
	o := k.As("Owner").Confirmed()
	o.Do("clean.keep", KeepIn{api.Docker, choice(0), true}, "", nil)
	in := CleanIn{Engine: api.Docker, Days: 7, Items: []api.Choice{choice(0)}}
	o.Refused("clean.run", in, "Docker", "CTR-CLEAN-KEPT")
	o.Do("clean.keep", KeepIn{api.Docker, choice(0), false}, "", nil)
	in.Items = []api.Choice{choice(0), choice(1), choice(2)}
	o.Refused("clean.run", in, "Docker", "CTR-18-E2")
	o.Refused("clean.run", in, "", "CONFIRM")
	k.As("Operator").Refused("clean.run", in, "Docker", "NO-PERMISSION")
	in.Data = true
	j := start(k, o, "clean.run", in, "Docker")
	good(t, j)
	if out := decode[api.CleanOut](t, j.Result); len(out.Removed) != 3 || out.Freed != 50 {
		t.Errorf("%+v", out)
	}
	if a := audit(k, "clean.run", "done"); !strings.Contains(a, "nginx:1") || !strings.Contains(a, "freed") {
		t.Error(a)
	}
	var n int
	if err := m.k.DB().QueryRow(`SELECT count(*) FROM ctr_removed WHERE name='old'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("the settings of the container are not kept: %d %v", n, err)
	}
	in.Items = nil
	if _, err := k.As("Owner").Confirmed().Try("clean.run", in, "Docker"); err == nil {
		t.Error("nothing was chosen")
	}
	if _, err := of(k, "Developer", "p1").Try("clean.look", CleanLookIn{api.Docker, 7}, ""); err == nil {
		t.Error("the whole server with a right in one project")
	}
}

// Only what can be made again goes without a person.
func TestCTR24_T12_CleansBySchedule(t *testing.T) {
	k, _, y := yardOf(t, aut.Register)
	y.put("a", "old", wish("old"))
	y.spare = []api.Spare{{Kind: api.CleanContainers, ID: id("a"), Name: "old", Why: "stopped"}, {Kind: api.CleanImages, ID: sum(1), Name: "nginx:1", Size: 50, Why: "no-container"},
		{Kind: api.CleanImages, ID: sum(2), Name: "nova/a1", Why: "no-container", Keep: "release"}, {Kind: api.CleanImages, ID: sum(3), Name: "mine:1", Why: "no-container"}, {Kind: api.CleanVolumes, ID: "data", Name: "data", Why: "no-container"}}
	o := k.As("Owner").Confirmed()
	o.Do("clean.keep", KeepIn{api.Docker, api.Choice{Kind: api.CleanImages, ID: sum(3), Name: "mine:1"}, true}, "", nil)
	in := CleanScheduleIn{CleanPlan{Engine: api.Docker, Days: 7, Images: true, Networks: true}, "0 3 * * 0", "UTC"}
	o.Refused("clean.schedule", in, "", "CONFIRM")
	k.As("Operator").Confirmed().Refused("clean.schedule", in, "Docker", "NO-PERMISSION")
	o.Refused("clean.schedule", CleanScheduleIn{CleanPlan{Engine: api.Docker, Days: 7}, "0 3 * * 0", "UTC"}, "Docker", "INVALID")
	o.Refused("clean.schedule", CleanScheduleIn{CleanPlan{Engine: api.Docker, Days: 0, Images: true}, "0 3 * * 0", "UTC"}, "Docker", "INVALID")
	var v aut.View
	o.Do("clean.schedule", in, "Docker", &v)
	if v.ID == "" || v.What.Command != "Clean up Docker: images, networks, if unused and older than 7 days" {
		t.Fatalf("%+v", v)
	}
	var s aut.StartOut
	o.Do("automation.run", aut.StartIn{ID: v.ID, Name: v.Name, As: "real"}, v.Name, &s)
	good(t, k.WaitJob(s.Job.ID))
	y.mu.Lock()
	defer y.mu.Unlock()
	if len(y.cleans) != 1 || len(y.cleans[0].Items) != 1 || y.cleans[0].Items[0].Name != "nginx:1" || y.cleans[0].Store {
		t.Fatalf("%+v", y.cleans)
	}
	if a := audit(k, "clean.run", "done"); !strings.Contains(a, "nginx:1") || !strings.Contains(a, "scheduled") {
		t.Error(a)
	}
}
