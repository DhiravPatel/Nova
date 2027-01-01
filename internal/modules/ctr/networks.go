package ctr

import (
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

// Networks (CTR-20): which containers reach each other, and why not.

func (m *Module) registerNetworks(read func(name, feature string) core.Action) {
	k := m.k
	core.Handle(k, read("networks.list", "CTR-20"), m.networkList)
	core.Handle(k, core.Action{Name: "networks.create", Feature: "CTR-20"}, m.networkCreate)
	core.Handle(k, core.Action{Name: "networks.remove", Feature: "CTR-20"}, m.networkRemove)
	core.Handle(k, core.Action{Name: "networks.join", Feature: "CTR-20"}, func(c *core.Ctx, in JoinIn) (struct{}, error) { return m.networkJoin(c, in, false) })
	core.Handle(k, core.Action{Name: "networks.leave", Feature: "CTR-20"}, func(c *core.Ctx, in JoinIn) (struct{}, error) { return m.networkJoin(c, in, true) })
	// It starts a small program beside the container, and changes nothing.
	core.Handle(k, core.Action{Name: "networks.test", Feature: "CTR-20", Timeout: time.Minute}, m.networkTest)
}

type NetView struct {
	api.Net
	// InProject is the identity of the project to which it belongs.
	InProject string `json:"inProject,omitempty"`
}

type networksOut struct {
	Networks []NetView `json:"networks"`
}

func (v *NetView) at(engine string) core.Object {
	return core.Object{Kind: "network", ID: engine + "/" + v.Name, Name: v.Name, Project: v.InProject}
}

func (m *Module) networkViews(c *core.Ctx, engine string) ([]NetView, error) {
	l, err := core.Call[[]api.Net](c, c.Broker(), api.OpNetworks, api.ImagesIn{Engine: engine})
	if err != nil {
		return nil, err
	}
	stacks, err := m.stackProjects(c, engine)
	if err != nil {
		return nil, err
	}
	out := []NetView{}
	for _, n := range l {
		v := NetView{Net: n, InProject: n.Owner}
		switch {
		case v.InProject != "" || n.Common || n.Server:
		case n.Release != nil:
			if d, ok := core.Use[releases](m.k, "dep"); ok {
				v.InProject = d.ProjectOf(n.Release.App)
			}
		default:
			if v.InProject = stacks[n.Project]; v.InProject == "" {
				v.InProject = m.projectOfMembers(n.Members)
			}
		}
		out = append(out, v)
	}
	return out, nil
}

// projectOfMembers is the project to which all members belong, if it is one.
func (m *Module) projectOfMembers(l []api.Member) (p string) {
	for _, x := range l {
		r, _, ok := m.row(x.Engine, x.ID)
		if !ok {
			return ""
		}
		q := m.place(&r).Project
		if q == "" || p != "" && p != q {
			return ""
		}
		p = q
	}
	return p
}

func (m *Module) networkList(c *core.Ctx, in EngineIn) (out networksOut, err error) {
	out.Networks = []NetView{}
	if _, err := m.known(in.Engine); err != nil {
		return out, err
	}
	l, err := m.networkViews(c, in.Engine)
	if err != nil {
		return out, err
	}
	whole := c.MayAll("containers.read")
	for _, v := range l {
		if !whole {
			v.Members = slices.DeleteFunc(slices.Clone(v.Members), func(x api.Member) bool {
				r, _, ok := m.row(x.Engine, x.ID)
				return !ok || !m.may(c, "containers.read", &r)
			})
			if len(v.Members) == 0 && !sees(c, "containers.read", v.at(in.Engine)) {
				continue
			}
		}
		out.Networks = append(out.Networks, v)
	}
	return out, nil
}

// NetRef names a network by its identity and by the name that was seen.
type NetRef struct {
	api.NetRef
}

func (r NetRef) Object() core.Object {
	return core.Object{Kind: "network", ID: r.ID, Name: r.Name}
}

func (m *Module) network(c *core.Ctx, r NetRef) (v NetView, err error) {
	if err := m.usable(r.Engine); err != nil {
		return v, err
	}
	l, err := m.networkViews(c, r.Engine)
	if err != nil {
		return v, err
	}
	i := slices.IndexFunc(l, func(v NetView) bool { return v.ID == r.ID && v.Name == r.Name })
	if i < 0 || !sees(c, "networks.manage", l[i].at(r.Engine)) {
		return v, fault.NotFound()
	}
	return l[i], nil
}

type NetCreateIn struct {
	Engine string `json:"engine"`
	Name   string `json:"name"`
	// Range of addresses; empty lets the engine choose a free one.
	Range string `json:"range,omitempty"`
	// Internal: no way out of it.
	Internal bool   `json:"internal,omitempty"`
	Project  string `json:"project,omitempty"`
}

func (i NetCreateIn) Object() core.Object {
	return core.Object{Kind: "network", ID: i.Engine + "/" + i.Name, Name: i.Name, Project: i.Project}
}

func (m *Module) networkCreate(c *core.Ctx, in NetCreateIn) (out api.NetRef, err error) {
	if err := m.usable(in.Engine); err != nil {
		return out, err
	}
	if err := m.mayUse(c, "networks.manage", in.Project); err != nil {
		return out, err
	}
	out, err = core.Call[api.NetRef](c, c.Broker(), api.OpNetworkMake, api.NetMakeIn{Engine: in.Engine, Name: in.Name, Range: in.Range, Internal: in.Internal, Project: in.Project})
	if err != nil {
		return out, err
	}
	c.Note("range", in.Range)
	c.Note("internal", in.Internal)
	m.networkChanged(c, in.Object(), []string{})
	return out, nil
}

func (m *Module) networkChanged(c *core.Ctx, o core.Object, members []string) {
	c.Note("members", members)
	c.EmitFor("network.changed", o, core.Data{"network": o.Name, "members": members})
}

func (m *Module) networkRemove(c *core.Ctx, in NetRef) (none struct{}, err error) {
	v, err := m.network(c, in)
	if err != nil {
		return none, err
	}
	if n := len(v.Members); n > 0 {
		l := []string{}
		for _, x := range v.Members {
			l = append(l, x.Name)
		}
		f := fault.Spec("CTR-20-E2").With("containers", m.seen(c, in.Engine, l))
		f.Message = count(n, "container") + " " + map[bool]string{true: "is", false: "are"}[n == 1] + " connected."
		return none, f
	}
	if _, err := core.Call[struct{}](c, c.Broker(), api.OpNetworkDrop, in.NetRef); err != nil {
		return none, err
	}
	m.networkChanged(c, v.at(in.Engine), []string{})
	return none, nil
}

type JoinIn struct {
	NetRef
	Container api.Ref `json:"container"`
	// Aliases are more names by which others in the network find it.
	Aliases []string `json:"aliases,omitempty"`
	// Reason of an administrator, where the guard asks for one.
	Reason string `json:"reason,omitempty"`
}

func (m *Module) networkJoin(c *core.Ctx, in JoinIn, leave bool) (none struct{}, err error) {
	v, err := m.network(c, in.NetRef)
	if err != nil {
		return none, err
	}
	r, err := m.rowFor(c, in.Container)
	if err != nil {
		return none, err
	}
	if c.Person != nil && !m.may(c, "networks.manage", &r) {
		return none, fault.NotFound()
	}
	if err := m.ours(&r); err != nil {
		return none, err
	}
	if in.Reason != "" {
		if in.Reason, err = reasonOf(in.Reason); err != nil {
			return none, err
		}
		c.Note("reason", in.Reason)
	}
	w := m.who(c, in.Reason, false)
	w.Except = m.excepted(r.ID)
	if _, err := core.Call[struct{}](c, c.Broker(), api.OpNetworkJoin, api.JoinIn{NetRef: in.NetRef.NetRef, Container: in.Container, Leave: leave, Aliases: in.Aliases, Rules: m.facts(c), Who: w}); err != nil {
		return none, err
	}
	members := []string{}
	for _, x := range v.Members {
		if x.ID != r.ID {
			members = append(members, x.Name)
		}
	}
	if !leave {
		members = append(members, r.Name)
	}
	slices.Sort(members)
	c.Note("container", r.Name)
	m.networkChanged(c, v.at(in.Engine), members)
	return none, nil
}

type NetTestIn struct {
	From api.Ref `json:"from"`
	To   api.Ref `json:"to"`
	// Host is a name of the other one; its own name if empty.
	Host string `json:"host,omitempty"`
	Port int    `json:"port"`
}

func (i NetTestIn) Object() core.Object {
	return core.Object{Kind: "container", ID: i.From.ID, Name: i.From.Name}
}

func (m *Module) networkTest(c *core.Ctx, in NetTestIn) (out api.NetTestOut, err error) {
	for _, x := range []api.Ref{in.From, in.To} {
		r, err := m.rowFor(c, x)
		if err != nil {
			return out, err
		}
		if c.Person != nil && !m.may(c, "networks.manage", &r) {
			return out, fault.NotFound()
		}
	}
	c.Note("to", in.To.Name)
	c.Note("port", in.Port)
	return core.Call[api.NetTestOut](c, c.Broker(), api.OpNetworkTest, api.NetTestIn{From: in.From, To: in.To, Host: strings.TrimSpace(in.Host), Port: in.Port})
}
