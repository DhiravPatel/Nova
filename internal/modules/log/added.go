package logs

import (
	"context"
	"database/sql"
	"errors"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Added is a file, or a pattern of files, that somebody has added (LOG-07).
type Added struct {
	ID      string `json:"id"`
	Path    string `json:"path"`
	Name    string `json:"name"`
	Project string `json:"project,omitempty"`
	// Helper: the Privileged Helper hands it over, for reading only.
	Helper bool   `json:"helper"`
	Age    int    `json:"age,omitempty"` // days; older files of a pattern are left out
	At     string `json:"at"`
	By     string `json:"by"`

	Account string `json:"-"`
}

const mostAdded = 500

func (a *Added) place() core.Object {
	return core.Object{Kind: "log-source", ID: a.ID, Name: a.Name, Project: a.Project}
}

func (m *Module) added(ctx context.Context, removed bool) ([]Added, error) {
	q := `SELECT id,path,name,project,helper,age,account,at,person FROM log_added WHERE removed_at='' ORDER BY name, id`
	if removed {
		q = `SELECT id,path,name,project,helper,age,account,at,person FROM log_added WHERE removed_at<>''`
	}
	rows, err := m.k.DB().QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Added{}
	for rows.Next() {
		var a Added
		if err := rows.Scan(&a.ID, &a.Path, &a.Name, &a.Project, &a.Helper, &a.Age, &a.Account, &a.At, &a.By); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (m *Module) addedOne(ctx context.Context, id string) (a Added, err error) {
	err = m.k.DB().QueryRowContext(ctx, `SELECT id,path,name,project,helper,age,account,at,person FROM log_added WHERE id=? AND removed_at=''`, id).Scan(&a.ID, &a.Path, &a.Name, &a.Project, &a.Helper, &a.Age, &a.Account, &a.At, &a.By)
	if errors.Is(err, sql.ErrNoRows) {
		err = gone
	}
	return a, err
}

// Candidate is a file that looks like a log.
type Candidate struct {
	logapi.Candidate
	Project     string `json:"project,omitempty"`
	ProjectName string `json:"projectName,omitempty"`
	// Added is the source that has it already.
	Added string `json:"added,omitempty"`
}

type findOut struct {
	Files []Candidate `json:"files"`
}

func (m *Module) filesFind(c *core.Ctx, _ struct{}) (out findOut, err error) {
	out.Files = []Candidate{}
	in := logapi.FindIn{Folders: []safefs.Name{}}
	w := m.places()
	names := map[string]string{}
	if w != nil {
		for _, o := range w.All() {
			if d := w.Folder(o.ID); d != "" && c.MayAt("logs.manage", o) && c.MayAt("files.read", core.Object{Kind: "file", ID: d, Project: o.ID}) {
				in.Folders = append(in.Folders, safefs.Name(d))
				names[o.ID] = o.Name
			}
		}
	}
	l, err := core.Call[[]logapi.Candidate](c, c.Worker(), logapi.OpFind, in)
	if err != nil {
		return out, err
	}
	have, err := m.added(c, false)
	if err != nil {
		return out, err
	}
	all := c.MayAll("logs.manage")
	for _, x := range l {
		f := Candidate{Candidate: x}
		if w != nil {
			if o, ok := w.Of(x.Path); ok {
				f.Project, f.ProjectName = o.Project, names[o.Project]
			}
		}
		if !all && (f.Project == "" || names[f.Project] == "") {
			continue
		}
		if i := slices.IndexFunc(have, func(a Added) bool { return covers(a.Path, x.Path) }); i >= 0 {
			f.Added = have[i].ID
		}
		out.Files = append(out.Files, f)
	}
	return out, nil
}

// covers tells whether a source has a file already.
func covers(pattern, file string) bool {
	if pattern == file {
		return true
	}
	ok, _ := path.Match(pattern, file)
	return ok && strings.Contains(path.Base(pattern), "*")
}

type LookIn struct {
	Path   string `json:"path"`
	Helper bool   `json:"helper,omitempty"`
}

type LookOut struct {
	logapi.Look
	Project     string `json:"project,omitempty"` // by its folder
	ProjectName string `json:"projectName,omitempty"`
	Name        string `json:"name"` // suggested
	Helper      bool   `json:"helper"`
	// Age is suggested for a pattern of many files, in days.
	Age int `json:"age,omitempty"`
	// Large: it has grown beyond the limit, so a rotation is offered.
	Large bool `json:"large,omitempty"`
}

// inspect reads a file with the account of the person, or through the helper.
func (m *Module) inspect(c *core.Ctx, p string, helper bool) (logapi.Look, error) {
	if helper {
		return core.Call[logapi.Look](c, c.Helper(), logapi.OpLook, logapi.LookIn{Name: p, Hide: m.hides()})
	}
	l, err := core.Call[logapi.Look](c, c.Worker(), logapi.OpLook, logapi.LookIn{Name: p})
	if err == nil {
		h := m.hide.Load().Stream()
		for i := range l.Sample {
			l.Sample[i], _ = h.Line(l.Sample[i])
		}
		return l, nil
	}
	if code := fault.From(err).Code; code == "LOG-NO-TEXT" || code == "INVALID" {
		return l, err
	}
	// LOG-07-E1: the helper can hand over exactly this one file.
	if _, err2 := core.Call[logapi.Look](c, c.Helper(), logapi.OpLook, logapi.LookIn{Name: p, Hide: m.hides()}); err2 == nil {
		return l, fault.Spec("LOG-07-E1").With("helper", true)
	}
	return l, err
}

// belongs finds the project of a path. Whoever manages the logs of single
// projects reaches only files in the folders of these.
func (m *Module) belongs(c *core.Ctx, p string) (project string, err error) {
	if !path.IsAbs(p) || path.Clean(p) != p || len(p) > 4000 || !utf8.ValidString(p) || strings.Contains(path.Dir(p), "*") || strings.Count(path.Base(p), "*") > 2 {
		return "", fault.Invalid("path", "Enter the whole path of a file. Only its name may contain a star.")
	}
	if w := m.places(); w != nil {
		if o, ok := w.Of(p); ok {
			project = o.Project
		}
	}
	if !c.MayAll("logs.manage") && (project == "" || !c.MayIn("logs.manage", project)) {
		return "", fault.Forbidden("logs.manage")
	}
	return project, nil
}

func (m *Module) filesLook(c *core.Ctx, in LookIn) (out LookOut, err error) {
	if out.Project, err = m.belongs(c, in.Path); err != nil {
		return out, err
	}
	if out.Look, err = m.inspect(c, in.Path, in.Helper); err != nil {
		return out, err
	}
	out.ProjectName, out.Helper, out.Name = m.projectName(out.Project), in.Helper, path.Base(in.Path)
	if strings.Contains(out.Name, "*") && out.Files > 20 {
		out.Age = 7
	}
	out.Large = out.Size > m.limit()
	return out, nil
}

type AddIn struct {
	Path    string `json:"path"`
	Name    string `json:"name"`
	Project string `json:"project,omitempty"`
	Helper  bool   `json:"helper,omitempty"`
	Age     int    `json:"age,omitempty"`
}

func (in AddIn) Object() core.Object { return core.Object{Kind: "log-source", Name: in.Name} }

func (m *Module) described(c *core.Ctx, name *string, project string, age int, p string) error {
	*name = strings.TrimSpace(*name)
	if n := utf8.RuneCountInString(*name); n < 1 || n > 80 || strings.ContainsFunc(*name, func(r rune) bool { return r < 32 || r == 127 }) {
		return fault.Invalid("name", "Enter a name of 1 to 80 characters.")
	}
	if age < 0 || age > 3650 {
		return fault.Invalid("age", "Choose 1 to 3,650 days.")
	}
	if age > 0 && !strings.Contains(path.Base(p), "*") {
		return fault.Invalid("age", "An age limits the files of a pattern.")
	}
	if project != "" && m.projectName(project) == "" || !c.MayIn("logs.manage", project) {
		return fault.Invalid("project", "Choose one of your projects.")
	}
	return nil
}

func (m *Module) filesAdd(c *core.Ctx, in AddIn) (Added, error) {
	if _, err := m.belongs(c, in.Path); err != nil {
		return Added{}, err
	}
	if err := m.described(c, &in.Name, in.Project, in.Age, in.Path); err != nil {
		return Added{}, err
	}
	l, err := m.inspect(c, in.Path, in.Helper)
	if err != nil {
		return Added{}, err
	}
	a := Added{ID: core.NewID(), Path: in.Path, Name: in.Name, Project: in.Project, Helper: in.Helper, Age: in.Age, At: core.Now(), By: c.Person.Name, Account: c.Person.Account}
	c.Target = a.place() // its history begins with this entry
	c.Note("path", a.Path)
	c.Note("project", m.projectName(a.Project))
	c.Note("helper", a.Helper)
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		var n, same int
		if err := tx.QueryRow(`SELECT count(*), coalesce(sum(path=?),0) FROM log_added WHERE removed_at=''`, a.Path).Scan(&n, &same); err != nil {
			return err
		}
		if same > 0 {
			return fault.New(409, "LOG-HAVE", "This file is a source already.", "Open it from the list of sources.")
		}
		if n >= mostAdded {
			return fault.New(409, "LOG-TOO-MANY", "There are already 500 added sources.", "Remove some that nobody needs, or add a pattern for similar files.")
		}
		_, err := tx.Exec(`INSERT INTO log_added VALUES (?,?,?,?,?,?,?,?,?,'')`, a.ID, a.Path, a.Name, a.Project, a.Helper, a.Age, a.Account, a.At, a.By)
		if err == nil && l.Format != "" {
			_, err = tx.Exec(`INSERT INTO log_meta VALUES (?,'','','',0,?) ON CONFLICT DO NOTHING`, logapi.Added+":"+a.ID, l.Format)
		}
		return err
	})
	if err != nil {
		return Added{}, err
	}
	c.EmitFor("log.source-added", a.place(), core.Data{"source": a.Name, "format": l.Format, "project": a.Project})
	return a, nil
}

type ChangeIn struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Project string `json:"project,omitempty"`
	Age     int    `json:"age,omitempty"`
}

// managed finds a source that the person may manage.
func (m *Module) managed(c *core.Ctx, id string, removed bool) (Added, error) {
	l, err := m.added(c, removed)
	if err != nil {
		return Added{}, err
	}
	for _, a := range l {
		if a.ID == id && c.MayAt("logs.manage", a.place()) {
			c.Target = a.place() // for its history
			return a, nil
		}
	}
	return Added{}, gone
}

func (m *Module) filesChange(c *core.Ctx, in ChangeIn) (Added, error) {
	a, err := m.managed(c, in.ID, false)
	if err != nil {
		return a, err
	}
	if err := m.described(c, &in.Name, in.Project, in.Age, a.Path); err != nil {
		return a, err
	}
	c.Note("path", a.Path)
	c.Note("before", core.Data{"name": a.Name, "project": m.projectName(a.Project), "age": a.Age})
	a.Name, a.Project, a.Age = in.Name, in.Project, in.Age
	c.Note("after", core.Data{"name": a.Name, "project": m.projectName(a.Project), "age": a.Age})
	return a, m.k.Tx(c, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE log_added SET name=?, project=?, age=? WHERE id=?`, a.Name, a.Project, a.Age, a.ID)
		return err
	})
}

type idIn struct {
	ID string `json:"id"`
}

// filesRemove forgets the source; the file stays as it is.
func (m *Module) filesRemove(c *core.Ctx, in idIn) (Added, error) {
	a, err := m.managed(c, in.ID, false)
	if err != nil {
		return a, err
	}
	c.Note("path", a.Path)
	return a, m.k.Tx(c, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE log_added SET removed_at=? WHERE id=?`, core.Now(), a.ID)
		return err
	})
}

func (m *Module) filesRestore(c *core.Ctx, in idIn) (Added, error) {
	a, err := m.managed(c, in.ID, true)
	if err != nil {
		return a, err
	}
	c.Note("path", a.Path)
	return a, m.k.Tx(c, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT count(*) FROM log_added WHERE removed_at='' AND path=?`, a.Path).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return fault.New(409, "LOG-HAVE", "This file is a source already.", "Open it from the list of sources.")
		}
		_, err := tx.Exec(`UPDATE log_added SET removed_at='' WHERE id=?`, a.ID)
		return err
	})
}
