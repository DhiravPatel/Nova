package dom

import (
	"context"
	"encoding/json"
	"maps"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/fault"
	entry "github.com/nova-desktop/nova/internal/helper/entrance/api"
	"github.com/nova-desktop/nova/internal/names"
	"github.com/nova-desktop/nova/internal/preview/gate"
)

// Addresses that lead to an environment of an application (DEP). Where its
// visitors go now is known to DEP alone. This module keeps nothing of it in
// its records: it remembers what Lead has brought to the web server, and asks
// DEP after a restart.

// Releases is offered by DEP as "dep".
type Releases interface {
	// ServedBy tells where visitors of an environment go now. ok is false if
	// there is no such environment.
	ServedBy(app, env string) (t Served, ok bool)
	// Environments lists what an address can lead to.
	Environments(project string) []Environment
}

// Served is where the visitors of an environment go. At most one of Ways,
// Folder, To and Closed is set; with none of them nothing is live, and visitors
// see a notice that says so.
type Served struct {
	Ways []ServedWay `json:"ways,omitempty"`
	// Folder of a static release below the home of the project's account.
	Folder string `json:"folder,omitempty"`
	Single bool   `json:"single,omitempty"` // unknown paths show the start page
	// Assets are folders below Folder whose files browsers keep for a year.
	Assets []string `json:"assets,omitempty"`
	// To is a full address to which all visitors are sent with 302, without the
	// path that they asked for.
	To string `json:"to,omitempty"`
	// Closed answers with 410 and no page of NOVA.
	Closed bool `json:"closed,omitempty"`
	// Notice is shown instead of Ways or Folder.
	Notice *ServedNotice `json:"notice,omitempty"`
}

// ServedWay is a port of this server. With several ways the weights divide
// the visitors, and each visitor stays on one side.
type ServedWay struct {
	Port   int `json:"port"`
	Weight int `json:"weight"` // 1 to 100
}

type ServedNotice struct {
	Title string    `json:"title"`
	Text  string    `json:"text"`
	Until time.Time `json:"until,omitzero"` // expected end; zero: not known
	// People lets those through who are signed in to NOVA and may see the
	// project. See NoPass for addresses where that is not possible.
	People bool `json:"people,omitempty"`
}

// Environment is something that an address can lead to.
type Environment struct {
	App   string `json:"app"`
	Env   string `json:"env"`
	Name  string `json:"name"` // of the application
	Label string `json:"label"`
	Style string `json:"style"`
	Live  bool   `json:"live"`
}

// Numbers of the visitors of an environment.
type Numbers struct {
	Requests int64 `json:"requests"`
	Errors   int64 `json:"errors"` // 5xx
	SlowMs   int64 `json:"slowMs"` // 95 of 100 requests were at least as fast
}

// envKey names an environment.
type envKey struct{ app, env string }

type envOf struct {
	Environment
	project string
}

func (m *Module) releases() (Releases, bool) { return core.Use[Releases](m.k, "dep") }

// environments are all that exist, with their projects.
func (m *Module) environments() map[envKey]envOf {
	out := map[envKey]envOf{}
	x, ok := m.releases()
	ps, has := m.projectsOf()
	if !ok || !has {
		return out
	}
	for _, p := range ps.All() {
		for _, e := range x.Environments(p.ID) {
			out[envKey{e.App, e.Env}] = envOf{e, p.ID}
		}
	}
	return out
}

func (e envOf) label() string {
	if e.Label == "" || e.Label == e.Name {
		return e.Name
	}
	return e.Name + ": " + e.Label
}

// served is where visitors of an environment go. d may be nil. It must not be
// called with m.mu, because DEP has locks of its own.
func (m *Module) served(d *draft, k envKey) (Served, bool) {
	if d != nil {
		if s, ok := d.served[k]; ok {
			return s, true
		}
	}
	x, ok := m.releases()
	if !ok {
		return Served{}, false
	}
	s, ok := x.ServedBy(k.app, k.env)
	if !ok {
		return Served{}, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	// While DEP switches, it may be ahead of the web server.
	if now, had := m.led[k]; had {
		return now, true
	}
	if d != nil {
		d.asked[k] = s
	}
	return s, true
}

func leadsToEnv(q Route, app, env string) bool {
	return q.Target.Kind == release && q.Target.App == app && (env == "" || q.Target.Env == env)
}

func leadsToRelease(r *record) bool {
	return slices.ContainsFunc(r.Routes, func(q Route) bool { return q.Target.Kind == release })
}

// ---- the state ------------------------------------------------------------------

// Seen.Notice: why visitors see a page or an answer of NOVA.
const (
	noticeEmpty = "empty" // nothing is live yet
	noticeWork  = "maintenance"
	noticeGone  = "missing" // the environment no longer exists
	noticeLast  = "last"    // the last word of a deleted application
	noticeShut  = "closed"  // 410
)

func said(title, text, instead string) *entrance.Notice {
	n := &entrance.Notice{Title: tidyText(title, 200), Text: tidyText(text, 2000), Retry: 600}
	if n.Title == "" {
		n.Title = instead
	}
	return n
}

// tidyText leaves out what the web server would refuse.
func tidyText(s string, most int) string {
	s = strings.Map(func(c rune) rune {
		if c == '\t' || c == '\r' {
			return ' '
		}
		if c != '\n' && c != ' ' && !unicode.IsPrint(c) {
			return -1
		}
		return c
	}, strings.ToValidUTF8(s, ""))
	if r := []rune(s); len(r) > most {
		s = string(r[:most-1]) + "…"
	}
	return strings.TrimSpace(s)
}

func (n *ServedNotice) shown(now time.Time) *entrance.Notice {
	x := said(n.Title, n.Text, "Back soon")
	if x.Text == "" {
		x.Text = "Work is being done on this site. Please come back in a few minutes."
	}
	if n.Until.After(now) { // an end that has passed would send programs back at once
		x.Until, x.Retry = n.Until.UTC().Format(time.RFC3339), 0
	}
	return x
}

func nobody() entrance.Target {
	return entrance.Target{Kind: entrance.Ports, Ports: []entrance.Backend{{Address: nowhere.Address, Port: nowhere.Port, Weight: 1}}}
}

// lead writes a target of the kinds release, closed and last into a route of
// the web server.
func (m *Module) lead(a *around, d *draft, t Target, o *entrance.Route, people bool) {
	o.Target = nobody()
	switch t.Kind {
	case closed:
		o.Target = entrance.Target{Kind: entrance.Gone}
		return
	case last:
		o.Notice = said(t.Title, t.Text, "Not available")
		return
	}
	s, ok := m.served(d, envKey{t.App, t.Env})
	switch {
	case !ok:
		o.Notice = said("Not available", "This application is not available at the moment.", "")
		return
	case s.Closed:
		o.Target = entrance.Target{Kind: entrance.Gone}
		return
	case s.To != "":
		o.Target = entrance.Target{Kind: entrance.Leads, To: s.To}
		return
	case s.Folder != "":
		o.Target = entrance.Target{Kind: entrance.Folder, Folder: s.Folder, Release: true, Whole: s.Single}
		for _, f := range s.Assets {
			if f = strings.Trim(f, "/"); entrance.AssetsFit(f) && len(o.Target.Assets) < 10 {
				o.Target.Assets = append(o.Target.Assets, f)
			}
		}
	case len(s.Ways) > 0:
		o.Target = entrance.Target{Kind: entrance.Ports, Sticky: len(s.Ways) > 1}
		for _, w := range s.Ways {
			b := m.local(a, w.Port)
			o.Target.Ports = append(o.Target.Ports, entrance.Backend{Address: b.Address, Port: b.Port, Weight: max(w.Weight, 1)})
		}
	case s.Notice == nil:
		o.Notice = said("Nothing here yet", "This application has no released version yet.", "")
		return
	}
	if s.Notice != nil {
		o.Notice = s.Notice.shown(m.now())
		o.Notice.People = s.Notice.People && people
	}
}

// seeRelease is see for the same kinds.
func (m *Module) seeRelease(a *around, t Target, s *Seen, listens func(int)) {
	s.State = answers
	switch t.Kind {
	case closed:
		s.Label, s.Notice = "Closed (410)", noticeShut
		return
	case last:
		s.Label, s.Notice = said(t.Title, "", "Not available").Title, noticeLast
		return
	}
	k := envKey{t.App, t.Env}
	e, known := a.envs[k]
	v, ok := m.served(nil, k)
	if !known || !ok {
		s.Label, s.State, s.Notice = "an application that no longer exists", silent, noticeGone
		return
	}
	s.Label, s.Project, s.ProjectName = e.label(), e.project, a.names[e.project]
	switch {
	case v.Closed:
		s.Notice = noticeShut
	case v.To != "":
		s.Address = v.To
	case v.Folder != "":
		s.Address = v.Folder
	case len(v.Ways) > 0:
		silence := false
		for _, w := range v.Ways {
			listens(w.Port)
			silence = silence || s.State == silent
		}
		if s.Address = "127.0.0.1:" + strconv.Itoa(v.Ways[0].Port); silence {
			s.State = silent
		}
	case v.Notice == nil:
		s.State, s.Notice = unknown, noticeEmpty
	}
	if v.Notice != nil {
		s.Notice, s.Pass = noticeWork, v.Notice.People
	}
}

// ---- people who pass a notice ------------------------------------------------------

// homeLike tells whether people can sign in to NOVA at an address.
func homeLike(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}

// homeOf is where people sign in who want to see a site during maintenance.
func (m *Module) homeOf(r *record) string {
	if r.Home != "" {
		return r.Home
	}
	if r.Protection.Home != "" {
		return r.Protection.Home
	}
	for _, o := range m.list() { // the same NOVA, so any of them will do
		if o.Home != "" {
			return o.Home
		}
	}
	return ""
}

// lets tells whether a notice of a release can let people through at all.
// Whoever knows only a password has no name.
func (m *Module) lets(r *record) bool {
	return r.Protection.Kind == people || r.Protection.Kind == none && m.homeOf(r) != ""
}

// passage are the projects whose members pass a notice at an address that has
// no protection of its own.
func (m *Module) passage(d *draft, r *record) []envKey {
	var out []envKey
	if r.Protection.Kind != none || !m.lets(r) {
		return nil
	}
	for _, q := range r.Routes {
		if q.Target.Kind != release {
			continue
		}
		k := envKey{q.Target.App, q.Target.Env}
		if s, ok := m.served(d, k); ok && s.Notice != nil && s.Notice.People {
			out = append(out, k)
		}
	}
	return out
}

// may tells whether a person may be at an address: by its protection, or
// during maintenance as somebody who may see the project.
func (m *Module) may(p *core.Person, r *record) bool {
	if r.Protection.Kind != none {
		return allowed(p, r.Protection)
	}
	l := m.passage(nil, r)
	if len(l) == 0 || p == nil || p.State != "active" {
		return false
	}
	envs := m.environments()
	// The gate knows sites and no routes, so all of them count.
	return !slices.ContainsFunc(l, func(k envKey) bool { return envs[k].project == "" || !m.sees(p, envs[k].project) })
}

// guarded describes an address for the gate. ok is false if nobody signs in
// there.
func (m *Module) guarded(d *draft, r *record) (s gate.Site, ok bool) {
	switch {
	case r == nil || r.State == off:
		return s, false
	case r.Protection.Kind != none:
		return gate.Site{ID: r.ID, Names: r.Names, Kind: r.Protection.Kind, Home: r.Protection.Home}, true
	case len(m.passage(d, r)) > 0:
		return gate.Site{ID: r.ID, Names: r.Names, Kind: people, Home: m.homeOf(r)}, true
	}
	return s, false
}

// NoPass names the addresses of an environment at which ServedNotice.People
// has no effect: those with a password, all behind Apache, and those of which
// nobody knows where people sign in, because NOVA was never used in a browser.
func (m *Module) NoPass(c *core.Ctx, app, env string) []string {
	out := []string{}
	e, err := m.entrance(c, false)
	able := err == nil && e != nil && slices.Contains(e.Can, "gate")
	for _, r := range m.leading(app, env) {
		if !able || !m.lets(r) {
			out = append(out, r.name())
		}
	}
	return out
}

// ---- leading visitors ----------------------------------------------------------------

// leading are the live addresses with a route to an environment, or to any of
// an application.
func (m *Module) leading(app, env string) []*record {
	return slices.DeleteFunc(m.list(), func(r *record) bool {
		return r.State == off || !slices.ContainsFunc(r.Routes, func(q Route) bool { return leadsToEnv(q, app, env) })
	})
}

// AddressesOf lists the addresses that lead to an environment, or to any of
// the application if env is empty. Services are the environments.
func (m *Module) AddressesOf(app, env string) []Of {
	out := []Of{}
	for _, r := range m.leading(app, env) {
		x := Of{ID: r.ID, Name: r.name(), Names: slices.Clone(r.Names), State: r.State}
		for _, q := range r.Routes {
			if leadsToEnv(q, app, env) && !slices.Contains(x.Services, q.Target.Env) {
				x.Services = append(x.Services, q.Target.Env)
			}
		}
		out = append(out, x)
	}
	return out
}

// fits checks what DEP wants. Nothing here asks whether the program works:
// the exchange proves that.
func (m *Module) fits(c *core.Ctx, s Served) error {
	kinds := 0
	for _, on := range []bool{len(s.Ways) > 0, s.Folder != "", s.To != "", s.Closed} {
		if on {
			kinds++
		}
	}
	if kinds > 1 || s.Notice != nil && (s.To != "" || s.Closed) {
		return fault.Invalid("served", "Visitors can only be led to one kind of target.")
	}
	if s.To != "" {
		return away(s.To)
	}
	if len(s.Ways) > waysMax {
		return fault.Invalid("ways", "These are too many ports.")
	}
	a := m.around()
	seen := map[int]bool{}
	for _, w := range s.Ways {
		if w.Port < 1024 || w.Port > 65535 || seen[w.Port] || w.Weight < 0 || w.Weight > 100 || w.Weight == 0 && len(s.Ways) > 1 {
			return fault.Invalid("ways", "A port is a number from 1024 to 65535 and a weight one from 1 to 100, and no port is there twice.")
		}
		seen[w.Port] = true
		if err := notOwn(w.Port); err != nil {
			return err
		}
		if s.Notice == nil && a.known && len(a.listen[w.Port]) == 0 {
			return m.quiet(nil, Target{Kind: port, Port: w.Port}, Seen{Address: ":" + strconv.Itoa(w.Port)})
		}
	}
	if s.Folder == "" {
		return nil
	}
	if _, ok := entrance.HomeOfRelease(s.Folder); !ok {
		return fault.Invalid("folder", "This is not the folder of a release.")
	}
	if s.Notice != nil {
		return nil // it is not shown now, or only to people of the server
	}
	out, err := core.Call[entry.FolderOut](c, c.Helper(), entry.OpShow, entry.FolderIn{Folder: s.Folder})
	if err != nil {
		return err
	}
	if !out.Readable {
		return unreadable(out)
	}
	return nil
}

func unreadable(out entry.FolderOut) error {
	return fault.New(409, "DOM-FOLDER", "The web server may not read this folder.", "Let everybody pass through “"+out.Blocked+"”, or choose a folder below /var/www.").With("blocked", out.Blocked)
}

// away checks where all visitors are sent: like the target of a redirect, but
// a full address, and without access data, because everybody gets to see it.
func away(to string) error {
	u, err := url.Parse(to)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" || u.User != nil || strings.ContainsAny(to, "{}") {
		return fault.Invalid("to", "Enter a full address such as https://example.com, without a name and password in it.")
	}
	_, err = address(to)
	return err
}

// circles tells whether sending visitors away would bring them back here.
func circles(r *record, routes []Route, to string) error {
	x := entrance.Site{ID: "x", Names: r.Names, ToMain: r.ToMain, Certificate: "shown", Routes: forWeb(routes)}
	for i, q := range routes {
		if q.Target.Kind == release {
			x.Routes[i].Target = entrance.Target{Kind: entrance.Leads, To: to}
		} else if q.Target.Kind != redirect {
			x.Routes[i].Target = nobody()
		}
	}
	l, err := entrance.Loops(&x)
	if err == nil && len(l) > 0 {
		err = fault.Spec("DOM-06-E1").With("from", l)
	}
	return err
}

// Lead brings the visitors of an environment to s, in one exchange with its
// proof, and returns when they are there. Without an address it succeeds and
// touches nothing.
func (m *Module) Lead(c *core.Ctx, app, env string, s Served) error {
	k := envKey{app, env}
	if len(m.leading(app, env)) == 0 {
		return nil // an address that comes now asks DEP itself
	}
	if err := m.fits(c, s); err != nil {
		return err
	}
	var l []*record
	if err := m.exchange(c, func(d *draft) error {
		l = nil
		for _, r := range d.live() {
			if !slices.ContainsFunc(r.Routes, func(q Route) bool { return leadsToEnv(q, app, env) }) {
				continue
			}
			if s.To != "" {
				if err := circles(r, slices.DeleteFunc(slices.Clone(r.Routes), func(q Route) bool { return q.Target.Kind == release && !leadsToEnv(q, app, env) }), s.To); err != nil {
					return err
				}
			}
			// As a changed one it is proven, and never softened.
			x, err := d.edit(r.ID)
			if err != nil {
				return err
			}
			if c.Person != nil && homeLike(c.Meta.Origin) {
				x.Home = c.Meta.Origin
			}
			l = append(l, x)
		}
		d.loose = d.loose || len(l) == 0
		d.served[k] = s
		return nil
	}); err != nil {
		return err
	}
	m.steady(c)
	for _, r := range l {
		if _, ok := m.guarded(nil, r); !ok {
			m.endStays(r.ID)
		}
		for _, q := range r.Routes {
			if leadsToEnv(q, app, env) {
				c.EmitFor("route.changed", r.object(), core.Data{"name": r.name(), "path": q.Path, "target": m.label(m.around(), q)})
				break
			}
		}
	}
	return nil
}

// forgets drops what was led for environments without an address: DEP does
// not tell about their switches. The caller holds m.mu.
func (m *Module) forgets() {
	maps.DeleteFunc(m.led, func(k envKey, _ Served) bool {
		for _, r := range m.all {
			if r.State != off && slices.ContainsFunc(r.Routes, func(q Route) bool { return leadsToEnv(q, k.app, k.env) }) {
				return false
			}
		}
		return true
	})
}

// overtaken tells whether DEP has switched an environment while this draft
// gave it its first address. DEP looks for addresses after it has changed its
// answer, and this looks after the address is there, so one of both notices.
func (m *Module) overtaken(d *draft) bool {
	for k, was := range d.asked {
		if now, ok := m.served(nil, k); ok && !reflect.DeepEqual(now, was) {
			return true
		}
	}
	return false
}

const (
	steadyLooks = 10
	steadyPause = 15 * time.Millisecond
	steadyTime  = 3 * time.Second
)

// steady waits until nobody arrives at the former state any more. The old
// processes of nginx accept for about a tenth of a second beside the new ones,
// so the first good answer proves only that there are new ones.
func (m *Module) steady(c *core.Ctx) {
	e, err := m.entrance(c, false)
	if err != nil || e == nil || e.Kind != entrance.Nginx {
		return
	}
	m.mu.RLock()
	want := m.version
	m.mu.RUnlock()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c), steadyTime)
	defer cancel()
	for good := 0; good < steadyLooks; good++ {
		l, err := m.probe(ctx, []names.Probe{{Address: "127.0.0.1", Port: 80, Name: entrance.LiveName, Path: entrance.LivePath}})
		if err != nil || len(l) == 0 {
			return // the exchange itself was proven
		}
		if v, _ := strconv.ParseInt(strings.TrimSpace(l[0].Body), 10, 64); v < want {
			good = -1
		}
		if !wait(ctx, steadyPause) {
			return
		}
	}
}

// Farewell is the last word about a deleted application. With remove, the
// addresses that lead only to it are disconnected, with the way back, and it
// disappears from the others. Otherwise its addresses keep names and
// certificate, and last goes into their own records: nobody can be asked about
// the application any more. It returns the names of all these addresses.
func (m *Module) Farewell(c *core.Ctx, app string, remove bool, last Served) (names []string, err error) {
	names = []string{}
	var t Target
	if !remove {
		if t, err = lastTarget(last); err != nil {
			return names, err
		}
	}
	if len(m.leading(app, "")) == 0 {
		return names, nil
	}
	var l []*record
	if err = m.exchange(c, func(d *draft) error {
		l = nil
		d.loose = true
		for _, r := range d.live() {
			if !slices.ContainsFunc(r.Routes, func(q Route) bool { return leadsToEnv(q, app, "") }) {
				continue
			}
			x, err := d.edit(r.ID)
			if err != nil {
				return err
			}
			l = append(l, x)
			if remove {
				left := slices.DeleteFunc(slices.Clone(x.Routes), func(q Route) bool { return leadsToEnv(q, app, "") })
				if len(left) == 0 {
					x.become(off, nil)
				} else {
					x.Routes = left
					d.versions[x.ID] = "An application was deleted"
				}
				continue
			}
			if t.Kind == redirect {
				if err := circles(x, x.Routes, t.To); err != nil {
					return err
				}
			}
			for i := range x.Routes {
				if leadsToEnv(x.Routes[i], app, "") {
					x.Routes[i].setWays([]Way{{Target: t, Weight: 1}})
				}
			}
			d.versions[x.ID] = "An application was deleted"
		}
		return nil
	}); err != nil {
		return names, err
	}
	a := m.around()
	for _, r := range l {
		names = append(names, r.name())
		d := core.Data{"name": r.name(), "path": "/", "target": ""}
		if r.State == off {
			d["state"] = off
		} else {
			d["target"] = m.label(a, mainRoute(r))
		}
		c.EmitFor("route.changed", r.object(), d)
		if _, ok := m.guarded(nil, r); !ok {
			m.endStays(r.ID)
		}
	}
	slices.Sort(names)
	return names, nil
}

func lastTarget(s Served) (Target, error) {
	if len(s.Ways) > 0 || s.Folder != "" {
		return Target{}, fault.Invalid("last", "Nothing of a deleted application can be shown.")
	}
	switch {
	case s.To != "":
		return Target{Kind: redirect, To: s.To}, away(s.To)
	case s.Closed:
		return Target{Kind: closed}, nil
	case s.Notice != nil:
		n := said(s.Notice.Title, s.Notice.Text, "Not available")
		return Target{Kind: last, Title: n.Title, Text: n.Text}, nil
	}
	return Target{Kind: last, Title: "Not available", Text: "This application is no longer available."}, nil
}

// ---- numbers --------------------------------------------------------------------------

// Numbers counts the visitors of an environment, about ten seconds late and in
// whole minutes of the last two days. port is one way of it. 0 means all, also
// what the web server answered by itself; then a minute that had begun before
// from does not count, so that nothing of a former release gets in. Errors are
// only those of the application: a notice with 503 is none. DOM-12-E1 says that
// nobody counts.
func (m *Module) Numbers(ctx context.Context, app, env string, port int, from, to time.Time) (Numbers, error) {
	var out Numbers
	e, err := m.entrance(m.k.System(ctx, "domains.traffic", "DOM-12"), false)
	if err != nil {
		return out, err
	}
	able := e != nil && slices.Contains(e.Can, "traffic")
	begin := from.Unix() - from.Unix()%minuteStep
	if port == 0 && begin < from.Unix() {
		begin += minuteStep
	}
	counted := false
	var times [12]int64
	for _, r := range m.leading(app, env) {
		if !r.Record || !able {
			continue
		}
		counted = true
		not := map[int]bool{}
		if port == 0 {
			not = m.otherPorts(ctx, r, app, env)
		}
		if err := m.ways(ctx, r.ID, begin, to.Unix(), func(p int, requests, failed int64, t [12]int64) {
			if port != 0 && p != port || not[p] {
				return
			}
			out.Requests += requests
			if p != 0 {
				out.Errors += failed
			}
			for i := range t {
				times[i] += t[i]
			}
		}); err != nil {
			return out, err
		}
	}
	if !counted {
		f := fault.Spec("DOM-12-E1")
		if !able {
			f.Message, f.Next = "The web server of this server reports no requests.", "Use nginx or Caddy to see numbers."
		}
		return out, f
	}
	out.SlowMs = int64(percentile(times, 0.95))
	return out, nil
}

// otherPorts are those to which the other routes of an address lead now.
func (m *Module) otherPorts(ctx context.Context, r *record, app, env string) map[int]bool {
	out, own := map[int]bool{}, map[int]bool{}
	a := m.around()
	m.mu.RLock()
	over := maps.Clone(m.ports)
	m.mu.RUnlock()
	for _, q := range r.Routes {
		for _, w := range q.ways() {
			if w.Target.Kind != release {
				out[m.resolve(ctx, a, w.Target, over).Port] = true
				continue
			}
			s, _ := m.served(nil, envKey{w.Target.App, w.Target.Env})
			for _, x := range s.Ways {
				if leadsToEnv(q, app, env) {
					own[x.Port] = true
				} else {
					out[x.Port] = true
				}
			}
		}
	}
	maps.DeleteFunc(out, func(p int, _ bool) bool { return own[p] })
	return out
}

func (m *Module) ways(ctx context.Context, site string, from, to int64, each func(port int, requests, failed int64, times [12]int64)) error {
	rows, err := m.k.Volatile.Read().QueryContext(ctx, `SELECT port, requests, failed, times FROM dom_way WHERE site=? AND at>=? AND at<?`, site, from, to)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var p int
		var requests, failed int64
		var raw string
		var times [12]int64
		if err := rows.Scan(&p, &requests, &failed, &raw); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(raw), &times); err != nil {
			return err
		}
		each(p, requests, failed, times)
	}
	return rows.Err()
}
