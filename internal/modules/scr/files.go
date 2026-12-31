package scr

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	work "github.com/nova-desktop/nova/internal/worker/scr"
)

// linesMax is the largest environment file (SCR-05).
const linesMax = 1000

type SourceIn struct {
	Project string `json:"project"`
	Env     string `json:"env"`
	File    string `json:"file,omitempty"`
	Text    string `json:"text,omitempty"` // pasted instead of a file
}

func (in SourceIn) Object() core.Object { return SearchIn{in.Project}.Object() }

// Entry is one variable of a file. Its value stays on the server.
type Entry struct {
	Name   string `json:"name"`
	Line   int    `json:"line"`
	Secret bool   `json:"secret"`
	Kind   string `json:"kind"`
	Origin string `json:"origin,omitempty"`
	Empty  bool   `json:"empty"`
	// Example: looks like a placeholder.
	Example bool `json:"example"`
	// Known: new, same (stored with this value) or other.
	Known string `json:"known"`
}

type LookOut struct {
	Entries []Entry `json:"entries"`
	Wrong   []int   `json:"wrong"` // lines that are not complete
	Version string  `json:"version,omitempty"`
	Open    bool    `json:"open"` // others on this server can read the file
}

type FilesOut struct {
	Files []string `json:"files"`
	Kept  []Kept   `json:"kept"`
}

type Kept struct {
	ID    string `json:"id"`
	File  string `json:"file"`
	Until string `json:"until"`
}

type Pick struct {
	Name   string `json:"name"`
	Secret bool   `json:"secret"`
}

type TakeIn struct {
	SourceIn
	Version string `json:"version,omitempty"`
	Pick    []Pick `json:"pick"`
	// Replace: programs receive the values at their start, and the file is put
	// away for a week.
	Replace bool `json:"replace,omitempty"`
	Ignore  bool `json:"ignore,omitempty"`
}

type TakeOut struct {
	Secrets []Stored `json:"secrets"`
	Plain   int      `json:"plain"`
	Same    int      `json:"same"` // were stored already
	Kept    *Kept    `json:"kept,omitempty"`
}

func (m *Module) files(c *core.Ctx, in SearchIn) (FilesOut, error) {
	out := FilesOut{Files: []string{}, Kept: []Kept{}}
	p, err := m.mine(c, in.Project)
	if err != nil {
		return out, err
	}
	f, err := core.Call[work.FilesOut](c, c.Worker(), "scr.files", work.FindIn{Dir: p.Dir})
	if err != nil {
		return out, err
	}
	out.Files = f.Files
	rows, err := m.k.DB().QueryContext(c, `SELECT id, file, until FROM scr_files WHERE project=? AND until>? ORDER BY until DESC`, p.ID, core.FormatTime(m.now()))
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var k Kept
		if err := rows.Scan(&k.ID, &k.File, &k.Until); err != nil {
			return out, err
		}
		out.Kept = append(out.Kept, k)
	}
	return out, rows.Err()
}

// read returns the entries of a file or of pasted text. The text is never run.
func (m *Module) read(c *core.Ctx, p Place, in SourceIn) (list []unit.EnvEntry, wrong []int, f work.FileOut, err error) {
	if !known(in.Env) {
		return nil, nil, f, fault.Invalid("env", "Choose development, test or production.")
	}
	if (in.File == "") == (in.Text == "") {
		return nil, nil, f, fault.Invalid("file", "Choose a file or paste its text.")
	}
	f.Text = in.Text
	if in.File != "" {
		if f, err = core.Call[work.FileOut](c, c.Worker(), "scr.read", work.FileIn{Dir: p.Dir, File: in.File}); err != nil {
			return nil, nil, f, err
		}
	}
	if len(f.Text) > unit.EnvMax || strings.Count(f.Text, "\n") > linesMax {
		return nil, nil, f, fault.New(422, "SCR-FILE-LONG", "This file has more than 1,000 lines.", "Bring it in with several smaller parts.")
	}
	all, wrong := unit.EnvEntries(f.Text)
	// The last value of a name counts, as for every program that reads such files.
	at := map[string]int{}
	for _, e := range all {
		if i, twice := at[e.Name]; twice {
			list[i] = e
			continue
		}
		at[e.Name] = len(list)
		list = append(list, e)
	}
	return list, wrong, f, nil
}

func (m *Module) look(c *core.Ctx, in SourceIn) (LookOut, error) {
	out := LookOut{Entries: []Entry{}, Wrong: []int{}}
	p, err := m.mine(c, in.Project)
	if err != nil {
		return out, err
	}
	list, wrong, f, err := m.read(c, p, in)
	if err != nil {
		return out, err
	}
	k, err := m.open(c)
	if err != nil {
		return out, err
	}
	out.Version, out.Open, out.Wrong = f.Version, f.Open, append(out.Wrong, wrong...)
	for _, e := range list {
		kind, origin, _ := recognise(e.Name, e.Value)
		x := Entry{Name: e.Name, Line: e.Line, Secret: secretLooking(e.Name, e.Value), Kind: kind, Origin: origin, Empty: e.Value == "", Example: e.Value != "" && isExample(e.Value)}
		if x.Known, err = m.knows(c, k, p.ID, in.Env, e); err != nil {
			return out, err
		}
		out.Entries = append(out.Entries, x)
	}
	return out, nil
}

func (m *Module) knows(ctx context.Context, k *keys, project, env string, e unit.EnvEntry) (string, error) {
	var same bool
	err := m.k.DB().QueryRowContext(ctx, `SELECT v.print=? FROM scr_secrets s JOIN scr_versions v ON v.secret=s.id AND v.n=s.version WHERE s.project=? AND s.env=? AND s.name=?`, k.printOf(e.Value), project, env, e.Name).Scan(&same)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return "new", nil
	case err != nil:
		return "", err
	case same:
		return "same", nil
	}
	return "other", nil
}

// take stores the chosen entries: secret ones here, the others with the
// project.
func (m *Module) take(c *core.Ctx, in TakeIn) (TakeOut, error) {
	out := TakeOut{Secrets: []Stored{}}
	p, err := m.mine(c, in.Project)
	if err != nil {
		return out, err
	}
	if in.Replace && (in.File == "" || in.Env != Development) {
		return out, fault.Invalid("replace", "Only a file for development can be replaced, because programs are started from it.")
	}
	list, _, f, err := m.read(c, p, in.SourceIn)
	if err != nil {
		return out, err
	}
	if in.File != "" && f.Version != in.Version {
		return out, fault.New(409, "SCR-FILE-CHANGED", "“"+in.File+"” has changed in the meantime.", "Read it again, so that no new value is lost.")
	}
	values := map[string]string{}
	for _, e := range list {
		values[e.Name] = e.Value
	}
	if len(in.Pick) == 0 || len(in.Pick) > linesMax {
		return out, fault.Invalid("pick", "Choose at least one variable.")
	}
	plain, secret := map[string]string{}, []string{}
	for _, x := range in.Pick {
		v, ok := values[x.Name]
		if !ok {
			return out, fault.Invalid("pick", "“"+x.Name+"” is not in this file.")
		}
		if x.Secret && v != "" {
			secret = append(secret, x.Name)
		} else {
			plain[x.Name] = v
		}
	}
	if in.Replace && slices.ContainsFunc(list, func(e unit.EnvEntry) bool {
		return !slices.ContainsFunc(in.Pick, func(x Pick) bool { return x.Name == e.Name })
	}) {
		return out, fault.Invalid("pick", "Take over all variables before the file is put away.")
	}
	k, err := m.open(c)
	if err != nil {
		return out, err
	}
	pr, err := m.projects()
	if err != nil {
		return out, err
	}
	if len(plain) > 0 {
		if err := pr.SetPlain(c, p.ID, in.Env, plain); err != nil {
			return out, err
		}
		out.Plain = len(plain)
	}
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		out.Secrets, out.Same = out.Secrets[:0], 0
		for _, name := range secret {
			v := values[name]
			kind, origin, end := recognise(name, v)
			ends := ""
			if !end.IsZero() {
				ends = core.FormatTime(end)
			}
			var id string
			var same bool
			err := tx.QueryRow(`SELECT s.id, v.print=? FROM scr_secrets s JOIN scr_versions v ON v.secret=s.id AND v.n=s.version WHERE s.project=? AND s.env=? AND s.name=?`, k.printOf(v), p.ID, in.Env, name).Scan(&id, &same)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				s := &Secret{Project: p.ID, Env: in.Env, Name: name, Kind: kind, Origin: origin, Owner: c.Person.ID, Ends: ends}
				if err := m.create(tx, k, s, v, c.Person.ID); err != nil {
					return err
				}
				out.Secrets = append(out.Secrets, Stored{s.ID, in.Env, 1, true})
			case err != nil:
				return err
			case same:
				out.Same++
			default:
				if err := m.quiet(tx, id); err != nil {
					return err
				}
				n, err := m.add(tx, k, id, v, c.Person.ID, true)
				if err != nil {
					return err
				}
				out.Secrets = append(out.Secrets, Stored{id, in.Env, n, false})
			}
			if _, err := tx.Exec(`INSERT INTO scr_uses VALUES (?,?,?,?,?,'variable',?,?,?) ON CONFLICT DO NOTHING`, p.ID, in.Env, name, part, Every, name, core.Now(), c.Person.ID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return TakeOut{}, err
	}
	c.Note("file", in.File)
	c.Note("secrets", len(secret))
	c.Note("plain", len(plain))
	for _, s := range out.Secrets {
		if s.New {
			m.tell(c, "secret.created", core.Object{Kind: "secret", ID: s.ID, Project: p.ID}, core.Data{"env": in.Env, "from": "file"})
		}
	}
	if !in.Replace {
		return out, nil
	}
	a, err := core.Call[work.AwayOut](c, c.Worker(), "scr.put-away", work.AwayIn{FileIn: work.FileIn{Dir: p.Dir, File: in.File}, Version: f.Version, Ignore: in.Ignore})
	if err != nil {
		return out, err
	}
	out.Kept = &Kept{ID: core.NewID(), File: in.File, Until: core.FormatTime(m.now().Add(work.Kept))}
	_, err = m.k.Records.Exec(c, `INSERT INTO scr_files VALUES (?,?,?,?,?,?)`, out.Kept.ID, p.ID, in.File, a.Kept, out.Kept.Until, c.Person.ID)
	return out, err
}

type FileBackIn struct {
	Project string `json:"project"`
	ID      string `json:"id"`
}

func (in FileBackIn) Object() core.Object { return SearchIn{in.Project}.Object() }

// fileBack puts a file back that was put away. The stored values stay.
func (m *Module) fileBack(c *core.Ctx, in FileBackIn) (struct{}, error) {
	p, err := m.mine(c, in.Project)
	if err != nil {
		return struct{}{}, err
	}
	var file, kept string
	err = m.k.DB().QueryRowContext(c, `SELECT file, kept FROM scr_files WHERE id=? AND project=?`, in.ID, p.ID).Scan(&file, &kept)
	if errors.Is(err, sql.ErrNoRows) {
		return struct{}{}, fault.NotFound()
	}
	if err != nil {
		return struct{}{}, err
	}
	c.Note("file", file)
	if _, err := core.Call[work.None](c, c.Worker(), "scr.put-back", work.BackIn{FileIn: work.FileIn{Dir: p.Dir, File: file}, Kept: kept}); err != nil {
		return struct{}{}, err
	}
	_, err = m.k.Records.Exec(c, `DELETE FROM scr_files WHERE id=?`, in.ID)
	return struct{}{}, err
}

// tidy lets the accounts remove files whose week is over.
func (m *Module) tidy(ctx context.Context) error {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT DISTINCT person FROM scr_files WHERE until<?`, core.FormatTime(m.now().Add(-time.Minute)))
	if err != nil {
		return err
	}
	var l []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			rows.Close()
			return err
		}
		l = append(l, p)
	}
	rows.Close()
	var errs error
	for _, p := range l {
		c, err := m.k.ForPerson(ctx, p, "secrets.import", "SCR-05")
		if err == nil {
			_, err = core.Call[work.None](c, c.Worker(), "scr.tidy", work.None{})
		}
		if err == nil {
			_, err = m.k.Records.Exec(ctx, `DELETE FROM scr_files WHERE person=? AND until<?`, p, core.FormatTime(m.now().Add(-time.Minute)))
		}
		errs = errors.Join(errs, err)
	}
	return errs
}
