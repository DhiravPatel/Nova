package dom

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/entrance"
	entry "github.com/nova-desktop/nova/internal/helper/entrance/api"
	"github.com/nova-desktop/nova/internal/names"
)

// Limits that the interface shows.
type Limits struct {
	Addresses int `json:"addresses"`
	Names     int `json:"names"`
	Routes    int `json:"routes"`
	Redirects int `json:"redirects"`
	Open      int `json:"open"`
}

var limits = Limits{addressesMax, entrance.MaxNames, entrance.MaxRoutes, entrance.MaxRedirects, entrance.MaxOpen}

type Entrance struct {
	Kind      string        `json:"kind,omitempty"`
	Name      string        `json:"name"`
	Version   string        `json:"version"`
	Role      string        `json:"role"`
	Running   bool          `json:"running"`
	Installed bool          `json:"installed"`
	Can       []string      `json:"can"`
	Broken    *entry.Broken `json:"broken,omitempty"`
	Elsewhere *Elsewhere    `json:"elsewhere,omitempty"`
}

// Elsewhere is a web server that NOVA cannot use, on the public ports.
type Elsewhere struct {
	What  string `json:"what"`
	Where string `json:"where"`
}

type Named struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type Overview struct {
	Addresses []Address      `json:"addresses"`
	Entrance  Entrance       `json:"entrance"`
	Servers   []entry.Server `json:"servers"`
	Holders   []entry.Holder `json:"holders"`
	Offers    []string       `json:"offers"`
	Adopted   []Adopted      `json:"adopted"`
	Self      names.Self     `json:"self"`
	Projects  []Named        `json:"projects"`
	Limits    Limits         `json:"limits"`
}

type details struct {
	Address   Address    `json:"address"`
	DNS       *DNS       `json:"dns,omitempty"`
	Redirects []Redirect `json:"redirects"`
	More      bool       `json:"more"`
	Versions  []Version  `json:"versions"`
}

func (m *Module) addressActions() {
	read := func(name string) core.Action {
		return core.Action{Name: name, Feature: "DOM-02", Permission: "domains.read", Risk: core.View}
	}
	core.Handle(m.k, read("domains.overview"), m.overview)
	core.Handle(m.k, read("domains.get"), m.details)
	core.Handle(m.k, read("domains.targets"), m.targets)
	m.connectActions()
}

// view is an address for one person. a may be nil.
func (m *Module) view(c *core.Ctx, r *record, a *around) Address {
	if a == nil {
		a = m.around()
	}
	x := Address{ID: r.ID, Name: r.name(), Shown: shown(r.name()), Names: append([]string{}, r.Names...), ToMain: r.ToMain, Project: r.Project, ProjectName: a.names[r.Project],
		State: r.State, Problem: r.Problem, Routes: []Route{}, Redirects: r.Redirects, Certificate: m.certificateView(r), Record: r.Record, Notice: r.Notice, File: r.File, Kind: r.Kind, Own: r.Own, At: r.At, By: r.By,
		Protection: Protection{Kind: r.Protection.Kind, Roles: append([]string{}, r.Protection.Roles...), People: append([]string{}, r.Protection.People...), Open: append([]string{}, r.Protection.Open...), PassName: r.Protection.PassName}}
	if r.Protection.Kind != none {
		_ = m.k.DB().QueryRowContext(c, `SELECT count(*) FROM dom_token WHERE address=? AND until>?`, r.ID, core.FormatTime(m.now())).Scan(&x.Protection.Tokens)
	}
	for _, q := range r.Routes {
		l := q.ways()
		for i, w := range l {
			w.Seen = m.see(a, w.Target)
			if c.Person != nil {
				w.Target, w.Seen = m.hide(c.Person, w.Target, w.Seen)
			}
			l[i] = w
		}
		q.setWays(l)
		x.Routes = append(x.Routes, q)
	}
	if len(x.Routes) > 0 {
		q := mainRoute(&record{Routes: x.Routes})
		x.Target = q.Seen.Label + others(q)
	}
	return x
}

// mainRoute is the one for the first page.
func mainRoute(r *record) Route {
	for _, q := range r.Routes {
		if q.Path == "/" {
			return q
		}
	}
	return r.Routes[0]
}

func (m *Module) overview(c *core.Ctx, _ struct{}) (Overview, error) {
	out := Overview{Addresses: []Address{}, Servers: []entry.Server{}, Holders: []entry.Holder{}, Offers: []string{}, Adopted: []Adopted{}, Self: names.Self{V4: []string{}, V6: []string{}}, Projects: []Named{}, Limits: limits}
	l, err := m.lookAt(c, false)
	if err != nil {
		return out, err
	}
	a := m.around()
	lately := m.lately(c)
	for _, r := range m.list() {
		if r.State == off || !m.sees(c.Person, r.Project) {
			continue
		}
		x := m.view(c, r, a)
		if r.Record {
			if x.Traffic = lately[r.ID]; x.Traffic == nil {
				x.Traffic = &Lately{}
			}
		}
		out.Addresses = append(out.Addresses, x)
	}
	out.Servers, out.Holders, out.Offers = m.withContainers(c, l.Servers), l.Holders, l.Offers
	out.Adopted = m.adopted(c, out.Servers)
	if !c.MayAll("domains.read") {
		out.Servers, out.Holders = []entry.Server{}, []entry.Holder{} // the web sites of everybody
	}
	out.Entrance = m.entranceView(l)
	ctx, cancel := context.WithTimeout(c, 3*time.Second)
	defer cancel()
	if s, err := m.selfs(ctx); err == nil {
		out.Self = s
	}
	if x, ok := m.projectsOf(); ok {
		for _, p := range x.Seen(c.Person) {
			out.Projects = append(out.Projects, Named{p.ID, p.Name})
		}
	}
	return out, nil
}

const redirectsShown = 500

func (m *Module) details(c *core.Ctx, in idIn) (details, error) {
	out := details{Redirects: []Redirect{}, Versions: []Version{}}
	r, err := m.reach(c, in.ID)
	if err != nil {
		return out, err
	}
	out.Address = m.view(c, r, nil)
	if r.Record {
		if out.Address.Traffic = m.lately(c)[r.ID]; out.Address.Traffic == nil {
			out.Address.Traffic = &Lately{}
		}
	}
	page, err := m.findRedirects(c, r, "", "", redirectsShown)
	if err != nil {
		return out, err
	}
	out.Redirects, out.More = page.Redirects, page.Total > redirectsShown
	if out.Versions, err = m.versions(c, r.ID); err != nil {
		return out, err
	}
	if r.State != off {
		m.lookedOn(r)
		ctx, cancel := context.WithTimeout(c, 6*time.Second)
		defer cancel()
		if d, err := m.dns(ctx, r.Names); err == nil {
			out.DNS = &d
			m.shielded(c, r, d)
		}
	}
	return out, nil
}

// address checks where a redirect leads. {rest} is checked with its route.
func address(to string) (string, error) {
	to = strings.TrimSpace(to)
	_, err := entrance.Loops(&entrance.Site{ID: "x", Names: []string{"x.example"}, Routes: []entrance.Route{{ID: "x", Path: "/", Target: entrance.Target{Kind: entrance.Leads, To: to}}}})
	return to, err
}

// used tells who has a name on this server already.
type Used struct {
	By     string `json:"by"` // address, found
	Target string `json:"target"`
	ID     string `json:"id,omitempty"`
	File   string `json:"file,omitempty"`
}

func (m *Module) usedBy(c *core.Ctx, l []string, but string) *Used {
	for _, r := range m.list() {
		if r.ID == but || r.State == off || !slices.ContainsFunc(r.Names, func(n string) bool { return slices.Contains(l, n) }) {
			continue
		}
		if c.Person != nil && !m.sees(c.Person, r.Project) {
			return &Used{By: "address", Target: "an address of another project"}
		}
		return &Used{By: "address", Target: m.view(c, r, nil).Target, ID: r.ID}
	}
	look, err := m.lookAt(c, false)
	if err != nil {
		return nil
	}
	for _, s := range m.withContainers(c, look.Servers) {
		for _, f := range s.Sites {
			if slices.ContainsFunc(f.Names, func(n string) bool { return slices.Contains(l, strings.ToLower(strings.TrimSuffix(n, "."))) }) {
				if c.Person != nil && !c.MayAll("domains.read") {
					return &Used{By: "found", Target: "an address of another project"}
				}
				return &Used{By: "found", Target: strings.Join(f.Targets, ", "), File: f.File}
			}
		}
	}
	return nil
}
