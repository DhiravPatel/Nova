package dbs

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/judge"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
)

const (
	textMax   = 1 << 20
	reasonMax = 1000
	passTime  = 10 * time.Minute
	// noTable is what a person types if a statement names no table.
	noTable = "run it"
)

func (m *Module) queryActions() {
	k := m.k
	core.Stream(k, core.Action{Name: "databases.query", Feature: "DBS-07"}, m.queryStream)
	core.Handle(k, core.Action{Name: "databases.step", Feature: "DBS-08", Permission: "databases.query", Risk: core.Change, Fresh: core.No, Timeout: 6 * time.Minute}, m.decide)
	core.Handle(k, core.Action{Name: "databases.window", Feature: "DBS-07", Risk: core.View}, m.windowState)
	core.Handle(k, core.Action{Name: "databases.window.close", Feature: "DBS-07", Quiet: true}, m.windowClose)
	core.Handle(k, core.Action{Name: "databases.allow", Feature: "DBS-08", Permission: "databases.query", Risk: core.Destroy, Secret: true}, m.allow)
	core.Handle(k, core.Action{Name: "databases.inputs", Feature: "DBS-07", Risk: core.View}, m.inputs)
}

type QueryIn struct {
	Connection string             `json:"connection"`
	Window     string             `json:"window"`
	Text       string             `json:"text"`
	Values     map[string]db.Cell `json:"values,omitempty"`
	Rows       int                `json:"rows,omitempty"`
	TimeoutMs  int64              `json:"timeoutMs,omitempty"`
	Pass       string             `json:"pass,omitempty"`
}

func (in QueryIn) Object() core.Object { return OneIn{in.Connection}.Object() }

// The messages of the stream; exactly one field is set.
type QueryMsg struct {
	Statement *StatementMsg `json:"statement,omitempty"`
	Expect    *ExpectMsg    `json:"expect,omitempty"`
	Columns   []db.Column   `json:"columns,omitempty"`
	Rows      [][]db.Cell   `json:"rows,omitempty"`
	Done      *DoneMsg      `json:"done,omitempty"`
	Open      *OpenView     `json:"open,omitempty"`
	Failed    *FailedMsg    `json:"failed,omitempty"`
}

type StatementMsg struct {
	Index int    `json:"index"`
	Count int    `json:"count"`
	Line  int    `json:"line"`
	Start int    `json:"start"`
	End   int    `json:"end"`
	Verb  string `json:"verb"`
	Reads bool   `json:"reads"`
}

type ExpectMsg struct {
	Rows int64 `json:"rows"`
}

type DoneMsg struct {
	db.Done
	// Copy brings the old rows back.
	Copy string `json:"copy,omitempty"`
}

type FailedMsg struct {
	Fault    *fault.Fault `json:"fault"`
	Line     int          `json:"line,omitempty"`
	Position int          `json:"position,omitempty"` // in the text, from 0; -1 unknown
}

// run is one text on its way through safe mode.
type run struct {
	m    *Module
	c    *core.Ctx
	x    *Connection
	w    *window
	in   QueryIn
	send func(QueryMsg) error
	// readOnly is for saved queries that run with the rights of their author.
	readOnly bool
	pass     bool
}

func (m *Module) queryStream(c *core.Ctx, in QueryIn, s *rpc.Stream) error {
	x, err := m.find(c, in.Connection)
	if err != nil {
		return err
	}
	return (&run{m: m, c: c, x: x, in: in, send: func(q QueryMsg) error { return s.Send(q) }}).do()
}

func (r *run) do() error {
	m, c, x, in := r.m, r.c, r.x, &r.in
	if len(in.Text) > textMax {
		return fault.Invalid("text", "This text is too long. For a whole file, use the import.")
	}
	if in.Rows == 0 {
		in.Rows = m.k.Settings.Int(setRows)
	}
	if in.Rows < 100 || in.Rows > db.RowsMax {
		return fault.Invalid("rows", "Choose a limit from 100 to 100,000 rows.")
	}
	if in.TimeoutMs == 0 {
		in.TimeoutMs = int64(m.k.Settings.Int(setTime)) * 1000
	}
	if in.TimeoutMs < 1000 || in.TimeoutMs > time.Hour.Milliseconds() {
		return fault.Invalid("timeoutMs", "Choose a time from 1 second to 1 hour.")
	}
	l, err := split(x, in.Text)
	if err != nil {
		return err
	}
	if len(l) == 0 {
		return fault.Invalid("text", "Write a query first.")
	}
	if len(l) > 1000 {
		return fault.Invalid("text", "These are more than 1,000 statements. For a whole file, use the import.")
	}
	if in.Pass != "" {
		if err := m.usePass(c, x, in.Pass, in.Text); err != nil {
			return err
		}
		r.pass = true
	}
	if r.w, err = m.window(c, x, in.Window, true); err != nil {
		return err
	}
	w := r.w
	if !w.turn.TryLock() {
		return fault.New(409, "DBS-RUNNING", "A query is still running in this window.", "Stop it, or open another window.")
	}
	defer w.turn.Unlock()
	w.touch(m.now(), true)
	defer func() { w.touch(m.now(), false) }()
	if o := w.step(m.now()); o != nil && !o.Manual {
		return fault.New(409, "DBS-OPEN", "A change in this window still waits for your decision.", "Keep it or take it back first.")
	}
	verbs := []string{}
	defer func() { c.Note("statements", verbs) }()
	for i, s := range l {
		verbs = append(verbs, s.Verb)
		if err := r.send(QueryMsg{Statement: &StatementMsg{Index: i, Count: len(l), Line: s.Line, Start: units(r.in.Text, s.Start), End: units(r.in.Text, s.End), Verb: s.Verb, Reads: s.Reads}}); err != nil {
			return err
		}
		e := &entry{person: c.Person.ID, connection: x.ID, kind: x.Kind, text: s.Text, verb: s.Verb, at: m.now()}
		wait, err := r.one(s, e)
		if err != nil {
			if c.Err() != nil {
				err = explain(&db.Failure{Class: db.FailStopped}, x)
			}
			m.remember(c, e, "failed", err)
			f := fault.From(m.helped(c, x, err))
			if serr := r.send(QueryMsg{Failed: &FailedMsg{Fault: f, Line: s.Line, Position: units(r.in.Text, place(s, err))}}); serr != nil {
				return serr
			}
			c.Note("failed", f.Code)
			return nil
		}
		if wait {
			return nil // it waits for a person; what follows is not run
		}
	}
	return nil
}

// split takes a text apart and explains where that is not possible.
func split(x *Connection, text string) ([]judge.Statement, error) {
	l, err := judge.Split(x.Kind, text)
	return l, unread(err)
}

func bind(x *Connection, text string, values map[string]db.Cell) (string, []db.Cell, error) {
	t, args, err := judge.Bind(x.Kind, text, values)
	return t, args, unread(err)
}

func unread(err error) error {
	var e *judge.Error
	if !errors.As(err, &e) {
		return err
	}
	return fault.New(422, "DBS-TEXT", "Line "+strconv.Itoa(e.Line)+": "+e.Msg, "Correct the text.").With("line", e.Line)
}

// place translates the position that a database names into one of the whole
// text, in bytes. Databases count characters, and they have seen the text with
// places instead of the named inputs.
func place(s judge.Statement, err error) int {
	var l *located
	if !errors.As(err, &l) || l.position <= 0 || l.sent == "" || s.Text == "" || l.sent[0] != s.Text[0] {
		return -1 // unknown, or it was the statement that counts
	}
	sent, n, i := l.sent, 0, 0
	for i < len(s.Text) && sent != "" {
		if n++; n == l.position {
			return s.Start + i
		}
		_, a := utf8.DecodeRuneInString(s.Text[i:])
		_, b := utf8.DecodeRuneInString(sent)
		if s.Text[i] == ':' && (sent[0] == '$' || sent[0] == '?') {
			a, b = inputEnd(s.Text[i:]), inputEnd(sent)
			n += utf8.RuneCountInString(sent[:b]) - 1
			if n >= l.position {
				return s.Start + i
			}
		}
		i, sent = i+a, sent[b:]
	}
	return s.Start + len(s.Text)
}

// units turns a place in bytes into one as browsers count, in UTF-16.
func units(text string, at int) int {
	if at < 0 {
		return at
	}
	n := 0
	for _, r := range text[:min(at, len(text))] {
		n += utf16.RuneLen(r)
	}
	return n
}

func inputEnd(s string) int {
	n := 1
	for n < len(s) && (s[n] == '_' || s[n] >= '0' && s[n] <= '9' || s[n] >= 'a' && s[n] <= 'z' || s[n] >= 'A' && s[n] <= 'Z') {
		n++
	}
	return n
}

// located carries the position of a failure beside the fault.
type located struct {
	error
	position int
	missing  *db.Failure
	sent     string // the text as the database got it, with places for values
}

func (l *located) Unwrap() error { return l.error }

// name is the word at which the database stopped: PostgreSQL does not say
// which column it misses.
func (l *located) name() string {
	t := []rune(l.sent)
	if l.position <= 0 || l.position > len(t) {
		return ""
	}
	t = t[l.position-1:]
	b, quoted := strings.Builder{}, false
	for _, c := range t {
		switch {
		case c == '"' || c == '`':
			quoted = !quoted
		case quoted || c == '_' || c == '$' || unicode.IsLetter(c) || unicode.IsDigit(c):
			b.WriteRune(c)
		case c == '.':
			b.Reset() // the part before it is the table
		default:
			return b.String()
		}
	}
	return b.String()
}

func (r *run) explain(err error, sent string) error {
	f := db.Failed(err)
	if f == nil {
		return explain(err, r.x)
	}
	return &located{explain(err, r.x), f.Position, f, sent}
}

// one runs a single statement. wait says that a change is open.
func (r *run) one(s judge.Statement, e *entry) (wait bool, err error) {
	x, w := r.x, r.w
	if err := forbidden(s); err != nil {
		return false, err
	}
	text, args, err := bind(x, s.Text, r.in.Values)
	if err != nil {
		return false, err
	}
	if s.Changes == judge.Step {
		return false, r.typedStep(s, e)
	}
	manual := w.step(r.m.now()) != nil
	if s.Reads {
		done, sent, err := r.read(s, manual)
		if err == nil {
			e.rows, e.took = done.Rows, done.TookMs
			r.m.remember(r.c, e, "done", nil)
			r.m.finished(r.c, x, s.Verb, done)
			return false, r.send(QueryMsg{Done: &DoneMsg{Done: done}})
		}
		if !db.Is(err, db.FailReadOnly) || x.Level == LevelRead || r.readOnly {
			return false, r.explain(err, sent)
		}
		// It looked like reading, but the database knows better: a function in
		// it changes something. From here on it is a change like every other.
		s.Reads, s.Changes, s.Reversible = false, judge.Unknown, x.Kind == db.Postgres || x.Kind == db.SQLite
	}
	return r.change(s, text, args, e, manual)
}

// read runs a statement in a step in which the database refuses changes.
func (r *run) read(s judge.Statement, manual bool) (d db.Done, text string, err error) {
	text, _ = s.Limit(r.in.Rows + 1) // one more tells whether there would have been more
	text, args, err := bind(r.x, text, r.in.Values)
	if err != nil {
		return d, "", err
	}
	q := db.Query{SQL: text, Args: args, Rows: r.in.Rows, TimeoutMs: r.in.TimeoutMs}
	if manual {
		d, err = r.w.s.Run(r.c, q, r.columns, r.rows)
		return d, text, err
	}
	if err := r.w.s.Begin(r.c, db.Begin{ReadOnly: true, HoldMs: holdTime.Milliseconds()}); err != nil {
		return d, "", err
	}
	d, err = r.w.s.Run(r.c, q, r.columns, r.rows)
	r.back()
	return d, text, err
}

func (r *run) columns(c []db.Column) error { return r.send(QueryMsg{Columns: c}) }
func (r *run) rows(l [][]db.Cell) error    { return r.send(QueryMsg{Rows: l}) }

// back ends a step without keeping anything, also when the browser has gone.
func (r *run) back() {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.c), 15*time.Second)
	defer cancel()
	if err := r.w.s.Rollback(ctx); err != nil {
		r.w.s.Close()
	}
}

// needed are the permissions that a change asks for.
func needed(s judge.Statement) []string {
	switch s.Changes {
	case judge.Rows:
		return []string{"databases.write"}
	case judge.Structure:
		return []string{"databases.structure"}
	case judge.Accounts:
		return []string{"databases.accounts"}
	case judge.Settings:
		return []string{"databases.settings"}
	case judge.Locks:
		return []string{"databases.write"}
	}
	return []string{"databases.write", "databases.structure"}
}

// change judges, counts, runs and lets a person decide (DBS-08).
func (r *run) change(s judge.Statement, text string, args []db.Cell, e *entry, manual bool) (wait bool, err error) {
	m, c, x, w := r.m, r.c, r.x, r.w
	if r.readOnly {
		return false, fault.New(409, "DBS-ONLY-READS", "This saved query runs with the rights of its author, so it may only read.", "Let it run with the rights of the viewer.")
	}
	if x.Level == LevelRead {
		m.refused(c, x, "only-reading")
		return false, readOnly(x)
	}
	if x.Stage {
		return false, fault.New(409, "DBS-ENDED", "This version of MySQL gets no more repairs, so NOVA only reads and copies it.", "Move to MySQL 8.4 to change data here.")
	}
	needs := needed(s)
	for _, p := range needs {
		if !c.MayAt(p, x.place()) {
			return false, fault.Forbidden(p)
		}
	}
	expected := int64(-1)
	count := x.Level == LevelCheck || s.NoCondition && x.RefuseAll
	if q, ok := s.Count(); ok && count {
		q, args, err := bind(x, q, r.in.Values)
		if err != nil {
			return false, err
		}
		if n, err := r.count(q, args, manual); err == nil {
			expected = n
		} else if c.Err() != nil {
			return false, err
		} else if !db.Is(err, db.FailTimeout, db.FailLock) {
			return false, r.explain(err, q) // the statement itself is wrong
		}
	}
	if err := r.judge(s, expected); err != nil {
		return false, err
	}
	if expected >= 0 {
		if err := r.send(QueryMsg{Expect: &ExpectMsg{expected}}); err != nil {
			return false, err
		}
	}
	check := x.Level == LevelCheck
	q := db.Query{SQL: text, Args: args, Rows: r.in.Rows, TimeoutMs: r.in.TimeoutMs}
	if !s.Reversible || !check || manual {
		// Free, or a change that this database makes final at once. For the
		// second a pass was needed, so a person has read what it means.
		d, err := w.s.Run(c, q, r.columns, r.rows)
		if err != nil {
			return false, r.explain(err, text)
		}
		e.rows, e.took = d.Affected, d.TookMs
		m.remember(c, e, "done", nil)
		if !manual {
			m.told(c, &openStep{Affected: d.Affected, Verb: s.Verb, Targets: names(s), entry: e})
		}
		return false, r.send(QueryMsg{Done: &DoneMsg{Done: d}})
	}
	if err := w.s.Begin(c, db.Begin{HoldMs: holdTime.Milliseconds()}); err != nil {
		return false, r.explain(err, "")
	}
	var keep *copyOf
	if expected != 0 {
		if keep, err = m.before(c, x, w.s, s, r.in.Values, expected); err != nil {
			r.back()
			return false, r.explain(err, "")
		}
	}
	d, err := w.s.Run(c, q, r.columns, r.rows)
	if err == nil && keep != nil {
		err = keep.after(c, w.s)
	}
	if err != nil {
		r.back()
		return false, r.explain(err, text)
	}
	e.rows, e.took = d.Affected, d.TookMs
	o := &openStep{Affected: d.Affected, Expected: expected, Verb: s.Verb, Targets: names(s), Until: m.now().Add(holdTime), copy: keep, needs: needs, entry: e}
	if s.Changes == judge.Rows && expected == d.Affected && d.Affected <= x.Ask {
		// Few rows and exactly the counted ones: nothing is left to ask.
		out, err := m.final(c, x, w, o)
		if err != nil {
			return false, err
		}
		return false, r.send(QueryMsg{Done: &DoneMsg{Done: d, Copy: out.Copy}})
	}
	w.setStep(o)
	if err := r.send(QueryMsg{Done: &DoneMsg{Done: d}}); err != nil {
		return true, err
	}
	return true, r.send(QueryMsg{Open: o.view()})
}

// count asks how many rows a change would meet, without changing anything.
func (r *run) count(q string, args []db.Cell, manual bool) (int64, error) {
	if !manual {
		if err := r.w.s.Begin(r.c, db.Begin{ReadOnly: true, HoldMs: holdTime.Milliseconds()}); err != nil {
			return 0, err
		}
		defer r.back()
	}
	d, err := r.w.s.All(r.c, db.Query{SQL: q, Args: args, Rows: 1, TimeoutMs: min(r.in.TimeoutMs, 30_000)})
	if err != nil {
		return 0, err
	}
	if len(d.Rows) != 1 || len(d.Rows[0]) != 1 {
		return 0, errors.New("dbs: a count without a number")
	}
	return strconv.ParseInt(d.Rows[0][0].Text, 10, 64)
}

// judge refuses what this connection always refuses. A pass, for which a
// person has typed the name and given a reason, lets one text through.
func (r *run) judge(s judge.Statement, expected int64) error {
	if r.pass {
		return nil
	}
	x := r.x
	name := noTable
	if n := names(s); len(n) > 0 {
		name = n[0]
	}
	var f *fault.Fault
	rule := ""
	switch {
	case s.NoCondition && x.RefuseAll:
		rule, f = "no-condition", fault.Spec("DBS-08-E1")
		what := map[string]string{"delete": "delete", "truncate": "delete"}[s.Verb]
		if what == "" {
			what = "change"
		}
		if f.Message = "This would " + what + " all rows of “" + name + "”."; expected >= 0 {
			f.Message = "This would " + what + " all " + thousands(expected) + " rows of “" + name + "”."
			f = f.With("rows", expected)
		}
	case s.Whole && x.RefuseDrop:
		rule = "removes"
		f = fault.New(409, "DBS-REFUSED", "This would remove “"+name+"” with everything in it.", "If you really mean it, type its name and give a reason.")
	case !s.Reversible && x.Level == LevelCheck:
		rule = "final"
		f = fault.New(409, "DBS-FINAL", "This database makes such a change final at once, so it cannot be tried and taken back.", "Make a backup first. Then type the name and give a reason.")
	default:
		return nil
	}
	r.m.refused(r.c, x, rule)
	return f.With("rule", rule).With("allow", true).With("name", name)
}

func names(s judge.Statement) []string {
	out := []string{}
	for _, n := range s.Targets {
		t := n.Name
		if n.Schema != "" {
			t = n.Schema + "." + t
		}
		if !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}

func thousands(n int64) string {
	s := strconv.FormatInt(n, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// forbidden are statements that no pass lets through.
func forbidden(s judge.Statement) error {
	switch s.Forbidden {
	case "":
		return nil
	case judge.CopyStream:
		return fault.New(422, "DBS-COPY", "COPY with data in the text does not work here.", "Use the import or the export of the table.")
	case judge.Protection:
		return fault.New(403, "DBS-PROTECTION", "This statement would switch off what protects this database, so it is not run.", "Safety levels are set in the settings of the connection.")
	}
	if s.Forbidden == judge.VersionComment {
		return fault.New(422, "DBS-COMMENT", "A comment in this statement is run by some versions of the database and not by others, so nobody can say what it does.", "Remove the signs /*! and */ around it.")
	}
	return fault.New(403, "DBS-FILES", "This statement reads or writes files of the server, so it is not run.", "Use the import or the export. They have the rights of your own account.")
}

// typedStep carries out BEGIN, COMMIT and ROLLBACK as a person typed them. On
// connections with checks NOVA opens the steps itself, because a typed COMMIT
// would make a change final that nobody has looked at.
func (r *run) typedStep(s judge.Statement, e *entry) error {
	if r.x.Level == LevelCheck {
		return fault.New(409, "DBS-STEPS", "On this connection NOVA opens a step for every change itself.", "Leave out BEGIN and COMMIT. You decide at the end whether the change is kept.")
	}
	m, w := r.m, r.w
	var err error
	switch s.Verb {
	case "begin":
		if w.step(m.now()) != nil {
			return fault.New(409, "DBS-STEP-OPEN", "A step is already open in this window.", "End it with COMMIT or ROLLBACK.")
		}
		if err = w.s.Begin(r.c, db.Begin{HoldMs: holdTime.Milliseconds(), ReadOnly: r.x.Level == LevelRead}); err == nil {
			w.setStep(&openStep{Expected: -1, Verb: "begin", Targets: []string{}, Until: m.now().Add(holdTime), Manual: true, entry: e})
		}
	case "commit", "rollback":
		if w.step(m.now()) == nil {
			return expired()
		}
		w.setStep(nil)
		if s.Verb == "commit" {
			err = w.s.Commit(r.c)
		} else {
			err = w.s.Rollback(r.c)
		}
	default:
		_, err = w.s.Run(r.c, db.Query{SQL: s.Text, TimeoutMs: r.in.TimeoutMs}, nil, nil)
	}
	if err != nil {
		return r.explain(err, "")
	}
	m.remember(r.c, e, "done", nil)
	return r.send(QueryMsg{Done: &DoneMsg{}})
}

// ---- passes ----------------------------------------------------------------

type AllowIn struct {
	Connection string `json:"connection"`
	Text       string `json:"text"`
	Name       string `json:"name"` // the table, typed by a person
	Reason     string `json:"reason"`
}

func (in AllowIn) Object() core.Object {
	return core.Object{Kind: "database", ID: in.Connection, Name: in.Name}
}

type AllowOut struct {
	Pass string `json:"pass"`
}

// allow gives a pass for one text. The kernel has asked for the name and for a
// fresh identity check before.
func (m *Module) allow(c *core.Ctx, in AllowIn) (AllowOut, error) {
	x, err := m.find(c, in.Connection)
	if err != nil {
		return AllowOut{}, err
	}
	if len(in.Text) > textMax {
		return AllowOut{}, fault.Invalid("text", "This text is too long.")
	}
	if n := len([]rune(strings.TrimSpace(in.Reason))); n < 3 || n > reasonMax {
		return AllowOut{}, fault.Invalid("reason", "Say in a few words why this has to be.")
	}
	l, err := split(x, in.Text)
	if err != nil {
		return AllowOut{}, err
	}
	// The typed name has to be one that the text really touches.
	ok, rules := false, []string{}
	for _, s := range l {
		for _, p := range needed(s) {
			if !s.Reads && !c.MayAt(p, x.place()) {
				return AllowOut{}, fault.Forbidden(p)
			}
		}
		if s.NoCondition || s.Whole || !s.Reversible && !s.Reads {
			rules = append(rules, s.Verb)
			n := names(s)
			ok = ok || len(n) == 0 && in.Name == noTable || slices.Contains(n, in.Name)
		}
	}
	if len(rules) > 1 {
		return AllowOut{}, fault.Invalid("text", "Several statements in this text are dangerous. Run them one by one, so that each is confirmed by its own name.")
	}
	if len(rules) == 0 || !ok {
		return AllowOut{}, fault.Invalid("name", "Type the name of the table that this statement is about.")
	}
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return AllowOut{}, err
	}
	pass := core.NewID() + hexOf(b)
	c.Note("statements", rules)
	c.Note("reason", in.Reason)
	c.Note("connection", x.Name)
	mark := markOf(in.Text)
	_, err = m.k.Records.Exec(c, `INSERT INTO dbs_passes VALUES (?,?,?,?,?,?)`, digest(pass), c.Person.ID, x.ID, mark[:], in.Reason, core.FormatTime(m.now().Add(passTime)))
	return AllowOut{pass}, err
}

func markOf(text string) [32]byte { return sha256.Sum256([]byte(text)) }
func digest(s string) string      { h := sha256.Sum256([]byte(s)); return hexOf(h[:]) }

func hexOf(b []byte) string {
	const d = "0123456789abcdef"
	out := make([]byte, 0, 2*len(b))
	for _, x := range b {
		out = append(out, d[x>>4], d[x&15])
	}
	return string(out)
}

// usePass takes a pass for exactly this text. It works once.
func (m *Module) usePass(c *core.Ctx, x *Connection, pass, text string) error {
	bad := fault.New(403, "DBS-PASS", "This permission has ended or belongs to another text.", "Run the statement again and confirm it anew.")
	return m.k.Tx(c, func(tx *sql.Tx) error {
		var mark []byte
		var reason, until string
		err := tx.QueryRow(`DELETE FROM dbs_passes WHERE pass=? AND person=? AND connection=? RETURNING mark, reason, until`, digest(pass), c.Person.ID, x.ID).Scan(&mark, &reason, &until)
		if errors.Is(err, sql.ErrNoRows) {
			return bad
		}
		if err != nil {
			return err
		}
		want := markOf(text)
		if subtle.ConstantTimeCompare(mark, want[:]) != 1 || until < core.FormatTime(m.now()) {
			return bad
		}
		c.Note("allowed", true)
		c.Note("reason", reason)
		return nil
	})
}

// ---- what a text asks for --------------------------------------------------

type InputsIn struct {
	Connection string `json:"connection"`
	Text       string `json:"text"`
}

func (in InputsIn) Object() core.Object { return OneIn{in.Connection}.Object() }

type Judged struct {
	Line        int      `json:"line"`
	Start       int      `json:"start"`
	End         int      `json:"end"`
	Verb        string   `json:"verb"`
	Reads       bool     `json:"reads"`
	Targets     []string `json:"targets"`
	NoCondition bool     `json:"noCondition"`
	Reversible  bool     `json:"reversible"`
}

type InputsOut struct {
	Inputs     []string `json:"inputs"`
	Statements []Judged `json:"statements"`
}

func (m *Module) inputs(c *core.Ctx, in InputsIn) (InputsOut, error) {
	out := InputsOut{Inputs: []string{}, Statements: []Judged{}}
	x, err := m.find(c, in.Connection)
	if err != nil {
		return out, err
	}
	if len(in.Text) > textMax {
		return out, fault.Invalid("text", "This text is too long.")
	}
	l, err := split(x, in.Text)
	if err != nil {
		return out, err
	}
	for _, s := range l {
		out.Statements = append(out.Statements, Judged{s.Line, s.Start, s.End, s.Verb, s.Reads, names(s), s.NoCondition, s.Reversible})
	}
	i, err := judge.Inputs(x.Kind, in.Text)
	out.Inputs = append(out.Inputs, i...)
	return out, err
}
