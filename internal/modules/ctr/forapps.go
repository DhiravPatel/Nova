package ctr

import (
	"cmp"
	"context"
	"io"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/looker"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

// What the App store needs besides StackApply and StackRemove (APP). The
// caller has checked the right of the person.

// AppEngines are the engines that NOVA may change, the first choice first.
func (m *Module) AppEngines() []string {
	return slices.DeleteFunc(m.kinds(), func(k string) bool { return m.usable(k) != nil })
}

// AppFresh looks at the engine itself: the rows follow its events, and work that
// begins right after other work must not trust them.
func (m *Module) AppFresh(c *core.Ctx, kind string) error {
	m.mu.Lock()
	e := m.engines[kind]
	m.mu.Unlock()
	if e == nil {
		return m.usable(kind)
	}
	return m.readAll(c, e)
}

// AppParts are the containers of a stack, by service.
func (m *Module) AppParts(engine, stack string) (out []Row) {
	m.every(func(r *Row) {
		if r.Engine == engine && r.Project == stack && r.Release == nil && !r.Kept {
			out = append(out, *r)
		}
	})
	slices.SortFunc(out, func(a, b Row) int { return strings.Compare(a.Service, b.Service) })
	return out
}

// AppHalt stops what runs of a stack, those first that need the others, and
// returns it for AppResume.
func (m *Module) AppHalt(c *core.Ctx, engine, stack string) (halted []Row, err error) {
	if err := cmp.Or(m.usable(engine), m.AppFresh(c, engine)); err != nil {
		return nil, err
	}
	by := "NOVA"
	if c.Person != nil {
		by = c.Person.Name
	}
	left := slices.DeleteFunc(m.AppParts(engine, stack), func(r Row) bool { return r.Status != "running" && r.Status != "restarting" })
	for len(left) > 0 {
		i := slices.IndexFunc(left, func(r Row) bool {
			return !slices.ContainsFunc(left, func(o Row) bool { return slices.Contains(o.DependsOn, r.Service) })
		})
		i = max(i, 0) // a circle cannot be made, but must not hang either
		m.planned(left[i].ID, by)
		if _, err := m.verb(c, &left[i], "stop"); err != nil {
			return halted, err
		}
		halted, left = append(halted, left[i]), slices.Delete(left, i, i+1)
	}
	return halted, nil
}

// AppResume starts again what AppHalt has stopped.
func (m *Module) AppResume(c *core.Ctx, halted []Row) (err error) {
	c = c.With(context.WithoutCancel(c))
	for _, r := range slices.Backward(halted) {
		if _, e := m.verb(c, &r, "start"); e != nil {
			err = cmp.Or(err, e)
		}
	}
	return err
}

// AppVolumes tells the size of volumes. Those that are gone are left out.
func (m *Module) AppVolumes(c *core.Ctx, engine string, names []string) (map[string]int64, error) {
	out := map[string]int64{}
	if len(names) == 0 {
		return out, nil
	}
	l, err := core.Call[api.VolumesOut](c, c.Broker(), api.OpVolumes, api.VolumesIn{Engine: engine, Names: names, Sizes: true})
	for _, v := range l.Volumes {
		if slices.Contains(names, v.Name) {
			out[v.Name] = v.Size
		}
	}
	return out, err
}

// AppCopy copies a volume of a stack that stands still. The copy belongs to
// the same stack.
func (m *Module) AppCopy(c *core.Ctx, engine, from, to, project string) error {
	_, err := core.Call[looker.Out](c, c.Broker(), api.OpVolumeCopy, api.VolumeCopyIn{VolumeIn: api.VolumeIn{Engine: engine, Name: from}, To: to, Project: project, Same: true})
	return err
}

// AppDrop removes volumes. One that is gone already is fine.
func (m *Module) AppDrop(c *core.Ctx, engine string, names ...string) (err error) {
	c = c.With(context.WithoutCancel(c))
	for _, n := range names {
		if _, e := core.Call[struct{}](c, c.Broker(), api.OpVolumeDrop, api.VolumeIn{Engine: engine, Name: n}); e != nil && fault.From(e).Status != 404 {
			err = cmp.Or(err, e)
			continue
		}
		err = cmp.Or(err, m.exec1(c, `DELETE FROM ctr_stay WHERE engine=? AND kind=? AND id=?`, engine, api.CleanVolumes, n))
	}
	return err
}

// AppKeep protects volumes that no container uses for a while from cleaning up.
func (m *Module) AppKeep(c *core.Ctx, engine string, names ...string) (err error) {
	for _, n := range names {
		err = cmp.Or(err, m.exec1(c, `INSERT OR IGNORE INTO ctr_stay VALUES (?,?,?,?,?)`, engine, api.CleanVolumes, n, core.Now(), "App store"))
	}
	return err
}

// AppPack writes a volume that nobody uses at the moment as a tar archive.
func (m *Module) AppPack(c *core.Ctx, engine, volume string, to io.Writer) error {
	call, err := core.Open(c, c.Broker(), api.OpVolumePack, api.VolumeIn{Engine: engine, Name: volume})
	if err != nil {
		return err
	}
	defer call.Close()
	if _, err := call.Recv(); err != nil { // looker.Out
		return err
	}
	if _, err := io.Copy(to, call.Reader()); err != nil {
		return err
	}
	_, err = call.Result()
	return err
}

// AppUnpack makes a volume of a stack from an archive.
func (m *Module) AppUnpack(c *core.Ctx, in api.VolumeUnpackIn, from io.Reader) error {
	call, err := core.Open(c, c.Broker(), api.OpVolumeUnpack, in)
	if err != nil {
		return err
	}
	defer call.Close()
	src := &halfway{r: from}
	_, err = io.Copy(call, src)
	if src.err != nil { // the archive broke off; the broker takes the volume away
		return src.err
	}
	if err == nil {
		err = call.CloseSend()
	}
	if _, e := call.Recv(); e != nil && e != io.EOF { //nolint:errorlint // the plain end
		err = e // the reason of the other side says more
	}
	return err
}

// halfway keeps the error of a source apart from those of the other side, which
// would be waited for in vain.
type halfway struct {
	r   io.Reader
	err error
}

func (h *halfway) Read(p []byte) (int, error) {
	n, err := h.r.Read(p)
	if err != nil && err != io.EOF { //nolint:errorlint // the plain end
		h.err = err
	}
	return n, err
}

// Neighbour is a container of somebody else that reaches one of the stack.
type Neighbour struct {
	Name    string `json:"name"`
	Project string `json:"project,omitempty"`
	// Part is the service that it reaches, Why: network, variable.
	Part string `json:"part"`
	Why  string `json:"why"`
}

// AppNeighbours looks for containers that use parts of a stack: they sit in
// one of its networks, or a variable of theirs names a container of it.
func (m *Module) AppNeighbours(c *core.Ctx, engine, stack string) (out []Neighbour, err error) {
	if err := m.AppFresh(c, engine); err != nil {
		return nil, err
	}
	parts := m.AppParts(engine, stack)
	mine := func(name string) int { return slices.IndexFunc(parts, func(r Row) bool { return r.Name == name }) }
	seen := map[string]bool{}
	nets, err := core.Call[[]api.Net](c, c.Broker(), api.OpNetworks, api.ImagesIn{Engine: engine})
	if err != nil {
		return nil, err
	}
	for _, n := range nets {
		if n.Common || n.Server || !slices.ContainsFunc(n.Members, func(x api.Member) bool { return mine(x.Name) >= 0 }) {
			continue
		}
		for _, x := range n.Members {
			if x.Project == stack || mine(x.Name) >= 0 || seen[x.Name] {
				continue
			}
			seen[x.Name] = true
			out = append(out, Neighbour{Name: x.Name, Project: x.Project, Why: "network"})
		}
	}
	var others []Row
	m.every(func(r *Row) {
		if r.Engine == engine && r.Project != stack && r.Status == "running" && !r.Kept && !seen[r.Name] {
			others = append(others, *r)
		}
	})
	rules := m.facts(c)
	for _, r := range others {
		x, err := core.Call[api.Details](c, c.Broker(), api.OpInspect, api.InspectIn{Ref: r.ref(), Rules: rules})
		if err != nil {
			if c.Err() != nil {
				return out, err
			}
			continue // gone meanwhile
		}
		for _, v := range x.Variables {
			i := slices.IndexFunc(parts, func(p Row) bool { return namesHost(v.Value, p.Name) })
			if i >= 0 {
				out = append(out, Neighbour{Name: r.Name, Project: r.Project, Part: parts[i].Service, Why: "variable"})
				break
			}
		}
	}
	slices.SortFunc(out, func(a, b Neighbour) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// namesHost tells whether a value has a host name as a word of its own, as in
// postgres://wiki-db-1:5432/stats.
func namesHost(value, host string) bool {
	for rest := value; ; {
		i := strings.Index(rest, host)
		if i < 0 || host == "" {
			return false
		}
		end := i + len(host)
		word := func(b byte) bool {
			return b == '-' || b == '_' || b == '.' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
		}
		if (i == 0 || !word(rest[i-1])) && (end == len(rest) || !word(rest[end])) {
			return true
		}
		rest = rest[end:]
	}
}

// AppVersion is the version of a stack that was carried out last, 0 if there
// is none. StackApply wants it as Base.
func (m *Module) AppVersion(ctx context.Context, engine, name string) (int, error) {
	r, err := m.stackRow(ctx, engine, name)
	if err != nil || r == nil {
		return 0, err
	}
	return r.Version, nil
}

// AppTaken tells whether something at the engine already has the name of a
// stack: NOVA's own record, a container, or a volume that would be taken over.
func (m *Module) AppTaken(c *core.Ctx, engine, name string) (bool, error) {
	if n, err := m.AppVersion(c, engine, name); err != nil || n > 0 {
		return n > 0, err
	}
	l, err := core.Call[[]api.StackSeen](c, c.Broker(), api.OpStacks, api.StacksIn{Engine: engine})
	if err != nil {
		return false, err
	}
	if slices.ContainsFunc(l, func(x api.StackSeen) bool { return x.Name == name }) {
		return true, nil
	}
	v, err := core.Call[api.VolumesOut](c, c.Broker(), api.OpVolumes, api.VolumesIn{Engine: engine})
	return slices.ContainsFunc(v.Volumes, func(x api.Volume) bool { return strings.HasPrefix(x.Name, name+"_") }), err
}

// AppPorts are the ports that containers have on this server, also those of
// containers that stand still.
func (m *Module) AppPorts() map[int]bool {
	out := map[int]bool{}
	m.every(func(r *Row) {
		for _, p := range r.Ports {
			out[p.Port] = true
		}
	})
	return out
}

// AppCompany tells whether containers of somebody else than the stack belong to
// a project.
func (m *Module) AppCompany(project, engine, stack string) bool {
	var l []Row
	m.every(func(r *Row) { l = append(l, *r) })
	return slices.ContainsFunc(l, func(r Row) bool {
		return (r.Engine != engine || r.Project != stack) && m.place(&r).Project == project
	})
}
