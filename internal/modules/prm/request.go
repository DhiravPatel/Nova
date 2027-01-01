package prm

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/catalog"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/iam"
)

const (
	mostRequests = 10
	requestLife  = 14 * 24 * time.Hour
	longestGrant = 720 // hours
)

// Wanted is what a request is about, as the server knows it.
type Wanted struct {
	core.Object
	ProjectName string `json:"projectName,omitempty"`
}

type Who struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type Request struct {
	ID         string   `json:"id"`
	Person     Who      `json:"person"`
	Permission string   `json:"permission"`
	Allows     string   `json:"allows"`
	Object     Wanted   `json:"object"`
	Hours      int      `json:"hours"`
	Reason     string   `json:"reason"`
	Action     string   `json:"action,omitempty"`
	Back       string   `json:"back,omitempty"`
	At         string   `json:"at"`
	State      string   `json:"state"`
	AnsweredBy string   `json:"answeredBy,omitempty"`
	AnsweredAt string   `json:"answeredAt,omitempty"`
	Note       string   `json:"note,omitempty"`
	Mine       bool     `json:"mine"`
	MayAnswer  bool     `json:"mayAnswer"`
	Strong     bool     `json:"strong"`
	Wider      []string `json:"wider"`
	Until      string   `json:"until,omitempty"`
	// Covers is what a yes gives, which can be more than the object: not every
	// right can be held for a single thing.
	Covers *core.Scope `json:"covers,omitempty"`

	answered string // identity
}

type Requests struct {
	Requests  []Request `json:"requests"`
	Approvers int       `json:"approvers"`
}

type RequestIn struct {
	Permission string `json:"permission"`
	Object     *Asked `json:"object,omitempty"`
	Hours      int    `json:"hours"`
	Reason     string `json:"reason"`
	Action     string `json:"action,omitempty"`
	Back       string `json:"back,omitempty"`
}

// Asked names an object. Everything else about it is looked up.
type Asked struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Env  string `json:"env,omitempty"`
}

type OneIn struct {
	ID string `json:"id"`
}

type AnswerIn struct {
	ID       string      `json:"id"`
	Decision string      `json:"decision"`
	Hours    *int        `json:"hours,omitempty"`
	Scope    *core.Scope `json:"scope,omitempty"`
	Note     string      `json:"note,omitempty"`
}

type GrantIn struct {
	ID    string      `json:"id"`
	Name  string      `json:"name"` // of the person
	Hours *int        `json:"hours,omitempty"`
	Scope *core.Scope `json:"scope,omitempty"`
	Note  string      `json:"note,omitempty"`
}

func (i GrantIn) Object() core.Object {
	return core.Object{Kind: "request", ID: i.ID, Name: i.Name}
}

func (m *Module) registerRequests() {
	own := func(name string, risk core.Risk) core.Action {
		return core.Action{Name: name, Feature: "PRM-07", Permission: core.SignedIn, Risk: risk, Fresh: core.No}
	}
	core.Handle(m.k, own("prm.requests.list", core.View), m.requests)
	core.Handle(m.k, own("prm.request.make", core.Change), m.request)
	core.Handle(m.k, own("prm.request.remind", core.Change), m.requestRemind)
	core.Handle(m.k, own("prm.request.withdraw", core.Change), m.requestWithdraw)
	core.Handle(m.k, core.Action{Name: "prm.request.answer", Feature: "PRM-07", Permission: manage, Risk: core.Change, Fresh: core.No}, m.requestAnswer)
	core.Handle(m.k, core.Action{Name: "prm.request.grant", Feature: "PRM-07", Permission: manage, Risk: core.Critical, Fresh: core.Yes}, func(c *core.Ctx, in GrantIn) (Request, error) {
		r, err := m.requestOf(c, in.ID)
		if err != nil {
			return r, err
		}
		if r.Person.Name != in.Name {
			return r, fault.NotFound()
		}
		return m.grant(c, r, in.Hours, in.Scope, in.Note, true)
	})
}

const requestColumns = `id, person, permission, object, hours, reason, action, back, at, state, answered_by, answered_name, answered_at, note, until`

// wanted reads requests. names are the people that exist, by ID.
func (m *Module) wanted(ctx context.Context, tail string, args ...any) ([]Request, error) {
	people, err := m.iam.People(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := m.k.DB().QueryContext(ctx, `SELECT `+requestColumns+` FROM prm_request `+tail, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Request{}
	for rows.Next() {
		r := Request{Wider: []string{}}
		var object string
		if err := rows.Scan(&r.ID, &r.Person.ID, &r.Permission, &object, &r.Hours, &r.Reason, &r.Action, &r.Back, &r.At, &r.State, &r.answered, &r.AnsweredBy, &r.AnsweredAt, &r.Note, &r.Until); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(object), &r.Object); err != nil {
			return nil, err
		}
		i := slices.IndexFunc(people, func(p iam.PersonInfo) bool { return p.ID == r.Person.ID })
		if i < 0 {
			continue // removed meanwhile
		}
		r.Person.Name = people[i].Name
		r.Allows = catalog.Permissions[r.Permission].Allows
		r.Strong = r.Hours == 0 || risky(r.Permission)
		for _, name := range catalog.Roles[1:] {
			if catalog.RoleHas(name, r.Permission) {
				r.Wider = append(r.Wider, name)
			}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// scopeOf is the narrowest scope that covers what was asked for and can hold
// the permission.
func scopeOf(permission string, o core.Object) core.Scope {
	try := []core.Scope{}
	switch o.Kind {
	case "app":
		try = append(try, core.Scope{Kind: core.ScopeEnvironment, ID: o.ID, Env: o.Env, Name: o.Name})
	case "file":
		try = append(try, core.Scope{Kind: core.ScopeFolder, ID: o.ID, Name: o.Name})
	case core.ScopeContainer, core.ScopeDatabase, core.ScopeService:
		try = append(try, core.Scope{Kind: o.Kind, ID: o.ID, Name: o.Name})
	}
	if o.Project != "" {
		name := ""
		if o.Kind == "project" {
			name = o.Name
		}
		try = append(try, core.Scope{Kind: core.ScopeProject, ID: o.Project, Name: name})
	}
	for _, s := range try {
		if core.Fits(s.Kind, permission) {
			return s
		}
	}
	return core.Scope{Kind: core.ScopeEverything}
}

func (m *Module) requests(c *core.Ctx, _ struct{}) (out Requests, err error) {
	may := c.MayAll(manage)
	tail, args := `WHERE person = ? ORDER BY state <> 'open', at DESC, id LIMIT 200`, []any{c.Person.ID}
	if may {
		tail, args = `ORDER BY state <> 'open', at DESC, id LIMIT 500`, nil
	}
	if out.Requests, err = m.wanted(c, tail, args...); err != nil {
		return out, err
	}
	for i := range out.Requests {
		m.mark(c, &out.Requests[i])
	}
	l, err := m.managers(c, c.Person.ID)
	out.Approvers = len(l)
	return out, err
}

// mark adds what the person who looks may do.
func (m *Module) mark(c *core.Ctx, r *Request) {
	r.Mine = r.Person.ID == c.Person.ID
	if r.State == "open" && !r.Mine && c.MayAll(manage) {
		_, r.MayAnswer = m.mayGive(c, c.Person, core.Grant{Permission: r.Permission, Scope: scopeOf(r.Permission, r.Object.Object)})
	}
	if r.Object.Project != "" && r.Object.ProjectName == "" {
		r.Object.ProjectName = m.projectName(r.Object.Project)
	}
	if r.State == "open" {
		s := scopeOf(r.Permission, r.Object.Object)
		if s.Kind == core.ScopeProject && s.Name == "" {
			s.Name = r.Object.ProjectName
		}
		r.Covers = &s
	}
}

func (m *Module) projectName(id string) string {
	l := m.projects()
	if i := slices.IndexFunc(l, func(p core.Object) bool { return p.ID == id }); i >= 0 {
		return l[i].Name
	}
	return ""
}

func (m *Module) requestOf(c *core.Ctx, id string) (Request, error) {
	l, err := m.wanted(c, `WHERE id = ?`, id)
	if err != nil {
		return Request{}, err
	}
	if len(l) != 1 || l[0].Person.ID != c.Person.ID && !c.MayAll(manage) {
		return Request{}, fault.NotFound()
	}
	m.mark(c, &l[0])
	return l[0], nil
}

var errAnswered = fault.New(409, "PRM-REQUEST-OVER", "This request is already closed.", "Look at the list again.")

func (m *Module) request(c *core.Ctx, in RequestIn) (r Request, err error) {
	if !m.k.Settings.Bool(setAsk) {
		return r, fault.New(409, "PRM-REQUESTS-OFF", "Requests are switched off on this server.", "Ask somebody who manages people directly.")
	}
	p, ok := catalog.Permissions[in.Permission]
	if !ok || in.Permission == "server.ownership" {
		return r, fault.Invalid("permission", "This right cannot be asked for.")
	}
	if in.Hours < 0 || in.Hours > longestGrant {
		return r, fault.Invalid("hours", "Ask for 1 hour to 30 days, or permanently.")
	}
	reason, err := text("reason", in.Reason, 10, 500)
	if err != nil {
		return r, err
	}
	if len(in.Action) > 100 || len(in.Back) > 500 || in.Back != "" && !strings.HasPrefix(in.Back, "#/") {
		return r, fault.Invalid("back", "This is not a place in NOVA.")
	}
	var o core.Object
	if in.Object != nil && in.Object.Kind != "" && in.Object.Kind != core.ScopeEverything {
		kind := in.Object.Kind
		if kind == core.ScopeEnvironment {
			kind = "app"
		}
		// What the person cannot see does not exist for them, also not here.
		l, ok := m.k.Places(c, c.Person, core.Object{Kind: kind, ID: in.Object.ID, Env: in.Object.Env})
		if !ok || len(l) == 0 || !c.Sees(l[0]) && !c.May(in.Permission, l[0]) {
			return r, fault.NotFound()
		}
		if o = l[0]; o.Kind == core.OwnThing {
			o = core.Object{}
		}
	}
	if o.ID == "" && c.MayAll(in.Permission) || o.ID != "" && c.May(in.Permission, o) {
		return r, fault.New(409, "PRM-HAVE-ALREADY", "You already have this right.", "Try again what you wanted to do.")
	}
	b, _ := json.Marshal(o)
	r = Request{ID: core.NewID()}
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		var same string
		err := tx.QueryRow(`SELECT id FROM prm_request WHERE person = ? AND state = 'open' AND permission = ? AND json_extract(object,'$.kind') IS json_extract(?3,'$.kind') AND json_extract(object,'$.id') IS json_extract(?3,'$.id') AND json_extract(object,'$.env') IS json_extract(?3,'$.env')`, c.Person.ID, in.Permission, string(b)).Scan(&same)
		if err == nil {
			return fault.Spec("PRM-07-E2").WithStatus(409).With("request", same)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var n int
		if err := tx.QueryRow(`SELECT count(*) FROM prm_request WHERE person = ? AND state = 'open'`, c.Person.ID).Scan(&n); err != nil {
			return err
		}
		if n >= mostRequests {
			return fault.New(409, "PRM-REQUESTS-FULL", "You already have ten open requests.", "Withdraw one that you do not need any more.").With("most", mostRequests)
		}
		_, err = tx.Exec(`INSERT INTO prm_request (id, person, permission, object, hours, reason, action, back, at) VALUES (?,?,?,?,?,?,?,?,?)`, r.ID, c.Person.ID, in.Permission, string(b), in.Hours, reason, in.Action, in.Back, core.FormatTime(m.now()))
		return err
	})
	if err != nil {
		return r, err
	}
	if r, err = m.requestOf(c, r.ID); err != nil {
		return r, err
	}
	c.Target = r.object()
	c.Note("permission", r.Permission)
	c.Note("object", o)
	c.Note("hours", r.Hours)
	c.Note("reason", reason)
	c.Emit("access.requested", core.Data{"permission": r.Permission, "object": o, "hours": r.Hours, "reason": reason})
	m.ask(c, r, p.Allows)
	return r, nil
}

func (r Request) object() core.Object {
	return core.Object{Kind: "request", ID: r.ID, Name: r.Person.Name}
}

func cause(r Request) string { return "request:" + r.ID }

// ask puts a request before everybody who can answer it.
func (m *Module) ask(c *core.Ctx, r Request, allows string) {
	where := ""
	if r.Object.Name != "" {
		where = " (" + r.Object.Name + ")"
	}
	n := dsk.Note{Cause: cause(r), Kind: dsk.KindRequest, Severity: dsk.Warning, Object: r.object(), Title: r.Person.Name + " asks for access: " + allows + where, Body: r.Reason}
	if !r.Strong {
		n.Actions = append(n.Actions, dsk.NoteAction{Label: "Approve", Action: "prm.request.answer", Input: AnswerIn{ID: r.ID, Decision: "grant"}})
	}
	n.Actions = append(n.Actions, dsk.NoteAction{Label: "Decline", Action: "prm.request.answer", Input: AnswerIn{ID: r.ID, Decision: "decline"}})
	m.tellManagers(c, r.Person.ID, n)
}

func (m *Module) requestRemind(c *core.Ctx, in OneIn) (Request, error) {
	r, err := m.mine(c, in.ID)
	if err != nil {
		return r, err
	}
	// Once an hour is enough for everybody.
	x, err := m.k.Records.Exec(c, `UPDATE prm_request SET reminded = ? WHERE id = ? AND state = 'open' AND reminded < ?`, core.FormatTime(m.now()), r.ID, core.FormatTime(m.now().Add(-time.Hour)))
	if err != nil {
		return r, err
	}
	if n, _ := x.RowsAffected(); n != 1 {
		return r, fault.New(429, "PRM-REMINDED", "A reminder was sent less than an hour ago.", "Wait a while, or talk to somebody who manages people.")
	}
	c.Target = r.object()
	m.ask(c, r, r.Allows)
	return r, nil
}

func (m *Module) mine(c *core.Ctx, id string) (Request, error) {
	r, err := m.requestOf(c, id)
	switch {
	case err != nil:
		return r, err
	case !r.Mine:
		return r, fault.NotFound()
	case r.State != "open":
		return r, errAnswered
	}
	return r, nil
}

func (m *Module) requestWithdraw(c *core.Ctx, in OneIn) (Request, error) {
	r, err := m.mine(c, in.ID)
	if err != nil {
		return r, err
	}
	return m.answered(c, r, "withdrawn", "", time.Time{}, nil)
}

// answered closes a request once; step runs in the same change of the records.
func (m *Module) answered(c *core.Ctx, r Request, state, note string, until time.Time, step func(*sql.Tx) (string, error)) (Request, error) {
	by, name := "", ""
	if state == "granted" || state == "declined" {
		by, name = c.Person.ID, c.Person.Name
	}
	err := m.k.Tx(c, func(tx *sql.Tx) (err error) {
		access := ""
		if step != nil {
			if access, err = step(tx); err != nil {
				return err
			}
		}
		x, err := tx.Exec(`UPDATE prm_request SET state = ?, answered_by = ?, answered_name = ?, answered_at = ?, note = ?, until = ?, access = ? WHERE id = ? AND state = 'open'`,
			state, by, name, core.FormatTime(m.now()), note, stamp(until), access, r.ID)
		if err != nil {
			return err
		}
		if n, err := x.RowsAffected(); err != nil || n != 1 {
			return errors.Join(err, errAnswered)
		}
		return nil
	})
	if err != nil {
		return r, err
	}
	c.Target = r.object()
	c.Note("permission", r.Permission)
	c.Note("object", r.Object.Object)
	c.Note("reason", r.Reason)
	c.Note("decision", state)
	if note != "" {
		c.Note("note", note)
	}
	d := func() core.Data { return core.Data{"decision": state, "by": name} }
	m.k.Emit("access.answered", r.object(), d())
	m.k.EmitTo(r.Person.ID, "access.answered", r.object(), d())
	m.settle(c, cause(r), name)
	l, err := m.wanted(c, `WHERE id = ?`, r.ID)
	if err != nil || len(l) != 1 {
		return r, errors.Join(err, errors.New("the request is gone"))
	}
	if c.Person != nil {
		m.mark(c, &l[0])
	}
	return l[0], nil
}

func (m *Module) answerable(c *core.Ctx, id string) (Request, error) {
	r, err := m.requestOf(c, id)
	switch {
	case err != nil:
		return r, err
	case r.Mine:
		return r, fault.New(403, "PRM-SELF", "Nobody can answer their own request.", "Somebody else who manages people has to do it.")
	case r.State != "open":
		return r, errAnswered
	}
	return r, nil
}

func (m *Module) requestAnswer(c *core.Ctx, in AnswerIn) (Request, error) {
	r, err := m.answerable(c, in.ID)
	if err != nil {
		return r, err
	}
	switch in.Decision {
	case "grant":
		return m.grant(c, r, in.Hours, in.Scope, in.Note, false)
	case "decline":
		note, err := text("note", in.Note, 0, 500)
		if err != nil {
			return r, err
		}
		out, err := m.answered(c, r, "declined", note, time.Time{}, nil)
		if err == nil {
			m.tell(c, r.Person.ID, dsk.Note{Kind: dsk.KindNews, Severity: dsk.Info, Object: r.object(), Title: c.Person.Name + " declined your request: " + r.Allows, Body: note})
		}
		return out, err
	}
	return r, fault.Invalid("decision", "Approve or decline.")
}

var errStronger = fault.New(409, "PRM-NEEDS-CONFIRMATION", "This gives more than a small right for a limited time, so it needs a confirmation.", "Open the request in People and approve it there.")

// grant answers with a yes. Without a confirmation it can give what was asked
// for or less, and never something that only administrators hold.
func (m *Module) grant(c *core.Ctx, r Request, hours *int, scope *core.Scope, note string, confirmed bool) (Request, error) {
	r, err := m.answerable(c, r.ID)
	if err != nil {
		return r, err
	}
	h := r.Hours
	if hours != nil {
		h = *hours
	}
	if h < 0 || h > longestGrant {
		return r, fault.Invalid("hours", "Choose 1 hour to 30 days, or permanently.")
	}
	asked := scopeOf(r.Permission, r.Object.Object)
	want := asked
	if scope != nil {
		want = *scope
	}
	if !confirmed && (risky(r.Permission) || h == 0 || r.Hours != 0 && h > r.Hours || !m.inside(c, want, asked)) {
		return r, errStronger
	}
	if note, err = text("note", note, 0, 500); err != nil {
		return r, err
	}
	var until time.Time
	if h > 0 {
		until = m.now().Add(time.Duration(h) * time.Hour)
	}
	g, err := m.wish(c, "", r.Permission, want, nil, until)
	if err != nil {
		return r, err
	}
	if g, err = m.given(c, g); err != nil {
		return r, err
	}
	p, err := m.one(c, r.Person.ID)
	if err != nil {
		return r, err
	}
	if p.State != "active" {
		return r, fault.New(409, "PRM-IS-SUSPENDED", "This person is suspended.", "Let the person return first.")
	}
	right := iam.Right{Grant: g, GivenBy: c.Person.ID, Remind: "offer"}
	right.Reason = r.Reason
	c.Note("scope", g.Scope)
	c.Note("until", stamp(g.Until))
	out, err := m.answered(c, r, "granted", note, g.Until, func(tx *sql.Tx) (string, error) { return m.iam.Give(tx, r.Person.ID, right) })
	if err != nil {
		return out, err
	}
	m.told(c, person(p.ID, p.Name), "given", "", what(g), g.Scope)
	n := dsk.Note{Kind: dsk.KindNews, Severity: dsk.Success, Object: r.object(), Title: c.Person.Name + " approved your request: " + r.Allows, Body: note}
	m.tell(c, r.Person.ID, n)
	return out, nil
}

// inside tells whether a scope lies within another one.
func (m *Module) inside(c *core.Ctx, s, in core.Scope) bool {
	if in.Kind == core.ScopeEverything || s.Kind == in.Kind && s.ID == in.ID && (in.Env == "" || s.Env == in.Env) {
		return true
	}
	o, ok := object(s)
	if !ok {
		return false
	}
	l, ok := m.k.Places(c, c.Person, o)
	g := core.Grant{Permission: "projects.read", Scope: in}
	return ok && len(l) > 0 && !slices.ContainsFunc(l, func(o core.Object) bool { return !g.Covers("projects.read", o) })
}

// recorded are kinds whose objects stand in the records.
var recorded = []string{"project", "app", "address", "secret", "database"}

// expireRequests closes what nobody answered, and what is about something that
// does not exist any more.
func (m *Module) expireRequests(ctx context.Context) error {
	l, err := m.wanted(ctx, `WHERE state = 'open'`)
	if err != nil {
		return err
	}
	for _, r := range l {
		note, close := "", m.now().Sub(core.ParseTime(r.At)) > requestLife
		if !close && slices.Contains(recorded, r.Object.Kind) {
			// Only the records decide: a container or a file that is away for a
			// moment is not gone.
			if _, ok := m.k.Places(ctx, nil, r.Object.Object); !ok {
				note, close = "What this was about does not exist any more.", true
			}
		}
		if !close {
			continue
		}
		c := m.k.System(ctx, "prm.request.expire", "PRM-07")
		if _, err := m.answered(c, r, "expired", note, time.Time{}, nil); err != nil && !errors.Is(err, errAnswered) {
			return err
		}
		m.tell(ctx, r.Person.ID, dsk.Note{Kind: dsk.KindNews, Severity: dsk.Info, Object: r.object(), Title: "Your request was closed without an answer: " + r.Allows, Body: note})
	}
	return nil
}
