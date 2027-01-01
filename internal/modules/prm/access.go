package prm

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/catalog"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/iam"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

type ScopesIn struct {
	Kind   string `json:"kind"`
	Search string `json:"search,omitempty"`
}

type Count struct {
	Kind  string `json:"kind"`
	Count int    `json:"count"`
}

type ScopeOut struct {
	Scope       core.Scope `json:"scope"`
	Includes    []Count    `json:"includes"`
	ProjectName string     `json:"projectName,omitempty"`
}

type LookIn struct {
	Person     string       `json:"person,omitempty"`
	Role       string       `json:"role,omitempty"`
	Permission string       `json:"permission,omitempty"`
	Scope      core.Scope   `json:"scope"`
	Except     []core.Scope `json:"except,omitempty"`
	Until      string       `json:"until,omitempty"`
	Replaces   string       `json:"replaces,omitempty"`
}

type LookOut struct {
	Gains       []Permission `json:"gains"`
	Loses       []Permission `json:"loses"`
	Empty       bool         `json:"empty"`
	Outside     string       `json:"outside,omitempty"`
	FullControl bool         `json:"fullControl"`
	Terminal    bool         `json:"terminal"`
}

type GiveIn struct {
	Person     string       `json:"person"`
	Name       string       `json:"name"`
	Role       string       `json:"role,omitempty"`
	Permission string       `json:"permission,omitempty"`
	Scope      core.Scope   `json:"scope"`
	Except     []core.Scope `json:"except,omitempty"`
	Until      string       `json:"until,omitempty"`
	Remind     string       `json:"remind,omitempty"`
	Reason     string       `json:"reason,omitempty"`
	Replaces   string       `json:"replaces,omitempty"`
}

func (i GiveIn) Object() core.Object { return person(i.Person, i.Name) }

type EndIn struct {
	Person string `json:"person"`
	Name   string `json:"name"`
	Access string `json:"access"`
	Reason string `json:"reason,omitempty"`
}

func (i EndIn) Object() core.Object { return person(i.Person, i.Name) }

type ScopeIn struct {
	Person string       `json:"person"`
	Name   string       `json:"name"`
	Access string       `json:"access"`
	Scope  core.Scope   `json:"scope"`
	Except []core.Scope `json:"except,omitempty"`
}

func (i ScopeIn) Object() core.Object { return person(i.Person, i.Name) }

type UntilIn struct {
	Person string `json:"person"`
	Name   string `json:"name"`
	Access string `json:"access"`
	Until  string `json:"until,omitempty"`
	Remind string `json:"remind,omitempty"`
}

func (i UntilIn) Object() core.Object { return person(i.Person, i.Name) }

type scopeBefore struct {
	Scope  core.Scope   `json:"scope"`
	Except []core.Scope `json:"except"`
}

type untilBefore struct {
	Until  string `json:"until,omitempty"`
	Remind string `json:"remind"`
}

type Changed[T any] struct {
	Access Access `json:"access"`
	Before T      `json:"before"`
}

var errGuest = fault.New(422, "PRM-GUEST-SCOPE", "A guest sees one project.", "Choose the project. Anything else can be given in addition, as a single right.").With("field", "scope")

// text checks a sentence that people write.
func text(field, s string, least, most int) (string, error) {
	s = strings.TrimSpace(s)
	if n := utf8.RuneCountInString(s); n < least || n > most || strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) && r != '\n' }) {
		if least > 0 {
			return "", fault.Invalid(field, "Write a few words, neither shorter nor longer than the field allows.").With("least", least).With("most", most)
		}
		return "", fault.Invalid(field, "This text is too long.").With("most", most)
	}
	return s, nil
}

// end checks when a grant ends.
func (m *Module) end(s, field string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil || t.Year() > 2100 {
		return t, fault.Invalid(field, "This is not a date.")
	}
	// One that is over before the answer arrives helps nobody.
	if t = t.UTC().Truncate(time.Millisecond); !t.After(m.now()) {
		next := m.now().Add(24 * time.Hour).Truncate(time.Hour)
		return t, fault.Spec("PRM-06-E1").WithStatus(422).With("field", field).With("suggested", core.FormatTime(next))
	}
	return t, nil
}

// scope checks that a scope names something that exists, and gives it the name
// that the server knows.
func (m *Module) scope(c *core.Ctx, s core.Scope, except bool) (core.Scope, error) {
	bad := fault.Invalid("scope", "Choose what this is for.")
	if except && s.Kind == core.ScopeProject && s.ID == core.AnyProject {
		return core.Scope{Kind: s.Kind, ID: s.ID}, nil
	}
	if s.Kind == core.ScopeEverything {
		if s.ID != "" || s.Env != "" || except {
			return s, bad
		}
		return core.Scope{Kind: s.Kind}, nil
	}
	o, ok := object(s)
	if !ok || s.ID == "" || s.Kind != core.ScopeEnvironment && s.Env != "" {
		return s, bad
	}
	l, ok := m.k.Places(c, c.Person, o)
	if !ok || len(l) == 0 {
		return s, bad
	}
	out := core.Scope{Kind: s.Kind, ID: s.ID, Env: s.Env, Name: l[0].Name}
	switch s.Kind {
	case core.ScopeFolder:
		if s.ID == "/" {
			return s, bad
		}
		// A folder that is itself a link would cover another place than the one
		// that was chosen.
		if l[0].ID != string(safefs.Name(s.ID)) {
			return s, fault.Spec("PRM-05-E1").WithStatus(422).With("field", "scope").With("path", l[0].ID)
		}
		out.Name = safefs.Name(s.ID).Display()
	case core.ScopeEnvironment:
		if s.Env != "" && !slices.ContainsFunc(m.k.Listed(c, "app"), func(a core.Object) bool { return a.ID == s.ID && a.Env == s.Env }) {
			return s, bad
		}
	case core.ScopeContainer, core.ScopeDatabase, core.ScopeService:
		out.ID = l[0].ID // the name that stays when it is made again
	}
	return out, nil
}

// wish checks the form of a grant. Who may give it is a second question.
func (m *Module) wish(c *core.Ctx, role, single string, s core.Scope, except []core.Scope, until time.Time) (g core.Grant, err error) {
	g = core.Grant{Role: role, Permission: single, Until: until}
	if (role == "") == (single == "") || role != "" && !slices.Contains(catalog.Roles, role) {
		return g, fault.Invalid("role", "Choose a role, or a single right.")
	}
	if _, ok := catalog.Permissions[single]; single != "" && !ok {
		return g, fault.Invalid("permission", "Choose a role, or a single right.")
	}
	if role == "Owner" || single == "server.ownership" {
		return g, fault.New(409, "PRM-OWNER-HANDOVER", "Ownership is offered, not given: the other person has to accept it.", "Offer it on the page about ownership.")
	}
	if g.Scope, err = m.scope(c, s, false); err != nil {
		return g, err
	}
	if len(except) > 50 {
		return g, fault.Invalid("except", "At most 50 exceptions are possible.")
	}
	for _, x := range except {
		if x, err = m.scope(c, x, true); err != nil {
			return g, fault.Invalid("except", "One of the exceptions does not exist.")
		}
		g.Except = append(g.Except, x)
	}
	whole := g.Scope.Kind == core.ScopeEverything
	switch {
	case role == "Administrator" && (!whole || len(g.Except) > 0):
		return g, fault.Invalid("scope", "This role always covers the whole server.")
	case role == "Guest" && g.Scope.Kind != core.ScopeProject:
		return g, errGuest
	case single != "" && !core.Fits(g.Scope.Kind, single):
		return g, fault.Invalid("scope", "This right cannot be limited in this way.")
	case !whole && g.Scope.Kind != core.ScopeProject && len(g.Except) > 0:
		return g, fault.Invalid("except", "Exceptions are possible for the whole server and for projects.")
	}
	return g, nil
}

// mayGive answers whether a person holds everything that a grant would give,
// over all of its scope (PRM-R3), and until when. Raised rights are not
// passed on: they are for one task in one browser.
func (m *Module) mayGive(ctx context.Context, p *core.Person, g core.Grant) (until time.Time, ok bool) {
	if p == nil || p.State != "active" || g.Role == "Owner" || g.Role != "" && slices.Index(catalog.Roles, g.Role) < iam.Rank(p) {
		return until, false
	}
	var places []core.Object
	if o, limited := object(g.Scope); limited {
		if g.Scope.Kind == core.ScopeFolder {
			o.Kind = "tree"
		}
		if places, ok = m.k.Places(ctx, p, o); !ok {
			return until, false
		}
	}
	list := p.Rights(m.now())
	for _, x := range contents(g.Role, g.Permission) {
		best, held := time.Time{}, false
		for _, h := range list {
			if h.Session != "" || !h.Holds(x.Name) || slices.ContainsFunc(h.Except, func(e core.Scope) bool { return !excepts(g.Except, e) }) {
				continue
			}
			if h.Scope.Kind != core.ScopeEverything {
				if len(places) == 0 || slices.ContainsFunc(places, func(o core.Object) bool { return !h.Covers(x.Name, o) }) {
					continue
				}
			}
			if h.Until.IsZero() {
				best, held = time.Time{}, true
				break
			}
			best, held = later(best, h.Until), true
		}
		if !held {
			return until, false
		}
		if !best.IsZero() && (until.IsZero() || best.Before(until)) {
			until = best
		}
	}
	return until, true
}

func excepts(l []core.Scope, e core.Scope) bool {
	return slices.ContainsFunc(l, func(x core.Scope) bool { return x.Kind == e.Kind && x.ID == e.ID && x.Env == e.Env })
}

// fit cuts a grant to what its giver may pass on at this moment.
func (m *Module) fit(ctx context.Context, giver *core.Person, g core.Grant) (core.Grant, bool) {
	if g.Role == "Guest" && g.Until.IsZero() {
		g.Until = m.now().Add(7 * 24 * time.Hour)
	}
	until, ok := m.mayGive(ctx, giver, g)
	if !ok {
		return g, false
	}
	if !until.IsZero() && (g.Until.IsZero() || g.Until.After(until)) {
		g.Until = until
	}
	g.By, g.Since = giver.Name, m.now()
	return g, true
}

// given is fit for the person of a wish.
func (m *Module) given(c *core.Ctx, g core.Grant) (core.Grant, error) {
	g, ok := m.fit(c, c.Person, g)
	if !ok {
		return g, fault.Spec("PRM-03-E2").WithStatus(403).With("field", "role")
	}
	return g, nil
}

func reminder(s string) (string, error) {
	switch s {
	case "":
		return "offer", nil
	case "remind", "offer":
		return s, nil
	}
	return "", fault.Invalid("remind", "Choose one of the two.")
}

func what(g core.Grant) string {
	if g.Role != "" {
		return g.Role
	}
	return g.Permission
}

// told announces a change to those who manage people, and to the person
// themselves (PRM-R6).
func (m *Module) told(c *core.Ctx, p core.Object, change, before, after string, s core.Scope) {
	data := func() core.Data {
		return core.Data{"person": p.ID, "before": before, "after": after, "scope": s, "change": change, "by": c.Person.Name}
	}
	c.EmitFor("person.role-changed", p, data())
	m.k.EmitTo(p.ID, "person.role-changed", p, data())
	m.k.Recheck(c, p.ID)
}

func (m *Module) give(c *core.Ctx, in GiveIn) (Access, error) {
	p, err := m.other(c, in.Person, in.Name)
	if err != nil {
		return Access{}, err
	}
	reason, err := text("reason", in.Reason, 0, 500)
	if err != nil {
		return Access{}, err
	}
	until, err := m.end(in.Until, "until")
	if err != nil {
		return Access{}, err
	}
	r := iam.Right{Person: p.ID, GivenBy: c.Person.ID}
	if r.Remind, err = reminder(in.Remind); err != nil {
		return Access{}, err
	}
	if r.Grant, err = m.wish(c, in.Role, in.Permission, in.Scope, in.Except, until); err != nil {
		return Access{}, err
	}
	if r.Grant, err = m.given(c, r.Grant); err != nil {
		return Access{}, err
	}
	r.Reason = reason
	before := ""
	if in.Replaces != "" {
		old, err := m.held(p, in.Replaces)
		if err != nil {
			return Access{}, err
		}
		before = old.Role + old.Permission
	}
	c.Note("before", before)
	c.Note("after", what(r.Grant))
	c.Note("scope", r.Scope)
	if len(r.Except) > 0 {
		c.Note("except", r.Except)
	}
	if !r.Until.IsZero() {
		c.Note("until", stamp(r.Until))
	}
	if reason != "" {
		c.Note("reason", reason)
	}
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		if r.ID, err = m.iam.Give(tx, p.ID, r); err != nil {
			return err
		}
		if in.Replaces == "" {
			return nil
		}
		ok, err := m.iam.EndRight(tx, in.Replaces, c.Person.ID, "replaced")
		if err == nil && !ok {
			err = fault.NotFound()
		}
		return err
	})
	if err != nil {
		return Access{}, err
	}
	m.told(c, person(p.ID, p.Name), "given", before, what(r.Grant), r.Scope)
	return m.access(c, r), nil
}

// held finds a grant of a person that counts. Raised rights have ways of their
// own.
func (m *Module) held(p Person, id string) (Access, error) {
	i := slices.IndexFunc(p.Access, func(a Access) bool { return a.ID == id })
	if i < 0 || p.Access[i].Raised {
		return Access{}, fault.NotFound()
	}
	return p.Access[i], nil
}

func (m *Module) endOne(c *core.Ctx, in EndIn) (struct{}, error) {
	p, err := m.other(c, in.Person, in.Name)
	if err != nil {
		return struct{}{}, err
	}
	reason, err := text("reason", in.Reason, 0, 500)
	if err != nil {
		return struct{}{}, err
	}
	a, err := m.held(p, in.Access)
	if err != nil {
		return struct{}{}, err
	}
	c.Note("before", a.Role+a.Permission)
	c.Note("scope", a.Scope)
	if reason != "" {
		c.Note("reason", reason)
	}
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		ok, err := m.iam.EndRight(tx, a.ID, c.Person.ID, "removed")
		if err == nil && !ok {
			err = fault.NotFound()
		}
		return err
	})
	if err != nil {
		return struct{}{}, err
	}
	m.told(c, person(p.ID, p.Name), "ended", a.Role+a.Permission, "", a.Scope)
	return struct{}{}, nil
}

func (m *Module) right(ctx context.Context, id string) (iam.Right, error) {
	l, err := m.iam.Rights(ctx, m.k.DB(), `WHERE id = ? AND ended_at = '' AND session = ''`, id)
	if err != nil || len(l) != 1 {
		if err == nil {
			err = fault.NotFound()
		}
		return iam.Right{}, err
	}
	return l[0], nil
}

// change is the common way of the two small changes. fn gets the grant and
// says what it should become.
func (m *Module) change(c *core.Ctx, id, name, access, kind string, fn func(iam.Right) (iam.Right, error)) (before iam.Right, after Access, err error) {
	p, err := m.other(c, id, name)
	if err != nil {
		return before, after, err
	}
	if _, err := m.held(p, access); err != nil {
		return before, after, err
	}
	if before, err = m.right(c, access); err != nil {
		return before, after, err
	}
	now, err := fn(before)
	if err != nil {
		return before, after, err
	}
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		if err := m.iam.ChangeRight(tx, now); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE prm_review SET seen_by = ?, seen_at = ? WHERE access = ? AND seen_at = ''`, c.Person.ID, core.FormatTime(m.now()), access)
		return err
	})
	if err != nil {
		return before, after, err
	}
	m.told(c, person(p.ID, p.Name), kind, what(before.Grant), what(now.Grant), now.Scope)
	return before, m.access(c, now), nil
}

func (m *Module) rescope(c *core.Ctx, in ScopeIn) (out Changed[scopeBefore], err error) {
	old, a, err := m.change(c, in.Person, in.Name, in.Access, "scope", func(r iam.Right) (iam.Right, error) {
		if r.Role == "Owner" || r.Role == "Administrator" {
			return r, fault.Invalid("scope", "This role always covers the whole server.")
		}
		g, err := m.wish(c, r.Role, r.Permission, in.Scope, in.Except, r.Until)
		if err != nil {
			return r, err
		}
		if g.Scope.Kind == core.ScopeEverything && !narrower(r.Grant, g) {
			return r, fault.New(409, "PRM-WIDER", "The whole server is given as a new right, because that needs a confirmation.", "Give the role again and choose the whole server.").With("field", "scope")
		}
		g, err = m.given(c, g)
		if err != nil {
			return r, err
		}
		r.Scope, r.Except, r.Until = g.Scope, g.Except, g.Until
		return r, nil
	})
	if err != nil {
		return out, err
	}
	c.Note("before", scopeBefore{old.Scope, append([]core.Scope{}, old.Except...)})
	c.Note("after", scopeBefore{a.Scope, a.Except})
	return Changed[scopeBefore]{a, scopeBefore{old.Scope, append([]core.Scope{}, old.Except...)}}, nil
}

// narrower tells whether a grant on the whole server keeps its exceptions.
func narrower(old, now core.Grant) bool {
	return old.Scope.Kind == core.ScopeEverything && !slices.ContainsFunc(old.Except, func(e core.Scope) bool { return !excepts(now.Except, e) })
}

func (m *Module) reuntil(c *core.Ctx, in UntilIn) (out Changed[untilBefore], err error) {
	until, err := m.end(in.Until, "until")
	if err != nil {
		return out, err
	}
	old, a, err := m.change(c, in.Person, in.Name, in.Access, "until", func(r iam.Right) (iam.Right, error) {
		if r.Role == "Owner" && !until.IsZero() {
			return r, fault.Invalid("until", "An Owner has no end.")
		}
		if r.Role == "Guest" && until.IsZero() {
			return r, fault.Invalid("until", "A guest always needs an end.")
		}
		w, err := reminder(in.Remind)
		if err != nil {
			return r, err
		}
		// A longer time is a new gift, a shorter one is not.
		if g := r.Grant; until.IsZero() && !g.Until.IsZero() || until.After(g.Until) && !g.Until.IsZero() {
			g.Until = until
			if g, err = m.given(c, g); err != nil {
				return r, err
			}
			until = g.Until
		}
		r.Until, r.Remind = until, w
		return r, nil
	})
	if err != nil {
		return out, err
	}
	b := untilBefore{stamp(old.Until), old.Remind}
	c.Note("before", b.Until)
	c.Note("after", a.Until)
	return Changed[untilBefore]{a, b}, nil
}

// keep says that a grant that the update left as wide as it was is meant so.
func (m *Module) keep(c *core.Ctx, in EndIn) (struct{}, error) {
	p, err := m.other(c, in.Person, in.Name)
	if err != nil {
		return struct{}{}, err
	}
	a, err := m.held(p, in.Access)
	if err != nil {
		return struct{}{}, err
	}
	c.Note("scope", a.Scope)
	_, err = m.k.Records.Exec(c, `UPDATE prm_review SET seen_by = ?, seen_at = ? WHERE access = ? AND seen_at = ''`, c.Person.ID, core.FormatTime(m.now()), a.ID)
	return struct{}{}, err
}

func (m *Module) look(c *core.Ctx, in LookIn) (out LookOut, err error) {
	out.Gains, out.Loses = []Permission{}, []Permission{}
	until, err := m.end(in.Until, "until")
	if err != nil {
		return out, err
	}
	g, err := m.wish(c, in.Role, in.Permission, in.Scope, in.Except, until)
	if err != nil {
		return out, err
	}
	kept, old := map[string]bool{}, map[string]bool{}
	if in.Person != "" {
		p, err := m.one(c, in.Person)
		if err != nil {
			return out, err
		}
		out.FullControl = len(p.FullControl) > 0
		for _, a := range p.Access {
			for _, x := range contents(a.Role, a.Permission) {
				if a.ID == in.Replaces {
					old[x.Name] = true
				} else if !a.Raised {
					kept[x.Name] = true
				}
			}
		}
	}
	now := map[string]bool{}
	for _, x := range contents(g.Role, g.Permission) {
		if !core.Fits(g.Scope.Kind, x.Name) {
			continue // the role holds it, but not within this scope
		}
		now[x.Name] = true
		if !old[x.Name] && !kept[x.Name] {
			out.Gains = append(out.Gains, x)
		}
		out.Terminal = out.Terminal || x.Name == "terminal.use"
	}
	for name := range old {
		if !now[name] && !kept[name] {
			out.Loses = append(out.Loses, permission(name))
		}
	}
	slices.SortFunc(out.Loses, func(a, b Permission) int { return strings.Compare(a.Name, b.Name) })
	if g.Scope.Kind == core.ScopeProject {
		n := 0
		for _, x := range m.includes(c, g.Scope.ID) {
			n += x.Count
		}
		out.Empty = n == 0
	}
	if g.Scope.Kind != core.ScopeEverything {
		out.Outside = m.outside(g.Scope)
	}
	return out, nil
}

func (m *Module) projects() []core.Object {
	if w, ok := core.Use[interface{ All() []core.Object }](m.k, "prj.where"); ok {
		return w.All()
	}
	return nil
}

// outside names one thing that lies just outside, so that the border of a scope
// becomes clear.
func (m *Module) outside(s core.Scope) string {
	for _, p := range m.projects() {
		if s.Kind != core.ScopeProject || p.ID != s.ID {
			return p.Name
		}
	}
	return ""
}
