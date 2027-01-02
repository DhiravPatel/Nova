package logs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

// ViewSpec is what a saved view remembers (LOG-06): what and how, never a
// fixed time.
type ViewSpec struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Sources     []string `json:"sources"`
	Text        string   `json:"text,omitempty"`
	Levels      []string `json:"levels,omitempty"`
	Columns     []string `json:"columns,omitempty"`
	Last        int      `json:"last"` // seconds before now, 0 for everything
	Live        bool     `json:"live"` // the live view, or else a search
	// Was keeps the names of the sources, to say which one is gone.
	Was []WasSource `json:"was,omitempty"`
}

// WasSource is a source as it was when the view was saved.
type WasSource struct {
	Key     string `json:"key"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Project string `json:"project,omitempty"`
}

// SavedView is a view under a name. Its identity never changes, so that a
// runbook can refer to it.
type SavedView struct {
	ID string `json:"id"`
	ViewSpec
	Project     string `json:"project,omitempty"` // empty: only for its owner
	ProjectName string `json:"projectName,omitempty"`
	Home        bool   `json:"home"` // shown on the page of the project
	Version     int    `json:"version"`
	Owner       string `json:"owner"`
	Mine        bool   `json:"mine"`
	UsedAt      string `json:"usedAt,omitempty"`
	ChangedAt   string `json:"changedAt"`
	ChangedBy   string `json:"changedBy"`
	CanChange   bool   `json:"canChange"`

	owner string
}

const (
	mostViews    = 200 // of a project, and of a person
	keptVersions = 20
)

const viewQuery = `SELECT v.id, v.project, v.owner, v.owner_name, v.home, v.version, v.used_at, x.spec, x.at, x.person FROM log_view v JOIN log_view_version x ON x.view=v.id AND x.version=v.version `

func (m *Module) viewsWhere(ctx context.Context, tail string, args ...any) ([]*SavedView, error) {
	rows, err := m.k.DB().QueryContext(ctx, viewQuery+tail, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*SavedView{}
	for rows.Next() {
		v := &SavedView{}
		var spec string
		if err := rows.Scan(&v.ID, &v.Project, &v.owner, &v.Owner, &v.Home, &v.Version, &v.UsedAt, &spec, &v.ChangedAt, &v.ChangedBy); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(spec), &v.ViewSpec); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// shows tells whether the person may open a view: it is theirs, or it belongs
// to a project whose logs they may read.
func (m *Module) shows(c *core.Ctx, v *SavedView) bool {
	v.Mine = v.owner == c.Person.ID
	ok := v.Project == "" && v.Mine || v.Project != "" && c.MayIn("logs.read", v.Project)
	v.CanChange = v.Mine || v.Project != "" && c.MayIn("logs.manage", v.Project)
	return ok
}

func (m *Module) oneView(c *core.Ctx, id string, removed bool) (*SavedView, error) {
	q := `WHERE v.id=? AND v.removed_at=''`
	if removed {
		q = `WHERE v.id=? AND v.removed_at<>''`
	}
	l, err := m.viewsWhere(c, q, id)
	if err != nil {
		return nil, err
	}
	if len(l) == 0 || !m.shows(c, l[0]) {
		return nil, gone
	}
	l[0].ProjectName = m.projectName(l[0].Project)
	return l[0], nil
}

// afterChange returns a view after a change, without what only the server needs.
func (m *Module) afterChange(c *core.Ctx, id string) (*SavedView, error) {
	v, err := m.oneView(c, id, false)
	if err == nil {
		v.Was = nil
	}
	return v, err
}

type ViewsIn struct {
	Project string `json:"project,omitempty"`
	Home    bool   `json:"home,omitempty"`
}

type ViewsOut struct {
	Views []*SavedView `json:"views"`
}

func (m *Module) views(c *core.Ctx, in ViewsIn) (out ViewsOut, err error) {
	out.Views = []*SavedView{}
	l, err := m.viewsWhere(c, `WHERE v.removed_at='' ORDER BY v.project, v.id`)
	if err != nil {
		return out, err
	}
	for _, v := range l {
		if in.Project != "" && v.Project != in.Project || in.Home && !v.Home || !m.shows(c, v) {
			continue
		}
		v.ProjectName, v.Was = m.projectName(v.Project), nil
		out.Views = append(out.Views, v)
	}
	slices.SortStableFunc(out.Views, func(a, b *SavedView) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out, nil
}

// Lost is LOG-06-E1 for one source of a view.
type Lost struct {
	Key string `json:"key"`
	// Name is given only to people who may know of it.
	Name string `json:"name,omitempty"`
	// Instead is a source that may take its place.
	Instead     string       `json:"instead,omitempty"`
	InsteadName string       `json:"insteadName,omitempty"`
	Fault       *fault.Fault `json:"fault"`
}

type ViewOpenOut struct {
	*SavedView
	Lost []Lost `json:"lost"`
}

// viewOpen returns a view with the rights of the person who opens it.
func (m *Module) viewOpen(c *core.Ctx, in idIn) (out ViewOpenOut, err error) {
	v, err := m.oneView(c, in.ID, false)
	if err != nil {
		return out, err
	}
	out.SavedView, out.Lost = v, []Lost{}
	_, missing, err := m.find(c, v.Sources, false)
	if err != nil {
		return out, err
	}
	for _, k := range missing {
		x := Lost{Key: k, Fault: fault.Spec("LOG-06-E1")}
		i := slices.IndexFunc(v.Was, func(w WasSource) bool { return w.Key == k })
		if i >= 0 && (v.Mine || v.Was[i].Project != "" && c.MayIn("logs.read", v.Was[i].Project) || c.MayAll("logs.read")) {
			x.Name = v.Was[i].Name
			if y := m.instead(c, v.Was[i], v.Sources); y != nil {
				x.Instead, x.InsteadName = y.Key, y.Name
			}
		}
		out.Lost = append(out.Lost, x)
	}
	v.Was = nil
	// The last use helps with tidying up later. It is no change of the view.
	_ = m.k.Tx(c, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE log_view SET used_at=? WHERE id=?`, core.Now(), v.ID)
		return err
	})
	return out, nil
}

// instead suggests a source of the same kind: with the same name, or the only
// one of the project that is not in the view yet.
func (m *Module) instead(c *core.Ctx, w WasSource, have []string) *from {
	l, err := m.all(c, "*")
	if err != nil {
		return nil
	}
	l = slices.DeleteFunc(l, func(x *from) bool { return slices.Contains(have, x.Key) || !x.may(c, false) })
	for _, x := range l {
		if strings.EqualFold(x.Name, w.Name) {
			return x
		}
	}
	l = slices.DeleteFunc(l, func(x *from) bool { return w.Project == "" || x.Project != w.Project || x.Kind != w.Kind })
	if len(l) == 1 {
		return l[0]
	}
	return nil
}

type ViewSaveIn struct {
	ID string `json:"id,omitempty"` // empty makes a new one
	ViewSpec
	Project string `json:"project,omitempty"`
	Home    bool   `json:"home,omitempty"`
}

func (in ViewSaveIn) Object() core.Object { return core.Object{Kind: "log-view", Name: in.Name} }

func (m *Module) checkView(c *core.Ctx, in *ViewSaveIn) error {
	in.Name, in.Description = strings.TrimSpace(in.Name), strings.TrimSpace(in.Description)
	if n := utf8.RuneCountInString(in.Name); n < 1 || n > 80 {
		return fault.Invalid("name", "Enter a name of 1 to 80 characters.")
	}
	if utf8.RuneCountInString(in.Description) > 500 {
		return fault.Invalid("description", "Write at most 500 characters.")
	}
	if len(in.Sources) == 0 || len(in.Sources) > 200 {
		return fault.Invalid("sources", "Choose at least one source.")
	}
	if in.Last < 0 || time.Duration(in.Last)*time.Second > longestBack {
		return fault.Invalid("last", "Choose a period.")
	}
	if _, err := parse(in.Text); err != nil {
		return err
	}
	if err := errors.Join(checkColumns(in.Columns), (&Ask{Levels: in.Levels}).check()); err != nil {
		return fault.Invalid("columns", "Choose from the offered levels and at most 8 columns.")
	}
	// Others read a view, and it stays for years.
	for _, t := range []string{in.Name, in.Description, in.Text} {
		if m.hide.Load().Text(t) != t {
			return fault.New(422, "LOG-VIEW-SECRET", "This view contains a secret.", "Take it out of the name, the description and the search.").With("field", "text")
		}
	}
	if in.Project != "" && (m.projectName(in.Project) == "" || !c.MayIn("logs.read", in.Project)) {
		return fault.Invalid("project", "Choose one of your projects.")
	}
	if in.Home && in.Project == "" {
		return fault.Invalid("home", "Only a view of a project can be shown on its page.")
	}
	return nil
}

func (m *Module) viewSave(c *core.Ctx, in ViewSaveIn) (*SavedView, error) {
	if err := m.checkView(c, &in); err != nil {
		return nil, err
	}
	var old *SavedView
	if in.ID != "" {
		v, err := m.oneView(c, in.ID, false)
		if err != nil {
			return nil, err
		}
		if !v.CanChange {
			return nil, fault.New(403, "LOG-VIEW-OTHER", "This view belongs to somebody else.", "Save it under another name.")
		}
		old = v
	}
	// A view must not teach anybody about sources that its writer cannot see.
	found, missing, err := m.find(c, in.Sources, false)
	if err != nil {
		return nil, err
	}
	in.Was = nil
	for _, k := range in.Sources {
		if p, ok := strings.CutPrefix(k, "project:"); ok && !slices.Contains(missing, k) {
			in.Was = append(in.Was, WasSource{Key: k, Name: m.projectName(p), Kind: "project", Project: p})
		}
	}
	for _, x := range found {
		if slices.Contains(in.Sources, x.Key) {
			in.Was = append(in.Was, WasSource{Key: x.Key, Name: x.Name, Kind: x.Kind, Project: x.Project})
		}
	}
	for _, k := range missing {
		i := -1
		if old != nil {
			i = slices.IndexFunc(old.Was, func(w WasSource) bool { return w.Key == k })
		}
		if i < 0 {
			return nil, fault.Invalid("sources", "Choose one of the listed logs.")
		}
		in.Was = append(in.Was, old.Was[i])
	}
	id := in.ID
	if id == "" {
		id = core.NewID()
	}
	// A new one gets its identity here, and its history begins with this entry.
	c.Target = core.Object{Kind: "log-view", ID: id, Name: in.Name, Project: in.Project}
	c.Note("view", in.Name)
	c.Note("project", m.projectName(in.Project))
	if err := m.storeView(c, id, old == nil, in.ViewSpec, in.Project, in.Home); err != nil {
		return nil, err
	}
	return m.afterChange(c, id)
}

func (m *Module) storeView(c *core.Ctx, id string, fresh bool, spec ViewSpec, project string, home bool) error {
	b, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	return m.k.Tx(c, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT count(*) FROM log_view WHERE removed_at='' AND id<>? AND project=? AND (project<>'' OR owner=?)`, id, project, c.Person.ID).Scan(&n); err != nil {
			return err
		}
		if n >= mostViews {
			return fault.New(409, "LOG-TOO-MANY", "There are already 200 views here.", "Remove those that nobody uses any more.")
		}
		if fresh {
			if _, err := tx.Exec(`INSERT INTO log_view VALUES (?,?,?,?,?,1,'','')`, id, project, c.Person.ID, c.Person.Name, home); err != nil {
				return err
			}
		} else if _, err := tx.Exec(`UPDATE log_view SET project=?, home=?, version=(SELECT max(version)+1 FROM log_view_version WHERE view=?3) WHERE id=?3`, project, home, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO log_view_version SELECT id, version, ?, ?, ? FROM log_view WHERE id=?`, string(b), core.Now(), c.Person.Name, id); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM log_view_version WHERE view=?1 AND version<=(SELECT version FROM log_view WHERE id=?1)-?2`, id, keptVersions)
		return err
	})
}

type ViewVersion struct {
	Version int    `json:"version"`
	At      string `json:"at"`
	By      string `json:"by"`
	ViewSpec
}

func (m *Module) viewVersions(c *core.Ctx, in idIn) ([]ViewVersion, error) {
	v, err := m.oneView(c, in.ID, false)
	if err != nil {
		return nil, err
	}
	rows, err := m.k.DB().QueryContext(c, `SELECT version,at,person,spec FROM log_view_version WHERE view=? ORDER BY version DESC`, v.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ViewVersion{}
	for rows.Next() {
		var x ViewVersion
		var spec string
		if err := rows.Scan(&x.Version, &x.At, &x.By, &spec); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(spec), &x.ViewSpec); err != nil {
			return nil, err
		}
		x.Was = nil
		out = append(out, x)
	}
	return out, rows.Err()
}

type ViewBackIn struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
}

// viewBack makes an earlier version the newest one. Nothing is lost by it.
func (m *Module) viewBack(c *core.Ctx, in ViewBackIn) (*SavedView, error) {
	v, err := m.changeable(c, in.ID, false)
	if err != nil {
		return nil, err
	}
	var raw string
	err = m.k.DB().QueryRowContext(c, `SELECT spec FROM log_view_version WHERE view=? AND version=?`, v.ID, in.Version).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, gone
	}
	var spec ViewSpec
	if err := errors.Join(err, json.Unmarshal([]byte(raw), &spec)); err != nil {
		return nil, err
	}
	c.Note("view", spec.Name)
	c.Note("version", in.Version)
	if err := m.storeView(c, v.ID, false, spec, v.Project, v.Home); err != nil {
		return nil, err
	}
	return m.afterChange(c, v.ID)
}

func (m *Module) changeable(c *core.Ctx, id string, removed bool) (*SavedView, error) {
	v, err := m.oneView(c, id, removed)
	if err != nil {
		return nil, err
	}
	if !v.CanChange {
		return nil, fault.New(403, "LOG-VIEW-OTHER", "This view belongs to somebody else.", "Save it under another name.")
	}
	c.Target = core.Object{Kind: "log-view", ID: v.ID, Name: v.Name, Project: v.Project} // for its history
	return v, nil
}

func (m *Module) viewRemove(c *core.Ctx, in idIn) (*SavedView, error) {
	return m.viewAway(c, in.ID, false, core.Now())
}

func (m *Module) viewRestore(c *core.Ctx, in idIn) (*SavedView, error) {
	return m.viewAway(c, in.ID, true, "")
}

func (m *Module) viewAway(c *core.Ctx, id string, removed bool, at string) (*SavedView, error) {
	v, err := m.changeable(c, id, removed)
	if err != nil {
		return nil, err
	}
	c.Note("view", v.Name)
	v.Was = nil
	return v, m.k.Tx(c, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE log_view SET removed_at=? WHERE id=?`, at, v.ID)
		return err
	})
}
