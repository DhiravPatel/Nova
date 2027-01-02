package ctr

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nova-desktop/nova/internal/accounts"
	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/looker"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	logs "github.com/nova-desktop/nova/internal/modules/log"
	"github.com/nova-desktop/nova/internal/modules/prm"
	"github.com/nova-desktop/nova/internal/modules/scr"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/rpc"
)

// yard is the part of the Engine Broker for images, volumes, networks and
// stacks. What the real one does is tested in internal/broker.
type yard struct {
	*maker
	orders  []api.StackIn
	plan    func(api.StackIn) api.StackPlan
	over    func(api.StackIn) api.StackDone
	gone    []api.StackRemoveIn
	stacks  []api.StackSeen
	logins  []api.Login
	images  []api.Image
	hub     map[string]string // name:tag -> fingerprint
	asked   []string
	pulls   []api.PullIn
	drops   []string
	builds  []api.BuildIn
	source  string
	built   *fault.Fault
	volumes []api.Volume
	sizes   map[string]int64
	seen    map[string]looker.Seen
	copies  []api.VolumeCopyIn
	files   []api.FilesIn
	nets    []api.Net
	joins   []api.JoinIn
	spare   []api.Spare
	cleans  []api.CleanIn
}

func sum(n int) string { return fmt.Sprintf("sha256:%064x", n) }

func (y *yard) lock() func() { y.maker.mu.Lock(); return y.maker.mu.Unlock }

func (y *yard) register(r *ops.Registry) {
	ops.Handle(r, api.OpStacks, func(*ops.Call, api.StacksIn) ([]api.StackSeen, error) {
		defer y.lock()()
		return append([]api.StackSeen{}, y.stacks...), nil
	})
	ops.Handle(r, api.OpStackPlan, func(_ *ops.Call, in api.StackIn) (api.StackPlan, error) {
		defer y.lock()()
		y.orders = append(y.orders, in)
		if y.plan != nil {
			return y.plan(in), nil
		}
		return api.StackPlan{Parts: []api.Part{}, Networks: []string{}, Volumes: []string{}, Taken: []string{}}, nil
	})
	ops.Stream(r, api.OpStackApply, func(_ *ops.Call, in api.StackIn, st *rpc.Stream) error {
		defer y.lock()()
		y.orders = append(y.orders, in)
		done := api.StackDone{}
		for _, s := range in.Stack.Services {
			_ = st.Send(api.StackNews{Service: s.Name, Step: "start"})
			done.Parts = append(done.Parts, api.PartDone{Service: s.Name, Action: "create", State: "running", Seal: "seal-" + s.Name, ImageID: sum(1)})
		}
		if y.over != nil {
			done = y.over(in)
		}
		return st.Send(api.StackNews{Over: &done})
	})
	ops.Handle(r, api.OpStackRemove, func(_ *ops.Call, in api.StackRemoveIn) (api.StackRemoved, error) {
		defer y.lock()()
		y.gone = append(y.gone, in)
		return api.StackRemoved{Containers: []string{"x"}, Networks: []string{}, Volumes: in.Volumes, Kept: []string{"shop_data"}}, nil
	})
	ops.Handle(r, api.OpLogin, func(_ *ops.Call, in api.LoginIn) (struct{}, error) {
		defer y.lock()()
		if in.Password == "wrong" {
			return struct{}{}, fault.Spec("CTR-17-E1")
		}
		return struct{}{}, nil
	})
	ops.Handle(r, api.OpImages, func(*ops.Call, api.ImagesIn) (api.ImagesOut, error) {
		defer y.lock()()
		return api.ImagesOut{Images: slices.Clone(y.images), Total: 7}, nil
	})
	ops.Handle(r, api.OpImageLook, func(_ *ops.Call, in api.ImageLookIn) (out api.ImageLookOut, _ error) {
		defer y.lock()()
		y.asked = append(y.asked, in.Image)
		if in.Login != nil {
			y.logins = append(y.logins, *in.Login)
		}
		d, ok := y.hub[in.Image]
		if !ok {
			return out, fault.New(404, "CTR-PULL-ABSENT", "Absent.", "")
		}
		if d == "down" {
			return out, fault.New(502, "CTR-PULL-UNREACHABLE", "Down.", "")
		}
		return api.ImageLookOut{Name: in.Image, Digest: d, Platforms: []string{"linux/arm64"}, Fits: true}, nil
	})
	ops.Stream(r, api.OpImagePull, func(_ *ops.Call, in api.PullIn, st *rpc.Stream) error {
		defer y.lock()()
		y.pulls = append(y.pulls, in)
		_ = st.Send(api.PullStep{Done: 1, Total: 2})
		name, _, _ := split(in.Image)
		d := y.hub[in.Image]
		if _, _, s := split(in.Image); s != "" {
			d = s
		}
		if d == "" {
			return fault.New(404, "CTR-PULL-ABSENT", "Absent.", "")
		}
		return st.Send(api.PullStep{Pulled: &api.Pulled{ID: d, Name: in.Image, Digest: name + "@" + d, Size: 9}})
	})
	ops.Handle(r, api.OpImageLayers, func(*ops.Call, api.ImageRef) (api.LayersOut, error) {
		return api.LayersOut{Layers: []api.Layer{}}, nil
	})
	ops.Handle(r, api.OpImageName, func(*ops.Call, api.NameIn) (struct{}, error) { return struct{}{}, nil })
	ops.Handle(r, api.OpImageDrop, func(_ *ops.Call, in api.DropIn) (api.DropOut, error) {
		defer y.lock()()
		y.drops = append(y.drops, in.ID)
		return api.DropOut{Freed: 5}, nil
	})
	ops.Stream(r, api.OpImagePush, func(_ *ops.Call, in api.PushIn, st *rpc.Stream) error {
		defer y.lock()()
		if in.Login != nil {
			y.logins = append(y.logins, *in.Login)
		}
		return st.Send(api.PullStep{Pulled: &api.Pulled{ID: in.ID, Name: in.Name}})
	})
	ops.Stream(r, api.OpImageMake, func(_ *ops.Call, in api.BuildIn, st *rpc.Stream) error {
		b, err := io.ReadAll(io.LimitReader(st.Reader(), in.Size))
		if err != nil {
			return err
		}
		defer y.lock()()
		y.builds, y.source = append(y.builds, in), string(b)
		_ = st.Send(release.News{Begin: "s1"})
		_ = st.Send(release.News{Lines: []release.Line{{Step: "s1", Text: "[1/2] RUN make"}, {Step: "s1", Text: "ok"}}})
		if y.built != nil {
			_ = st.Send(release.News{End: &release.StepEnd{Step: "s1", Code: 2, Reason: "exit"}})
			return y.built
		}
		_ = st.Send(release.News{End: &release.StepEnd{Step: "s1"}})
		return st.Send(release.News{Built: &release.Built{Image: sum(9), Bytes: 99}})
	})

	ops.Handle(r, api.OpVolumes, func(_ *ops.Call, in api.VolumesIn) (out api.VolumesOut, _ error) {
		defer y.lock()()
		out.Volumes = []api.Volume{}
		for _, v := range y.volumes {
			if len(in.Names) > 0 && !slices.Contains(in.Names, v.Name) {
				continue
			}
			if v.Size = -1; in.Sizes {
				v.Size = y.sizes[v.Name]
			}
			out.Volumes = append(out.Volumes, v)
		}
		return out, nil
	})
	ops.Handle(r, api.OpVolumeSee, func(*ops.Call, api.VolumesIn) (map[string]looker.Seen, error) {
		defer y.lock()()
		return maps.Clone(y.seen), nil
	})
	ops.Handle(r, api.OpVolumeMake, func(_ *ops.Call, in api.VolumeMakeIn) (struct{}, error) {
		defer y.lock()()
		y.volumes = append(y.volumes, vol(in.Name, in.Project))
		return struct{}{}, nil
	})
	ops.Handle(r, api.OpVolumeDrop, func(_ *ops.Call, in api.VolumeIn) (struct{}, error) {
		defer y.lock()()
		y.drops = append(y.drops, in.Name)
		return struct{}{}, nil
	})
	ops.Handle(r, api.OpVolumeCopy, func(_ *ops.Call, in api.VolumeCopyIn) (looker.Out, error) {
		defer y.lock()()
		y.copies = append(y.copies, in)
		return looker.Out{Files: 3, Bytes: 30}, nil
	})
	ops.Handle(r, api.OpVolumeFiles, func(_ *ops.Call, in api.FilesIn) (api.FilesOut, error) {
		defer y.lock()()
		y.files = append(y.files, in)
		return api.FilesOut{Out: looker.Out{Entries: []looker.Entry{{Name: "a.txt", Kind: "file"}}}}, nil
	})
	ops.Stream(r, api.OpVolumeRead, func(_ *ops.Call, in api.FilesIn, st *rpc.Stream) error {
		_ = st.Send(looker.Out{Entry: &looker.Entry{Name: "a.txt", Size: 5}, Version: "v1"})
		text := "hello"
		if strings.HasSuffix(in.Path, ".bin") {
			text = "a\x00b\xffc"
		}
		_, err := st.Write([]byte(text))
		return err
	})
	ops.Handle(r, api.OpVolumeClosed, func(*ops.Call, api.VolumeIn) (struct{}, error) { return struct{}{}, nil })

	ops.Handle(r, api.OpNetworks, func(*ops.Call, api.ImagesIn) ([]api.Net, error) {
		defer y.lock()()
		return slices.Clone(y.nets), nil
	})
	ops.Handle(r, api.OpNetworkMake, func(_ *ops.Call, in api.NetMakeIn) (api.NetRef, error) {
		return api.NetRef{Engine: in.Engine, ID: "n9", Name: in.Name}, nil
	})
	ops.Handle(r, api.OpNetworkDrop, func(_ *ops.Call, in api.NetRef) (struct{}, error) {
		defer y.lock()()
		y.drops = append(y.drops, in.Name)
		return struct{}{}, nil
	})
	ops.Handle(r, api.OpNetworkJoin, func(_ *ops.Call, in api.JoinIn) (struct{}, error) {
		defer y.lock()()
		y.joins = append(y.joins, in)
		return struct{}{}, nil
	})
	ops.Handle(r, api.OpNetworkTest, func(*ops.Call, api.NetTestIn) (api.NetTestOut, error) {
		return api.NetTestOut{Steps: []looker.Step{{Step: "name", Good: true}}, Common: []string{"app"}}, nil
	})

	ops.Handle(r, api.OpCleanLook, func(*ops.Call, api.CleanLookIn) (api.CleanLookOut, error) {
		defer y.lock()()
		return api.CleanLookOut{Items: slices.Clone(y.spare)}, nil
	})
	ops.Handle(r, api.OpClean, func(_ *ops.Call, in api.CleanIn) (api.CleanOut, error) {
		defer y.lock()()
		y.cleans = append(y.cleans, in)
		out := api.CleanOut{Removed: []api.Spare{}, Stayed: []api.Stayed{}, Freed: 50}
		for _, x := range in.Items {
			i := slices.IndexFunc(y.spare, func(s api.Spare) bool { return s.ID == x.ID })
			out.Removed = append(out.Removed, y.spare[i])
		}
		return out, nil
	})
}

func vol(name, owner string) api.Volume {
	return api.Volume{Name: name, Driver: "local", Kind: "local", Owner: owner, Size: -1, At: core.Now(), Labels: map[string]string{}, Users: []api.User{}}
}

// land are two projects: p1 in /srv/shop and p2 in /srv/blog.
type land struct{}

var homes = map[string]string{"p1": "/srv/shop", "p2": "/srv/blog"}

func (land) Folder(p string) string { return homes[p] }
func (land) Of(path string) (core.Object, bool) {
	for p, d := range homes {
		if path == d || strings.HasPrefix(path, d+"/") {
			return core.Object{Kind: "project", ID: p, Name: p, Project: p}, true
		}
	}
	return core.Object{}, false
}
func (land) All() []core.Object {
	return []core.Object{{Kind: "project", ID: "p1", Name: "Shop", Project: "p1"}, {Kind: "project", ID: "p2", Name: "Blog", Project: "p2"}}
}

func yardOf(t *testing.T, more ...func(*core.Kernel) error) (*coretest.Kit, *Module, *yard) {
	t.Helper()
	oldS, oldH, oldE := stayAlive, healthTime, askEvery
	stayAlive, healthTime, askEvery = 60*time.Millisecond, 200*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { stayAlive, healthTime, askEvery = oldS, oldH, oldE })
	var m *Module
	all := append([]func(*core.Kernel) error{logs.Register, scr.Register}, more...)
	k := coretest.New(t, append(all, func(k *core.Kernel) error {
		k.Provide("prj.where", land{})
		k.Locate("project", func(_ context.Context, _ *core.Person, o core.Object) ([]core.Object, bool) {
			if homes[o.ID] == "" {
				return nil, false
			}
			return []core.Object{{Kind: "project", ID: o.ID, Name: o.ID, Project: o.ID}}, true
		})
		m = fresh(k)
		m.cloud = func() bool { return false }
		m.readers = accounts.Reader{FS: fstest.MapFS{"etc/passwd": {Data: []byte("root:x:0:0::/root:/bin/sh\n")}, "etc/group": {Data: []byte("docker:x:111:\n")}}}
		return m.register()
	})...)
	k.Reaches(prm.Reach())
	s := &sim{state: api.Works, rows: map[string]*api.Container{}, listen: map[chan api.Event]bool{}}
	s.register(k.Broker)
	current = s
	x := &maker{sim: s, plans: map[string]api.Plan{}, open: make(chan struct{})}
	x.image = api.ImageFacts{Name: "docker.io/library/redis:7", Present: true, Ports: []api.PlanPort{}, Folders: []string{}, Variables: []api.PlanVariable{}, Users: []string{}, Command: []string{}, Entrypoint: []string{}}
	x.register(k.Broker)
	y := &yard{maker: x, hub: map[string]string{}, sizes: map[string]int64{}, seen: map[string]looker.Seen{}}
	y.register(k.Broker)
	connect(k, "full")
	return k, m, y
}

// of is a person with a role in one project only.
func of(k *coretest.Kit, role, project string) coretest.Caller {
	return k.Person(core.Person{ID: role + project, Name: role + " of " + project, Grants: []core.Grant{{ID: role + project, Role: role, Scope: core.Scope{Kind: core.ScopeProject, ID: project}}}}).Confirmed()
}

func decode[T any](t *testing.T, raw json.RawMessage) (out T) {
	t.Helper()
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("%v: %s", err, raw)
	}
	return out
}
