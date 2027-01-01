package dom

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/publicsuffix"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/iam"
)

type checkIn struct {
	Name    string `json:"name"`
	WWW     bool   `json:"www,omitempty"` // look at the other form too
	Project string `json:"project,omitempty"`
}
type Checked struct {
	Name  string `json:"name"`
	Shown string `json:"shown"`
	// WWW: the name is a domain by itself, so people also try it with www.
	WWW         bool     `json:"www"`
	DNS         DNS      `json:"dns"`
	Used        *Used    `json:"used,omitempty"`
	Suggestions []string `json:"suggestions"`
}

type connectIn struct {
	Name    string `json:"name"`
	WWW     string `json:"www"`            // none, both, redirect
	Main    string `json:"main,omitempty"` // name, www
	Target  Target `json:"target"`
	Project string `json:"project,omitempty"`
	Move    bool   `json:"move,omitempty"`
}

func (m *Module) connectActions() {
	core.Handle(m.k, core.Action{Name: "domains.check", Feature: "DOM-01", Permission: "domains.manage", Risk: core.View, Timeout: 40 * time.Second}, m.check)
	core.Handle(m.k, core.Action{Name: "domains.connect", Feature: "DOM-01", Timeout: time.Minute}, m.connect)
	core.Handle(m.k, core.Action{Name: "domains.dns", Feature: "DOM-01", Permission: "domains.read", Risk: core.View, Timeout: 40 * time.Second}, func(c *core.Ctx, in idIn) (DNS, error) {
		r, err := m.reach(c, in.ID)
		if err != nil {
			return DNS{}, err
		}
		if r.State == off {
			return DNS{}, isOff()
		}
		m.lookedOn(r)
		d, err := m.dns(c, r.Names)
		if err != nil {
			return d, err
		}
		m.shielded(c, r, d)
		m.proceed(m.k.System(c, "domains.connect", "DOM-01"), r.ID, d)
		return d, nil
	})
	core.Handle(m.k, core.Action{Name: "domains.disconnect", Feature: "DOM-01", Fresh: core.No, Timeout: time.Minute}, m.disconnect)
	core.Handle(m.k, core.Action{Name: "domains.disconnect.back", Feature: "DOM-01", Fresh: core.No, Timeout: time.Minute}, m.connectAgain)
}

func other(name string) string {
	if n, ok := strings.CutPrefix(name, "www."); ok {
		return n
	}
	return "www." + name
}

func (m *Module) check(c *core.Ctx, in checkIn) (Checked, error) {
	out := Checked{Suggestions: []string{}}
	n, err := tidy(in.Name)
	if err != nil {
		return out, err
	}
	if err := ownName(c, n); err != nil {
		return out, err
	}
	l := []string{n}
	if in.WWW {
		l = append(l, other(n))
	}
	out.Name, out.Shown = n, shown(n)
	apex, err := publicsuffix.EffectiveTLDPlusOne(n)
	out.WWW = err == nil && (n == apex || n == "www."+apex)
	out.Used = m.usedBy(c, l, "")
	word, _, _ := strings.Cut(strings.TrimPrefix(n, "www."), ".")
	if in.Project != "" && m.sees(c.Person, in.Project) {
		word = m.projectName(in.Project)
	}
	out.Suggestions = m.suggest(c.Person, word, n)
	out.DNS, err = m.dns(c, l)
	return out, err
}

// ownName protects the address at which people reach NOVA itself.
func ownName(c *core.Ctx, n string) error {
	if strings.EqualFold(iam.HostOf(c.Meta), n) {
		return fault.New(403, "DOM-OWN", "Under this name you use NOVA itself.", "Choose another name for the application.").With("field", "name")
	}
	return nil
}

// suggest offers names below the domains that already lead here.
func (m *Module) suggest(p *core.Person, word, but string) []string {
	out := []string{}
	word = strings.Trim(strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			return r
		case r >= 'A' && r <= 'Z':
			return r + 'a' - 'A'
		}
		return '-'
	}, word), "-")
	if word == "" || len(word) > 40 {
		return out
	}
	taken, zones := map[string]bool{but: true}, []string{}
	for _, r := range m.list() {
		for _, n := range r.Names {
			taken[n] = true
			if z, err := publicsuffix.EffectiveTLDPlusOne(n); err == nil && m.sees(p, r.Project) && r.State == works && !slices.Contains(zones, z) {
				zones = append(zones, z)
			}
		}
	}
	for _, z := range zones {
		if n := word + "." + z; !taken[n] && len(out) < 5 {
			if n, err := tidy(n); err == nil {
				out = append(out, n)
			}
		}
	}
	return out
}

func (in *connectIn) names() ([]string, error) {
	n, err := tidy(in.Name)
	if err != nil {
		return nil, err
	}
	switch in.WWW {
	case "none", "":
		return []string{n}, nil
	case "both", "redirect":
	default:
		return nil, fault.Invalid("www", "Choose none, both or redirect.")
	}
	n = strings.TrimPrefix(n, "www.")
	if n, err = tidy(n); err != nil {
		return nil, err
	}
	w, err := tidy("www." + n)
	if err != nil {
		return nil, err
	}
	switch in.Main {
	case "name", "":
		return []string{n, w}, nil
	case "www":
		return []string{w, n}, nil
	}
	return nil, fault.Invalid("main", "Choose the name with or without www.")
}

func usedFault(u *Used) *fault.Fault {
	f := fault.New(409, "DOM-USED", "This name already leads to something on this server: "+u.Target+".", "Move the name here, or choose another one.")
	if u.By == "found" {
		f.Next = "Take the address over from the present web server first, or choose another name."
	}
	f = f.With("by", u.By).With("target", u.Target)
	if u.ID != "" {
		f = f.With("id", u.ID)
	}
	if u.File != "" {
		f = f.With("file", u.File)
	}
	return f
}

func (m *Module) connect(c *core.Ctx, in connectIn) (out addressOut, err error) {
	l, err := in.names()
	if err != nil {
		return out, err
	}
	c.Note("name", l[0])
	for _, n := range l {
		if err := ownName(c, n); err != nil {
			return out, err
		}
	}
	if err := m.permitted(c, &in.Target); err != nil {
		return out, err
	}
	project := in.Project
	if project == "" {
		project = in.Target.Project
		if x, ok := m.portsOf(); ok && in.Target.Kind == port {
			if id, _, ok := x.PortOf(in.Target.Port); ok {
				project = id
			}
		}
		if in.Target.Kind == release {
			project = m.environments()[envKey{in.Target.App, in.Target.Env}].project
		}
	} else if m.projectName(project) == "" || !m.sees(c.Person, project) {
		return out, fault.NotFound()
	}
	if !c.MayIn("domains.manage", project) {
		if project == "" {
			return out, fault.Forbidden("domains.manage").With("action", c.Action.Name)
		}
		return out, fault.NotFound()
	}
	if u := m.usedBy(c, l, ""); u != nil && (u.By == "found" || u.ID == "" || !in.Move) {
		return out, usedFault(u)
	}
	now := core.Now()
	r := &record{ID: core.NewID(), Names: l, ToMain: in.WWW == "redirect", Project: project, State: waiting, Since: now, Record: true, Notice: none, Protection: protection{Kind: none},
		Routes: []Route{{ID: core.NewID(), Path: "/", Target: in.Target}}, At: now, By: c.Person.Name, Person: c.Person.ID}
	if homeLike(c.Meta.Origin) {
		r.Home = c.Meta.Origin
	}
	id := r.ID
	err = m.exchange(c, func(d *draft) error {
		x := r.clone()
		if len(d.live()) >= addressesMax {
			return fault.New(409, "DOM-TOO-MANY", fmt.Sprintf("This server has %d addresses, and that is the limit.", addressesMax), "Disconnect one that nobody uses any more.")
		}
		for _, n := range l {
			o := d.user(n)
			if o == nil {
				continue
			}
			if !in.Move || o.Own || !m.sees(c.Person, o.Project) {
				return usedFault(&Used{By: "address", Target: shown(o.name()), ID: o.ID})
			}
			if o, err = d.edit(o.ID); err != nil {
				return err
			}
			// The certificate goes along, so that visitors never see a gap.
			if q := d.certs[o.Certificate]; q.good(m.now()) && q.fits(l) {
				x.Certificate = o.Certificate
				x.State = works
			}
			o.Names = slices.DeleteFunc(slices.Clone(o.Names), func(s string) bool { return s == n })
			if len(o.Names) == 0 {
				o.Names = []string{n}
				o.become(off, nil)
			}
		}
		d.add(x)
		d.versions[id] = "Connected"
		return nil
	})
	if err != nil {
		return out, err
	}
	r = m.get(id)
	c.Target = r.object()
	out.Address = m.view(c, r, nil)
	c.Note("target", out.Address.Target)
	c.Emit("domain.connected", core.Data{"name": r.name(), "target": out.Address.Target, "certificate": requested})
	m.lookedOn(r)
	return out, nil
}

func (d *draft) live() (l []*record) {
	for _, r := range d.all {
		if r.State != off {
			l = append(l, r)
		}
	}
	return l
}

func (m *Module) disconnect(c *core.Ctx, in idIn) (struct{}, error) {
	r, err := m.reach(c, in.ID)
	if err != nil {
		return struct{}{}, err
	}
	err = m.exchange(c, func(d *draft) error {
		d.loose = true
		x, err := d.edit(in.ID)
		if err == nil {
			x.become(off, nil)
		}
		return err
	})
	if err != nil {
		return struct{}{}, err
	}
	c.Note("name", r.name())
	c.Emit("route.changed", core.Data{"name": r.name(), "path": "/", "target": "", "state": off})
	m.endGate(r.ID)
	return struct{}{}, nil
}

func (m *Module) connectAgain(c *core.Ctx, in idIn) (struct{}, error) {
	r, err := m.reach(c, in.ID)
	if err != nil {
		return struct{}{}, err
	}
	if r.State != off {
		return struct{}{}, nil
	}
	if u := m.usedBy(c, r.Names, r.ID); u != nil {
		return struct{}{}, usedFault(u)
	}
	err = m.exchange(c, func(d *draft) error {
		for _, n := range r.Names {
			if o := d.user(n); o != nil && o.ID != r.ID {
				return usedFault(&Used{By: "address", Target: shown(o.name()), ID: o.ID})
			}
		}
		x, err := d.edit(in.ID)
		if err != nil {
			return err
		}
		x.Told = false
		x.become(waiting, nil)
		if q := d.certs[x.Certificate]; q.good(m.now()) && q.fits(x.Names) {
			x.become(works, nil)
		}
		return nil
	})
	if err != nil {
		return struct{}{}, err
	}
	c.Note("name", r.name())
	c.Emit("domain.connected", m.connectedData(r, requested))
	m.lookedOn(r)
	return struct{}{}, nil
}

// ---- waiting for the record in the domain ------------------------------------------

const (
	lookedFor  = 40 * time.Second // after the last question the page counts as closed
	remindAt   = 3 * 24 * time.Hour
	stopAsking = 14 * 24 * time.Hour
)

// lookedOn: somebody has the page open.
func (m *Module) lookedOn(r *record) {
	if r.State != waiting {
		return
	}
	m.mu.Lock()
	m.watching[r.ID] = m.now()
	m.mu.Unlock()
}

// every tells how often the records of a waiting address are looked at.
func every(age time.Duration, watched bool) time.Duration {
	switch {
	case watched:
		return lookEvery
	case age < time.Hour:
		return time.Minute
	case age < 24*time.Hour:
		return 5 * time.Minute
	case age < 7*24*time.Hour:
		return 30 * time.Minute
	case age < stopAsking:
		return 3 * time.Hour
	}
	return 0 // no more by itself; opening the page begins again
}

func (m *Module) watchNames(ctx context.Context) {
	asked := map[string]time.Time{}
	t := time.NewTicker(m.watchPause)
	defer t.Stop()
	for {
		m.watchOnce(ctx, asked)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (m *Module) watchOnce(ctx context.Context, asked map[string]time.Time) {
	now := m.now()
	open := map[string]bool{}
	for _, r := range m.list() {
		if r.State != waiting || ctx.Err() != nil {
			continue
		}
		open[r.ID] = true
		m.mu.RLock()
		seen := m.watching[r.ID]
		m.mu.RUnlock()
		watched := !seen.IsZero() && now.Sub(seen) < lookedFor
		age := now.Sub(core.ParseTime(r.Since))
		p := every(age, watched)
		if p == 0 || now.Sub(asked[r.ID]) < p {
			continue
		}
		asked[r.ID] = now
		c := m.k.System(ctx, "domains.connect", "DOM-01")
		x, cancel := context.WithTimeout(ctx, 30*time.Second)
		d, err := m.dns(x, r.Names)
		cancel()
		if err == nil {
			m.shielded(c, r, d)
			m.proceed(c, r.ID, d)
		}
		if r = m.get(r.ID); r != nil && r.State == waiting && !r.Told && age >= remindAt {
			if err := m.remember(c, func(d *draft) error {
				x, err := d.edit(r.ID)
				if err == nil {
					x.Told = true
				}
				return err
			}); err == nil {
				m.tell(ctx, r.Person, dsk.Note{Cause: "dom-waiting:" + r.ID, Severity: "warning", Title: shown(r.name()) + " still does not lead here", Body: "The record in the domain is not right yet. NOVA looks for some more days and then stops.", Object: r.object()})
			}
		}
	}
	for id := range asked {
		if !open[id] {
			delete(asked, id)
			m.mu.Lock()
			delete(m.watching, id)
			m.mu.Unlock()
		}
	}
}

// proceed lets a waiting address go on if its records are right now.
func (m *Module) proceed(c *core.Ctx, id string, dns DNS) {
	r := m.get(id)
	if r == nil || r.State != waiting {
		return
	}
	code := func(f *fault.Fault) string {
		if f == nil {
			return ""
		}
		return f.Code
	}
	if !dns.goes() && code(r.Problem) == code(dns.Problem) {
		return
	}
	moved := false
	err := m.remember(c, func(d *draft) error {
		x, err := d.edit(id)
		if err != nil || x.State != waiting {
			return err
		}
		if x.Problem = dns.Problem; !dns.goes() {
			return nil
		}
		moved = true
		x.become(preparing, nil)
		if q := d.certs[x.Certificate]; q != nil && !q.good(m.now()) {
			y := d.cert(q.ID)
			y.Next = "" // the reason for the pause may be gone
		} else if q != nil && q.fits(x.Names) {
			x.become(works, nil)
		}
		return nil
	})
	if err != nil {
		m.k.Log.Warn("the state of an address was not stored", "err", err)
		return
	}
	r = m.get(id)
	c.EmitFor("route.changed", r.object(), core.Data{"name": r.name(), "path": "/", "target": mainLabel(m, r), "state": r.State})
	if moved {
		m.hurry()
	}
}

// shielded remembers whether a protective service stands in front.
func (m *Module) shielded(c *core.Ctx, r *record, d DNS) {
	if d.Look.Shield == r.Shield || d.State == unknown {
		return
	}
	if err := m.remember(m.k.System(c, "domains.connect", "DOM-01"), func(x *draft) error {
		y, err := x.edit(r.ID)
		if err == nil {
			y.Shield = d.Look.Shield
		}
		return err
	}); err != nil {
		m.k.Log.Warn("the service in front of an address was not stored", "err", err)
	}
}

// ---- changes in the neighbourhood ----------------------------------------------------

func (m *Module) projectNews(ctx context.Context, e core.Event) {
	if e.Name != "project.deleted" {
		m.stir()
		return
	}
	if err := m.release(m.k.System(ctx, "domains.disconnect", "DOM-01"), e.Object.ID); err != nil {
		m.k.Log.Error("the addresses of a deleted project were not released", "project", e.Object.ID, "err", err)
	}
}

// release disconnects the addresses of a project that is gone. They stay in
// the records for a while, like every disconnected one.
func (m *Module) release(c *core.Ctx, project string) error {
	var l []*record
	for _, r := range m.list() {
		if r.Project == project && r.State != off {
			l = append(l, r)
		}
	}
	m.mu.RLock()
	chosen := false
	for k := range m.ports {
		chosen = chosen || strings.HasPrefix(k, project+"/")
	}
	m.mu.RUnlock()
	if len(l) == 0 && !chosen {
		m.stir() // others may lead there
		return nil
	}
	err := m.exchange(c, func(d *draft) error {
		d.loose = true
		for _, r := range l {
			x, err := d.edit(r.ID)
			if err != nil {
				return err
			}
			x.become(off, nil)
		}
		for k := range d.ports {
			if strings.HasPrefix(k, project+"/") {
				delete(d.ports, k)
			}
		}
		d.step(func(tx *sql.Tx) error {
			_, err := tx.Exec(`DELETE FROM dom_port WHERE project=?`, project)
			return err
		})
		return nil
	})
	if err != nil {
		return err
	}
	for _, r := range l {
		m.endGate(r.ID)
		if err := m.k.Audit.System(c, "domains.disconnect", "DOM-01", r.object(), core.Data{"name": r.name(), "why": "project-deleted"}); err != nil {
			return err
		}
		c.EmitFor("route.changed", r.object(), core.Data{"name": r.name(), "path": "/", "target": "", "state": off})
	}
	return nil
}
