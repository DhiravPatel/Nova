package api

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/catalog"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/iam"
)

type empty struct{}

// About tells a program where it is and whose rights it has.
type About struct {
	Version   string        `json:"version"`
	Interface string        `json:"interface"`
	Server    string        `json:"server"`
	Label     string        `json:"label"`
	Person    string        `json:"person"`
	Program   *core.Program `json:"program,omitempty"`
	Limit     int           `json:"limit"` // requests in a minute
}

// Function is one line of the reference.
type Function struct {
	Name string `json:"name"`
	// Words are its name in the companion: the verb and the object.
	Words      string       `json:"words"`
	Module     string       `json:"module"`
	Title      string       `json:"title"`
	Feature    string       `json:"feature"`
	Permission string       `json:"permission"`
	Allows     string       `json:"allows"`
	Risk       string       `json:"risk"`
	Confirm    bool         `json:"confirm"`
	State      string       `json:"state"` // stable, trial, ending
	Ends       *core.Ending `json:"ends,omitempty"`
	Kind       string       `json:"kind"` // wish, down, up
	// May is false if the asking person has the right nowhere.
	May bool `json:"may"`
}

type Functions struct {
	Functions []Function `json:"functions"`
	// Gone are functions of earlier versions with their successors.
	Gone []Gone `json:"gone"`
	// Apart from version and limit nothing here belongs to this server.
	Interface string `json:"interface"`
	Limit     int    `json:"limit"`
}

type Gone struct {
	Name string      `json:"name"`
	Ends core.Ending `json:"ends"`
}

type nameIn struct {
	Name string `json:"name"`
}

type ErrorOut struct {
	Code string `json:"code"`
	When string `json:"when"`
	Says string `json:"says"`
	Next string `json:"next"`
}

type Detail struct {
	Function
	Input  *Schema `json:"input"`
	Output *Schema `json:"output"`
	// Schemas are the named parts of both.
	Schemas map[string]*Schema `json:"schemas"`
	Errors  []ErrorOut         `json:"errors"`
	// Picks names the kind of object behind a field, so that it can be chosen
	// from a list.
	Picks map[string]string `json:"picks"`
}

type ObjectsIn struct {
	Kind   string `json:"kind"`
	Search string `json:"search,omitempty"`
}

type EnoughIn struct {
	Action string          `json:"action"`
	Input  json.RawMessage `json:"input,omitempty"`
}

// Enough is the narrowest token that could have sent a request.
type Enough struct {
	Rights []iam.TokenRight `json:"rights"`
	// Sentence names the right in words (API-01-E1).
	Sentence string `json:"sentence"`
	// May is false if the person lacks the right themselves.
	May bool `json:"may"`
	// Any token will do: the function needs no right of its own.
	Any bool `json:"any"`
	// Touches are the things that the request would reach, for a trial run.
	Touches []core.Object `json:"touches"`
	// Confirm is true if the name has to be repeated.
	Confirm bool `json:"confirm"`
}

type Use struct {
	Token   string       `json:"token"`
	Name    string       `json:"name"`
	Person  string       `json:"person"`
	Action  string       `json:"action"`
	State   string       `json:"state"` // trial, ending
	Ends    *core.Ending `json:"ends,omitempty"`
	Count   int          `json:"count"`
	FirstAt string       `json:"firstAt"`
	LastAt  string       `json:"lastAt"`
}

func (m *Module) actions() {
	look := func(name, feature string) core.Action {
		return core.Action{Name: name, Feature: feature, Permission: core.SignedIn, Risk: core.View, Programs: core.Yes}
	}
	core.Handle(m.k, look("api.about", "API-02"), func(c *core.Ctx, _ empty) (About, error) {
		s := m.iam.Server(c.Meta)
		return About{Version: m.k.Version, Interface: MainVersion, Server: s.Name, Label: s.Label, Person: c.Person.Name, Program: c.Person.Program, Limit: m.k.Settings.Int(setRequests)}, nil
	})
	core.Handle(m.k, look("api.describe", "API-01"), func(*core.Ctx, empty) (*Document, error) { return m.document(), nil })
	core.Handle(m.k, look("api.functions.list", "API-01"), m.list)
	core.Handle(m.k, look("api.functions.get", "API-01"), m.get)
	core.Handle(m.k, look("api.objects.list", "API-01"), m.objects)
	core.Handle(m.k, look("api.enough", "API-01"), m.enough)
	core.Handle(m.k, look("api.uses.list", "API-07"), m.listUses)
}

// document is made once, when somebody asks for it and everything is there.
func (m *Module) document() *Document {
	m.once.Do(func() { m.doc = Describe(m.k) })
	return m.doc
}

// Words turns the name of a function into the order of the companion (API-02):
// databases.backup.start is "start databases-backup". It depends on nothing
// but the name, so it stays as long as the name does.
func Words(name string) string {
	i := strings.LastIndex(name, ".")
	if i < 0 {
		return name
	}
	return name[i+1:] + " " + strings.ReplaceAll(name[:i], ".", "-")
}

func kindOf(a core.Action) string {
	if a.Streams() {
		return fileStreams[a.Name]
	}
	return "wish"
}

func (m *Module) function(c *core.Ctx, a core.Action) Function {
	f := catalog.Features[a.Feature]
	out := Function{Name: a.Name, Words: Words(a.Name), Module: f.Module, Title: f.Title, Feature: a.Feature, Permission: a.Permission, Allows: catalog.Permissions[a.Permission].Allows,
		Risk: a.Risk.String(), Confirm: confirms(a), State: state(a), Ends: a.Ends, Kind: kindOf(a), May: true}
	if a.Permission[0] == '*' {
		out.Permission = ""
	} else {
		out.May = c.Can(a.Permission)
	}
	return out
}

func (m *Module) list(c *core.Ctx, _ empty) (Functions, error) {
	out := Functions{Functions: []Function{}, Gone: []Gone{}, Interface: MainVersion, Limit: m.k.Settings.Int(setRequests)}
	for _, a := range m.k.Actions() {
		if Public(a) {
			out.Functions = append(out.Functions, m.function(c, a))
		}
	}
	gone := m.k.Retired()
	for _, n := range slices.Sorted(maps.Keys(gone)) {
		out.Gone = append(out.Gone, Gone{n, gone[n]})
	}
	return out, nil
}

func (m *Module) find(name string) (core.Action, bool) {
	for _, a := range m.k.Actions() {
		if a.Name == name {
			return a, Public(a)
		}
	}
	return core.Action{}, false
}

func (m *Module) get(c *core.Ctx, in nameIn) (out Detail, err error) {
	a, ok := m.find(in.Name)
	if !ok {
		return out, fault.NotFound()
	}
	doc := m.document()
	out = Detail{Function: m.function(c, a), Input: &Schema{}, Output: &Schema{}, Schemas: map[string]*Schema{}, Errors: []ErrorOut{}, Picks: map[string]string{}}
	switch out.Kind {
	case "wish":
		op := doc.Paths["/api/v1/wish/"+a.Name]["post"]
		out.Input = op.RequestBody.Content["application/json"].Schema.Properties["input"]
		out.Output = op.Responses["200"].Content["application/json"].Schema.Properties["data"]
	case "down":
		out.Input = doc.Paths["/api/v1/down/"+a.Name]["get"].Parameters[0].Content["application/json"].Schema
	case "up":
		out.Input = doc.Paths["/api/v1/up/"+a.Name]["post"].Parameters[0].Content["application/json"].Schema
	}
	gather(doc, out.Input, out.Schemas)
	gather(doc, out.Output, out.Schemas)
	for _, code := range errorsOf(a.Feature) {
		e := catalog.Errors[code]
		out.Errors = append(out.Errors, ErrorOut{e.Code, e.When, e.Says, e.Next})
	}
	r, _ := m.k.ReachOf(a.Name)
	for _, at := range r.At {
		kind, field, _ := strings.Cut(at, ":")
		field, _, _ = strings.Cut(field, "@")
		if !strings.ContainsAny(field, "./") {
			out.Picks[field] = strings.TrimSuffix(kind, "*")
		}
	}
	return out, nil
}

func gather(d *Document, s *Schema, into map[string]*Schema) {
	if s == nil {
		return
	}
	if x, name := follow(d, s); name != "" {
		if _, have := into[name]; have {
			return
		}
		into[name] = x
		s = x
	}
	gather(d, s.Items, into)
	gather(d, s.Additional, into)
	for _, x := range s.AnyOf {
		gather(d, x, into)
	}
	for _, x := range s.Properties {
		gather(d, x, into)
	}
}

const mostObjects = 200

func (m *Module) objects(c *core.Ctx, in ObjectsIn) ([]core.Object, error) {
	var l []core.Object
	if in.Kind == "project" {
		if w, ok := core.Use[interface{ All() []core.Object }](m.k, "prj.where"); ok {
			for _, o := range w.All() {
				o.Kind, o.Project = "project", o.ID
				l = append(l, o)
			}
		}
	} else {
		l = m.k.Listed(c, in.Kind)
	}
	search := strings.ToLower(strings.TrimSpace(in.Search))
	out := []core.Object{}
	for _, o := range l {
		if len(out) < mostObjects && strings.Contains(strings.ToLower(o.Name), search) && c.Sees(o) {
			out = append(out, o)
		}
	}
	slices.SortStableFunc(out, func(a, b core.Object) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// enough finds the narrowest right for a request and tries it with the code
// that decides about real ones, so that the advice cannot be wrong.
func (m *Module) enough(c *core.Ctx, in EnoughIn) (out Enough, err error) {
	a, ok := m.find(in.Action)
	if !ok {
		return out, fault.NotFound()
	}
	out.Rights, out.Touches, out.Confirm = []iam.TokenRight{}, []core.Object{}, confirms(a)
	if a.Programs == core.Yes {
		out.May, out.Any, out.Sentence = true, true, "Every access token can do this."
		return out, nil
	}
	if a.Permission == core.SignedIn {
		out.Rights = append(out.Rights, iam.TokenRight{Permission: core.SignedIn, Scope: core.Scope{Kind: core.ScopeEverything}})
		out.May, out.Sentence = true, "This needs the right to read and change what belongs only to you."
		return out, nil
	}
	allows := catalog.Permissions[a.Permission].Allows
	out.Sentence = "This needs the right to " + strings.ToLower(allows[:1]) + allows[1:] + "."
	all := core.Scope{Kind: core.ScopeEverything}
	try := func(l []core.Scope) bool {
		p := *c.Person
		p.Limit = []core.Grant{}
		for _, s := range l {
			p.Limit = append(p.Limit, core.Grant{Permission: a.Permission, Scope: s, Until: time.Now().Add(time.Minute)})
		}
		d, _, err := m.k.Explain(c, &p, a.Name, in.Input)
		return err == nil && d.Allowed
	}
	scopes := []core.Scope{all}
	touched, err := m.k.Touches(a.Name, in.Input)
	if err != nil {
		return out, err
	}
	for _, o := range touched {
		// Named only if the person sees it; the rest is refused anyway.
		if places, ok := m.k.Places(c, c.Person, o); ok && len(out.Touches) < 50 {
			for _, x := range places {
				if c.Sees(x) {
					out.Touches = append(out.Touches, x)
				}
			}
		}
	}
	if len(touched) > 0 {
		direct, project := []core.Scope{}, []core.Scope{}
		for _, o := range touched {
			if s, ok := scopeOf(o); ok && core.Fits(s.Kind, a.Permission) {
				direct = append(direct, s)
			}
			if places, ok := m.k.Places(c, c.Person, o); ok {
				for _, x := range places {
					s := core.Scope{Kind: core.ScopeProject, ID: x.Project}
					if x.Project != "" && !slices.Contains(project, s) {
						project = append(project, s)
					}
				}
			}
		}
		for _, l := range [][]core.Scope{direct, project} {
			if len(l) > 0 && try(l) {
				scopes = l
				break
			}
		}
	}
	out.May = try(scopes)
	if c.Person.Program != nil && out.May {
		d, _, err := m.k.Explain(c, c.Person, a.Name, in.Input)
		out.May = err == nil && d.Allowed
	}
	for _, s := range scopes {
		out.Rights = append(out.Rights, iam.TokenRight{Permission: a.Permission, Scope: s})
	}
	return out, nil
}

func scopeOf(o core.Object) (core.Scope, bool) {
	switch o.Kind {
	case "app":
		return core.Scope{Kind: core.ScopeEnvironment, ID: o.ID, Env: o.Env}, true
	case "container", "database", "service":
		return core.Scope{Kind: o.Kind, ID: o.ID}, true
	}
	return core.Scope{}, false
}

func (m *Module) listUses(c *core.Ctx, _ empty) ([]Use, error) {
	who := c.Person.ID
	if c.MayAll("people.manage") {
		who = ""
	}
	rows, err := m.k.DB().QueryContext(c, `SELECT u.token, u.name, u.person, u.action, u.count, u.first_at, u.last_at FROM api_use u WHERE ?1 = '' OR u.person = ?1 ORDER BY u.last_at DESC LIMIT 500`, who)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Use{}
	for rows.Next() {
		var u Use
		if err := rows.Scan(&u.Token, &u.Name, &u.Person, &u.Action, &u.Count, &u.FirstAt, &u.LastAt); err != nil {
			return nil, err
		}
		if a, ok := m.find(u.Action); ok && state(a) != "stable" {
			u.State, u.Ends = state(a), a.Ends
			out = append(out, u)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if p, err := m.iam.Person(c, out[i].Person); err == nil {
			out[i].Person = p.Name
		}
	}
	return out, nil
}
