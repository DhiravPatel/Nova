package dom

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/fault"
	entry "github.com/nova-desktop/nova/internal/helper/entrance/api"
)

type routesIn struct {
	namedIn
	Routes []Route `json:"routes"`
	// Anyway: the person knows that nothing answers there.
	Anyway bool `json:"anyway,omitempty"`
}
type routesOut struct {
	Address Address `json:"address"`
	TookMs  int64   `json:"tookMs"`
}

type lookIn struct {
	ID        string     `json:"id"`
	Routes    []Route    `json:"routes"`
	Redirects []Redirect `json:"redirects,omitempty"`
	URL       string     `json:"url,omitempty"`
}
type Trouble struct {
	Code    string   `json:"code"`
	Message string   `json:"message"`
	IDs     []string `json:"ids"`
}
type Passed struct {
	URL    string            `json:"url"`
	Fields map[string]string `json:"fields"`
}
type Tried struct {
	Rule   string `json:"rule"`
	Kind   string `json:"kind"`
	Target string `json:"target"`
	Passed Passed `json:"passed"`
}
type looked struct {
	Order    []string  `json:"order"`
	Problems []Trouble `json:"problems"`
	Answer   *Tried    `json:"answer,omitempty"`
}

type versionIn struct {
	namedIn
	Version int64 `json:"version"`
}
type versionsOut struct {
	Versions []Version `json:"versions"`
}
type noticeIn struct {
	namedIn
	Notice string `json:"notice"`
	Text   string `json:"text,omitempty"`
}

func (m *Module) routeActions() {
	core.Handle(m.k, core.Action{Name: "domains.routes.look", Feature: "DOM-02", Risk: core.View}, m.lookRoutes)
	core.Handle(m.k, core.Action{Name: "domains.routes.set", Feature: "DOM-02", Timeout: time.Minute}, m.setRoutes)
	core.Handle(m.k, core.Action{Name: "domains.versions", Feature: "DOM-02", Permission: "domains.read", Risk: core.View}, func(c *core.Ctx, in idIn) (versionsOut, error) {
		r, err := m.reach(c, in.ID)
		if err != nil {
			return versionsOut{[]Version{}}, err
		}
		l, err := m.versions(c, r.ID)
		return versionsOut{l}, err
	})
	core.Handle(m.k, core.Action{Name: "domains.versions.back", Feature: "DOM-02", Timeout: time.Minute}, m.versionBack)
	core.Handle(m.k, core.Action{Name: "domains.notice.set", Feature: "DOM-02", Timeout: time.Minute}, func(c *core.Ctx, in noticeIn) (addressOut, error) {
		r, err := m.live(c, in.ID, in.Name)
		if err != nil {
			return addressOut{}, err
		}
		if in.Notice != none && in.Notice != Maintenance {
			return addressOut{}, fault.Invalid("notice", "Choose none or maintenance.")
		}
		c.Note("notice", in.Notice)
		return m.putNotice(c, r, in.Notice, strings.TrimSpace(in.Text))
	})
}

func (m *Module) putNotice(c *core.Ctx, r *record, kind, text string) (out addressOut, err error) {
	err = m.exchange(c, func(d *draft) error {
		x, err := d.edit(r.ID)
		if err == nil {
			x.Notice, x.NoticeText = kind, text
			if kind == none {
				x.NoticeText = ""
			}
		}
		return err
	})
	if err != nil {
		return out, err
	}
	c.EmitFor("route.changed", r.object(), core.Data{"name": r.name(), "path": "/", "target": mainLabel(m, r), "notice": kind})
	out.Address = m.view(c, m.get(r.ID), nil)
	return out, nil
}

func mainLabel(m *Module, r *record) string { return m.see(m.around(), mainRoute(r).Target).Label }

// forWeb are routes in the form of the web server, only to compare paths.
func forWeb(l []Route) []entrance.Route {
	out := make([]entrance.Route, len(l))
	for i, q := range l {
		out[i] = entrance.Route{ID: q.ID, Path: q.Path, Strip: q.Strip}
		if q.Target.Kind == redirect {
			out[i].Target = entrance.Target{Kind: entrance.Leads, To: q.Target.To, Permanent: q.Target.Permanent}
		}
	}
	return out
}

// wanted completes the routes that came from the interface: what a person may
// not see comes back empty and stays as it is; everything else that is new is
// checked. fresh are the routes with a new target.
func (m *Module) wanted(c *core.Ctx, r *record, l []Route) (out []Route, fresh map[string]bool, err error) {
	fresh = map[string]bool{}
	if len(l) == 0 || len(l) > entrance.MaxRoutes {
		return nil, nil, fault.Invalid("routes", "An address needs at least one route.")
	}
	old := map[string]Route{}
	for _, q := range r.Routes {
		old[q.ID] = q
	}
	for _, q := range l {
		q.Path, q.Seen = strings.TrimSpace(q.Path), Seen{}
		if len(q.ID) > 64 {
			return nil, nil, fault.Invalid("routes", "The id of a route is not valid.")
		}
		o, had := old[q.ID]
		hidden := false
		if had {
			t, _ := m.hide(c.Person, o.Target, Seen{Project: o.Target.Project})
			hidden = t == q.Target
		}
		if hidden || had && o.Target == q.Target {
			q.Target = o.Target
		} else {
			if err := m.permitted(c, &q.Target); err != nil {
				return nil, nil, fault.From(err).With("route", q.ID)
			}
			fresh[q.ID] = true
		}
		out = append(out, q)
	}
	return out, fresh, nil
}

func (m *Module) lookRoutes(c *core.Ctx, in lookIn) (looked, error) {
	out := looked{Order: []string{}, Problems: []Trouble{}}
	r, err := m.reach(c, in.ID)
	if err != nil {
		return out, err
	}
	trouble := func(f *fault.Fault, ids ...string) {
		if ids == nil {
			ids = []string{}
			if id, ok := f.Data["route"].(string); ok {
				ids = append(ids, id)
			}
		}
		out.Problems = append(out.Problems, Trouble{f.Code, f.Message, ids})
	}
	routes := in.Routes
	if len(routes) == 0 {
		routes = r.Routes
	}
	l, fresh, err := m.wanted(c, r, routes)
	if err != nil {
		f := fault.From(err)
		if _, ok := f.Data["route"]; !ok {
			return out, err
		}
		trouble(f)
		return out, nil
	}
	order, err := entrance.Order(forWeb(l))
	if err != nil {
		trouble(fault.From(err))
		return out, nil
	}
	for _, q := range order {
		out.Order = append(out.Order, q.ID)
	}
	for _, x := range entrance.Same(forWeb(l)) {
		trouble(fault.Spec("DOM-02-E2"), x.Wins, x.Loses)
	}
	a := m.around()
	for _, q := range l {
		if s := m.see(a, q.Target); fresh[q.ID] && s.State == silent {
			trouble(m.quiet(c.Person, q.Target, s), q.ID)
		}
	}
	x := r.clone()
	x.Routes = l
	d := &draft{m: m, all: map[string]*record{r.ID: x}, certs: map[string]*cert{}, redirects: map[string][]Redirect{}, changed: map[string]bool{r.ID: true}}
	m.mu.RLock()
	d.ports = m.ports
	m.mu.RUnlock()
	if in.Redirects != nil {
		d.redirects[r.ID] = in.Redirects
	}
	s, _, err := m.state(c, d, a, &entry.Server{Can: []string{"gate", "traffic"}})
	if err != nil {
		return out, err
	}
	site := &s.Sites[0]
	site.Certificate = "shown" // the question is what happens once it works
	if ids, err := entrance.Loops(site); err != nil {
		trouble(fault.From(err))
		return out, nil
	} else if len(ids) > 0 {
		var hit []string
		for _, q := range l {
			if slices.Contains(ids, q.Path) {
				hit = append(hit, q.ID)
			}
		}
		if hit == nil {
			hit = ids[:min(len(ids), 50)]
		}
		trouble(fault.Spec("DOM-06-E1"), hit...)
	}
	if in.URL != "" {
		if len(in.URL) > 4000 {
			return out, fault.Invalid("url", "This address is too long.")
		}
		w, err := entrance.Match(site, in.URL)
		if err != nil {
			return out, err
		}
		out.Answer = m.tried(c, a, x, w)
	}
	return out, nil
}

// tried puts an answer of entrance.Match into words of the interface.
func (m *Module) tried(c *core.Ctx, a *around, r *record, w entrance.Answer) *Tried {
	t := &Tried{Rule: w.Rule, Kind: w.Kind, Target: w.Location, Passed: Passed{URL: w.Location, Fields: map[string]string{}}}
	switch w.Kind {
	case entrance.ByNothing, entrance.ByOther, entrance.ByRefusal:
		return nil
	case entrance.ByMain, entrance.ByHTTPS:
		t.Kind, t.Rule = redirect, shown(r.name())
	case entrance.ByNotice:
		t.Rule, t.Target = "/", notice(r).Title
	case entrance.ByRoute:
		i := slices.IndexFunc(r.Routes, func(q Route) bool { return q.ID == w.Rule })
		q := r.Routes[i]
		target, seen := m.hide(c.Person, q.Target, m.see(a, q.Target))
		t.Rule, t.Kind, t.Target = q.Path, target.Kind, seen.Label
		switch {
		case w.Target.Kind == entrance.Leads:
			t.Kind = "leads"
		case w.Target.Kind == entrance.Folder:
			t.Passed.URL = w.File
		case seen.Address != "" || target.Kind == container:
			at := seen.Address
			if at == "" {
				at = seen.Label
			}
			t.Passed.URL = "http://" + at + w.Path
		default:
			t.Passed.URL = w.Path
		}
		for k, v := range w.Fields {
			t.Passed.Fields[k] = v
		}
	}
	return t
}

func (m *Module) setRoutes(c *core.Ctx, in routesIn) (out routesOut, err error) {
	began := time.Now()
	r, err := m.live(c, in.ID, in.Name)
	if err != nil {
		return out, err
	}
	l, fresh, err := m.wanted(c, r, in.Routes)
	if err != nil {
		return out, err
	}
	if _, err := entrance.Order(forWeb(l)); err != nil {
		return out, err
	}
	if x := entrance.Same(forWeb(l)); len(x) > 0 {
		return out, fault.Spec("DOM-02-E2").With("routes", []string{x[0].Wins, x[0].Loses}).With("wins", x[0].Wins)
	}
	a := m.around()
	if !in.Anyway {
		for _, q := range l {
			if s := m.see(a, q.Target); fresh[q.ID] && s.State == silent {
				return out, m.quiet(c.Person, q.Target, s).With("route", q.ID)
			}
		}
	}
	// Only the ids of present routes stay; all others are made here.
	taken := map[string]bool{}
	for i := range l {
		known := slices.ContainsFunc(r.Routes, func(o Route) bool { return o.ID == l[i].ID })
		if !known || taken[l[i].ID] {
			l[i].ID = core.NewID()
		}
		taken[l[i].ID] = true
	}
	diff := m.compare(a, r.Routes, l)
	if len(diff) == 0 {
		out.Address = m.view(c, r, a)
		return out, nil
	}
	if err := m.exchange(c, func(d *draft) error {
		x, err := d.edit(r.ID)
		if err != nil {
			return err
		}
		x.Routes = slices.Clone(l)
		d.versions[r.ID] = clip(strings.Join(diff, "; "), 300)
		return nil
	}); err != nil {
		return out, err
	}
	out.TookMs = time.Since(began).Milliseconds()
	c.Note("changes", diff)
	for _, q := range l {
		if fresh[q.ID] || len(l) == 1 {
			c.EmitFor("route.changed", r.object(), core.Data{"name": r.name(), "path": q.Path, "target": m.see(a, q.Target).Label})
			break
		}
	}
	if len(fresh) == 0 {
		c.EmitFor("route.changed", r.object(), core.Data{"name": r.name(), "path": "/", "target": mainLabel(m, m.get(r.ID))})
	}
	out.Address = m.view(c, m.get(r.ID), nil)
	return out, nil
}

// compare writes the difference of two lists of routes in words (DOM-02-T10).
func (m *Module) compare(a *around, before, after []Route) []string {
	out := []string{}
	words := func(q Route) string {
		s := q.Path + " → " + m.see(a, q.Target).Label
		if q.Strip {
			s += " without the beginning"
		}
		return s
	}
	old := map[string]Route{}
	for _, q := range before {
		q.Seen = Seen{}
		old[q.ID] = q
	}
	for _, q := range after {
		q.Seen = Seen{}
		o, had := old[q.ID]
		delete(old, q.ID)
		switch {
		case !had:
			out = append(out, "added "+words(q))
		case o != q:
			out = append(out, "changed "+words(o)+" to "+words(q))
		}
	}
	for _, q := range before {
		if _, left := old[q.ID]; left {
			out = append(out, "removed "+words(q))
		}
	}
	return out
}

func (m *Module) versionBack(c *core.Ctx, in versionIn) (out addressOut, err error) {
	r, err := m.live(c, in.ID, in.Name)
	if err != nil {
		return out, err
	}
	routes, l, err := m.readVersion(c, r.ID, in.Version)
	if nothing(err) {
		return out, fault.NotFound()
	}
	if err != nil {
		return out, err
	}
	for _, q := range routes {
		if q.Target.Kind == app && !m.sees(c.Person, q.Target.Project) {
			return out, fault.New(409, "DOM-VERSION-TARGET", "That version leads to a project that no longer exists, or that you may not see.", "Choose another version, or change the routes by hand.")
		}
	}
	if err := m.exchange(c, func(d *draft) error {
		x, err := d.edit(r.ID)
		if err != nil {
			return err
		}
		x.Routes, d.redirects[r.ID] = slices.Clone(routes), l
		d.versions[r.ID] = "Back to version " + strconv.FormatInt(in.Version, 10)
		return nil
	}); err != nil {
		return out, err
	}
	c.Note("version", in.Version)
	c.EmitFor("route.changed", r.object(), core.Data{"name": r.name(), "path": "/", "target": mainLabel(m, m.get(r.ID))})
	out.Address = m.view(c, m.get(r.ID), nil)
	return out, nil
}
