package prj

import (
	"context"
	"database/sql"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/run/follow"
	"github.com/nova-desktop/nova/internal/modules/scr"
	"github.com/nova-desktop/nova/internal/redact"
	"github.com/nova-desktop/nova/internal/worker/prj"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	files "github.com/nova-desktop/nova/internal/worker/scr"
)

// Variables of a project (PRJ-06). Values that are not secret lie here, secret
// ones in the module SCR; people see both in one table. A program receives,
// each one before the other: what stands in the file .env of the project, the
// values of NOVA, and what NOVA itself decides, such as the port.

const (
	variablesMax = 500
	earlierMax   = 5 // values that are kept for each name
)

type Row struct {
	Name string `json:"name"`
	// From: nova, secret, file, or "" without a value.
	From   string `json:"from,omitempty"`
	Value  string `json:"value,omitempty"`  // never of a secret and never from a file
	Secret string `json:"secret,omitempty"` // identity in SCR
	Off    bool   `json:"off,omitempty"`    // the secret is switched off
	Needed bool   `json:"needed"`           // cannot start without it
	Asked  bool   `json:"asked"`            // the project asks for it
	File   string `json:"file,omitempty"`
	Line   int    `json:"line,omitempty"`
	Hint   string `json:"hint,omitempty"` // address: has no protocol part
	// Private names usually hold a secret; the interface suggests to store it as one.
	Private bool `json:"private,omitempty"`
}

type EnvironmentIn struct {
	Project string `json:"project"`
	Env     string `json:"env,omitempty"`
}

func (in EnvironmentIn) Object() core.Object { return ProjectIn{in.Project}.Object() }

type EnvironmentOut struct {
	Env  string `json:"env"`
	Rows []Row  `json:"rows"`
	// Stale are the running parts that still use earlier values.
	Stale []string `json:"stale"`
	// Counts of values in the other environments.
	Counts map[string]int `json:"counts"`
}

func envOf(s string) (string, error) {
	switch s {
	case "":
		return scr.Development, nil
	case scr.Development, scr.Test, scr.Production:
		return s, nil
	}
	return "", fault.Invalid("env", "Choose development, test or production.")
}

// plain returns the values that are not secret.
func (m *Module) plain(ctx context.Context, project, env string) (map[string]string, string, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT name, value, gone, at FROM prj_variables v WHERE project=?1 AND env=?2 AND n=(SELECT max(n) FROM prj_variables w WHERE w.project=v.project AND w.env=v.env AND w.name=v.name)`, project, env)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	out, last := map[string]string{}, ""
	for rows.Next() {
		var n, v, at string
		var gone bool
		if err := rows.Scan(&n, &v, &gone, &at); err != nil {
			return nil, "", err
		}
		last = max(last, at)
		if !gone {
			out[n] = v
		}
	}
	return out, last, rows.Err()
}

// put stores values; nil removes one. Earlier values are kept for a while.
func (m *Module) put(ctx context.Context, person, project, env string, values map[string]*string) error {
	return m.k.Tx(ctx, func(tx *sql.Tx) error {
		for _, n := range slices.Sorted(maps.Keys(values)) {
			v, gone := "", values[n] == nil
			if !gone {
				v = *values[n]
			}
			if _, err := tx.Exec(`INSERT INTO prj_variables SELECT ?1,?2,?3,coalesce(max(n),0)+1,?4,?5,?6,?7 FROM prj_variables WHERE project=?1 AND env=?2 AND name=?3`, project, env, n, v, gone, core.Now(), person); err != nil {
				return err
			}
			if _, err := tx.Exec(`DELETE FROM prj_variables WHERE project=?1 AND env=?2 AND name=?3 AND n<=(SELECT max(n)-?4 FROM prj_variables WHERE project=?1 AND env=?2 AND name=?3)`, project, env, n, earlierMax); err != nil {
				return err
			}
		}
		var n int
		if err := tx.QueryRow(`SELECT count(DISTINCT name) FROM prj_variables WHERE project=? AND env=?`, project, env).Scan(&n); err != nil {
			return err
		}
		if n > variablesMax {
			return fault.New(409, "PRJ-VARIABLES", "A project can have up to 500 variables.", "Remove those that nothing asks for.")
		}
		return nil
	})
}

var reference = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// resolve replaces ${NAME} in values that are not secret. hide are results
// that contain a secret. A circle is refused, because no program could make
// anything of it.
func resolve(plain, secret map[string]string) (out map[string]string, hide []string, err error) {
	out = map[string]string{}
	var walk func(n string, way []string) (string, bool, error)
	walk = func(n string, way []string) (string, bool, error) {
		if slices.Contains(way, n) {
			f := fault.New(422, "PRJ-VARIABLE-LOOP", "“"+strings.Join(append(way, n), "” → “")+"” refer to each other.", "Give one of them a value of its own.")
			return "", false, f.With("names", way)
		}
		covered := false
		var err error
		v := reference.ReplaceAllStringFunc(plain[n], func(s string) string {
			x := s[2 : len(s)-1]
			if v, ok := secret[x]; ok {
				covered = true
				return v
			}
			if _, ok := plain[x]; !ok || err != nil {
				return s
			}
			v, c, e := walk(x, append(slices.Clone(way), n))
			covered, err = covered || c, e
			return v
		})
		return v, covered, err
	}
	for n := range plain {
		v, covered, err := walk(n, nil)
		if err != nil {
			return nil, nil, err
		}
		if len(v) > 256<<10 {
			return nil, nil, fault.New(422, "PRJ-VARIABLE-LONG", "“"+n+"” becomes too long.", "Refer to fewer other variables.")
		}
		if out[n] = v; covered {
			hide = append(hide, v)
		}
	}
	return out, hide, nil
}

// hand collects what a program of the project receives at its start.
func (m *Module) hand(ctx context.Context, project, env, program string) (*unit.Hand, error) {
	plain, _, err := m.plain(ctx, project, env)
	if err != nil {
		return nil, err
	}
	var h *unit.Hand
	if s, ok := core.Use[*scr.Module](m.k, "scr"); ok {
		if h, err = s.Hand(ctx, project, env, program); err != nil {
			return nil, err
		}
	}
	if h == nil {
		if len(plain) == 0 {
			return nil, nil
		}
		h = &unit.Hand{Env: map[string]string{}}
	}
	values, hide, err := resolve(plain, h.Env)
	if err != nil {
		return nil, err
	}
	for n, v := range values {
		if _, taken := h.Env[n]; !taken {
			h.Env[n] = v
		}
	}
	h.Hide = append(h.Hide, hide...)
	return h, nil
}

func hint(name, value string) string {
	u := strings.ToUpper(name)
	if value == "" || strings.Contains(value, "://") || strings.HasPrefix(value, "/") || strings.Contains(value, "${") {
		return ""
	}
	if strings.HasSuffix(u, "_URL") || strings.HasSuffix(u, "_URI") || u == "URL" {
		if p, err := url.Parse("https://" + value); err == nil && p.Host != "" {
			return "address"
		}
	}
	return ""
}

func (m *Module) environment(c *core.Ctx, in EnvironmentIn) (EnvironmentOut, error) {
	out := EnvironmentOut{Rows: []Row{}, Stale: []string{}, Counts: map[string]int{}}
	env, err := envOf(in.Env)
	if err != nil {
		return out, err
	}
	p, err := m.find(c, in.Project)
	if err != nil {
		return out, err
	}
	out.Env = env
	plain, last, err := m.plain(c, p.ID, env)
	if err != nil {
		return out, err
	}
	secrets := map[string]*scr.Secret{}
	s, _ := core.Use[*scr.Module](m.k, "scr")
	if s != nil {
		if secrets, err = s.Have(c, p.ID, env); err != nil {
			return out, err
		}
	}
	for _, e := range []string{scr.Development, scr.Test, scr.Production} {
		v, _, err := m.plain(c, p.ID, e)
		if err != nil {
			return out, err
		}
		out.Counts[e] = len(v)
		if s != nil {
			h, err := s.Have(c, p.ID, e)
			if err != nil {
				return out, err
			}
			out.Counts[e] += len(h)
		}
	}
	rows := map[string]*Row{}
	if c.Person.Account == p.Account {
		l, err := core.Call[[]prj.Variable](c, c.Worker(), "prj.variables", prj.DirIn{Dir: p.Dir})
		if err != nil {
			return out, err
		}
		for _, v := range l {
			r := &Row{Name: v.Name, Needed: v.Needed, Asked: true, File: v.File, Line: v.Line}
			if v.Set && env == scr.Development {
				r.From = "file"
			}
			rows[v.Name] = r
		}
	}
	row := func(n string) *Row {
		if rows[n] == nil {
			rows[n] = &Row{Name: n}
		}
		return rows[n]
	}
	for n, v := range plain {
		r := row(n)
		r.From, r.Value, r.Needed, r.Hint = "nova", v, false, hint(n, v)
	}
	for n, x := range secrets {
		r := row(n)
		r.From, r.Value, r.Secret, r.Off, r.Needed, r.Hint = "secret", "", x.ID, x.Off, false, ""
		if len(x.Uses) > 0 {
			last = max(last, x.ChangedAt)
		}
	}
	for _, n := range slices.Sorted(maps.Keys(rows)) {
		rows[n].Private = redact.SecretName(n)
		out.Rows = append(out.Rows, *rows[n])
	}
	slices.SortStableFunc(out.Rows, func(a, b Row) int {
		x := func(r Row) int {
			if r.Needed && r.From == "" {
				return 0
			}
			return 1
		}
		return x(a) - x(b)
	})
	if env == scr.Development && last != "" {
		for _, x := range p.Parts {
			if x.Kind == "" && x.Now != nil && x.Now.Running() && x.Now.StartedAt.Before(core.ParseTime(last)) {
				out.Stale = append(out.Stale, x.ID)
			}
		}
	}
	return out, nil
}

type VariableIn struct {
	Project string   `json:"project"`
	Envs    []string `json:"envs,omitempty"` // development if empty
	Name    string   `json:"name"`
	Value   string   `json:"value"`
	Secret  bool     `json:"secret,omitempty"`
	Remove  bool     `json:"remove,omitempty"` // only of values that are not secret
}

func (in VariableIn) Object() core.Object { return ProjectIn{in.Project}.Object() }

type VariableOut struct {
	View
	// Undo: earlier values by environment, absent if there was none.
	Before map[string]*string `json:"before,omitempty"`
	Stored []scr.Stored       `json:"stored,omitempty"` // for the undo of a secret
	Hint   string             `json:"hint,omitempty"`
}

func (m *Module) setVariable(c *core.Ctx, in VariableIn) (VariableOut, error) {
	p, err := m.own(c, in.Project)
	if err != nil {
		return VariableOut{}, err
	}
	if len(in.Envs) == 0 {
		in.Envs = []string{scr.Development}
	}
	for _, e := range in.Envs {
		if _, err := envOf(e); err != nil || e == "" {
			return VariableOut{}, fault.Invalid("envs", "Choose development, test or production.")
		}
	}
	slices.Sort(in.Envs)
	in.Envs = slices.Compact(in.Envs)
	if !unit.EnvName(in.Name) || len(in.Name) > 100 {
		return VariableOut{}, fault.Invalid("name", "Use letters, digits and underscores.")
	}
	if len(in.Value) > 64<<10 || strings.ContainsRune(in.Value, 0) {
		return VariableOut{}, fault.Invalid("value", "This value is too long.")
	}
	c.Note("name", in.Name)
	c.Note("envs", in.Envs)
	c.Note("secret", in.Secret)
	out := VariableOut{}
	s, _ := core.Use[*scr.Module](m.k, "scr")
	if in.Secret {
		if s == nil || !c.MayIn("secrets.write", p.ID) {
			return out, fault.Forbidden("secrets.write")
		}
		r, err := s.Store(c, scr.StoreIn{ValueIn: scr.ValueIn{Value: in.Value, Anyway: true}, Project: p.ID, Envs: in.Envs, Name: in.Name, Replace: true, Use: []string{scr.Every}})
		if err != nil {
			return out, err
		}
		out.Stored = r.Secrets
	} else {
		out.Before = map[string]*string{}
		for _, e := range in.Envs {
			if s != nil {
				h, err := s.Have(c, p.ID, e)
				if err != nil {
					return out, err
				}
				if h[in.Name] != nil && !in.Remove {
					f := fault.New(409, "PRJ-VARIABLE-SECRET", "“"+in.Name+"” is stored as a secret in "+e+".", "Save it as a secret, or delete the secret first.")
					return out, f.With("env", e)
				}
			}
			now, _, err := m.plain(c, p.ID, e)
			if err != nil {
				return out, err
			}
			out.Before[e] = nil
			if v, ok := now[in.Name]; ok {
				out.Before[e] = &v
			}
			if !in.Remove {
				now[in.Name] = in.Value
				if _, _, err := resolve(now, nil); err != nil {
					return out, err
				}
			}
		}
		v := &in.Value
		if in.Remove {
			v = nil
		} else {
			out.Hint = hint(in.Name, in.Value)
		}
		for _, e := range in.Envs {
			if err := m.put(c, c.Person.ID, p.ID, e, map[string]*string{in.Name: v}); err != nil {
				return out, err
			}
		}
	}
	for _, e := range in.Envs {
		follow.Tell(c, "project.variables-changed", p.object(), core.Data{"env": e, "names": []string{in.Name}})
	}
	out.View, err = m.assessed(c, p.ID)
	return out, err
}

// keptValue is one earlier value of a variable. Only values that are not
// secret are kept with the project.
type keptValue struct {
	Value string `json:"value"`
	Gone  bool   `json:"gone,omitempty"` // it was deleted
	At    string `json:"at"`
	By    string `json:"by"`
}

type EarlierIn struct {
	Project string `json:"project"`
	Env     string `json:"env,omitempty"`
	Name    string `json:"name"`
}

func (in EarlierIn) Object() core.Object { return ProjectIn{in.Project}.Object() }

type EarlierOut struct {
	Values []keptValue `json:"values"` // newest first; the first one counts now
}

// earlier shows what stood in a variable before. While a name is a secret
// it has no history here: what stood openly before is most often the same value.
func (m *Module) earlier(c *core.Ctx, in EarlierIn) (EarlierOut, error) {
	out := EarlierOut{Values: []keptValue{}}
	env, err := envOf(in.Env)
	if err != nil {
		return out, err
	}
	p, err := m.own(c, in.Project)
	if err != nil {
		return out, err
	}
	if s, ok := core.Use[*scr.Module](m.k, "scr"); ok {
		h, err := s.Have(c, p.ID, env)
		if err != nil {
			return out, err
		}
		if h[in.Name] != nil {
			return out, nil
		}
	}
	rows, err := m.k.DB().QueryContext(c, `SELECT value, gone, at, person FROM prj_variables WHERE project=? AND env=? AND name=? ORDER BY n DESC`, p.ID, env, in.Name)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var v keptValue
		if err := rows.Scan(&v.Value, &v.Gone, &v.At, &v.By); err != nil {
			return out, err
		}
		out.Values = append(out.Values, v)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	for i := range out.Values {
		if who, err := m.k.IDs.Person(c, out.Values[i].By); err == nil {
			out.Values[i].By = who.Name
		} else {
			out.Values[i].By = ""
		}
	}
	return out, nil
}

type VariablesFileIn struct {
	Project string `json:"project"`
	Env     string `json:"env,omitempty"`
	File    string `json:"file"`
}

func (in VariablesFileIn) Object() core.Object { return ProjectIn{in.Project}.Object() }

type VariablesFileOut struct {
	File   string   `json:"file"`
	Count  int      `json:"count"`
	Absent []string `json:"absent"` // secrets, which are only named in it
}

// variablesFile writes the values into a file for programs that read one. The
// values of secrets stay out: a file is a readable copy, and looking at a
// secret has its own right and its own record.
func (m *Module) variablesFile(c *core.Ctx, in VariablesFileIn) (VariablesFileOut, error) {
	out := VariablesFileOut{File: in.File, Absent: []string{}}
	env, err := envOf(in.Env)
	if err != nil {
		return out, err
	}
	p, err := m.own(c, in.Project)
	if err != nil {
		return out, err
	}
	c.Note("env", env)
	c.Note("file", in.File)
	plain, _, err := m.plain(c, p.ID, env)
	if err != nil {
		return out, err
	}
	values, _, err := resolve(plain, nil)
	if err != nil {
		return out, err
	}
	if s, ok := core.Use[*scr.Module](m.k, "scr"); ok {
		have, err := s.Have(c, p.ID, env)
		if err != nil {
			return out, err
		}
		out.Absent = slices.AppendSeq(out.Absent, maps.Keys(have))
		// So do values that a secret is a part of.
		for n, v := range values {
			if have[n] != nil {
				delete(values, n)
			} else if slices.ContainsFunc(reference.FindAllStringSubmatch(v, -1), func(x []string) bool { return have[x[1]] != nil }) {
				delete(values, n)
				out.Absent = append(out.Absent, n)
			}
		}
		slices.Sort(out.Absent)
	}
	var b strings.Builder
	b.WriteString("# Written by NOVA from the values for " + env + ". Later changes in NOVA do not change this file.\n")
	for _, n := range slices.Sorted(maps.Keys(values)) {
		q, ok := envQuote(values[n])
		if !ok {
			return out, fault.New(422, "PRJ-VARIABLE-FORM", "“"+n+"” contains every kind of quotation mark and cannot stand in such a file.", "Change this value first.")
		}
		b.WriteString(n + "=" + q + "\n")
		out.Count++
	}
	if len(out.Absent) > 0 {
		b.WriteString("\n# These are or contain secrets. NOVA hands them to the programs at their start:\n")
		for _, n := range out.Absent {
			b.WriteString("# " + n + "\n")
		}
	}
	_, err = core.Call[files.None](c, c.Worker(), "scr.create", files.CreateIn{FileIn: files.FileIn{Dir: p.Dir, File: in.File}, Text: b.String()})
	return out, err
}

// envQuote writes a value so that the usual readers of such files, and NOVA,
// read exactly it. Single quotes are taken first: nothing is replaced in them.
func envQuote(v string) (string, bool) {
	if v != "" && !strings.ContainsFunc(v, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_-./:@%+,=?&", r))
	}) {
		return v, true
	}
	for _, q := range []string{"'", "`", `"`} {
		if !strings.Contains(v, q) && (q != `"` || !strings.ContainsAny(v, "\\$\n")) {
			return q + v + q, true
		}
	}
	return "", false
}

// forSecrets is offered as "scr.projects".
type forSecrets struct{ m *Module }

func (s forSecrets) place(c *core.Ctx, p *Project) scr.Place {
	return scr.Place{ID: p.ID, Name: p.Name, Dir: p.Dir, Account: p.Account, Person: p.Person, Mine: c.Person != nil && c.Person.Account == p.Account}
}

func (s forSecrets) Place(c *core.Ctx, id string) (scr.Place, error) {
	p := s.m.get(id)
	if p == nil || c.Person != nil && !s.m.sees(c.Person, p) {
		return scr.Place{}, fault.NotFound()
	}
	return s.place(c, p), nil
}

func (s forSecrets) Places(c *core.Ctx) []scr.Place {
	out := []scr.Place{}
	for _, p := range s.m.list(func(p *Project) bool { return s.m.sees(c.Person, p) }) {
		out = append(out, s.place(c, p))
	}
	return out
}

func (s forSecrets) Programs(id string) []scr.Program {
	p := s.m.get(id)
	if p == nil {
		return nil
	}
	out := []scr.Program{}
	for _, x := range p.Parts {
		if x.Kind != "" {
			continue // the server for static pages needs nothing
		}
		g := scr.Program{ID: x.ID, Name: x.Name}
		if x.Now != nil && x.Now.Running() {
			g.Running, g.Since = true, x.Now.StartedAt
		}
		out = append(out, g)
	}
	if a, ok := core.Use[applications](s.m.k, "dep.programs"); ok {
		out = append(out, a.Programs(id)...)
	}
	if a, ok := core.Use[interface {
		Programs(project string) []scr.Program
	}](s.m.k, "aut.programs"); ok {
		out = append(out, a.Programs(id)...) // schedules; they never run for long, so nothing is restarted
	}
	return out
}

func (s forSecrets) Restart(c *core.Ctx, id, program string) error {
	if a, ok := core.Use[applications](s.m.k, "dep.programs"); ok && slices.ContainsFunc(a.Programs(id), func(x scr.Program) bool { return x.ID == program }) {
		return a.Restart(c, id, program)
	}
	p, err := s.m.own(c, id)
	if err != nil {
		return err
	}
	if err := s.m.halt(c, p.ID, []string{program}); err != nil {
		return err
	}
	_, err = s.m.launch(c, s.m.get(p.ID), how{parts: []string{program}})
	return err
}

func (s forSecrets) SetPlain(c *core.Ctx, id, env string, values map[string]string) error {
	p, err := s.m.own(c, id)
	if err != nil {
		return err
	}
	now, _, err := s.m.plain(c, p.ID, env)
	if err != nil {
		return err
	}
	set := map[string]*string{}
	for n, v := range values {
		if old, ok := now[n]; !ok || old != v {
			set[n] = &v
		}
		now[n] = v
	}
	if _, _, err := resolve(now, nil); err != nil {
		return err
	}
	return s.m.put(c, c.Person.ID, p.ID, env, set)
}
