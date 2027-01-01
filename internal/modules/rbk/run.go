package rbk

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/aut"
	"github.com/nova-desktop/nova/internal/modules/rbk/form"
	"github.com/nova-desktop/nova/internal/modules/scr"
	"github.com/nova-desktop/nova/internal/modules/trm"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/trm/past"
)

// Places where a snippet runs.
const (
	Current    = "current"
	New        = "new"
	Background = "background"
)

// States of a run.
const (
	Running = "running"
	Good    = "good"
	Failed  = "failed"
	Stopped = "stopped"
	Unknown = "unknown" // it may have ended well
)

// secretStore is the part of "scr" that is used here.
type secretStore interface {
	Keep(ctx context.Context, person, id, name, note, value string) (string, error)
	Kept(ctx context.Context, id string) (string, error)
	Drop(ctx context.Context, id string) error
}

var _ secretStore = (*scr.Module)(nil)

// Store can be replaced in tests by providing "rbk.store".
func (m *Module) store() (secretStore, bool) {
	if s, ok := core.Use[secretStore](m.k, "rbk.store"); ok {
		return s, true
	}
	s, ok := core.Use[*scr.Module](m.k, "scr")
	return s, ok
}

func (m *Module) keep(c *core.Ctx, id, name string, found []form.Found) (map[string]string, error) {
	out := map[string]string{}
	if len(found) == 0 {
		return out, nil
	}
	s, ok := m.store()
	if !ok {
		return nil, fault.Unavailable("Secrets")
	}
	for _, f := range found {
		n := "SNIPPET_" + strings.ToUpper(id[max(0, len(id)-8):]) + "_" + strings.ToUpper(f.Name)
		x, err := s.Keep(c, c.Person.ID, "", n, "Snippet “"+name+"”", f.Value)
		if err != nil {
			m.drop(c, out)
			return nil, err
		}
		out[f.Name] = x
	}
	return out, nil
}

func (m *Module) drop(ctx context.Context, kept map[string]string) {
	if s, ok := m.store(); ok {
		for _, id := range kept {
			if err := s.Drop(context.WithoutCancel(ctx), id); err != nil {
				m.k.Log.Error("secret of a snippet was not removed", "err", err)
			}
		}
	}
}

// uses decides who can run a snippet with the secret that its owner has
// stored. In a shell of their own a person could look at it, so somebody else
// needs the right to secrets. Whoever has no shell gets only what was
// released, in which nothing but the blanks can change.
func (s *Snippet) uses(c *core.Ctx) bool {
	return s.Mine || c.MayAt("secrets.use", core.Object{Kind: "secret", Project: s.Project}) || s.Released && !c.Can(shell)
}

type FillIn struct {
	ID     string            `json:"id"`
	Values map[string]string `json:"values"`
}

func (in FillIn) Object() core.Object { return core.Object{Kind: "snippet", ID: in.ID} }

type FillOut struct {
	Snippet *Snippet `json:"snippet"`
	// Values are what the person used last, or what the snippet says.
	Values map[string]string `json:"values"`
	// Filled is missing as long as a value is.
	Filled *form.Filled `json:"filled,omitempty"`
	// Error tells what does not fit, with the field.
	Error *fault.Fault `json:"error,omitempty"`
	// Notice is RBK-02-E1: a value contains a quote.
	Notice *fault.Fault `json:"notice,omitempty"`
	// Mark stands for the line that was shown. Only that line can be run.
	Mark string `json:"mark,omitempty"`
	// Secrets are the blanks that the person has to fill in themself.
	Secrets    []string `json:"secrets"`
	Places     []string `json:"places"`
	Place      string   `json:"place"` // used last
	Production bool     `json:"production"`
}

func (m *Module) production() bool {
	if look, ok := core.Use[func() core.Data](m.k, "server.look"); ok {
		d := look()
		return d["production"] == true || d["label"] == "production"
	}
	return false
}

func (s *Snippet) places(c *core.Ctx) []string {
	out := []string{}
	hidden := slices.ContainsFunc(s.Blanks, func(b form.Blank) bool { return b.Kind == form.Secret })
	if c.Can(shell) {
		if !hidden { // a secret has to reach the shell when it starts
			out = append(out, Current)
		}
		return append(out, New, Background)
	}
	if s.Released {
		out = append(out, Background)
	}
	return out
}

// fill prepares the form (without values) and shows the finished line (with
// them). Values of secrets are not needed for it and not asked for.
func (m *Module) fill(c *core.Ctx, in FillIn) (FillOut, error) {
	s, err := m.one(c, in.ID)
	if err != nil {
		return FillOut{}, err
	}
	out := FillOut{Snippet: s, Values: map[string]string{}, Secrets: []string{}, Places: s.places(c), Production: m.production()}
	var last, place string
	if err := m.k.DB().QueryRowContext(c, `SELECT given, place FROM rbk_last WHERE person=? AND snippet=?`, c.Person.ID, s.ID).Scan(&last, &place); err != nil && err != sql.ErrNoRows {
		return out, err
	}
	before := map[string]string{}
	_ = json.Unmarshal([]byte(last), &before)
	if slices.Contains(out.Places, place) {
		out.Place = place
	} else if len(out.Places) > 0 {
		out.Place = out.Places[0]
	}
	for _, b := range s.Blanks {
		if b.Kind == form.Secret {
			if !slices.Contains(s.Kept, b.Name) || !s.uses(c) {
				out.Secrets = append(out.Secrets, b.Name)
			}
			continue
		}
		v := before[b.Name]
		if v == "" || b.Kind == form.Choice && !slices.Contains(b.Options, v) {
			v = b.Default
		}
		if x, ok := in.Values[b.Name]; ok {
			v = x
		}
		out.Values[b.Name] = v
	}
	if in.Values == nil && slices.ContainsFunc(s.Blanks, func(b form.Blank) bool { return b.Kind != form.Secret && out.Values[b.Name] == "" }) {
		return out, nil // nothing is wrong yet
	}
	f, err := m.finish(c, s, out.Values, nil)
	if err != nil {
		if x := fault.From(err); x.Status < 500 {
			out.Error = x
			return out, nil
		}
		return out, err
	}
	out.Filled, out.Mark = &f, s.mark(f)
	if len(f.Quotes) > 0 {
		out.Notice = fault.Spec("RBK-02-E1")
	}
	return out, nil
}

// mark binds what runs to what was shown.
func (s *Snippet) mark(f form.Filled) string {
	raw, _ := json.Marshal([]any{s.ID, s.Version, f.Line, s.Risk})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:16])
}

// finish inserts the values. secrets may be missing where only the line
// counts.
func (m *Module) finish(c *core.Ctx, s *Snippet, values, secrets map[string]string) (form.Filled, error) {
	all := maps.Clone(values)
	if all == nil {
		all = map[string]string{}
	}
	for _, b := range s.Blanks {
		switch b.Kind {
		case form.Secret:
			if all[b.Name] = "x"; secrets != nil {
				all[b.Name] = secrets[b.Name]
			}
		case form.Project:
			if all[b.Name] != "" {
				f, err := m.folder(c, all[b.Name])
				if err != nil {
					return form.Filled{}, fault.Invalid("values."+b.Name, "Choose one of your projects.")
				}
				all[b.Name] = f
			}
		}
	}
	return form.Fill(s.Command, s.Blanks, all)
}

// folder of a project that the person may see.
func (m *Module) folder(c *core.Ctx, project string) (string, error) {
	w, ok := core.Use[interface{ Folder(string) string }](m.k, "prj.where")
	if !ok || !(c.MayAt(run, inProject(project)) || c.MayAt("projects.read", inProject(project))) {
		return "", fault.NotFound()
	}
	if f := w.Folder(project); f != "" {
		return f, nil
	}
	return "", fault.NotFound()
}

type RunIn struct {
	ID     string            `json:"id"`
	Values map[string]string `json:"values"`
	// Secrets are typed for this one run and never kept.
	Secrets map[string]string `json:"secrets,omitempty"`
	Mark    string            `json:"mark"`
	Place   string            `json:"place"`
	Shell   string            `json:"shell,omitempty"` // the current one
	// Folder and Project of a new shell or of the background.
	Folder  string `json:"folder,omitempty"`
	Project string `json:"project,omitempty"`
	Cols    int    `json:"cols,omitempty"`
	Rows    int    `json:"rows,omitempty"`
}

func (in RunIn) Object() core.Object { return core.Object{Kind: "snippet", ID: in.ID} }

type RunOut struct {
	Run   string        `json:"run"`
	Shell string        `json:"shell,omitempty"`
	Job   *core.JobInfo `json:"job,omitempty"`
	// Result: false means that this shell cannot tell how the line ends.
	Result bool `json:"result"`
}

func (m *Module) run(c *core.Ctx, in RunIn) (RunOut, error) {
	none := RunOut{}
	s, err := m.one(c, in.ID)
	if err != nil {
		return none, err
	}
	c.Note("place", in.Place)
	c.Note("version", s.Version)
	if s.Elsewhere {
		return none, fault.New(409, "RBK-SYSTEM", "This snippet was written for another system.", "Save a copy for this one, after you have looked whether it fits.")
	}
	if !slices.Contains([]string{Current, New, Background}, in.Place) {
		return none, fault.Invalid("place", "Choose the current terminal, a new one or the background.")
	}
	places := s.places(c)
	if len(places) == 0 {
		return none, fault.New(403, "RBK-NOT-RELEASED", "This snippet needs a terminal, and you may not use one.", "Ask an administrator to release it as a button.")
	}
	if !slices.Contains(places, in.Place) {
		if in.Place == Current && c.Can(shell) {
			return none, fault.New(409, "RBK-SECRET-PLACE", "A secret cannot be given to a shell that is open already.", "Run it in a new terminal or in the background.")
		}
		return none, fault.New(403, "RBK-PLACE", "Without a terminal, a snippet runs in the background only.", "Choose the background.")
	}
	given := map[string]string{}
	var kept secretStore
	for _, b := range s.Blanks {
		if b.Kind != form.Secret {
			continue
		}
		given[b.Name] = in.Secrets[b.Name]
		if given[b.Name] != "" || !slices.Contains(s.Kept, b.Name) || !s.uses(c) {
			continue
		}
		if kept == nil {
			var ok bool
			if kept, ok = m.store(); !ok {
				return none, fault.Unavailable("Secrets")
			}
		}
		var id string
		if err := m.k.DB().QueryRowContext(c, `SELECT secret FROM rbk_secrets WHERE snippet=? AND blank=?`, s.ID, b.Name).Scan(&id); err != nil {
			return none, err
		}
		if given[b.Name], err = kept.Kept(c, id); err != nil {
			return none, err
		}
	}
	f, err := m.finish(c, s, in.Values, given)
	if err != nil {
		return none, err
	}
	if in.Mark != s.mark(f) {
		return none, fault.New(409, "RBK-LOOK", "This is not the line that you were shown.", "Look at the finished line again before it runs.")
	}
	id := core.NewID()
	project := in.Project
	if project == "" {
		project = s.Project
	}
	if project != "" && !c.MayAt(run, inProject(project)) {
		return none, fault.NotFound()
	}
	r := Run{ID: id, Snippet: s.ID, Name: s.Name, Place: in.Place, At: core.Now(), State: Running}
	out := RunOut{Run: id, Result: true}
	switch in.Place {
	case Background:
		if err := m.note(c, s, in, r, project, ""); err != nil {
			return none, err
		}
		j, err := m.behind(c, s, f, in.Folder, project, id)
		if err != nil {
			m.close(c, c.Person.ID, id, Failed, 0, 0)
			return none, err
		}
		out.Job = &j
		c.Note("job", j.ID)
	default:
		t, ok := core.Use[*trm.Module](m.k, "trm")
		if !ok {
			return none, fault.Unavailable("Terminal")
		}
		if err := m.note(c, s, in, r, project, ""); err != nil {
			return none, err
		}
		if in.Place == Current {
			i, e := t.Type(c, in.Shell, f.Line, id)
			out.Shell, out.Result, err = i.ID, i.Marks, e
		} else {
			i, e := t.Run(c, clip(s.Name, 60), in.Folder, project, f.Line, id, f.Env, in.Cols, in.Rows)
			out.Shell, err = i.ID, e
		}
		if err != nil {
			m.close(c, c.Person.ID, id, Failed, 0, 0)
			return none, err
		}
		if !out.Result {
			m.close(c, c.Person.ID, id, Unknown, 0, 0)
		}
		c.Note("shell", out.Shell)
	}
	return out, nil
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// behind runs the line without a terminal, as a job.
func (m *Module) behind(c *core.Ctx, s *Snippet, f form.Filled, folder, project, id string) (core.JobInfo, error) {
	a, ok := core.Use[*aut.Module](m.k, "aut")
	if !ok {
		return core.JobInfo{}, fault.Unavailable("Automation")
	}
	o := aut.Order{ID: id, Secrets: f.Env, Released: s.Released}
	o.Name, o.Project = clip(s.Name, 80), project
	o.What = aut.What{Kind: aut.Command, Command: f.Line, Dir: folder}
	o.Limits = aut.Limits{Seconds: 24 * 3600, Overlap: "wait", Priority: "normal", KeepDays: 2, KeepMB: 50}
	person := c.Person.ID
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "snippets.run", Title: "“" + s.Name + "”", Object: s.object(), CanStop: true, StopEffect: "The command is ended. What it has done stays."},
		func(j *core.Job) (any, error) {
			j.Step("Running the command")
			n := 0
			o.Lines = func(l []unit.Line) {
				for _, x := range l {
					if n++; n < 2000 {
						j.Logf("%s", x.T)
					} else if n == 2000 {
						j.Logf("…")
					}
				}
			}
			from := time.Now()
			w, err := a.RunAs(j.Ctx, o)
			state := Good
			switch {
			case err != nil && j.Err() != nil:
				state = Stopped
			case err != nil && w.Started == "":
				state = Unknown
			case err != nil:
				state = Failed
			}
			m.close(j.Ctx, person, id, state, w.Code, time.Since(from).Milliseconds())
			return map[string]any{"run": id, "code": w.Code, "state": state}, err
		})
}

// Run is one use of a snippet. The finished line is not kept, because it can
// contain what belongs to nobody else.
type Run struct {
	ID      string `json:"id"`
	Snippet string `json:"snippet"`
	Name    string `json:"name"`
	Place   string `json:"place"`
	At      string `json:"at"`
	State   string `json:"state"`
	Code    int    `json:"code"`
	Ms      int64  `json:"ms"`
}

func (m *Module) note(c *core.Ctx, s *Snippet, in RunIn, r Run, project, whither string) error {
	values := map[string]string{}
	for _, b := range s.Blanks {
		if v := in.Values[b.Name]; b.Kind != form.Secret && v != "" && !past.Secret(v) && !past.Secret(b.Name+"="+v) {
			values[b.Name] = v
		}
	}
	raw, _ := json.Marshal(values)
	return m.k.Tx(c, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO rbk_last VALUES (?,?,?,?,?) ON CONFLICT (person,snippet) DO UPDATE SET given=excluded.given, place=excluded.place, at=excluded.at`,
			c.Person.ID, s.ID, string(raw), in.Place, r.At); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO rbk_runs (id,snippet,name,person,project,place,whither,at,state) VALUES (?,?,?,?,?,?,?,?,?)`,
			r.ID, s.ID, s.Name, c.Person.ID, project, in.Place, whither, r.At, Running)
		return err
	})
}

// ended hears from the terminal how a line ended.
func (m *Module) ended(ctx context.Context, r trm.Result) {
	state := Good
	switch {
	case r.Lost:
		state = Unknown
	case r.Code != 0:
		state = Failed
	}
	m.close(ctx, r.Person, r.Tag, state, r.Code, r.Ms)
}

// close writes the result once and tells about it.
func (m *Module) close(ctx context.Context, person, id, state string, code int, ms int64) {
	ctx = context.WithoutCancel(ctx)
	res, err := m.k.Records.Exec(ctx, `UPDATE rbk_runs SET state=?, code=?, ms=? WHERE id=? AND person=? AND state=?`, state, code, ms, id, person, Running)
	if err != nil {
		m.k.Log.Error("result of a snippet was not recorded", "err", err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return
	}
	o := core.Object{Kind: "snippet"}
	var place string
	if err := m.k.DB().QueryRowContext(ctx, `SELECT snippet,name,project,place FROM rbk_runs WHERE id=?`, id).Scan(&o.ID, &o.Name, &o.Project, &place); err != nil {
		m.k.Log.Error("result of a snippet", "err", err)
		return
	}
	d := core.Data{"run": id, "place": place, "result": state, "code": code, "ms": ms, "person": person}
	if err := m.k.Audit.System(ctx, "snippets.ended", "RBK-02", o, d); err != nil {
		m.k.Log.Error("result of a snippet is not in the audit log", "err", err)
	}
	m.k.EmitTo(person, "snippet.run", o, d)
	m.tell()
}

type RunsIn struct {
	ID string `json:"id,omitempty"`
}

// runs are those of the asking person.
func (m *Module) runs(c *core.Ctx, in RunsIn) ([]Run, error) {
	rows, err := m.k.DB().QueryContext(c, `SELECT id,snippet,name,place,at,state,code,ms FROM rbk_runs WHERE person=? AND (?='' OR snippet=?) ORDER BY at DESC, id DESC LIMIT 50`, c.Person.ID, in.ID, in.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		var r Run
		if err := rows.Scan(&r.ID, &r.Snippet, &r.Name, &r.Place, &r.At, &r.State, &r.Code, &r.Ms); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ---- for other modules -----------------------------------------------------

// line is a snippet with the values that it has from the start, for uses where
// nobody is asked.
func (m *Module) line(c *core.Ctx, id string) (*Snippet, string, error) {
	s, err := m.one(c, id)
	if err != nil {
		return nil, "", err
	}
	if s.Elsewhere {
		return nil, "", fault.New(409, "RBK-SYSTEM", "This snippet was written for another system.", "Choose another one.")
	}
	values := map[string]string{}
	for _, b := range s.Blanks {
		if b.Default == "" {
			return nil, "", fault.New(409, "RBK-BLANK", "“"+s.Name+"” asks for “"+b.Name+"”, and nobody will be there to answer.", "Give this blank a value from the start, or choose another snippet.")
		}
		values[b.Name] = b.Default
	}
	f, err := m.finish(c, s, values, nil)
	return s, f.Line, err
}

type starts struct{ m *Module }

// StartLine is for profiles of the terminal (TRM-13).
func (x starts) StartLine(c *core.Ctx, snippet string) (string, error) {
	_, l, err := x.m.line(c, snippet)
	return l, err
}

type source struct{ m *Module }

// List offers the snippets that can run without a question (AUT-01).
func (x source) List(c *core.Ctx, project string) ([]aut.Offer, error) {
	l, err := x.m.read(c, `WHERE s.removed_at='' AND (s.project='' OR s.project=?) ORDER BY s.name COLLATE NOCASE`, project)
	out := []aut.Offer{}
	for i := range l {
		if o, err := x.Get(c, l[i].ID); err == nil {
			out = append(out, o)
		}
	}
	return out, err
}

func (x source) Get(c *core.Ctx, id string) (aut.Offer, error) {
	s, line, err := x.m.line(c, id)
	if err != nil {
		return aut.Offer{}, err
	}
	return aut.Offer{ID: s.ID, Name: s.Name, Command: line, Project: s.Project}, nil
}
