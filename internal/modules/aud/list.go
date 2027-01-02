package aud

import (
	"encoding/json"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/catalog"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

// Results of an action as people see them.
const (
	Done    = "done"
	Failed  = "failed"
	Refused = "refused"
	Unknown = "unknown" // cut off: nobody knows whether it finished
	Running = "running"
)

// Entry is one action: its intention and its result together.
type Entry struct {
	Seq        int64           `json:"seq"`
	ID         string          `json:"id"`
	At         string          `json:"at"`
	EndedAt    string          `json:"endedAt,omitempty"`
	TookMs     int64           `json:"tookMs"`
	Person     string          `json:"person"`
	PersonName string          `json:"personName"`
	Way        string          `json:"way"` // screen, background, console, nova
	IP         string          `json:"ip"`
	Session    string          `json:"session"`
	Action     string          `json:"action"`
	Feature    string          `json:"feature"`
	Module     string          `json:"module"`
	Title      string          `json:"title"` // of the feature, for actions without a sentence
	Risk       string          `json:"risk"`
	Object     core.Object     `json:"object"`
	Result     string          `json:"result"`
	Error      string          `json:"error,omitempty"`
	Says       string          `json:"says,omitempty"` // the sentence of the error, if the specification has one
	Detail     json.RawMessage `json:"detail"`
	// Raised joins everything that was done during one elevation (PRM-08).
	Raised    string `json:"raised,omitempty"`
	RaisedFor string `json:"raisedFor,omitempty"`
	// Program is the access token that acted for the person (IAM-12).
	Program   string `json:"program,omitempty"`
	ProgramID string `json:"programId,omitempty"`
}

// ListIn filters the log. Empty fields do not filter.
type ListIn struct {
	Before  int64    `json:"before"` // continue below this number
	Limit   int      `json:"limit"`
	Text    string   `json:"text"`
	Actions []string `json:"actions"` // actions whose sentence contains the text; the browser knows the sentences
	Person  string   `json:"person"`  // identity, "nova" or "console"
	Module  string   `json:"module"`
	Risk    string   `json:"risk"`
	Result  string   `json:"result"`
	Object  string   `json:"object"`  // identity of an object
	Kind    string   `json:"kind"`    // of the object
	Address string   `json:"address"` // a network address or its beginning
	Raised  string   `json:"raised"`  // identity of an elevation
	From    string   `json:"from"`
	To      string   `json:"to"`
}

type ListOut struct {
	Entries []Entry `json:"entries"`
	// Next continues the list; 0 at the end.
	Next int64 `json:"next"`
	// SearchedTo is set when the time for one answer was over before the page
	// was full. Everything newer has been searched.
	SearchedTo string `json:"searchedTo,omitempty"`
	// RemovedTo is the time up to which the kept time has removed entries.
	RemovedTo string `json:"removedTo,omitempty"`
	// Notice says that the chosen period begins before that time (AUD-02-E1).
	Notice *fault.Fault `json:"notice,omitempty"`
}

const (
	window = 20_000                 // rows looked at in one step
	budget = 400 * time.Millisecond // for one answer
)

type query struct {
	where strings.Builder
	args  []any
}

func (q *query) and(cond string, args ...any) {
	q.where.WriteString(" AND " + cond)
	q.args = append(q.args, args...)
}

func like(s string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s) + "%"
}

func moment(field, s string) (string, error) {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return "", fault.Invalid(field, "Choose a day and a time.")
	}
	return core.FormatTime(t), nil
}

const lastResult = `coalesce((SELECT b.phase FROM audit b WHERE b.id=a.id AND b.phase<>'intent' ORDER BY b.seq DESC LIMIT 1),'intent')`
const cutOff = `EXISTS (SELECT 1 FROM audit b WHERE b.id=a.id AND b.phase='failed' AND b.detail LIKE '%"error":"AUD-01-E2"%')`

func (m *module) registerList() {
	k := m.k
	core.Handle(k, core.Action{Name: "audit.list", Feature: "AUD-01"}, m.list)
	core.Handle(k, core.Action{Name: "audit.get", Feature: "AUD-01"}, func(c *core.Ctx, in struct {
		ID string `json:"id"`
	}) (out struct {
		Entry
		Steps []core.AuditEntry `json:"steps"`
	}, err error) {
		out.Steps = []core.AuditEntry{}
		l, err := k.Audit.Query(c, `WHERE id=? ORDER BY seq LIMIT 100`, in.ID)
		if err != nil {
			return out, err
		}
		r := newReader(c)
		if len(l) == 0 || !r.sees(l[0].Object) {
			return out, fault.NotFound()
		}
		out.Entry = r.show(m.join(l))
		for _, e := range l {
			out.Steps = append(out.Steps, r.step(e))
		}
		return out, nil
	})
	core.Handle(k, core.Action{Name: "audit.choices", Feature: "AUD-01"}, m.choices)
}

func (m *module) list(c *core.Ctx, in ListIn) (ListOut, error) {
	r := newReader(c)
	return m.find(c, in, r, r.sees)
}

// find answers a filter with the entries whose object passes sees.
func (m *module) find(c *core.Ctx, in ListIn, r *reader, sees func(core.Object) bool) (ListOut, error) {
	out := ListOut{Entries: []Entry{}}
	if in.Limit <= 0 || in.Limit > 500 {
		in.Limit = 100
	}
	if utf8.RuneCountInString(in.Text) > 200 || len(in.Actions) > 500 {
		return out, fault.Invalid("text", "Search for at most 200 characters.")
	}
	var q query
	// The first row of an action stands for all of them.
	q.and(`NOT EXISTS (SELECT 1 FROM audit b WHERE b.id=a.id AND b.seq<a.seq)`)
	switch in.Person {
	case "":
	case "nova":
		q.and(`a.person='' AND a.person_name='NOVA'`)
	case "console":
		q.and(`a.person='' AND a.person_name NOT IN ('NOVA','')`)
	default:
		q.and(`(a.person=? OR a.person='' AND a.person_name='' AND EXISTS (SELECT 1 FROM audit b WHERE b.id=a.id AND b.person=?))`, in.Person, in.Person)
	}
	if in.Module != "" {
		if len(in.Module) != 3 {
			return out, fault.Invalid("module", "Choose one of the offered areas.")
		}
		q.and(`a.feature LIKE ? ESCAPE '\'`, strings.ToUpper(strings.Trim(like(in.Module), "%"))+"-%")
	}
	if in.Risk != "" {
		q.and(`a.risk=?`, in.Risk)
	}
	if in.Object != "" && in.Kind != "" { // through the index
		// What was made by an action has its identity only in the later rows.
		q.and(`(a.object_kind=? AND a.object_id=? OR a.object_id='') AND a.id IN (SELECT id FROM audit WHERE object_kind=? AND object_id=?)`, in.Kind, in.Object, in.Kind, in.Object)
	} else if in.Object != "" {
		q.and(`a.object_id=?`, in.Object)
	} else if in.Kind != "" {
		q.and(`a.object_kind=?`, in.Kind)
	}
	if in.Raised != "" {
		if len(in.Raised) > 64 {
			return out, fault.Invalid("raised", "Choose one of the offered elevations.")
		}
		q.and(`EXISTS (SELECT 1 FROM audit b WHERE b.id=a.id AND b.detail LIKE ? ESCAPE '\')`, like(`"raised":"`+in.Raised+`"`))
	}
	if in.Address != "" {
		// A reader with limits learns nothing about addresses, also not by trying.
		if !r.whole {
			return out, fault.Invalid("address", "Addresses can only be searched by people who see the whole log.")
		}
		if strings.Trim(in.Address, "0123456789abcdefABCDEF:./") != "" || len(in.Address) > 64 {
			return out, fault.Invalid("address", "Enter a network address or its beginning.")
		}
		short := core.ShortAddress(in.Address)
		if short == "" {
			short = in.Address
		}
		q.and(`(a.ip LIKE ? ESCAPE '\' OR a.ip=?)`, strings.TrimPrefix(like(strings.ToLower(in.Address)), "%"), short)
	}
	if !r.whole {
		// Most of the log belongs to others: what has a project outside of the
		// right is not even read.
		l, err := r.projects()
		if err != nil {
			return out, err
		}
		q.and(`(a.project='' OR a.project IN (`+marks(len(l))+`))`, anys(l)...)
	}
	switch in.Result {
	case "":
	case Unknown:
		q.and(`(` + lastResult + `='intent' OR ` + cutOff + `)`)
	case Running:
		q.and(lastResult + `='intent'`)
	case Failed:
		q.and(lastResult + `='failed' AND NOT ` + cutOff)
	case Done, Refused:
		q.and(lastResult+`=?`, in.Result)
	default:
		return out, fault.Invalid("result", "Choose one of the offered results.")
	}
	if t := strings.TrimSpace(in.Text); t != "" {
		p := like(t)
		args := append([]any{p, p, p, p}, anys(in.Actions)...)
		more := ""
		if r.whole {
			// Facts and addresses only for those who can read them.
			more = ` OR a.ip LIKE ? ESCAPE '\' OR EXISTS (SELECT 1 FROM audit b WHERE b.id=a.id AND b.detail LIKE ? ESCAPE '\')`
			args = append(args, p, p)
		}
		q.and(`(a.person_name LIKE ? ESCAPE '\' OR a.object_name LIKE ? ESCAPE '\' OR a.object_id LIKE ? ESCAPE '\' OR a.action LIKE ? ESCAPE '\'
			OR a.action IN (`+marks(len(in.Actions))+`)`+more+`)`, args...)
	}
	var err error
	if out.RemovedTo, err = m.k.Audit.RemovedTo(c); err != nil {
		return out, err
	}
	var low, high int64
	bounds, args := `SELECT coalesce(min(seq),0), coalesce(max(seq),-1) FROM audit`, []any{}
	if in.From != "" || in.To != "" {
		from, to := "", "9999"
		if in.From != "" {
			if from, err = moment("from", in.From); err != nil {
				return out, err
			}
		}
		if in.To != "" {
			if to, err = moment("to", in.To); err != nil {
				return out, err
			}
		}
		if in.From != "" && out.RemovedTo != "" && from <= out.RemovedTo {
			f := fault.Spec("AUD-02-E1").With("before", out.RemovedTo)
			f.Message = "Entries before " + core.ParseTime(out.RemovedTo).Format("2 January 2006") + " were removed by the rule."
			out.Notice = f
		}
		bounds, args = bounds+` WHERE at >= ? AND at <= ?`, []any{from, to}
		q.and(`a.at >= ? AND a.at <= ?`, from, to)
	}
	if err := c.K.DB().QueryRowContext(c, bounds, args...).Scan(&low, &high); err != nil {
		return out, err
	}
	if in.Before > 0 {
		high = min(high, in.Before-1)
	}
	first := []head{}
	end := time.Now().Add(budget)
scan:
	for high >= low {
		from := max(low, high-window+1)
		// Only what the decision needs is read, and the rest of the page once.
		most := window
		if r.whole {
			most = in.Limit - len(first)
		}
		l, err := m.heads(c, q.where.String(), append(append([]any{from, high}, q.args...), most))
		if err != nil {
			return out, err
		}
		for _, h := range l {
			if !sees(h.object) {
				continue
			}
			if first = append(first, h); len(first) == in.Limit {
				if h.seq > low {
					out.Next = h.seq
				}
				break scan
			}
		}
		high = from - 1
		if high >= low && time.Now().After(end) {
			out.Next = from
			_ = c.K.DB().QueryRowContext(c, `SELECT at FROM audit WHERE seq=?`, from).Scan(&out.SearchedTo)
			break
		}
	}
	if len(first) == 0 {
		return out, nil
	}
	ids := make([]string, len(first))
	for i, e := range first {
		ids[i] = e.id
	}
	rows, err := c.K.Audit.Query(c, `WHERE id IN (`+marks(len(ids))+`) ORDER BY seq`, anys(ids)...)
	if err != nil {
		return out, err
	}
	by := map[string][]core.AuditEntry{}
	for _, x := range rows {
		by[x.ID] = append(by[x.ID], x)
	}
	for _, e := range first {
		if len(by[e.id]) == 0 { // removed by the kept time just now
			continue
		}
		x := m.join(by[e.id])
		if in.Result == Running && x.Result != Running || in.Result == Unknown && x.Result != Unknown {
			continue
		}
		out.Entries = append(out.Entries, r.show(x))
	}
	return out, nil
}

type head struct {
	seq    int64
	id     string
	object core.Object
}

func (m *module) heads(c *core.Ctx, where string, args []any) (out []head, err error) {
	rows, err := m.k.DB().QueryContext(c, `SELECT a.seq,a.id,a.object_kind,a.object_id,a.project FROM audit a WHERE a.seq BETWEEN ? AND ?`+where+` ORDER BY a.seq DESC LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var h head
		if err := rows.Scan(&h.seq, &h.id, &h.object.Kind, &h.object.ID, &h.object.Project); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// join makes one entry of the rows of an action, oldest first.
func (m *module) join(rows []core.AuditEntry) Entry {
	a, z := rows[0], rows[len(rows)-1]
	e := Entry{Seq: a.Seq, ID: a.ID, At: a.At, Person: a.Person, PersonName: a.PersonName, IP: a.IP, Session: a.Session, Action: a.Action, Feature: a.Feature,
		Risk: a.Risk, Object: a.Object, Detail: z.Detail, Way: "screen"}
	var about struct {
		Raised    any    `json:"raised"`
		RaisedFor string `json:"raisedFor"`
		Program   string `json:"program"`
		ProgramID string `json:"programId"`
	}
	if json.Unmarshal(z.Detail, &about) == nil {
		e.Raised, _ = about.Raised.(string) // some actions note a yes or no under this name
		e.RaisedFor, e.Program, e.ProgramID = about.RaisedFor, about.Program, about.ProgramID
	}
	if a.Object.ID == "" && (a.Object.Kind == "" || a.Object.Kind == z.Object.Kind) && (a.Object.Project == "" || a.Object.Project == z.Object.Project) {
		e.Object = z.Object // it got its identity while it was made
	}
	e.Module, _, _ = strings.Cut(a.Feature, "-")
	e.Title = catalog.Features[a.Feature].Title
	switch {
	case a.Person == "" && a.PersonName == "NOVA":
		e.Way = "nova"
	case a.Person == "" && a.PersonName == "":
		e.Way = "door"      // before the sign-in
		if z.Person != "" { // who it was is known since then: a claim, a sign-in
			e.Person, e.PersonName = z.Person, z.PersonName
		}
	case a.Person == "":
		e.Way = "console"
	case a.Session == "":
		e.Way = "background"
	}
	switch z.Phase {
	case "intent":
		e.Result = Unknown
		if m.k.Audit.Open(a.ID) {
			e.Result = Running
		}
		return e
	case "refused":
		e.Result = Refused
	case "failed":
		e.Result = Failed
	default:
		e.Result = Done
	}
	if len(rows) > 1 {
		e.EndedAt = z.At
		e.TookMs = core.ParseTime(z.At).Sub(core.ParseTime(a.At)).Milliseconds()
	}
	var d struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(z.Detail, &d) == nil && d.Error != "" {
		e.Error, e.Says = d.Error, catalog.Errors[d.Error].Says
		if d.Error == "AUD-01-E2" {
			e.Result, e.EndedAt, e.TookMs = Unknown, "", 0
		}
	}
	return e
}

type Choice struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type ChoicesOut struct {
	People  []Choice `json:"people"`
	Modules []string `json:"modules"`
}

// choices offers what occurs in the log. The people are found by jumping
// through the index, so a long log costs nothing.
func (m *module) choices(c *core.Ctx, _ struct{}) (ChoicesOut, error) {
	out := ChoicesOut{People: []Choice{}, Modules: []string{}}
	r := newReader(c)
	people := `WITH RECURSIVE p(id) AS (
		SELECT min(person) FROM audit WHERE person > '' UNION ALL SELECT (SELECT min(person) FROM audit WHERE person > p.id) FROM p WHERE p.id IS NOT NULL)
		SELECT id, (SELECT person_name FROM audit WHERE person=p.id ORDER BY seq DESC LIMIT 1) FROM p WHERE id IS NOT NULL LIMIT 1000`
	args := []any{}
	if !r.whole { // only who did something in the projects that this person sees
		l, err := r.projects()
		if err != nil {
			return out, err
		}
		people = `SELECT person, max(person_name) FROM audit WHERE project <> '' AND project IN (` + marks(len(l)) + `) AND person > '' GROUP BY person LIMIT 1000`
		args = anys(l)
	}
	rows, err := c.K.DB().QueryContext(c, people, args...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var x Choice
		if err := rows.Scan(&x.ID, &x.Name); err != nil {
			return out, err
		}
		out.People = append(out.People, x)
	}
	for _, a := range c.K.Actions() {
		if mod, _, _ := strings.Cut(a.Feature, "-"); (a.Risk > core.View || a.Sensitive) && !slices.Contains(out.Modules, mod) {
			out.Modules = append(out.Modules, mod)
		}
	}
	slices.Sort(out.Modules)
	slices.SortFunc(out.People, func(a, b Choice) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return out, rows.Err()
}
