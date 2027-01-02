package dom

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/fault"
	entry "github.com/nova-desktop/nova/internal/helper/entrance/api"
	"github.com/nova-desktop/nova/internal/modules/ctr"
)

// Beside a web server that was here before (DOM-10). Its files are read by the
// helper; Core only decides which addresses NOVA is responsible for.

type foundOut struct {
	Servers []entry.Server `json:"servers"`
	Holders []entry.Holder `json:"holders"`
	Offers  []string       `json:"offers"`
	Adopted []Adopted      `json:"adopted"`
}

// Adopted is a website of another web server that somebody adopted (INS-13).
// Without a project it was adopted alone.
type Adopted struct {
	Kind        string `json:"kind"`
	File        string `json:"file"`
	Line        int    `json:"line"`
	Project     string `json:"project,omitempty"`
	ProjectName string `json:"projectName,omitempty"`
}

// adopted only marks; what a person may do does not depend on it. A project
// that the person may not see is not named, and its mark neither.
func (m *Module) adopted(c *core.Ctx, l []entry.Server) []Adopted {
	out := []Adopted{}
	f, ok := core.Use[interface {
		Placed(kind, location string) (core.Object, bool)
	}](m.k, "ins.found")
	if !ok {
		return out
	}
	for _, s := range l {
		for _, x := range s.Sites {
			if o, ok := f.Placed("websites", entrance.SiteKey(s.Kind, x.File, x.Names, x.Ports)); ok && (o.ID == "" || c.Sees(o)) {
				out = append(out, Adopted{s.Kind, x.File, x.Line, o.ID, o.Name})
			}
		}
	}
	return out
}

// kindIn is about the whole entrance, so there is no address to name.
type kindIn struct {
	Kind string `json:"kind"`
}

func (in kindIn) Object() core.Object { return webServer(in.Kind) }

func webServer(kind string) core.Object {
	return core.Object{Kind: "proxy", ID: kind, Name: "Web server"}
}

type roleIn struct {
	kindIn
	Role string `json:"role"`
}
type roleOut struct {
	Entrance Entrance `json:"entrance"`
}
type compareIn struct {
	Kind string `json:"kind"`
	File string `json:"file"`
}
type compared struct {
	Before []entrance.FoundSite `json:"before"`
	After  []Address            `json:"after"`
}
type adoptIn struct {
	compareIn
	Names []string `json:"names"`
}

func (in adoptIn) Object() core.Object {
	o := core.Object{Kind: "address"}
	if len(in.Names) > 0 {
		o.Name = in.Names[0]
	}
	return o
}

type returnIn struct {
	Address string `json:"address"`
	Name    string `json:"name"`
}

func (in returnIn) Object() core.Object {
	return core.Object{Kind: "address", ID: in.Address, Name: in.Name}
}

func (m *Module) entranceActions() {
	core.Handle(m.k, core.Action{Name: "domains.find", Feature: "DOM-10", Permission: "domains.read", Risk: core.View}, func(c *core.Ctx, _ struct{}) (foundOut, error) {
		l, err := m.lookAt(c, true)
		if err != nil {
			return foundOut{[]entry.Server{}, []entry.Holder{}, []string{}, []Adopted{}}, err
		}
		servers := m.withContainers(c, l.Servers)
		return foundOut{servers, l.Holders, l.Offers, m.adopted(c, servers)}, nil
	})
	core.Handle(m.k, core.Action{Name: "domains.entrance.install", Feature: "DOM-10"}, m.install10)
	core.Handle(m.k, core.Action{Name: "domains.entrance.role", Feature: "DOM-10", Timeout: 2 * time.Minute}, m.setRole)
	core.Handle(m.k, core.Action{Name: "domains.entrance.compare", Feature: "DOM-10", Risk: core.View}, func(c *core.Ctx, in compareIn) (compared, error) {
		out := compared{Before: []entrance.FoundSite{}, After: []Address{}}
		l, sites, _, err := m.translate(c, in)
		if err != nil {
			return out, err
		}
		a := m.around()
		out.Before = append(out.Before, sites...)
		for _, r := range l {
			out.After = append(out.After, m.view(c, r, a))
		}
		return out, nil
	})
	core.Handle(m.k, core.Action{Name: "domains.entrance.adopt", Feature: "DOM-10"}, m.adopt)
	core.Handle(m.k, core.Action{Name: "domains.entrance.return", Feature: "DOM-10"}, m.giveBack)
}

var serverNames = map[string]string{entrance.Caddy: "Caddy", entrance.Nginx: "nginx", entrance.Apache: "Apache", entrance.Traefik: "Traefik"}

func (m *Module) entranceView(l entry.Look) Entrance {
	if s := serving(l); s != nil {
		return Entrance{Kind: s.Kind, Name: serverNames[s.Kind], Version: s.Version, Role: s.Role, Running: s.Running, Installed: s.Installed, Can: s.Can, Broken: s.Broken}
	}
	e := Entrance{Role: entry.Watch, Can: []string{}}
	for _, h := range l.Holders {
		if h.Container == "" && slices.ContainsFunc(l.Servers, func(s entry.Server) bool { return s.Unit == h.Unit }) {
			continue // it is in the list, so NOVA can work beside it
		}
		where := h.Unit
		if h.Container != "" {
			where = "container " + h.Container
			if x, ok := m.containers(); ok {
				doors, _ := x.Doors()
				for _, d := range doors {
					if d.ID == h.Container || len(h.Container) >= 12 && strings.HasPrefix(d.ID, h.Container) {
						where = "container " + d.Name
					}
				}
			}
		}
		if where == "" {
			where = "port " + strconv.Itoa(h.Port)
		}
		e.Elsewhere = &Elsewhere{h.Program, where}
		break
	}
	return e
}

// ---- web servers in containers ------------------------------------------------------------

var hostRule = regexp.MustCompile(`(?i)\bHost\(([^)]*)\)`)
var hostName = regexp.MustCompile("[`\"']([^`\"']{1,253})[`\"']")

// withContainers adds web servers in containers that hold the public ports.
// Traefik tells its addresses in the labels of the other containers. All of
// this is only looked at.
func (m *Module) withContainers(c *core.Ctx, l []entry.Server) []entry.Server {
	out := slices.Clone(l)
	if out == nil {
		out = []entry.Server{}
	}
	x, ok := m.containers()
	if !ok || c.Person != nil && !c.MayAll("containers.read") {
		return out
	}
	doors, _ := x.Doors()
	for _, d := range doors {
		if !d.Running || !slices.ContainsFunc(d.Ports, func(p api.Port) bool { return p.Port == 80 || p.Port == 443 }) {
			continue
		}
		kind := ""
		image, _, _ := strings.Cut(d.Image[strings.LastIndexByte(d.Image, '/')+1:], ":")
		for word, k := range map[string]string{"traefik": entrance.Traefik, "caddy": entrance.Caddy, "nginx": entrance.Nginx, "httpd": entrance.Apache} {
			if strings.Contains(image, word) {
				kind = k
			}
		}
		if kind == "" {
			continue
		}
		s := entry.Server{Kind: kind, Unit: d.Name, Running: true, Config: "container " + d.Name, Role: entry.Watch, Sites: []entrance.FoundSite{}, Open: []entry.Closed{}, Can: []string{}}
		if kind == entrance.Traefik {
			s.Sites = m.labelled(c, x, doors)
		}
		out = append(out, s)
	}
	return out
}

const labelsFor = time.Minute

// labelled reads the addresses that containers ask Traefik for.
func (m *Module) labelled(ctx context.Context, x Containers, doors []ctr.Door) []entrance.FoundSite {
	m.lmu.Lock()
	if m.now().Sub(m.labelsAt) < labelsFor {
		defer m.lmu.Unlock()
		return slices.Clone(m.labels)
	}
	m.lmu.Unlock()
	out := []entrance.FoundSite{}
	limit, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for i, d := range doors {
		if !d.Running || i >= 200 {
			continue
		}
		_, labels, err := x.Inner(limit, d)
		if err != nil {
			continue
		}
		out = append(out, traefikSites(d.Name, labels)...)
	}
	m.lmu.Lock()
	m.labels, m.labelsAt = slices.Clone(out), m.now()
	m.lmu.Unlock()
	return out
}

func traefikSites(name string, labels map[string]string) []entrance.FoundSite {
	out := []entrance.FoundSite{}
	inside := ""
	keys := make([]string, 0, len(labels))
	for k, v := range labels {
		if strings.HasPrefix(k, "traefik.http.services.") && strings.HasSuffix(k, ".loadbalancer.server.port") {
			inside = ":" + v
		}
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		router, ours := strings.CutPrefix(k, "traefik.http.routers.")
		router, rule := strings.CutSuffix(router, ".rule")
		if !ours || !rule {
			continue
		}
		f := entrance.FoundSite{File: "container " + name, Names: []string{}, Ports: []int{80}, Targets: []string{name + inside},
			Special: &entrance.Unread{File: "container " + name, Text: clip(k+"="+labels[k], 200)}}
		for _, h := range hostRule.FindAllStringSubmatch(labels[k], 20) {
			for _, n := range hostName.FindAllStringSubmatch(h[1], 20) {
				if s, err := entrance.ASCII(n[1]); err == nil && !slices.Contains(f.Names, s) {
					f.Names = append(f.Names, s)
				}
			}
		}
		pre := "traefik.http.routers." + router + ".tls"
		if slices.ContainsFunc(keys, func(s string) bool { return s == pre && labels[s] != "false" || strings.HasPrefix(s, pre+".") }) {
			f.Ports = []int{443}
		}
		if len(f.Names) > 0 {
			out = append(out, f)
		}
	}
	return out
}

// ---- install and role ------------------------------------------------------------------------

func (m *Module) install10(c *core.Ctx, in kindIn) (core.JobInfo, error) {
	l, err := m.lookAt(c, true)
	if err != nil {
		return core.JobInfo{}, err
	}
	if serving(l) != nil {
		return core.JobInfo{}, fault.New(409, "DOM-JOINED", "NOVA already works with a web server.", "Use the present one.")
	}
	if !slices.Contains(l.Offers, in.Kind) {
		return core.JobInfo{}, fault.New(409, "DOM-NOT-OFFERED", "This web server cannot be installed on this server now.", "Look for web servers again.")
	}
	c.Note("server", in.Kind)
	c.Note("role", entry.Replace)
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "domains.entrance.install", Title: "Install " + serverNames[in.Kind], Object: webServer(in.Kind), Locks: []string{"entrance"}, Heavy: true}, func(j *core.Job) (any, error) {
		if err := m.runInstall(j, in.Kind); err != nil {
			m.forgetEntrance()
			return nil, err
		}
		m.forgetEntrance()
		j.Step("Testing it")
		if err := m.settle(j.Ctx); err != nil {
			return nil, err
		}
		j.EmitFor("proxy.adopted", webServer(in.Kind), core.Data{"server": in.Kind, "role": entry.Replace})
		return struct{}{}, nil
	})
}

func (m *Module) runInstall(j *core.Job, kind string) error {
	call, err := core.Open(j.Ctx, j.Helper(), entry.OpInstall, entry.InstallIn{Kind: kind})
	if err != nil {
		return err
	}
	defer call.Close()
	words := map[string]string{"packages": "Fetching the packages", "settings": "Writing the settings", "start": "Starting it"}
	for done := false; ; {
		f, err := call.Recv()
		if errors.Is(err, io.EOF) {
			if !done {
				return fault.Unavailable("The privileged helper")
			}
			return nil
		}
		if err != nil {
			return err
		}
		if f.Message == nil {
			continue
		}
		var s entry.Step
		if err := json.Unmarshal(f.Message, &s); err != nil {
			return err
		}
		if s.Step != "" {
			w := words[s.Step]
			if w == "" {
				w = s.Step
			}
			j.Step(w)
		}
		if s.Line != "" {
			j.Logf("%s", s.Line)
		}
		done = done || s.Done
	}
}

func brokenBefore(s entry.Server) *fault.Fault {
	f := fault.Spec("DOM-10-E2").With("file", s.Broken.File).With("line", s.Broken.Line).WithDetail(s.Broken.Text)
	f.Next = "Correct the settings in " + s.Broken.File + " first."
	return f
}

func (m *Module) setRole(c *core.Ctx, in roleIn) (out roleOut, err error) {
	if in.Role != entry.Watch && in.Role != entry.Add {
		return out, fault.Invalid("role", "Choose watch or add. NOVA replaces a web server only by installing one, or address by address.")
	}
	l, err := m.lookAt(c, true)
	if err != nil {
		return out, err
	}
	i := slices.IndexFunc(l.Servers, func(s entry.Server) bool { return s.Kind == in.Kind })
	if i < 0 {
		return out, fault.New(404, "DOM-NO-SERVER", "This web server is not on this server any more.", "Look for web servers again.")
	}
	s := l.Servers[i]
	c.Note("server", in.Kind)
	c.Note("role", in.Role)
	switch {
	case s.Role == in.Role || in.Role == entry.Add && s.Role == entry.Replace:
		out.Entrance = m.entranceView(l)
		return out, nil
	case in.Role == entry.Add:
		if s.Broken != nil {
			return out, brokenBefore(s)
		}
		if serving(l) != nil {
			return out, fault.New(409, "DOM-JOINED", "NOVA already works with another web server.", "Take NOVA out of that one first.")
		}
		if _, err := core.Call[entry.Server](c, c.Helper(), entry.OpJoin, entry.JoinIn{Kind: in.Kind}); err != nil {
			return out, err
		}
		m.forgetEntrance()
		if err := m.settle(c); err != nil {
			// A web server that does not take the first state stays as it was.
			_, left := core.Call[struct{}](c.With(context.WithoutCancel(c)), c.Helper(), entry.OpPart, struct{}{})
			m.forgetEntrance()
			return out, errors.Join(err, left)
		}
	default:
		// The turn keeps an address from arriving in this moment.
		err := func() error {
			m.turn.Lock()
			defer m.turn.Unlock()
			for _, r := range m.list() {
				if r.State != off {
					return fault.New(409, "DOM-IN-USE", "NOVA still has addresses at this web server.", "Disconnect them or give them back first.")
				}
			}
			_, err := core.Call[struct{}](c, c.Helper(), entry.OpPart, struct{}{})
			return err
		}()
		m.forgetEntrance()
		if err != nil {
			return out, err
		}
	}
	if l, err = m.lookAt(c, true); err != nil {
		return out, err
	}
	c.EmitFor("proxy.adopted", webServer(in.Kind), core.Data{"server": in.Kind, "role": in.Role})
	out.Entrance = m.entranceView(l)
	return out, nil
}

// ---- taking over -------------------------------------------------------------------------------

func special(file string, line int, text string) *fault.Fault {
	f := fault.Spec("DOM-10-E1").With("file", file).With("line", line)
	f.Next = "The file stays untouched. Open it in the editor to change it."
	if text != "" {
		f = f.With("text", text)
	}
	return f
}

// translate makes records of all addresses in one file, without changing
// anything. encrypted holds the ids of those that have a certificate.
func (m *Module) translate(c *core.Ctx, in compareIn) (l []*record, sites []entrance.FoundSite, e *entry.Server, err error) {
	look, err := m.lookAt(c, true)
	if err != nil {
		return nil, nil, nil, err
	}
	i := slices.IndexFunc(look.Servers, func(s entry.Server) bool { return s.Kind == in.Kind })
	if i < 0 {
		return nil, nil, nil, fault.New(404, "DOM-NO-SERVER", "This web server is not on this server any more.", "Look for web servers again.")
	}
	s := look.Servers[i]
	if s.Role == entry.Watch {
		return nil, nil, nil, fault.New(409, "DOM-ONLY-WATCHING", "NOVA only watches this web server.", "Let NOVA add its addresses there first.")
	}
	if s.Broken != nil {
		return nil, nil, nil, brokenBefore(s)
	}
	for _, f := range s.Sites {
		if f.File == in.File {
			sites = append(sites, f)
		}
	}
	if len(sites) == 0 {
		return nil, nil, nil, fault.New(404, "DOM-FILE-GONE", "This file no longer holds an address.", "Look for present addresses again.")
	}
	by := ""
	if c.Person != nil {
		by = c.Person.Name
	}
	for _, f := range sites {
		if f.As == nil {
			t, line := "", f.Line
			if f.Special != nil {
				t, line = f.Special.Text, f.Special.Line
			}
			return nil, nil, nil, special(in.File, line, t)
		}
		if !slices.Contains(f.Ports, 443) {
			// Usually it only leads to the encrypted one, which NOVA does by itself.
			if whole := slices.ContainsFunc(sites, func(o entrance.FoundSite) bool {
				return slices.Contains(o.Ports, 443) && !slices.ContainsFunc(f.Names, func(n string) bool { return !slices.Contains(o.Names, n) })
			}); whole {
				continue
			}
			return nil, nil, nil, fault.New(409, "DOM-ADOPT-PLAIN", "“"+first(f.Names)+"” has no certificate, and NOVA only answers encrypted. Taking it over would interrupt it.", "Set up encryption there first, or connect the name again with NOVA.").With("file", in.File).With("line", f.Line)
		}
		r := &record{ID: core.NewID(), Names: slices.Clone(f.As.Names), ToMain: f.As.ToMain, State: works, Since: core.Now(), Routes: []Route{}, Redirects: len(f.As.Redirects), Record: true, Notice: none,
			Protection: protection{Kind: none}, File: in.File, Kind: in.Kind, At: core.Now(), By: by}
		if c.Person != nil {
			r.Person = c.Person.ID
		}
		if len(r.Names) == 0 {
			return nil, nil, nil, special(in.File, f.Line, "")
		}
		for _, q := range f.As.Routes {
			x := Route{ID: core.NewID(), Path: q.Path, Strip: q.Strip}
			ways, ok := fromWeb(q.Target)
			if !ok {
				return nil, nil, nil, special(in.File, f.Line, strings.Join(f.Targets, ", "))
			}
			x.setWays(ways)
			r.Routes = append(r.Routes, x)
		}
		if len(r.Routes) == 0 {
			return nil, nil, nil, special(in.File, f.Line, "")
		}
		l = append(l, r)
	}
	return l, sites, &s, nil
}

func first(l []string) string {
	if len(l) == 0 {
		return "This address"
	}
	return l[0]
}

// fromWeb turns a target of the web server into one that people choose. What
// NOVA could not keep exactly is not translated.
func fromWeb(t entrance.Target) ([]Way, bool) {
	switch t.Kind {
	case entrance.Folder:
		return []Way{{Target: Target{Kind: folder, Folder: t.Folder, Whole: t.Whole}, Weight: 1}}, true
	case entrance.Leads:
		return []Way{{Target: Target{Kind: redirect, To: t.To, Permanent: t.Permanent}, Weight: 1}}, true
	case entrance.Ports:
		var out []Way
		for _, b := range t.Ports {
			ip, err := netip.ParseAddr(b.Address)
			if err != nil || !ip.IsLoopback() {
				return nil, false
			}
			out = append(out, Way{Target: Target{Kind: port, Port: b.Port}, Weight: max(b.Weight, 1)})
		}
		return out, len(out) > 0 && len(out) <= waysMax
	}
	return nil, false
}

func (m *Module) adopt(c *core.Ctx, in adoptIn) (core.JobInfo, error) {
	var none core.JobInfo
	l, sites, _, err := m.translate(c, in.compareIn)
	if err != nil {
		return none, err
	}
	var all []string
	for _, f := range sites {
		for _, n := range f.Names {
			if !slices.Contains(all, n) {
				all = append(all, n)
			}
		}
	}
	want := slices.Compact(slices.Sorted(slices.Values(in.Names)))
	if len(all) == 0 || len(want) == 0 || !slices.Contains(all, in.Names[0]) || !slices.Equal(want, slices.Sorted(slices.Values(all))) {
		return none, fault.New(409, "CHANGED", "The addresses in this file have changed meanwhile.", "Look at them again.").With("names", all)
	}
	for _, r := range l {
		for _, n := range r.Names {
			if err := ownName(c, n); err != nil {
				return none, err
			}
			if o := m.draft().user(n); o != nil {
				return none, usedFault(&Used{By: "address", Target: shown(o.name()), ID: o.ID})
			}
		}
	}
	c.Note("server", in.Kind)
	c.Note("file", in.File)
	c.Note("names", all)
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "domains.entrance.adopt", Title: "Take over " + shown(in.Names[0]), Object: in.Object(), Locks: []string{"entrance"}}, func(j *core.Job) (any, error) {
		out, err := m.runAdopt(j, in, l, sites)
		if err != nil {
			if err := m.k.Audit.System(j, "domains.entrance.adopt", "DOM-10", in.Object(), core.Data{"file": in.File, "names": all, "by": j.Person.Name, "error": fault.From(err).Code}); err != nil {
				m.k.Log.Error("a failed take-over was not recorded", "err", err)
			}
		}
		return out, err
	})
}

type addressesOut struct {
	Addresses []Address `json:"addresses"`
}

func (m *Module) runAdopt(j *core.Job, in adoptIn, l []*record, sites []entrance.FoundSite) (any, error) {
	j.Step("Taking the certificates along")
	var certs []*cert
	undo := func() {
		c := j.With(context.WithoutCancel(j.Ctx))
		for _, q := range certs {
			m.forgetKey(c, q.ID)
		}
	}
	redirects := map[string][]Redirect{}
	for _, r := range l {
		id := core.NewID()
		s, err := core.Call[entry.Stored](j.Ctx, j.Helper(), entry.OpTake, entry.TakeIn{ID: id, Kind: in.Kind, File: in.File, Name: r.name()})
		if err != nil {
			undo()
			return nil, err
		}
		q := &cert{ID: id, Address: r.ID, Names: s.Names, Authority: s.Issuer, Own: true, Start: s.Start, End: s.End, State: valid, Leaf: s.Leaf}
		q.plan()
		certs = append(certs, q)
		r.Certificate = id
		for _, f := range sites {
			if f.As != nil && slices.Contains(f.Ports, 443) && slices.Equal(f.As.Names, r.Names) {
				redirects[r.ID] = append([]Redirect{}, f.As.Redirects...)
			}
		}
	}
	j.Step("Changing over and comparing")
	err := m.exchange(j.Ctx, func(d *draft) error {
		for _, r := range l {
			for _, n := range r.Names {
				if o := d.user(n); o != nil {
					return usedFault(&Used{By: "address", Target: shown(o.name()), ID: o.ID})
				}
			}
			d.add(r.clone())
			d.redirects[r.ID] = redirects[r.ID]
			d.versions[r.ID] = "Taken over from " + in.File
		}
		for _, q := range certs {
			x := *q
			d.addCert(&x)
		}
		d.park = append(d.park, in.File)
		return nil
	})
	if err != nil {
		undo()
		return nil, err
	}
	m.hurry()
	out := addressesOut{[]Address{}}
	a := m.around()
	for _, r := range l {
		out.Addresses = append(out.Addresses, m.view(j.Ctx, m.get(r.ID), a))
		j.EmitFor("domain.connected", r.object(), m.connectedData(r, valid))
	}
	j.EmitFor("proxy.adopted", webServer(in.Kind), core.Data{"server": in.Kind, "role": "address", "names": in.Names})
	return out, nil
}

func (m *Module) giveBack(c *core.Ctx, in returnIn) (core.JobInfo, error) {
	r, err := m.named(c, in.Address, in.Name)
	if err != nil {
		return core.JobInfo{}, err
	}
	if r.File == "" {
		return core.JobInfo{}, fault.New(409, "DOM-NOT-TAKEN", "This address was not taken over from another web server.", "Disconnect it instead.")
	}
	var l []*record
	var all []string
	for _, x := range m.list() {
		if x.File == r.File && x.Kind == r.Kind {
			l = append(l, x)
			all = append(all, x.Names...)
		}
	}
	c.Note("server", r.Kind)
	c.Note("file", r.File)
	c.Note("names", all)
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "domains.entrance.return", Title: "Give back " + shown(r.name()), Object: r.object(), Locks: []string{"entrance"}}, func(j *core.Job) (any, error) {
		if err := m.exchange(j.Ctx, func(d *draft) error {
			for _, x := range l {
				if d.all[x.ID] != nil {
					d.drop(x.ID)
				}
			}
			d.back = append(d.back, r.File)
			return nil
		}); err != nil {
			return nil, err
		}
		for _, x := range l {
			m.endGate(x.ID)
			j.EmitFor("route.changed", x.object(), core.Data{"name": x.name(), "path": "/", "target": "", "state": off})
		}
		j.EmitFor("proxy.adopted", webServer(r.Kind), core.Data{"server": r.Kind, "role": "returned", "names": all})
		return struct{}{}, nil
	})
}

// forgetKey removes a certificate and its key that nothing needs any more.
func (m *Module) forgetKey(c *core.Ctx, id string) {
	if _, err := core.Call[struct{}](c, c.Helper(), entry.OpForget, idIn{id}); err != nil && c.Err() == nil {
		m.k.Log.Warn("a certificate that is no longer used was not removed", "certificate", id, "err", err)
	}
}
