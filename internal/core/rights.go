package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/catalog"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
)

// Kinds of scopes (PRM-05).
const (
	ScopeEverything  = "everything"
	ScopeProject     = "project"
	ScopeEnvironment = "environment" // of an application; without Env the whole application
	ScopeFolder      = "folder"
	ScopeContainer   = "container"
	ScopeDatabase    = "database"
	ScopeService     = "service"
)

// Scope is the part of the server that a grant applies to.
type Scope struct {
	Kind string `json:"kind"`
	ID   string `json:"id,omitempty"`
	Env  string `json:"env,omitempty"`
	Name string `json:"name,omitempty"` // for people; it decides nothing
}

// Grant is one sentence: this person may do this, on this, until then.
type Grant struct {
	ID         string    `json:"id"`
	Role       string    `json:"role,omitempty"` // a built-in role, or
	Permission string    `json:"permission,omitempty"`
	Scope      Scope     `json:"scope"`
	Except     []Scope   `json:"except,omitempty"` // exceptions always win
	Since      time.Time `json:"since"`
	Until      time.Time `json:"until"` // zero: no end
	// Session binds raised rights to one browser (PRM-08).
	Session string `json:"session,omitempty"`
	By      string `json:"by"` // name of the giver
	Reason  string `json:"reason,omitempty"`
}

// Holds tells whether the grant contains a permission.
func (g Grant) Holds(permission string) bool { return g.holds(permission) }

func (g *Grant) active(now time.Time) bool { return g.Until.IsZero() || now.Before(g.Until) }

func (g *Grant) holds(permission string) bool {
	if g.Permission != "" {
		return g.Permission == permission
	}
	return catalog.RoleHas(g.Role, permission)
}

// OwnThing is the kind of what belongs to nobody but the asking person, such as
// their home folder. Every grant with the permission covers it.
const OwnThing = "own"

func (s Scope) covers(permission string, o Object) bool {
	switch s.Kind {
	case ScopeEverything:
		return true
	case ScopeProject:
		return s.ID != "" && s.ID != AnyProject && o.Project == s.ID
	case ScopeEnvironment:
		// The application itself can be looked at from each of its
		// environments, but only a named one can be changed.
		return s.ID != "" && o.Kind == "app" && o.ID == s.ID && (s.Env == "" || o.Env == s.Env || o.Env == "" && strings.HasSuffix(permission, ".read"))
	case ScopeFolder:
		return o.Kind == "file" && s.ID != "" && inside(o.ID, s.ID)
	case ScopeContainer, ScopeDatabase, ScopeService:
		return s.ID != "" && o.Kind == s.Kind && o.ID == s.ID
	}
	return false // a rule that cannot be read says no
}

func inside(path, folder string) bool {
	return path == folder || strings.HasPrefix(path, strings.TrimSuffix(folder, "/")+"/")
}

func (g *Grant) covers(permission string, o Object) bool {
	if !g.Scope.covers(permission, o) {
		return false
	}
	for _, x := range g.Except {
		if x.Kind == ScopeEverything || x.Kind == ScopeProject && x.ID == AnyProject && o.Project != "" || x.covers(permission+".read", o) {
			return false
		}
	}
	return true
}

// AnyProject as an exception stands for every project, also for those that are
// made later. Another grant can still give single ones. It is no scope to give.
const AnyProject = "*"

// Covers tells whether the grant gives a permission on an object whose place
// is known, without a look at its time.
func (g Grant) Covers(permission string, at Object) bool {
	return g.holds(permission) && g.covers(permission, at)
}

// Gain adds a grant that was stored during this wish, so that its rest and its
// jobs can use it: whoever makes a project works on it at once.
func (c *Ctx) Gain(g Grant) {
	if c.Person == nil {
		return
	}
	p := *c.Person
	p.live, p.Grants = nil, append(slices.Clone(c.Person.grants()), g)
	c.Person = &p
}

func (g *Grant) everywhere() bool { return g.Scope.Kind == ScopeEverything && len(g.Except) == 0 }

// wholeYet are permissions that the specification also gives for a project, but
// whose pages show the whole server in this release: a limited grant holds
// nothing of them.
var wholeYet = []string{"metrics.read"}

// besides are permissions on the server as such that say nothing about what a
// grant excepts. Without them, one exception would take away the runtimes and
// new projects too.
var besides = []string{"projects.create", "runtimes.read", "runtimes.install", "packages.read", "network.read"}

// fits tells whether a scope of this kind can hold the permission at all. The
// words come from the table of permissions in the specification.
func fits(kind, permission string) bool {
	if kind == ScopeEverything {
		return true
	}
	if slices.Contains(wholeYet, permission) {
		return false
	}
	of := strings.ToLower(catalog.Permissions[permission].Scope)
	has := func(words ...string) bool {
		return slices.ContainsFunc(words, func(w string) bool { return strings.Contains(of, w) })
	}
	if has("own linux", "own shells", "own rights", "saved connections") {
		return true
	}
	switch kind {
	case ScopeProject:
		return has("project", "folder", "database", "application", "address", "service", "source", "container", "own or all")
	case ScopeEnvironment:
		return has("application")
	case ScopeFolder, ScopeContainer, ScopeDatabase, ScopeService:
		return has(kind)
	}
	return false
}

// Fits tells whether a scope of this kind can hold the permission.
func Fits(kind, permission string) bool { return fits(kind, permission) }

// grants of a person as they are at this moment. A person without a list of
// grants holds the roles on the whole server.
func (p *Person) grants() []Grant {
	if p.live != nil {
		return *p.live.Load()
	}
	if p.Grants != nil {
		return p.Grants
	}
	out := make([]Grant, 0, len(p.Roles))
	for _, r := range p.Roles {
		out = append(out, Grant{Role: r, Scope: Scope{Kind: ScopeEverything}})
	}
	return out
}

// begun is the person as a job keeps them: what has begun is finished with the
// rights of its beginning, also if one of them ends meanwhile (PRM-06-E2).
func (p *Person) begun(now time.Time) *Person {
	if p == nil {
		return nil
	}
	q := *p
	q.live, q.Grants = nil, p.present(now)
	for i := range q.Grants {
		q.Grants[i].Until = time.Time{}
	}
	return &q
}

// Rights lists the grants that count at a moment, for the page of a person and
// for whoever passes them on. While a program acts, they are cut to what it may
// do itself, so that it can give nothing to others that it does not have.
func (p *Person) Rights(now time.Time) []Grant {
	list := p.present(now)
	if p.Limit == nil {
		return list
	}
	out := []Grant{}
	for _, l := range p.Limit {
		for _, g := range list {
			if !l.active(now) || !g.holds(l.Permission) {
				continue
			}
			// Where two limits cannot be compared, nothing is left.
			x := l
			switch {
			case l.everywhere():
				x.Scope, x.Except = g.Scope, g.Except
			case !g.everywhere() && (g.Scope.Kind != l.Scope.Kind || g.Scope.ID != l.Scope.ID || g.Scope.Env != l.Scope.Env):
				continue
			case !g.everywhere():
				x.Except = append(slices.Clone(l.Except), g.Except...)
			}
			if x.Until.IsZero() || !g.Until.IsZero() && g.Until.Before(x.Until) {
				x.Until = g.Until
			}
			out = append(out, x)
		}
	}
	return out
}

func (p *Person) present(now time.Time) []Grant {
	return slices.DeleteFunc(slices.Clone(p.grants()), func(g Grant) bool { return !g.active(now) })
}

// Raised returns the raised rights of this session, if there are any.
func (p *Person) Raised(now time.Time) *Grant {
	for _, g := range p.grants() {
		if g.Session != "" && g.active(now) {
			return &g
		}
	}
	return nil
}

// Rules that can decide.
const (
	RuleSignedIn   = "signed-in"  // everybody who is signed in may do it
	RuleGrant      = "grant"      // Grant allows it
	RuleRaised     = "raised"     // Grant is a raise of this session
	RuleOwn        = "own"        // it is the person's own thing, and Grant allows it there
	RuleNoGrant    = "no-grant"   // nothing the person holds contains the permission
	RuleOutside    = "outside"    // Grant contains it, but not for this object
	RuleExcept     = "except"     // Grant would cover the object, but names it as an exception
	RuleEnded      = "ended"      // Grant would allow it, but its time is over
	RuleEverywhere = "whole"      // it concerns the whole server, and Grant is limited
	RuleState      = "state"      // the person is suspended or removed
	RuleUnknown    = "unknown"    // the object is not known, or belongs nowhere
	RuleConsole    = "console"    // only root on the server itself
	RuleProgram    = "program"    // the access token is limited further than its person
	RuleUnreadable = "unreadable" // a rule cannot be read, so the answer is no
)

// Decision is an answer with its reason. Both come from the same code, so that
// an explanation can never differ from what really happens (PRM-10).
type Decision struct {
	Allowed bool   `json:"allowed"`
	Rule    string `json:"rule"`
	// Grant is the one that decided, or the one that came closest.
	Grant *Grant `json:"grant,omitempty"`
	// Place is where the object belongs, as the server knows it.
	Place Object `json:"place"`
}

var strangers = []string{"invited", "suspended", "removed"}

// Decide answers whether a person may do something with an object, now. An
// object without a project is looked up first; see Locate.
func (k *Kernel) Decide(p *Person, permission string, o Object) Decision {
	return k.decide(k.ctx, p, permission, o, time.Now(), false)
}

func (k *Kernel) decide(ctx context.Context, p *Person, permission string, o Object, now time.Time, all bool) Decision {
	if d, done := basic(p, permission, o); done {
		return d
	}
	if d := whole(p, permission, now); d.Allowed {
		d.Place = o
		return d
	}
	places := []Object{o}
	if o.Project == "" && o.ID != "" && o.Kind != OwnThing {
		if fn := k.places[o.Kind]; fn != nil {
			l, ok := fn(ctx, p, o)
			if !ok || len(l) == 0 {
				return Decision{Rule: RuleUnknown, Place: o}
			}
			places = l
		}
	}
	return among(p, permission, places, now, all)
}

// among decides about an object that belongs to several places: one of them is
// enough to see it, a change needs the right on all (PRM-05).
func among(p *Person, permission string, places []Object, now time.Time, all bool) (d Decision) {
	for i, at := range places {
		x := one(p, permission, at, now)
		if i == 0 || x.Allowed != all {
			d = x
		}
		if x.Allowed != all {
			return d
		}
	}
	return d
}

func basic(p *Person, permission string, o Object) (Decision, bool) {
	switch {
	case p == nil || permission == Public || permission == Local:
		return Decision{Rule: RuleConsole, Place: o}, true
	case slices.Contains(strangers, p.State):
		return Decision{Rule: RuleState, Place: o}, true
	case permission == SignedIn:
		return Decision{Allowed: true, Rule: RuleSignedIn, Place: o}, true
	}
	return Decision{}, false
}

func ruleOf(g *Grant, o Object) string {
	switch {
	case g.Session != "":
		return RuleRaised
	case o.Kind == OwnThing:
		return RuleOwn
	}
	return RuleGrant
}

// both asks the grants of a person and, if a program acts for them, the limit of
// the program too. Each of the two can only take away.
func (p *Person) both(ask func([]Grant) Decision) Decision {
	d := ask(p.grants())
	if !d.Allowed || p.Limit == nil {
		return d
	}
	l := ask(p.Limit)
	if l.Allowed {
		return d
	}
	l.Rule = RuleProgram
	return l
}

// one is the heart of every decision. Nothing else says yes.
func one(p *Person, permission string, o Object, now time.Time) Decision {
	return p.both(func(list []Grant) Decision { return oneOf(list, permission, o, now) })
}

func oneOf(list []Grant, permission string, o Object, now time.Time) Decision {
	d := Decision{Rule: RuleNoGrant, Place: o}
	rank := 0
	closest := func(n int, rule string, g *Grant) {
		if n > rank {
			rank, d.Rule, d.Grant = n, rule, g
		}
	}
	for i := range list {
		g := &list[i]
		if !g.holds(permission) {
			continue
		}
		covered := g.covers(permission, o) || o.Kind == OwnThing && fits(g.Scope.Kind, permission)
		switch {
		case covered && g.active(now):
			return Decision{Allowed: true, Rule: ruleOf(g, o), Grant: g, Place: o}
		case covered:
			closest(3, RuleEnded, g)
		case g.active(now) && g.Scope.covers(permission, o):
			closest(4, RuleExcept, g)
		case g.active(now):
			closest(2, RuleOutside, g)
		default:
			closest(1, RuleEnded, g)
		}
	}
	return d
}

// whole decides about the server as such.
func whole(p *Person, permission string, now time.Time) Decision {
	return p.both(func(list []Grant) Decision { return wholeOf(list, permission, now) })
}

func wholeOf(list []Grant, permission string, now time.Time) Decision {
	d := Decision{Rule: RuleNoGrant}
	for i := range list {
		g := &list[i]
		if !g.holds(permission) {
			continue
		}
		switch {
		case g.active(now) && g.everywhere():
			return Decision{Allowed: true, Rule: ruleOf(g, Object{}), Grant: g}
		case g.active(now):
			d.Rule, d.Grant = RuleEverywhere, g
		case d.Grant == nil:
			d.Rule, d.Grant = RuleEnded, g
		}
	}
	return d
}

// server is whole, but an exception does not count where it has no meaning.
func server(p *Person, permission string, now time.Time) Decision {
	return p.both(func(list []Grant) Decision {
		d := wholeOf(list, permission, now)
		if d.Allowed || d.Rule != RuleEverywhere || !slices.Contains(besides, permission) {
			return d
		}
		for _, g := range list {
			if g.active(now) && g.holds(permission) && g.Scope.Kind == ScopeEverything {
				return Decision{Allowed: true, Rule: ruleOf(&g, Object{}), Grant: &g}
			}
		}
		return d
	})
}

func somewhere(p *Person, permission string, now time.Time) bool {
	return p.both(func(list []Grant) Decision {
		return Decision{Allowed: slices.ContainsFunc(list, func(g Grant) bool {
			return g.active(now) && g.holds(permission) && fits(g.Scope.Kind, permission)
		})}
	}).Allowed
}

// Allowed is the first gate: does the person hold the permission at least
// somewhere? It decides which applications exist for a person, never what
// happens to an object. For that there is Decide.
func (k *Kernel) Allowed(p *Person, permission string) bool {
	if d, done := basic(p, permission, Object{}); done {
		return d.Allowed
	}
	return somewhere(p, permission, time.Now())
}

// Everywhere tells whether the person holds the permission on the whole
// server, without limits. Totals, names of system parts and everything that
// belongs to no project need it.
func (k *Kernel) Everywhere(p *Person, permission string) bool {
	if d, done := basic(p, permission, Object{}); done {
		return d.Allowed
	}
	return server(p, permission, time.Now()).Allowed
}

// DecideWhole is Everywhere with its reason.
func (k *Kernel) DecideWhole(p *Person, permission string) Decision {
	if d, done := basic(p, permission, Object{}); done {
		return d
	}
	return server(p, permission, time.Now())
}

// moment is the time at which the rights of a wish count. What has begun is
// finished, also if the right ends meanwhile (PRM-08); a stream can stay open
// for days and always asks for the present.
func (c *Ctx) moment() time.Time {
	if c.begun.IsZero() {
		return time.Now()
	}
	return c.begun
}

// May tells whether the person of this wish may do something with an object.
// Lists ask it for each thing that they show.
func (c *Ctx) May(permission string, o Object) bool {
	return c.Person != nil && c.K.decide(c, c.Person, permission, o, c.moment(), false).Allowed
}

// MayWith is May for an object with everything that belongs to it, such as a
// folder with the projects below: the right has to cover all of it.
func (c *Ctx) MayWith(permission string, o Object) bool {
	return c.Person != nil && c.K.decide(c, c.Person, permission, o, c.moment(), true).Allowed
}

// MayAt is c.MayAt for code that has a person and no wish.
func (k *Kernel) MayAt(p *Person, permission string, at Object) bool {
	if d, done := basic(p, permission, at); done {
		return d.Allowed
	}
	now := time.Now()
	return whole(p, permission, now).Allowed || one(p, permission, at, now).Allowed
}

// MayAt is May for an object whose place the caller knows already: nobody is
// asked where it belongs.
func (c *Ctx) MayAt(permission string, at Object) bool {
	if c.MayAll(permission) {
		return true
	}
	if _, done := basic(c.Person, permission, at); done {
		return false
	}
	return one(c.Person, permission, at, c.moment()).Allowed
}

// While is May for a stream: it ends as soon as the person may not do this any
// more, also if the action itself is still allowed elsewhere.
func (c *Ctx) While(permission string, o Object) bool {
	if !c.May(permission, o) {
		return false
	}
	if s := c.stream; s != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.needs = append(s.needs, need{permission, o})
	}
	return true
}

type need struct {
	permission string
	object     Object
}

// MayIn is May for everything that belongs to a project. Without a project it
// asks for the whole server.
func (c *Ctx) MayIn(permission, project string) bool {
	if project == "" {
		return c.MayAll(permission)
	}
	return c.May(permission, Object{Kind: "project", ID: project, Project: project})
}

// MayIn is c.MayIn for code that has a person and no wish.
func (k *Kernel) MayIn(p *Person, permission, project string) bool {
	if project == "" {
		return k.Everywhere(p, permission)
	}
	return k.Decide(p, permission, Object{Kind: "project", ID: project, Project: project}).Allowed
}

// MayAll tells whether the person holds the permission on the whole server.
func (c *Ctx) MayAll(permission string) bool {
	if d, done := basic(c.Person, permission, Object{}); done {
		return d.Allowed
	}
	return server(c.Person, permission, c.moment()).Allowed
}

// Locator finds out where an object belongs, from its kind and identity only:
// what a browser says about names and projects is not used. It returns the
// object as the server knows it, once for each project it belongs to. ok is
// false if there is no such object.
type Locator func(ctx context.Context, p *Person, o Object) (places []Object, ok bool)

// Locate names the code that knows the objects of a kind. Without it, objects
// of the kind exist only for people whose rights cover the whole server.
func (k *Kernel) Locate(kind string, fn Locator) {
	if _, dup := k.places[kind]; dup {
		panic("two locators for " + kind)
	}
	k.places[kind] = fn
}

// Lists names the code that knows all objects of a kind, for people who choose
// what a right is limited to.
func (k *Kernel) Lists(kind string, fn func(context.Context) []Object) { k.lists[kind] = fn }

// Listed are all objects of a kind, whoever may see them.
func (k *Kernel) Listed(ctx context.Context, kind string) []Object {
	if fn := k.lists[kind]; fn != nil {
		return fn(ctx)
	}
	return nil
}

// Work is what somebody answers for and what another person takes over when
// they leave (PRM-09).
type Work struct {
	Kind string
	Of   func(ctx context.Context, person string) ([]Object, error)
	// Give changes the records inside a step; Read reads them again after it.
	Give func(tx *sql.Tx, from, to string) error
	Read func(ctx context.Context) error
}

// Works names a kind of work. HandsOver returns all of them.
func (k *Kernel) Works(w Work)      { k.works = append(k.works, w) }
func (k *Kernel) HandsOver() []Work { return k.works }

// Places asks where an object belongs, for locators whose objects lie in
// others.
func (k *Kernel) Places(ctx context.Context, p *Person, o Object) ([]Object, bool) {
	if fn := k.places[o.Kind]; fn != nil {
		return fn(ctx, p, o)
	}
	return []Object{o}, true
}

// Reach tells how an action is held within the limits of a person. It matters
// only to people whose right does not cover the whole server.
type Reach struct {
	// Mode is one of the constants below. The empty one refuses, so an action
	// that nobody thought about is closed and not open.
	Mode string
	// At names the places in the input that name objects, as "kind:field",
	// "kind:field.inner" or, if everything below the object is touched too,
	// "kind*:field". "kind:folder/names" joins a folder with the names in it, and
	// "kind:field@env" takes the environment from the field behind the sign.
	// Lists are followed. Whatever is found has to be covered.
	At []string
}

const (
	ReachServer = ""       // only with a right on the whole server
	ReachAt     = "at"     // At names at least one object
	ReachItself = "itself" // the action asks c.May for everything it shows or touches
	ReachOwn    = "own"    // only things of the asking person
)

// Reaches sets the table of all actions. The PRM module owns it.
func (k *Kernel) Reaches(t map[string]Reach) { k.reach = t }

// ReachOf tells how an action is limited and whether somebody decided so.
func (k *Kernel) ReachOf(action string) (Reach, bool) { r, ok := k.reach[action]; return r, ok }

type touched struct {
	Object
	deep bool
}

// touches reads the objects out of an input. The input is decoded in the same
// way as for the action itself and written again, so that a field in another
// spelling cannot be overlooked.
func (e *entry) touches(raw []byte, at []string) ([]touched, error) {
	v := reflect.New(e.input)
	if err := ops.Decode(raw, v.Interface()); err != nil {
		return nil, err
	}
	b, err := json.Marshal(v.Interface())
	if err != nil {
		return nil, err
	}
	var tree any
	if err := json.Unmarshal(b, &tree); err != nil {
		return nil, err
	}
	var out []touched
	for _, a := range at {
		kind, field, _ := strings.Cut(a, ":")
		kind, deep := strings.CutSuffix(kind, "*")
		field, env, _ := strings.Cut(field, "@")
		if m, ok := tree.(map[string]any); ok && env != "" {
			env, _ = m[env].(string)
		}
		base, name, joined := strings.Cut(field, "/")
		collect(tree, strings.Split(base, "."), func(id string) {
			if !joined {
				out = append(out, touched{Object{Kind: kind, ID: id, Env: env}, deep})
				return
			}
			collect(tree, strings.Split(name, "."), func(n string) {
				out = append(out, touched{Object{Kind: kind, ID: strings.TrimSuffix(id, "/") + "/" + n}, deep})
			})
		})
	}
	return out, nil
}

// Touches lists what an input names, for the reference of the interface. It
// decides nothing.
func (k *Kernel) Touches(action string, raw []byte) ([]Object, error) {
	e := k.actions[action]
	if e == nil {
		return nil, fault.NotFound()
	}
	l, err := e.touches(raw, k.reach[action].At)
	out := make([]Object, 0, len(l))
	for _, t := range l {
		out = append(out, t.Object)
	}
	return out, err
}

func collect(v any, path []string, found func(string)) {
	switch v := v.(type) {
	case []any:
		for _, x := range v {
			collect(x, path, found)
		}
	case map[string]any:
		if len(path) > 0 {
			collect(v[path[0]], path[1:], found)
		} else if id, ok := v["id"].(string); ok && id != "" {
			found(id)
		}
	case string:
		if len(path) == 0 && v != "" {
			found(v)
		}
	}
}

// within decides about a wish and everything that its input names.
func (k *Kernel) within(ctx context.Context, p *Person, e *entry, raw []byte, now time.Time) (Decision, error) {
	d, done := basic(p, e.Permission, Object{})
	if done && !d.Allowed {
		return d, nil
	}
	r, known := k.reach[e.Name]
	if done {
		// Open to everybody who is signed in: such an action shows only the
		// person's own things, or asks c.May itself. The table says so.
		if d.Allowed = known || k.reach == nil || limitless(p, now); !d.Allowed {
			d.Rule = RuleUnreadable
		}
		return d, nil
	}
	if d = whole(p, e.Permission, now); d.Allowed || !somewhere(p, e.Permission, now) {
		return d, nil
	}
	d = server(p, e.Permission, now)
	if r.Mode == ReachServer && !(d.Allowed && len(r.At) > 0) {
		return d, nil // if it is a no, it says: this concerns the whole server
	}
	list, err := e.touches(raw, r.At)
	if err != nil {
		return Decision{}, err
	}
	if len(list) == 0 {
		if d.Allowed {
			return d, nil
		}
		if r.Mode == ReachAt {
			return Decision{Rule: RuleUnknown}, nil
		}
		return Decision{Allowed: true, Rule: RuleOwn, Grant: d.Grant}, nil
	}
	for _, t := range list {
		if d = k.decide(ctx, p, e.Permission, t.Object, now, t.deep || e.Risk > View); !d.Allowed {
			return d, nil
		}
	}
	return d, nil
}

// limitless is true for people who hold a role on the whole server.
func limitless(p *Person, now time.Time) bool {
	return p.both(func(list []Grant) Decision {
		return Decision{Allowed: slices.ContainsFunc(list, func(g Grant) bool { return g.Role != "" && g.active(now) && g.everywhere() })}
	}).Allowed
}

// Explain is the answer to "may this person send this wish?", by the code that
// admits real wishes.
func (k *Kernel) Explain(ctx context.Context, p *Person, action string, raw []byte) (Decision, Action, error) {
	e := k.actions[action]
	if e == nil {
		return Decision{}, Action{}, fault.NotFound()
	}
	d, err := k.within(ctx, p, e, raw, time.Now())
	return d, e.Action, err
}

// visible tells whether a person has anything to do with a place: they hold
// some right there. Otherwise the object does not exist for them.
func (k *Kernel) visible(p *Person, at Object, now time.Time) bool {
	return p.both(func(list []Grant) Decision {
		return Decision{Allowed: slices.ContainsFunc(list, func(g Grant) bool { return g.active(now) && g.covers(".read", at) })}
	}).Allowed
}

// Visible is visible for other modules.
func (k *Kernel) Visible(p *Person, at Object) bool { return k.visible(p, at, time.Now()) }

// Sees is Visible for the wish of a person.
func (c *Ctx) Sees(at Object) bool {
	return c.Person != nil && c.K.visible(c.Person, at, c.moment())
}

// refuse turns a no into its words. What lies outside behaves as if it did not
// exist; only what the person can see is refused with the name of the right.
func (k *Kernel) refuse(p *Person, e *entry, d Decision, now time.Time) error {
	f := fault.Forbidden(e.Permission).With("action", e.Name)
	switch d.Rule {
	case RuleUnknown:
		return fault.NotFound()
	case RuleState:
		return fault.SignedOut()
	}
	if d.Place.ID == "" && d.Place.Project == "" {
		return f
	}
	if !k.visible(p, d.Place, now) {
		return fault.NotFound()
	}
	return f.With("object", d.Place)
}
