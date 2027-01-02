package app

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/guard"
	"github.com/nova-desktop/nova/internal/broker/looker"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/app/shelf"
	"github.com/nova-desktop/nova/internal/modules/ctr"
	"github.com/nova-desktop/nova/internal/modules/dom"
	"github.com/nova-desktop/nova/internal/modules/prj/prjtest"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
)

// dock plays the Engine Broker with containers, volumes and their content.
// What the real one does is tested in internal/broker and, as a whole, in
// real_linux_test.go.
type dock struct {
	mu      sync.Mutex
	turn    sync.Mutex // one work at a stack after another, as in the broker
	rows    map[string]*api.Container
	volumes map[string]string // name -> content
	owners  map[string]string // name -> stack
	nets    []api.Net
	orders  []api.StackIn
	acts    []string
	// bad says which service of an order fails.
	bad func(in api.StackIn, service string) string
	// down is what the engine says instead of carrying out. Half of it is done.
	down *fault.Fault
	// before runs at the start of carrying out, outside of the lock.
	before func()
}

func (d *dock) lock() func() { d.mu.Lock(); return d.mu.Unlock }

func (d *dock) register(r *ops.Registry) {
	ops.Handle(r, api.OpLook, func(*ops.Call, struct{}) ([]api.Engine, error) {
		return []api.Engine{{Kind: api.Docker, Name: "Docker", State: api.Works, Version: "29.1.3", API: "1.52", Weak: []string{}, Missing: []string{}}, {Kind: api.Podman, Name: "Podman", State: api.Absent, Weak: []string{}, Missing: []string{}}}, nil
	})
	ops.Handle(r, api.OpList, func(_ *ops.Call, in api.ListIn) (api.ListOut, error) {
		defer d.lock()()
		out := api.ListOut{Containers: []api.Container{}}
		for id, x := range d.rows {
			if in.IDs == nil || slices.Contains(in.IDs, id) {
				out.Containers = append(out.Containers, *x)
			}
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
	ops.Handle(r, api.OpAct, func(_ *ops.Call, in api.ActIn) (api.ActOut, error) {
		defer d.lock()()
		x := d.rows[in.ID]
		if x == nil {
			return api.ActOut{}, fault.Spec("CTR-06-E1").WithStatus(404)
		}
		d.acts = append(d.acts, in.Verb+" "+x.Service)
		x.Status = map[string]string{"stop": "exited"}[in.Verb]
		if x.Status == "" {
			x.Status = "running"
		}
		return api.ActOut{}, nil
	})
	ops.Handle(r, api.OpInspect, func(_ *ops.Call, in api.InspectIn) (api.Details, error) {
		defer d.lock()()
		if x := d.rows[in.ID]; x != nil {
			v := []api.Variable{}
			if x.Name == "stats" {
				v = append(v, api.Variable{Name: "DB", Value: "postgres://x@notes-db-1:5432/x"})
			}
			return api.Details{Container: *x, Variables: v}, nil
		}
		return api.Details{}, fault.Spec("CTR-06-E1").WithStatus(404)
	})
	ops.Handle(r, api.OpStacks, func(*ops.Call, api.StacksIn) ([]api.StackSeen, error) {
		defer d.lock()()
		out := []api.StackSeen{}
		for _, x := range d.rows {
			if x.Project != "" && !slices.ContainsFunc(out, func(s api.StackSeen) bool { return s.Name == x.Project }) {
				out = append(out, api.StackSeen{Name: x.Project, Files: []string{}, Services: []string{}})
			}
		}
		return out, nil
	})
	ops.Handle(r, api.OpStackPlan, func(*ops.Call, api.StackIn) (api.StackPlan, error) {
		return api.StackPlan{Parts: []api.Part{}, Networks: []string{}, Volumes: []string{}, Taken: []string{}}, nil
	})
	ops.Stream(r, api.OpStackApply, func(_ *ops.Call, in api.StackIn, st *rpc.Stream) error {
		d.turn.Lock()
		defer d.turn.Unlock()
		if d.before != nil {
			d.before()
		}
		defer d.lock()()
		d.orders = append(d.orders, in)
		for _, v := range in.Stack.Volumes {
			if _, ok := d.volumes[v.Name]; !ok {
				d.volumes[v.Name], d.owners[v.Name] = "", in.Stack.Name
			}
		}
		done := api.StackDone{}
		for i, s := range in.Stack.Services {
			if d.down != nil && i > 0 {
				return d.down
			}
			p := api.PartDone{Service: s.Name, Action: "create", State: "healthy", Seal: "seal", ImageID: "sha256:" + strings.Repeat("1", 64)}
			if d.bad != nil {
				if why := d.bad(in, s.Name); why != "" {
					p.State, p.Code, p.Detail = "failed", "exit", why
				}
			}
			name := in.Stack.Name + "-" + s.Name + "-1"
			x := &api.Container{Engine: api.Docker, ID: id64(name), Name: name, Image: s.Image, Project: in.Stack.Name, Service: s.Name, Status: "running", Health: "healthy", StartedAt: core.Now(), CreatedAt: core.Now(), LogDriver: "json-file", Ports: []api.Port{}, Findings: []guard.Finding{}}
			for _, n := range s.Needs {
				x.DependsOn = append(x.DependsOn, n.Service)
			}
			d.rows[x.ID] = x
			done.Parts = append(done.Parts, p)
		}
		return st.Send(api.StackNews{Over: &done})
	})
	ops.Handle(r, api.OpStackRemove, func(_ *ops.Call, in api.StackRemoveIn) (api.StackRemoved, error) {
		d.turn.Lock()
		defer d.turn.Unlock()
		defer d.lock()()
		for id, x := range d.rows {
			if x.Project == in.Name {
				delete(d.rows, id)
			}
		}
		return api.StackRemoved{Containers: []string{}, Networks: []string{}, Volumes: []string{}, Kept: []string{}}, nil
	})
	ops.Handle(r, api.OpVolumes, func(_ *ops.Call, in api.VolumesIn) (api.VolumesOut, error) {
		defer d.lock()()
		out := api.VolumesOut{Volumes: []api.Volume{}}
		for n, text := range d.volumes {
			if len(in.Names) == 0 || slices.Contains(in.Names, n) {
				out.Volumes = append(out.Volumes, api.Volume{Name: n, Driver: "local", Kind: "local", Size: int64(len(text)), Labels: map[string]string{}, Users: []api.User{}})
			}
		}
		return out, nil
	})
	ops.Handle(r, api.OpVolumeCopy, func(_ *ops.Call, in api.VolumeCopyIn) (looker.Out, error) {
		defer d.lock()()
		for _, x := range d.rows {
			if x.Project == d.owners[in.Name] && x.Status == "running" {
				return looker.Out{}, fault.New(409, "CTR-VOLUME-RUNNING", x.Name+" runs.", "")
			}
		}
		d.volumes[in.To], d.owners[in.To] = d.volumes[in.Name], d.owners[in.Name]
		return looker.Out{}, nil
	})
	ops.Handle(r, api.OpVolumeDrop, func(_ *ops.Call, in api.VolumeIn) (struct{}, error) {
		defer d.lock()()
		if _, ok := d.volumes[in.Name]; !ok {
			return struct{}{}, fault.NotFound()
		}
		delete(d.volumes, in.Name)
		return struct{}{}, nil
	})
	ops.Stream(r, api.OpVolumePack, func(_ *ops.Call, in api.VolumeIn, st *rpc.Stream) error {
		text := d.content(in.Name)
		if err := st.Send(looker.Out{}); err != nil {
			return err
		}
		return pack(st, text)
	})
	ops.Stream(r, api.OpVolumeUnpack, func(_ *ops.Call, in api.VolumeUnpackIn, st *rpc.Stream) error {
		b, err := io.ReadAll(st.Reader())
		if err != nil {
			return err
		}
		text, err := unpack(bytes.NewReader(b))
		if err != nil {
			return err
		}
		defer d.lock()()
		d.volumes[in.Name], d.owners[in.Name] = text, in.Stack
		return st.Send(looker.Out{})
	})
	ops.Handle(r, api.OpNetworks, func(*ops.Call, api.ImagesIn) ([]api.Net, error) {
		defer d.lock()()
		return append([]api.Net{}, d.nets...), nil
	})
}

func (d *dock) fails(fn func(api.StackIn, string) string) { defer d.lock()(); d.bad = fn }
func (d *dock) says(f *fault.Fault)                       { defer d.lock()(); d.down = f }

func id64(name string) string { return (printOf(name) + strings.Repeat("0", 64))[:64] }

func (d *dock) content(volume string) string { defer d.lock()(); return d.volumes[volume] }
func (d *dock) write(volume, text string)    { defer d.lock()(); d.volumes[volume] = text }

// state names everything that exists, to compare before and after.
func (d *dock) state() (containers, volumes []string) {
	defer d.lock()()
	for _, x := range d.rows {
		containers = append(containers, x.Name+" "+x.Status)
	}
	slices.Sort(containers)
	return containers, sorted(d.volumes)
}

func (d *dock) images(stack string) (out []string) {
	defer d.lock()()
	for _, x := range d.rows {
		if x.Project == stack {
			out = append(out, x.Service+"="+x.Image)
		}
	}
	slices.Sort(out)
	return out
}

func (d *dock) foreign(name string, nets ...api.Net) {
	defer d.lock()()
	d.rows[id64(name)] = &api.Container{Engine: api.Docker, ID: id64(name), Name: name, Image: "stats", Status: "running", StartedAt: core.Now(), CreatedAt: core.Now(), LogDriver: "json-file", Ports: []api.Port{}, Findings: []guard.Finding{}}
	d.nets = nets
}

// ---- the bench --------------------------------------------------------------------

type bed struct {
	*prjtest.Bed
	t    *testing.T
	m    *Module
	d    *dock
	boss boss
	time time.Time
}

// boss shows before every wish that it is them.
type boss struct{ coretest.Caller }

func (b boss) Do(action string, in any, confirm string, out any) {
	b.Confirmed().Do(action, in, confirm, out)
}

func (b boss) Try(action string, in any, confirm string) (json.RawMessage, error) {
	return b.Confirmed().Try(action, in, confirm)
}

func (b boss) Refused(action string, in any, confirm, code string) *fault.Fault {
	return b.Confirmed().Refused(action, in, confirm, code)
}

func digest(n string) string { return "@sha256:" + strings.Repeat(n, 64) }

// file is a description with a page and a database.
func file(web, more string) string {
	return `services:
  web:
    image: example.org/notes:` + web + digest("a") + `
    restart: unless-stopped
    mem_limit: 128m
    environment:
      DATABASE: postgres://notes:${DB_PASSWORD}@db:5432/notes
      ADMIN: ${ADMIN_PASSWORD}
      URL: ${NOVA_URL}
` + more + `    depends_on:
      db:
        condition: service_healthy
    healthcheck:
      test: ["CMD", "/notes", "check"]
  db:
    image: postgres:18` + digest("b") + `
    restart: unless-stopped
    mem_limit: 128m
    environment:
      POSTGRES_PASSWORD: ${DB_PASSWORD}
    volumes:
      - data:/var/lib/postgresql
    healthcheck:
      test: ["CMD", "pg_isready"]
volumes:
  data:
`
}

func version(n, day string, small bool, changes ...shelf.Change) shelf.Version {
	return shelf.Version{Version: n, Date: day, Small: small, Changes: append([]shelf.Change{}, changes...), Compose: file(n, "")}
}

func notes(versions ...shelf.Version) shelf.Entry {
	return shelf.Entry{ID: "notes", Name: "Notes", Icon: "note", Purpose: "for writing notes together", Words: []string{"notes", "wiki"}, Licence: "MIT",
		Home: "https://example.org", Source: "https://example.org/source", People: 5, Arch: []string{machine()}, Web: shelf.Web{Service: "web", Port: 8080},
		Secrets: []shelf.Secret{{Name: "DB_PASSWORD", Length: 32}, {Name: "ADMIN_PASSWORD", Length: 20}},
		Account: shelf.Account{Kind: shelf.Generated, User: "admin", Secret: "ADMIN_PASSWORD", Text: "Sign in with it."}, Versions: versions}
}

func (b *bed) offer(l ...shelf.Entry) {
	b.m.mu.Lock()
	defer b.m.mu.Unlock()
	b.m.list = &shown{List: shelf.List{Serial: 1, Day: b.time.Format(time.DateOnly), Entries: l}, Origin: "nova"}
}

func start(t *testing.T, more ...func(*core.Kernel) error) *bed {
	t.Helper()
	return startIn(t, prjtest.Options{}, &dock{rows: map[string]*api.Container{}, volumes: map[string]string{}, owners: map[string]string{}}, more...)
}

func startIn(t *testing.T, o prjtest.Options, d *dock, more ...func(*core.Kernel) error) *bed {
	t.Helper()
	b := &bed{t: t, d: d, time: time.Now()}
	o.Also = append([]func(*core.Kernel) error{ctr.Register, dom.Register, func(k *core.Kernel) (err error) {
		if b.m, err = New(k); err == nil {
			b.m.ports = func() map[int]bool { return map[int]bool{18100: true} }
			b.m.now = func() time.Time { return b.time }
		}
		return err
	}}, more...)
	b.Bed = prjtest.Start(t, o)
	d.register(b.Broker)
	b.boss = boss{b.As("Owner")}
	if _, err := b.boss.Try("containers.connect", map[string]string{"engine": "docker", "use": "full"}, "Docker"); err != nil {
		t.Fatal(err)
	}
	x, err := b.m.ctr()
	if err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(20 * time.Second); len(x.AppEngines()) == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no engine")
		}
	}
	return b
}

func (b *bed) tryInstall(in InstallIn) (*record, core.JobInfo) {
	b.t.Helper()
	var out InstallOut
	b.boss.Do("store.install", in, in.Name, &out)
	j := b.End(out.Job.ID)
	r, _ := b.m.get(b.t.Context(), out.App)
	return r, j
}

// installed brings Notes 1.0.0 to the server and some data into it.
func (b *bed) installed() *record {
	b.t.Helper()
	b.offer(notes(version("1.0.0", "2026-01-01", false)))
	r, j := b.tryInstall(InstallIn{Entry: "notes", Version: "1.0.0", Name: "notes"})
	if j.State != "succeeded" {
		b.t.Fatalf("%v", j.Error)
	}
	b.d.write(r.Volumes["data"], "first")
	return r
}

func (b *bed) do(action string, in any) core.JobInfo {
	b.t.Helper()
	return b.Job(b.boss.Confirmed(), action, in, "notes")
}

func (b *bed) good(action string, in any) core.JobInfo {
	b.t.Helper()
	j := b.do(action, in)
	if j.State != "succeeded" {
		b.t.Fatalf("%s: %v", action, j.Error)
	}
	return j
}

func (b *bed) read(id string) *record {
	b.t.Helper()
	r, err := b.m.get(b.t.Context(), id)
	if err != nil {
		b.t.Fatal(err)
	}
	return r
}

func (b *bed) count(table string) (n int) {
	b.t.Helper()
	if err := b.DB().QueryRow(`SELECT count(*) FROM ` + table).Scan(&n); err != nil {
		b.t.Fatal(err)
	}
	return n
}

// empty checks that nothing is left of any application.
func (b *bed) empty() {
	b.t.Helper()
	if c, v := b.d.state(); len(c)+len(v) != 0 {
		b.t.Errorf("left at the engine: %v %v", c, v)
	}
	for _, x := range []string{"app_installed", "app_snap", "prj_projects", "scr_secrets", "ctr_stack", "ctr_stay"} {
		if n := b.count(x); n != 0 {
			b.t.Errorf("%d rows left in %s", n, x)
		}
	}
}

// pack writes one file, as a volume with a text.
func pack(w io.Writer, text string) error {
	t := tar.NewWriter(w)
	if err := t.WriteHeader(&tar.Header{Name: "text", Mode: 0o600, Size: int64(len(text))}); err != nil {
		return err
	}
	if _, err := t.Write([]byte(text)); err != nil {
		return err
	}
	return t.Close()
}

func unpack(r io.Reader) (string, error) {
	t := tar.NewReader(r)
	if _, err := t.Next(); err != nil {
		return "", err
	}
	b, err := io.ReadAll(t)
	return string(b), err
}

func idle(b *bed) bool {
	l, err := b.Jobs.List(b.t.Context(), `WHERE ended_at=''`)
	return err == nil && len(l) == 0
}
