package dom

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/fault"
	entry "github.com/nova-desktop/nova/internal/helper/entrance/api"
	"github.com/nova-desktop/nova/internal/names"
	"github.com/nova-desktop/nova/internal/rpc"
)

// The planner is the only one that changes what the web server does. A wish
// changes a draft of the records; the planner turns the whole draft into a
// state, lets the helper exchange it, looks whether everything still works,
// and only then says yes and stores the records (DOM-R1). So the records never
// tell of something that visitors do not get.
//
// What arrives while an exchange runs is combined into the next one.

type draft struct {
	m         *Module
	all       map[string]*record
	certs     map[string]*cert
	ports     map[string]int
	served    map[envKey]Served     // what Lead changes
	asked     map[envKey]Served     // what DEP said about the others
	redirects map[string][]Redirect // only the changed ones
	changed   map[string]bool
	versions  map[string]string // address -> what was changed
	steps     []func(*sql.Tx) error
	park      []string // files of the present web server that NOVA takes over
	back      []string // and those that it gives back
	keys      []string // certificates that nobody needs afterwards
	anyway    map[string]bool
	// loose lets a wish through that must not depend on a web server.
	loose bool
	by    string
}

// edit returns a copy of a record that may be changed.
func (d *draft) edit(id string) (*record, error) {
	r := d.all[id]
	if r == nil {
		return nil, fault.NotFound()
	}
	if !d.changed[id] {
		r = r.clone()
		d.all[id], d.changed[id] = r, true
	}
	return r, nil
}

func (d *draft) add(r *record) { d.all[r.ID], d.changed[r.ID] = r, true }

// drop removes a record completely. A certificate that another address uses
// too goes over to that one; the keys of the others are removed afterwards.
func (d *draft) drop(id string) {
	delete(d.all, id)
	d.changed[id] = true
	for _, q := range d.certs {
		if q.Address != id {
			continue
		}
		heir := ""
		for _, r := range d.all {
			if r.Certificate == q.ID {
				heir = r.ID
			}
		}
		if heir != "" {
			d.cert(q.ID).Address = heir
			continue
		}
		delete(d.certs, q.ID)
		d.keys = append(d.keys, q.ID)
	}
}

func (d *draft) cert(id string) *cert {
	x := d.certs[id]
	if x == nil {
		return nil
	}
	y := *x
	d.certs[id] = &y
	d.steps = append(d.steps, func(tx *sql.Tx) error { return putCertificate(tx, &y) })
	return &y
}

func (d *draft) addCert(x *cert) {
	d.certs[x.ID] = x
	d.steps = append(d.steps, func(tx *sql.Tx) error { return putCertificate(tx, x) })
}

func (d *draft) step(fn func(*sql.Tx) error) { d.steps = append(d.steps, fn) }

// redirectsOf reads the present ones, or those that this draft has changed.
func (d *draft) redirectsOf(ctx context.Context, id string) ([]Redirect, error) {
	if l, ok := d.redirects[id]; ok {
		return l, nil
	}
	if r := d.all[id]; r == nil || r.Redirects == 0 {
		return []Redirect{}, nil
	}
	return readRedirects(ctx, d.m.k.DB(), id)
}

// user returns who uses a name.
func (d *draft) user(name string) *record {
	for _, r := range d.all {
		if r.State != off && slices.Contains(r.Names, name) {
			return r
		}
	}
	return nil
}

// fork gives a wish its own draft, so that one that fails leaves no trace.
func (d *draft) fork() *draft {
	x := *d
	x.all, x.certs, x.ports = maps.Clone(d.all), maps.Clone(d.certs), maps.Clone(d.ports)
	x.redirects, x.versions, x.anyway = maps.Clone(d.redirects), maps.Clone(d.versions), maps.Clone(d.anyway)
	// What the former wish has changed is copied again before the next change.
	x.changed = maps.Clone(d.changed)
	for id := range x.changed {
		if x.all[id] != nil {
			x.all[id] = x.all[id].clone()
		}
	}
	x.served = maps.Clone(d.served)
	x.steps, x.park, x.back, x.keys = slices.Clone(d.steps), slices.Clone(d.park), slices.Clone(d.back), slices.Clone(d.keys)
	return &x
}

type wish struct {
	fn   func(*draft) error
	by   string
	err  error
	over bool
}

// exchange carries out one wish. fn may run more than once and only changes
// the draft.
func (m *Module) exchange(c *core.Ctx, fn func(*draft) error) error {
	w := &wish{fn: fn}
	if c.Person != nil {
		w.by = c.Person.Name
	}
	m.qmu.Lock()
	m.queue = append(m.queue, w)
	m.qmu.Unlock()
	m.turn.Lock()
	defer m.turn.Unlock()
	if w.over { // somebody before us has taken it along
		return w.err
	}
	m.qmu.Lock()
	all := m.queue
	m.queue = nil
	m.qmu.Unlock()
	// An exchange that has begun is finished, whoever leaves meanwhile.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c), exchangeTime)
	defer cancel()
	x := c.With(ctx)
	if err := m.together(x, all); err != nil {
		for _, y := range all {
			if y.err != nil {
				continue // refused by itself, before the exchange
			}
			if len(all) > 1 {
				// One of them may be to blame; nobody pays for a neighbour.
				err = m.together(x, []*wish{y})
			}
			if y.err == nil {
				y.err = err
			}
		}
	}
	for _, y := range all {
		y.over = true
	}
	return w.err
}

const (
	exchangeTime = 50 * time.Second
	recordTime   = 30 * time.Second
)

func (m *Module) draft() *draft {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return &draft{m: m, all: maps.Clone(m.all), certs: maps.Clone(m.certs), ports: maps.Clone(m.ports), redirects: map[string][]Redirect{}, changed: map[string]bool{}, versions: map[string]string{}, served: map[envKey]Served{}, asked: map[envKey]Served{}, anyway: map[string]bool{}}
}

func (m *Module) together(c *core.Ctx, l []*wish) error {
	d := m.draft()
	n := 0
	for _, w := range l {
		x := d.fork()
		x.by = w.by
		if w.err = func() (err error) {
			defer func() {
				if v := recover(); v != nil {
					m.k.Log.Error("a wish for the entrance failed", "panic", v)
					err = errors.New("unexpected failure")
				}
			}()
			return w.fn(x)
		}(); w.err == nil {
			d = x
			n++
		}
	}
	if n == 0 {
		return nil
	}
	return m.carryOut(c, d)
}

// carryOut brings a draft to the web server and then into the records.
func (m *Module) carryOut(c *core.Ctx, d *draft) error {
	e, err := m.entrance(c, false)
	if err != nil || e == nil {
		if d.loose {
			return m.commit(c, d, 0, "")
		}
		if err == nil {
			err = noEntrance()
		}
		return err
	}
	a := m.around()
	s, places, err := m.state(c, d, a, e)
	if err != nil {
		return err
	}
	content, size := digestOf(s)
	if size > stateMax {
		return fault.New(409, "DOM-TOO-LARGE", "All redirects of this server together are too many for the web server.", "Remove redirects that nobody uses any more, or use patterns.")
	}
	m.mu.RLock()
	same := content == m.content && e.State == m.version && m.version > 0
	version := max(m.version, e.State) + 1
	m.mu.RUnlock()
	if same && len(d.park)+len(d.back) == 0 {
		return m.commit(c, d, 0, "")
	}
	s.Version = version
	// Long tables that stay as they are were checked when they came, and the
	// helper reads everything again before it changes anything.
	quick := *s
	quick.Sites = slices.Clone(s.Sites)
	for i, x := range quick.Sites {
		if _, new := d.redirects[x.ID]; !new {
			quick.Sites[i].Redirects = nil
		}
	}
	if err := entrance.Check(&quick, m.rules()); err != nil {
		return err
	}
	m.announce(d)
	defer m.announce(nil)
	if err := m.apply(c, d, s, places, e); err != nil {
		m.forgetEntrance()
		m.stir() // the yes may have arrived although the answer did not
		return err
	}
	// A slow exchange does not take the time for its own record.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c), recordTime)
	defer cancel()
	if err := m.commit(c.With(ctx), d, version, content); err != nil {
		// Visitors already get the new state, but the records do not tell of
		// it. The records win.
		m.forgetEntrance()
		m.stir()
		return err
	}
	if len(d.park)+len(d.back) > 0 {
		m.forgetEntrance()
	} else {
		m.sawState(version)
	}
	if m.overtaken(d) {
		if err := m.carryOut(c, m.draft()); err != nil {
			m.k.Log.Warn("a switch during another change is made up for later", "err", err)
			m.stir()
		}
	}
	return nil
}

// stateMax fits into one message to the helper together with its envelope.
const stateMax = 7 << 20

func digestOf(s *entrance.State) (string, int) {
	x := *s
	x.Version = 0
	b, _ := json.Marshal(x)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:]), len(b)
}

func (m *Module) commit(c *core.Ctx, d *draft, version int64, content string) error {
	at := version
	if at == 0 {
		m.mu.RLock()
		at = m.version
		m.mu.RUnlock()
	}
	err := m.k.Tx(c, func(tx *sql.Tx) error {
		for id, l := range d.redirects {
			if r := d.all[id]; r != nil {
				d.changed[id] = true
				r.Redirects = len(l)
			}
		}
		for id := range d.changed {
			r := d.all[id]
			if r == nil {
				continue
			}
			if _, ok := d.versions[id]; ok {
				r.Version = max(at, r.Version+1)
			}
		}
		// Names may move from one address to another, so they are all freed first.
		for id := range d.changed {
			if _, err := tx.Exec(`DELETE FROM dom_name WHERE address=?`, id); err != nil {
				return err
			}
		}
		for id := range d.changed {
			if r := d.all[id]; r != nil {
				if err := putRecord(tx, r); err != nil {
					return err
				}
			}
		}
		for id, l := range d.redirects {
			if d.all[id] != nil {
				if err := putRedirects(c, tx, id, l); err != nil {
					return err
				}
			}
		}
		for _, fn := range d.steps {
			if err := fn(tx); err != nil {
				return err
			}
		}
		// Last, because a certificate may have gone over to another address.
		for id := range d.changed {
			if d.all[id] == nil {
				if _, err := tx.Exec(`DELETE FROM dom_address WHERE id=?`, id); err != nil {
					return err
				}
			}
		}
		for id, what := range d.versions {
			r := d.all[id]
			if r == nil {
				continue
			}
			l, ok := d.redirects[id]
			if !ok {
				var err error
				if l, err = readRedirects(c, tx, id); err != nil {
					return err
				}
			}
			if err := putVersion(tx, r, l, d.by, what); err != nil {
				return err
			}
		}
		if version > 0 {
			_, err := tx.Exec(`UPDATE dom_entrance SET version=?, content=?`, version, content)
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.all, m.certs, m.ports = d.all, d.certs, d.ports
	maps.Copy(m.led, d.served)
	m.forgets()
	if version > 0 {
		m.version, m.content = version, content
	}
	m.mu.Unlock()
	m.tellGate()
	for _, id := range d.keys {
		m.forgetKey(c, id)
	}
	return nil
}

func noEntrance() *fault.Fault {
	return fault.New(409, "DOM-NO-ENTRANCE", "No web server receives visitors for NOVA yet.", "Install one, or let NOVA add its addresses to the present one.")
}

// ---- the state ----------------------------------------------------------------

// place says where a route really leads, for the look afterwards.
type place struct {
	site    string
	name    string
	tls     bool
	path    string
	strip   bool
	targets [waysMax]backend // without those that are gone
	kind    string
	other   string // what it is instead of ports, for releases
	covered bool   // the gate or a notice answers instead of the target
	notice  bool
	port    int // instead of 443
}

func (m *Module) state(ctx context.Context, d *draft, a *around, e *entry.Server) (*entrance.State, []place, error) {
	s := &entrance.State{Oldest: m.k.Settings.String(setOldest), Sites: []entrance.Site{}}
	places := []place{}
	record := false
	for _, id := range slices.Sorted(maps.Keys(d.all)) {
		r := d.all[id]
		if r.State == off {
			continue
		}
		x := entrance.Site{ID: r.ID, Names: r.Names, ToMain: r.ToMain, Routes: []entrance.Route{}, Headers: headers, Record: r.Record && slices.Contains(e.Can, "traffic")}
		if r.Own {
			x.Record = false
		}
		record = record || x.Record
		if q := d.certs[r.Certificate]; q != nil && q.State != requested && q.Start != "" {
			x.Certificate = q.ID
		}
		if r.Protection.Kind != none {
			if !slices.Contains(e.Can, "gate") {
				return nil, nil, noGate().With("name", r.name())
			}
			x.Gate = &entrance.Gate{Open: append([]string{}, r.Protection.Open...), PassName: r.Protection.PassName}
		}
		if r.Notice != none {
			x.Notice = notice(r)
		}
		x.Hooks = leadsToRelease(r)
		for _, q := range r.Routes {
			o := entrance.Route{ID: q.ID, Path: q.Path, Strip: q.Strip, Target: entrance.Target{Kind: entrance.Ports}}
			p := place{site: r.ID, name: r.name(), tls: x.Certificate != "", path: q.Path, strip: q.Strip, kind: q.Target.Kind, covered: x.Gate != nil || x.Notice != nil, notice: x.Notice != nil}
			switch q.Target.Kind {
			case folder:
				o.Target = entrance.Target{Kind: entrance.Folder, Folder: q.Target.Folder, Whole: q.Target.Whole}
			case door:
				o.Target, p.other, p.port = entrance.Target{Kind: entrance.Door}, door, r.Port
				x.Port, x.Record = r.Port, false
			case redirect:
				o.Target = entrance.Target{Kind: entrance.Leads, To: q.Target.To, Permanent: q.Target.Permanent}
			case release, closed, last:
				m.lead(a, d, q.Target, &o, slices.Contains(e.Can, "gate") && m.lets(r))
				p.covered, p.notice = p.covered || o.Notice != nil, p.notice || o.Notice != nil
				if o.Target.Kind == entrance.Ports {
					for i, b := range o.Target.Ports {
						p.targets[i] = backend{b.Address, b.Port}
					}
				} else {
					p.other = o.Target.Folder + o.Target.To + o.Target.Kind
				}
			default:
				o.Target.Ports = m.backends(ctx, a, q, d.ports)
				for i, b := range o.Target.Ports {
					p.targets[i] = backend{b.Address, b.Port}
				}
			}
			x.Routes = append(x.Routes, o)
			places = append(places, p)
		}
		var err error
		if x.Redirects, err = d.redirectsOf(ctx, id); err != nil {
			return nil, nil, err
		}
		if !d.changed[id] {
			m.soften(&x)
		}
		s.Sites = append(s.Sites, x)
	}
	if record {
		s.Traffic = &entrance.Traffic{Port: trafficPort(), Key: m.trafficKey, Visitors: m.k.Settings.String(setVisitors)}
	}
	return s, places, nil
}

// backends are the places of all targets of a route. One that is gone gets no
// visitors as long as another one remains, and two that have come to the same
// place are one with both shares.
func (m *Module) backends(ctx context.Context, a *around, q Route, over map[string]int) []entrance.Backend {
	var out []entrance.Backend
	for _, w := range q.ways() {
		b := m.resolve(ctx, a, w.Target, over)
		if b == nowhere {
			continue
		}
		if i := slices.IndexFunc(out, func(o entrance.Backend) bool { return o.Address == b.Address && o.Port == b.Port }); i >= 0 {
			out[i].Weight = min(100, out[i].Weight+w.Weight)
			continue
		}
		out = append(out, entrance.Backend{Address: b.Address, Port: b.Port, Weight: w.Weight})
	}
	if len(out) == 0 {
		out = append(out, entrance.Backend{Address: nowhere.Address, Port: nowhere.Port, Weight: 1})
	}
	return out
}

// soften keeps one address whose target is not allowed any more, such as the
// folder of a deleted project, from blocking the changes of all others. Its
// visitors get an error there.
func (m *Module) soften(x *entrance.Site) {
	try := *x
	try.Redirects = nil
	rules := m.rules()
	if entrance.Check(&entrance.State{Oldest: entrance.TLS12, Sites: []entrance.Site{try}}, rules) == nil {
		return
	}
	x.Routes = slices.Clone(x.Routes)
	for i, q := range x.Routes {
		try.Routes = []entrance.Route{q}
		if entrance.Check(&entrance.State{Oldest: entrance.TLS12, Sites: []entrance.Site{try}}, rules) != nil {
			x.Routes[i].Target = entrance.Target{Kind: entrance.Ports, Ports: []entrance.Backend{{Address: nowhere.Address, Port: nowhere.Port, Weight: 1}}}
		}
	}
}

// headers is the start value of dom.standard-protection-headers. The setting
// itself comes with DOM-07, which lets people see and correct its effect.
const headers = "basic"

func notice(r *record) *entrance.Notice {
	n := &entrance.Notice{Title: "Back soon", Text: r.NoticeText, Retry: 600}
	if r.Notice == Resting {
		n.Title, n.Retry = "This site is resting", 0
		if n.Text == "" {
			n.Text = "It is not in use at the moment."
		}
	}
	if n.Text == "" {
		n.Text = "Work is being done on this site. Please come back in a few minutes."
	}
	return n
}

// ---- exchange and look ----------------------------------------------------------

// view is one thing that a visitor could see, before and after.
type view struct {
	probe names.Probe
	what  string
	// direct are the targets themselves, asked without the web server. They
	// decide for a new or changed target what "works" means.
	direct []names.Probe
	fresh  bool // did not exist before
	notice bool // answers with an error on purpose
	strict bool // goes over to or from another web server, so even a missing page is worse
	before names.Probed
	told   []names.Probed // by the targets themselves
}

// Unchanged sites are only greeted, because a page of an application may take
// long. Beyond this number a random choice of them is.
const greeted = 60

func (m *Module) views(d *draft, s *entrance.State, places []place, e *entry.Server) []view {
	m.mu.RLock()
	was, first := m.places, m.version == 0
	m.mu.RUnlock()
	// After a restart nobody knows what was there before.
	first = first || was != nil
	old := map[string]place{}
	sites := map[string]bool{}
	for _, p := range was {
		old[p.site+"\x00"+p.path] = p
		sites[p.site] = true
	}
	var near, far []view
	moved := map[string]bool{}
	for _, p := range places {
		if o, ok := old[p.site+"\x00"+p.path]; !ok || o != p {
			moved[p.site] = true
		}
	}
	for id := range d.changed {
		moved[id] = true
	}
	n := map[string]int{}
	for _, p := range places {
		if !moved[p.site] {
			if n[p.site]++; n[p.site] == 1 && p.tls {
				far = append(far, view{probe: names.Probe{Address: "127.0.0.1", Port: p.https(), TLS: true, Name: p.name}, what: p.name})
			}
			continue
		}
		if n[p.site]++; n[p.site] > 10 {
			continue
		}
		at := strings.TrimSuffix(p.path, "*")
		if strings.Contains(at, "*") {
			continue // no single address stands for such a pattern
		}
		if p.path != at && !strings.HasSuffix(at, "/") {
			at = "/"
		}
		v := view{probe: names.Probe{Address: "127.0.0.1", Port: 80, Name: p.name, Path: at}, what: p.name + at, fresh: first && !sites[p.site] && len(d.park) == 0, strict: len(d.park) > 0, notice: p.notice}
		if p.tls {
			v.probe.Port, v.probe.TLS = p.https(), true
		}
		o, had := old[p.site+"\x00"+p.path]
		if p.tls && p.targets[0].Port > 0 && !p.covered && (!had || o.targets != p.targets || o.strip != p.strip || o.covered) {
			in := at
			if p.strip && p.path != "/" {
				in = "/" + strings.TrimPrefix(strings.TrimPrefix(at, strings.TrimSuffix(p.path, "/")), "/")
			}
			for _, b := range p.targets {
				if b.Port > 0 {
					v.direct = append(v.direct, names.Probe{Address: b.Address, Port: b.Port, Name: p.name, Path: in})
				}
			}
		}
		near = append(near, v)
	}
	// Addresses that go back to the present web server have to answer there.
	m.mu.RLock()
	for id := range d.changed {
		if r := m.all[id]; r != nil && d.all[id] == nil && len(d.back) > 0 && r.State != off && r.Notice == none {
			near = append(near, view{probe: names.Probe{Address: "127.0.0.1", Port: 443, TLS: true, Name: r.name(), Path: "/"}, what: r.name(), strict: true})
		}
	}
	m.mu.RUnlock()
	// The sites of the present web server that NOVA only stands beside.
	for _, f := range e.Sites {
		if slices.Contains(d.park, f.File) || len(f.Names) == 0 || strings.ContainsAny(f.Names[0], "*~_ ") || !strings.Contains(f.Names[0], ".") {
			continue
		}
		if slices.Contains(f.Ports, 443) {
			far = append(far, view{probe: names.Probe{Address: "127.0.0.1", Port: 443, TLS: true, Name: f.Names[0]}, what: f.Names[0]})
		} else if slices.Contains(f.Ports, 80) {
			far = append(far, view{probe: names.Probe{Address: "127.0.0.1", Port: 80, Name: f.Names[0]}, what: f.Names[0]})
		}
	}
	if len(far) > greeted {
		rand.Shuffle(len(far), func(i, j int) { far[i], far[j] = far[j], far[i] })
		far = far[:greeted]
	}
	if len(near) > 200 {
		near = near[:200]
	}
	return append(near, far...)
}

// probe opens addresses in the order of the list, in several calls at once if
// it is long.
func (m *Module) probe(ctx context.Context, l []names.Probe) ([]names.Probed, error) {
	out := make([]names.Probed, 0, len(l))
	type part struct {
		l   []names.Probed
		err error
	}
	var parts []chan part
	for some := range slices.Chunk(l, names.MaxProbes) {
		c := make(chan part, 1)
		parts = append(parts, c)
		go func() {
			x, err := m.names.Probe(ctx, names.ProbeIn{Probes: some})
			if err == nil && len(x.Results) != len(some) {
				err = errors.New("the part for names left out an answer")
			}
			c <- part{x.Results, err}
		}()
	}
	var err error
	for _, c := range parts {
		x := <-c
		out = append(out, x.l...)
		err = errors.Join(err, x.err)
	}
	return out, err
}

func broken(p names.Probed) bool {
	return !p.Open || p.Status == 502 || p.Status == 503 || p.Status == 504
}

// apply lets the helper exchange the state and says yes only if the running
// web server shows the new version and nothing has become worse.
func (m *Module) apply(c *core.Ctx, d *draft, s *entrance.State, places []place, e *entry.Server) error {
	views := m.views(d, s, places, e)
	l := []names.Probe{}
	for _, v := range views {
		l = append(l, v.probe)
	}
	for _, v := range views {
		l = append(l, v.direct...)
	}
	res, err := m.probe(c, l)
	if err != nil {
		return err // without eyes nothing is changed
	}
	n := len(views)
	for i := range views {
		views[i].before = res[i]
		views[i].told = res[n : n+len(views[i].direct)]
		n += len(views[i].direct)
	}
	in := entry.ApplyIn{State: *s, Park: append([]string{}, d.park...), Return: append([]string{}, d.back...)}
	call, err := core.Open(c, c.Helper(), entry.OpApply, in)
	if err != nil {
		return err
	}
	defer call.Close()
	var done entry.Applied
	if err := receive(call, &done); err != nil {
		return err
	}
	limit, cancel := context.WithTimeout(c, m.patience)
	why := m.healthy(limit, s.Version, views)
	cancel()
	if err := call.Send(entry.Keep{Keep: why == nil}); err != nil {
		return err
	}
	var kept entry.Kept
	if err := receive(call, &kept); err != nil {
		return err
	}
	if why != nil {
		return why
	}
	if kept.Version != s.Version {
		return unhealthy("The helper did not keep the new state.")
	}
	m.closed(c, d, done.Closed)
	m.mu.Lock()
	m.places = places
	m.mu.Unlock()
	return nil
}

func unhealthy(detail string) *fault.Fault {
	return fault.New(409, "DOM-UNHEALTHY", "The web server did not work well with this change, so the former state is back.", "Look at the details. Nothing was changed for your visitors.").WithDetail(detail)
}

// healthy looks from the outside. A web server hands over to its new state
// within moments, so a bad first answer is asked again.
func (m *Module) healthy(ctx context.Context, version int64, views []view) *fault.Fault {
	mark := names.Probe{Address: "127.0.0.1", Port: 80, Name: entrance.LiveName, Path: entrance.LivePath}
	want := strconv.FormatInt(version, 10)
	for pause := 15 * time.Millisecond; ; pause = min(2*pause, 500*time.Millisecond) {
		r, err := m.probe(ctx, []names.Probe{mark})
		if err == nil && strings.TrimSpace(r[0].Body) == want {
			break
		}
		if !wait(ctx, pause) {
			said := "The running web server does not show the new state."
			if err == nil && r[0].Failed != "" {
				said += " " + r[0].Failed
			}
			return unhealthy(said)
		}
	}
	open := views
	for try := 0; ; try++ {
		l := []names.Probe{}
		for _, v := range open {
			l = append(l, v.probe)
		}
		r, err := m.probe(ctx, l)
		if err != nil {
			return unhealthy("The addresses could not be tested: " + fault.From(err).Message)
		}
		var bad []view
		said := ""
		for i, v := range open {
			if s := v.worse(r[i]); s != "" {
				bad = append(bad, v)
				if said == "" {
					said = v.what + ": " + s
				}
			}
		}
		if len(bad) == 0 {
			return nil
		}
		if try == 4 || !wait(ctx, time.Duration(50<<try)*time.Millisecond) {
			return unhealthy(said)
		}
		open = bad
	}
}

// worse compares one view with what it was before. The answer is a sentence
// or "".
func (v *view) worse(now names.Probed) string {
	if v.probe.TLS && now.Open && len(now.Names) > 0 && !covers(now.Names, v.probe.Name) {
		if v.fresh || covers(v.before.Names, v.probe.Name) || len(v.before.Names) == 0 {
			return "the certificate of another name is shown."
		}
	}
	if v.strict && now.Status >= 400 && v.before.Status > 0 && v.before.Status < 400 {
		return fmt.Sprintf("it answered with %d before and with the error %d now.", v.before.Status, now.Status)
	}
	if !broken(now) || now.Failed == names.ProbeForbidden || v.notice && now.Open {
		return ""
	}
	said := "it does not answer."
	if now.Open {
		said = fmt.Sprintf("it answers with the error %d.", now.Status)
	} else if now.Failed != "" {
		said = "it does not answer: " + now.Failed
	}
	switch {
	case v.probe.Path == "":
		if !v.before.Open {
			return "" // was closed before
		}
	case !now.Open:
		if !v.before.Open && !v.fresh {
			return ""
		}
	case v.direct != nil:
		if slices.ContainsFunc(v.told, broken) {
			// A target itself is silent, and the person knows. Or it stands in
			// a network where nobody may look, so nothing is known.
			return ""
		}
	case broken(v.before) || v.fresh:
		return ""
	}
	return said
}

func covers(l []string, name string) bool {
	for _, n := range l {
		if n == name {
			return true
		}
		if rest, ok := strings.CutPrefix(n, "*."); ok {
			if _, parent, ok := strings.Cut(name, "."); ok && parent == rest {
				return true
			}
		}
	}
	return false
}

func wait(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func receive(call *rpc.Call, v any) error {
	for {
		f, err := call.Recv()
		if errors.Is(err, io.EOF) {
			return fault.Unavailable("The privileged helper")
		}
		if err != nil {
			return err
		}
		if f.Message != nil {
			return json.Unmarshal(f.Message, v)
		}
	}
}

// ---- keeping both sides equal ------------------------------------------------------

// settle compares records and web server and corrects the web server: after a
// restart, after a crash in the middle of an exchange, and when a container or
// a program has moved.
func (m *Module) settle(ctx context.Context) error {
	m.mu.RLock()
	idle := len(m.all) == 0 && m.version == 0
	m.mu.RUnlock()
	if idle {
		return nil
	}
	c := m.k.System(ctx, "domains.settle", "DOM-02")
	e, err := m.entrance(c, true)
	if err != nil || e == nil {
		return err
	}
	return m.exchange(c, func(*draft) error { return nil })
}
