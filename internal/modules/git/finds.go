package git

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/run/follow"
	"github.com/nova-desktop/nova/internal/modules/scr"
	"github.com/nova-desktop/nova/internal/redact"
	"github.com/nova-desktop/nova/internal/worker/git"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Secrets in commits (GIT-12). Findings hold the place and the kind, never the
// value and nothing that leads to it.

type Mark struct {
	Mark   string      `json:"mark"`
	Path   safefs.Name `json:"path"`
	Kind   string      `json:"kind"`
	Reason string      `json:"reason"`
	Person string      `json:"person"` // name
	At     string      `json:"at"`
}

type FindsOut struct {
	// At is the time of the last look through the whole history, "" for never.
	At       string        `json:"at"`
	Findings []git.Finding `json:"findings"`
	Commits  int           `json:"commits"`
	Full     bool          `json:"full"`
	Whole    bool          `json:"whole"`
	Harmless []Mark        `json:"harmless"`
	Strict   string        `json:"strict"`
}

type HarmlessIn struct {
	Where
	Marks  []string `json:"marks"`
	Reason string   `json:"reason,omitempty"`
	Off    bool     `json:"off,omitempty"` // count them as findings again
}

type MoveIn struct {
	Where
	Path safefs.Name `json:"path"`
	Mark string      `json:"mark"`
	Name string      `json:"name"`
	Envs []string    `json:"envs,omitempty"`
}

type MoveOut struct {
	Reference string `json:"reference"`
	Line      int    `json:"line"`
	Needs     string `json:"needs,omitempty"`
	Secret    string `json:"secret"` // its name
}

var markRule = regexp.MustCompile(`^[A-Za-z0-9+/=_-]{4,64}$`)

func checkMarks(l []string, reason string) error {
	if len(l) == 0 {
		return nil
	}
	if len(l) > 200 {
		return fault.Invalid("harmless", "These are too many.")
	}
	for _, x := range l {
		if !markRule.MatchString(x) {
			return fault.Invalid("harmless", "This is not a mark of a finding.")
		}
	}
	if r := strings.TrimSpace(reason); len([]rune(r)) < 3 || len(r) > 500 || strings.ContainsFunc(r, unicode.IsControl) {
		return fault.Invalid("reason", "Say in a few words why this is harmless. Everybody in the project can read it.")
	}
	return nil
}

func (m *Module) harmless(ctx *core.Ctx, p place, l []string, reason string, known []git.Finding) error {
	at := map[string]git.Finding{}
	for _, f := range known {
		at[f.Mark] = f
	}
	for _, x := range l {
		f := at[x]
		if _, err := m.k.Records.Exec(ctx, `INSERT INTO git_marks (dir, mark, person, at, reason, path, kind) VALUES (?,?,?,?,?,?,?) ON CONFLICT DO UPDATE SET reason=excluded.reason`,
			p.ref.Dir.Wire(), x, ctx.Person.ID, core.Now(), strings.TrimSpace(reason), f.Path.Wire(), f.Kind); err != nil {
			return err
		}
	}
	return nil
}

func (m *Module) prints(ctx context.Context, p place) ([]redact.Prints, error) {
	s, ok := core.Use[*scr.Module](m.k, "scr")
	if !ok || p.project == nil {
		return nil, nil
	}
	x, err := s.PrintsOf(ctx, p.project.ID)
	return []redact.Prints{x}, err
}

// stopped tells others that a secret was about to leave.
func (m *Module) stopped(c *core.Ctx, p place, err error) {
	f := fault.From(err)
	if f == nil || f.Code != "GIT-04-E1" && f.Code != "GIT-12-E1" {
		return
	}
	b, _ := json.Marshal(f.Data["findings"])
	var l []git.Finding
	_ = json.Unmarshal(b, &l)
	for _, x := range l[:min(len(l), 5)] {
		follow.Tell(c, "secret.found-in-code", p.object, core.Data{"file": x.Path, "kind": x.Kind})
	}
}

func (m *Module) finds(ctx context.Context, p place) (FindsOut, error) {
	out := FindsOut{Findings: []git.Finding{}, Harmless: []Mark{}, Strict: m.k.Settings.String(setSearch)}
	rows, err := m.k.DB().QueryContext(ctx, `SELECT m.mark, m.person, m.at, m.reason, m.path, m.kind FROM git_marks m WHERE m.dir=? ORDER BY m.at DESC`, p.ref.Dir.Wire())
	if err != nil {
		return out, err
	}
	defer rows.Close()
	off := map[string]bool{}
	for rows.Next() {
		var x Mark
		var path, person string
		if err := rows.Scan(&x.Mark, &person, &x.At, &x.Reason, &path, &x.Kind); err != nil {
			return out, err
		}
		x.Path, _ = safefs.FromWire(path)
		x.Person = person
		off[x.Mark] = true
		out.Harmless = append(out.Harmless, x)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return out, err
	}
	names := map[string]string{}
	for i := range out.Harmless {
		id := out.Harmless[i].Person
		if _, ok := names[id]; !ok {
			names[id] = ""
			if x, err := m.k.IDs.Person(ctx, id); err == nil && x != nil {
				names[id] = x.Name
			}
		}
		out.Harmless[i].Person = names[id]
	}
	var text string
	if err := m.k.DB().QueryRowContext(ctx, `SELECT at, result FROM git_finds WHERE dir=?`, p.ref.Dir.Wire()).Scan(&out.At, &text); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			err = nil
		}
		return out, err
	}
	var s git.Scanned
	if err := json.Unmarshal([]byte(text), &s); err != nil {
		return out, err
	}
	out.Commits, out.Full, out.Whole = s.Commits, s.Full, s.Whole
	for _, f := range s.Findings {
		if !off[f.Mark] {
			out.Findings = append(out.Findings, f)
		}
	}
	return out, nil
}

// OpenFinds counts the findings of a project that nobody has dealt with.
func (m *Module) OpenFinds(ctx context.Context) (map[string]int, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT f.dir, f.project, f.result FROM git_finds f WHERE f.project<>''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type one struct{ dir, project, result string }
	l := []one{}
	for rows.Next() {
		var x one
		if err := rows.Scan(&x.dir, &x.project, &x.result); err != nil {
			return nil, err
		}
		l = append(l, x)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := map[string]int{}
	for _, x := range l {
		var s git.Scanned
		if err := json.Unmarshal([]byte(x.result), &s); err != nil {
			return nil, err
		}
		dir, err := safefs.FromWire(x.dir)
		if err != nil {
			return nil, err
		}
		marks, err := m.marks(ctx, dir)
		if err != nil {
			return nil, err
		}
		for _, f := range s.Findings {
			if f.Sure && !slices.Contains(marks, f.Mark) {
				out[x.project]++
			}
		}
	}
	return out, nil
}

func (m *Module) registerFinds(view, change func(string, string) core.Action) {
	k := m.k
	core.Handle(k, view("git.finds", "GIT-12"), func(c *core.Ctx, in Where) (FindsOut, error) {
		p, err := m.place(c, in)
		if err != nil {
			return FindsOut{}, err
		}
		return m.finds(c, p)
	})
	core.Handle(k, change("git.finds.scan", "GIT-12"), func(c *core.Ctx, in Where) (core.JobInfo, error) {
		p, err := m.place(c, in)
		if err != nil {
			return core.JobInfo{}, err
		}
		c.Target = p.object
		prints, err := m.prints(c, p)
		if err != nil {
			return core.JobInfo{}, err
		}
		return k.Jobs.Start(c, m.spec(p, "git.finds.scan", "Look for secrets in “%s”", "The last result stays."), func(j *core.Job) (any, error) {
			s, err := exchange[git.Scanned](j.Ctx, "git.scan", git.ScanIn{Ref: p.ref, Prints: prints}, j)
			if err != nil {
				return nil, err
			}
			b, err := json.Marshal(s)
			if err != nil {
				return nil, err
			}
			id := ""
			if p.project != nil {
				id = p.project.ID
			}
			if _, err := k.Records.Exec(j, `INSERT INTO git_finds VALUES (?,?,?,?) ON CONFLICT DO UPDATE SET project=excluded.project, at=excluded.at, result=excluded.result`, p.ref.Dir.Wire(), id, core.Now(), string(b)); err != nil {
				return nil, err
			}
			out, err := m.finds(j, p)
			if err != nil {
				return nil, err
			}
			_ = j.Record("done", core.Data{"count": len(out.Findings), "commits": s.Commits})
			told := map[string]bool{}
			for _, f := range out.Findings {
				if f.Sure && !told[f.Kind+string(f.Path)] && len(told) < 5 {
					told[f.Kind+string(f.Path)] = true
					follow.Tell(j.Ctx, "secret.found-in-code", p.object, core.Data{"file": f.Path, "kind": f.Kind})
				}
			}
			return out, nil
		})
	})
	core.Handle(k, change("git.finds.harmless", "GIT-12"), func(c *core.Ctx, in HarmlessIn) (FindsOut, error) {
		p, err := m.place(c, in.Where)
		if err != nil {
			return FindsOut{}, err
		}
		c.Target = p.object
		c.Note("count", len(in.Marks))
		c.Note("harmless", !in.Off)
		if in.Off {
			in.Reason = "counts again"
		}
		if len(in.Marks) == 0 {
			return FindsOut{}, fault.Invalid("marks", "Choose at least one finding.")
		}
		if err := checkMarks(in.Marks, in.Reason); err != nil {
			return FindsOut{}, err
		}
		now, err := m.finds(c, p)
		if err != nil {
			return now, err
		}
		if !in.Off {
			c.Note("reason", strings.TrimSpace(in.Reason))
			if err := m.harmless(c, p, in.Marks, in.Reason, now.Findings); err != nil {
				return now, err
			}
			return m.finds(c, p)
		}
		for _, x := range in.Marks {
			if _, err := k.Records.Exec(c, `DELETE FROM git_marks WHERE dir=? AND mark=?`, p.ref.Dir.Wire(), x); err != nil {
				return now, err
			}
		}
		return m.finds(c, p)
	})
	// The value goes from the file to the secret store and appears nowhere on
	// its way: not in the answer, not in the record.
	core.Handle(k, change("git.finds.move", "GIT-12"), func(c *core.Ctx, in MoveIn) (MoveOut, error) {
		none := MoveOut{}
		p, err := m.place(c, in.Where)
		if err != nil {
			return none, err
		}
		c.Target = p.object
		if p.project == nil {
			return none, fault.New(409, "GIT-NO-PROJECT", "Secrets belong to a project, and this folder is none.", "Add it as a project first.")
		}
		if !c.MayIn("secrets.write", p.project.ID) {
			return none, fault.Forbidden("secrets.write")
		}
		s, err := m.store()
		if err != nil {
			return none, err
		}
		prints, err := m.prints(c, p)
		if err != nil {
			return none, err
		}
		if len(in.Envs) == 0 { // the program reads it wherever it runs
			in.Envs = []string{scr.Development, scr.Test, scr.Production}
		}
		c.Note("path", in.Path)
		c.Note("name", in.Name)
		w := git.MoveIn{Ref: p.ref, Path: in.Path, Mark: in.Mark, Name: in.Name, Prints: prints}
		got, err := core.Call[git.MoveOut](c, c.Worker(), "git.secret-move", w)
		if err != nil {
			return none, err
		}
		if _, err := s.Store(c, scr.StoreIn{ValueIn: scr.ValueIn{Value: got.Value, Anyway: true}, Project: p.project.ID, Envs: in.Envs, Name: in.Name, Note: "From " + in.Path.Display()}); err != nil {
			return none, err
		}
		c.Target = p.object
		w.Write = true
		// The value is a stored one from now on, which changes how it is found.
		if got, err = core.Call[git.MoveOut](c, c.Worker(), "git.secret-move", w); err != nil {
			return none, fault.From(err).With("stored", in.Name)
		}
		return MoveOut{Reference: got.Reference, Line: got.Line, Needs: got.Needs, Secret: in.Name}, nil
	})
}
