package fil

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const (
	mostFavourites = 200
	mostRecent     = 100
	mostLabels     = 100
	mostLabelled   = 5000 // items of one label
)

var labelColours = []string{"graphite", "blue", "teal", "green", "amber", "orange", "red", "magenta"}

type favourite struct {
	ID     string `json:"id"`
	Path   Name   `json:"path"`
	Name   string `json:"name"`
	Folder bool   `json:"folder"`
	// Gone: nothing is there any more (FIL-16-E1).
	Gone bool `json:"gone,omitempty"`
	Pos  int  `json:"position"`
}

type recentItem struct {
	Path   Name   `json:"path"`
	At     string `json:"at"`
	Folder bool   `json:"folder,omitempty"`
	Gone   bool   `json:"gone,omitempty"`
}

type projectPlace struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Path Name   `json:"path"`
}

type label struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Colour string `json:"colour"`
	// Project shares the label with everybody who works on it.
	Project     string `json:"project,omitempty"`
	ProjectName string `json:"projectName,omitempty"`
	Count       int    `json:"count"`
	// Mine: this person may change it.
	Mine bool `json:"mine,omitempty"`
}

type marksOut struct {
	Favourites []favourite    `json:"favourites"`
	Projects   []projectPlace `json:"projects"`
	Recent     []recentItem   `json:"recent"`
	Paused     bool           `json:"paused"`
	Labels     []label        `json:"labels"`
}

type favouriteIn struct {
	Path     Name   `json:"path"`
	Name     string `json:"name,omitempty"`
	Position *int   `json:"position,omitempty"`
}

type favouriteChange struct {
	ID       string `json:"id"`
	Path     Name   `json:"path,omitempty"` // a new place
	Name     string `json:"name,omitempty"`
	Position *int   `json:"position,omitempty"`
}

type labelIn struct {
	ID      string `json:"id,omitempty"` // empty: a new one
	Name    string `json:"name"`
	Colour  string `json:"colour"`
	Project string `json:"project,omitempty"`
}

type labelSet struct {
	Label string `json:"label"`
	Paths []Name `json:"paths"`
	On    bool   `json:"on"`
}

type labelledItem struct {
	Path   Name `json:"path"`
	Folder bool `json:"folder,omitempty"`
	Gone   bool `json:"gone,omitempty"`
}

// marks registers FIL-16. All of it lives in NOVA's records; nothing changes
// on the disk. Recent items are only ever given to the person themselves.
func (m *module) marks() {
	k := m.k
	change := func(name string) core.Action {
		return core.Action{Name: name, Feature: "FIL-16", Permission: core.SignedIn, Risk: core.Change, Quiet: true}
	}
	core.Handle(k, core.Action{Name: "files.marks", Feature: "FIL-16", Permission: core.SignedIn}, m.allMarks)
	core.Handle(k, change("files.favourite.add"), m.addFavourite)
	core.Handle(k, change("files.favourite.update"), m.changeFavourite)
	core.Handle(k, change("files.favourite.remove"), func(c *core.Ctx, in undoIn) (struct{}, error) {
		_, err := k.Records.Exec(c, `DELETE FROM fil_favourites WHERE id=? AND person=?`, in.ID, c.Person.ID)
		return struct{}{}, err
	})
	core.Handle(k, change("files.recent.add"), func(c *core.Ctx, in pathIn) (struct{}, error) {
		if err := in.Path.CheckPath(); err != nil {
			return struct{}{}, fault.Invalid("path", "This is not a full path.")
		}
		if !c.May("files.read", ref(in.Path)) {
			return struct{}{}, fault.NotFound()
		}
		return struct{}{}, m.opened(c, c.Person.ID, in.Path)
	})
	core.Handle(k, change("files.recent.clear"), func(c *core.Ctx, _ struct{}) (struct{}, error) {
		_, err := k.Records.Exec(c, `DELETE FROM fil_recent WHERE person=?`, c.Person.ID)
		return struct{}{}, err
	})
	core.Handle(k, change("files.recent.pause"), func(c *core.Ctx, in struct {
		Paused bool `json:"paused"`
	}) (struct{}, error) {
		b, _ := json.Marshal(in.Paused)
		_, err := k.Records.Exec(c, `INSERT INTO fil_prefs VALUES (?,'recent-paused',?) ON CONFLICT DO UPDATE SET value=excluded.value`, c.Person.ID, string(b))
		return struct{}{}, err
	})
	core.Handle(k, change("files.label.save"), m.saveLabel)
	core.Handle(k, change("files.label.remove"), func(c *core.Ctx, in undoIn) (struct{}, error) {
		if _, err := m.ownLabel(c, in.ID); err != nil {
			return struct{}{}, err
		}
		_, err := k.Records.Exec(c, `DELETE FROM fil_labels WHERE id=?`, in.ID)
		return struct{}{}, err
	})
	core.Handle(k, change("files.label.set"), m.setLabel)
	core.Handle(k, core.Action{Name: "files.label.items", Feature: "FIL-16", Permission: core.SignedIn}, m.labelItems)
	core.Handle(k, core.Action{Name: "files.labelled", Feature: "FIL-16", Permission: core.SignedIn}, m.labelled)

	k.On("file.renamed", m.followRename)
	k.On("file.moved", m.followMove)
	// A file that was saved here was worked on.
	k.On("file.saved", func(ctx context.Context, e core.Event) {
		if p, err := safefs.FromWire(e.Object.ID); err == nil && e.Person != "" && p.CheckPath() == nil {
			if err := m.opened(ctx, e.Person, p); err != nil {
				m.k.Log.Warn("recent item was not noted", "err", err)
			}
		}
	})
	k.On("person.removed", func(ctx context.Context, e core.Event) {
		err := m.k.Tx(ctx, func(tx *sql.Tx) error {
			var errs []error
			for _, q := range []string{`DELETE FROM fil_favourites WHERE person=?`, `DELETE FROM fil_recent WHERE person=?`, `DELETE FROM fil_labels WHERE person=? AND project=''`, `DELETE FROM fil_rights WHERE person=?`} {
				_, err := tx.Exec(q, e.Object.ID)
				errs = append(errs, err)
			}
			return errors.Join(errs...)
		})
		if err != nil {
			m.k.Log.Error("favourites of a removed person could not be removed", "err", err)
		}
	})
	k.On("project.deleted", func(ctx context.Context, e core.Event) {
		if _, err := m.k.Records.Exec(ctx, `DELETE FROM fil_labels WHERE project=?`, e.Object.ID); err != nil {
			m.k.Log.Error("labels of a removed project could not be removed", "err", err)
		}
	})
}

// opened notes a recent item, unless the person has paused that.
func (m *module) opened(ctx context.Context, person string, p Name) error {
	return m.k.Tx(ctx, func(tx *sql.Tx) error {
		if paused, err := pausedFor(tx, person); err != nil || paused {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO fil_recent VALUES (?,?,?) ON CONFLICT DO UPDATE SET at=excluded.at`, person, p.Wire(), m.now().UTC().Format(time.RFC3339Nano)); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM fil_recent WHERE person=?1 AND path NOT IN (SELECT path FROM fil_recent WHERE person=?1 ORDER BY at DESC LIMIT ?2)`, person, mostRecent)
		return err
	})
}

type row interface {
	QueryRow(q string, args ...any) *sql.Row
}

func pausedFor(db row, person string) (bool, error) {
	var v string
	err := db.QueryRow(`SELECT value FROM fil_prefs WHERE person=? AND kind='recent-paused'`, person).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return v == "true", err
}

// there asks the worker which places still exist. Without an answer nothing is
// called gone.
func (m *module) there(c *core.Ctx, paths []Name) map[Name]filapi.Exists {
	out := map[Name]filapi.Exists{}
	for _, p := range paths {
		out[p] = filapi.Exists{Path: p, Is: true}
	}
	for l := range slices.Chunk(paths, 500) {
		found, err := core.Call[[]filapi.Exists](c, c.Worker(), "fil.exist", filapi.PathsIn{Paths: l})
		if err != nil {
			m.k.Log.Warn("remembered places could not be looked at", "err", err)
			break
		}
		for _, e := range found {
			out[e.Path] = e
		}
	}
	return out
}

func (m *module) allMarks(c *core.Ctx, _ struct{}) (*marksOut, error) {
	out := &marksOut{Favourites: []favourite{}, Projects: []projectPlace{}, Recent: []recentItem{}, Labels: []label{}}
	var ask []Name
	rows, err := m.k.DB().QueryContext(c, `SELECT id, path, name, folder, pos FROM fil_favourites WHERE person=? ORDER BY pos, name`, c.Person.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var f favourite
		var wire string
		if err := rows.Scan(&f.ID, &wire, &f.Name, &f.Folder, &f.Pos); err != nil {
			return nil, err
		}
		// Outside of the present rights it is not shown, and comes back with
		// them.
		if f.Path, err = safefs.FromWire(wire); err != nil || !c.May("files.read", ref(f.Path)) {
			continue
		}
		ask = append(ask, f.Path)
		out.Favourites = append(out.Favourites, f)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	recent, err := m.k.DB().QueryContext(c, `SELECT path, at FROM fil_recent WHERE person=? ORDER BY at DESC`, c.Person.ID)
	if err != nil {
		return nil, err
	}
	defer recent.Close()
	for recent.Next() {
		var r recentItem
		var wire string
		if err := recent.Scan(&wire, &r.At); err != nil {
			return nil, err
		}
		if r.Path, err = safefs.FromWire(wire); err != nil || !c.May("files.read", ref(r.Path)) {
			continue
		}
		ask = append(ask, r.Path)
		out.Recent = append(out.Recent, r)
	}
	if err := recent.Err(); err != nil {
		return nil, err
	}
	if len(ask) > 0 {
		is := m.there(c, ask)
		for i := range out.Favourites {
			f := &out.Favourites[i]
			if e := is[f.Path]; !e.Is {
				f.Gone = true
			} else if e.Ident != "" {
				f.Folder = e.Folder
			}
		}
		for i := range out.Recent {
			r := &out.Recent[i]
			r.Gone, r.Folder = !is[r.Path].Is, is[r.Path].Folder
		}
	}
	if w, ok := m.where(); ok {
		for _, p := range w.All() {
			if d := w.Folder(p.ID); d != "" && c.MayIn("files.read", p.ID) {
				out.Projects = append(out.Projects, projectPlace{ID: p.ID, Name: p.Name, Path: Name(d)})
			}
		}
	}
	slices.SortFunc(out.Projects, func(a, b projectPlace) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	if out.Labels, err = m.labels(c); err != nil {
		return nil, err
	}
	out.Paused, err = pausedFor(m.k.DB(), c.Person.ID)
	return out, err
}

func markName(s string, longest int) (string, error) {
	s = strings.TrimSpace(s)
	if n := utf8.RuneCountInString(s); n == 0 || n > longest || strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return "", fault.Invalid("name", "Enter a name of 1 to 60 characters.")
	}
	return s, nil
}

func (m *module) addFavourite(c *core.Ctx, in favouriteIn) (*favourite, error) {
	if err := in.Path.CheckPath(); err != nil {
		return nil, fault.Invalid("path", "This is not a full path.")
	}
	if !c.May("files.read", ref(in.Path)) {
		return nil, fault.NotFound()
	}
	f := &favourite{ID: core.NewID(), Path: in.Path, Name: in.Name}
	if f.Name == "" {
		f.Name = in.Path.Base().Display()
		if r := []rune(f.Name); len(r) > 60 {
			f.Name = string(r[:59]) + "…"
		}
	}
	var err error
	if f.Name, err = markName(f.Name, 60); err != nil {
		return nil, err
	}
	e := m.there(c, []Name{in.Path})[in.Path]
	if !e.Is {
		return nil, fault.Spec("FIL-16-E1")
	}
	f.Folder = e.Folder
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		var n, last int
		if err := tx.QueryRow(`SELECT count(*), coalesce(max(pos),-1) FROM fil_favourites WHERE person=?`, c.Person.ID).Scan(&n, &last); err != nil {
			return err
		}
		if n >= mostFavourites {
			return fault.New(409, "FIL-FAVOURITES-FULL", "There are already 200 favourites.", "Remove one that you no longer need.")
		}
		f.Pos = last + 1
		if p := in.Position; p != nil && *p >= 0 && *p <= last {
			f.Pos = *p
			if _, err := tx.Exec(`UPDATE fil_favourites SET pos=pos+1 WHERE person=? AND pos>=?`, c.Person.ID, f.Pos); err != nil {
				return err
			}
		}
		r, err := tx.Exec(`INSERT OR IGNORE INTO fil_favourites VALUES (?,?,?,?,?,?)`, f.ID, c.Person.ID, f.Path.Wire(), f.Name, f.Folder, f.Pos)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return fault.New(409, "FIL-FAVOURITE-TWICE", "This is already one of your favourites.", "Look for it in the side list.")
		}
		return nil
	})
	return f, err
}

func (m *module) changeFavourite(c *core.Ctx, in favouriteChange) (struct{}, error) {
	var err error
	if in.Name != "" {
		if in.Name, err = markName(in.Name, 60); err != nil {
			return struct{}{}, err
		}
	}
	var folder bool
	if in.Path != "" {
		if in.Path.CheckPath() != nil {
			return struct{}{}, fault.Invalid("path", "This is not a full path.")
		}
		if !c.May("files.read", ref(in.Path)) {
			return struct{}{}, fault.NotFound()
		}
		e := m.there(c, []Name{in.Path})[in.Path]
		if !e.Is {
			return struct{}{}, fault.Spec("FIL-16-E1")
		}
		folder = e.Folder
	}
	return struct{}{}, m.k.Tx(c, func(tx *sql.Tx) error {
		var pos int
		err := tx.QueryRow(`SELECT pos FROM fil_favourites WHERE id=? AND person=?`, in.ID, c.Person.ID).Scan(&pos)
		if errors.Is(err, sql.ErrNoRows) {
			return fault.NotFound()
		}
		if err == nil && in.Name != "" {
			_, err = tx.Exec(`UPDATE fil_favourites SET name=? WHERE id=?`, in.Name, in.ID)
		}
		if err == nil && in.Path != "" {
			// If the new place is a favourite already, one of the two is enough.
			if _, err = tx.Exec(`DELETE FROM fil_favourites WHERE person=? AND path=? AND id<>?`, c.Person.ID, in.Path.Wire(), in.ID); err == nil {
				_, err = tx.Exec(`UPDATE fil_favourites SET path=?, folder=? WHERE id=?`, in.Path.Wire(), folder, in.ID)
			}
		}
		if err == nil && in.Position != nil {
			to := max(0, *in.Position)
			if to > pos {
				_, err = tx.Exec(`UPDATE fil_favourites SET pos=pos-1 WHERE person=? AND pos>? AND pos<=?`, c.Person.ID, pos, to)
			} else {
				_, err = tx.Exec(`UPDATE fil_favourites SET pos=pos+1 WHERE person=? AND pos>=? AND pos<?`, c.Person.ID, to, pos)
			}
			if err == nil {
				_, err = tx.Exec(`UPDATE fil_favourites SET pos=? WHERE id=?`, to, in.ID)
			}
		}
		return err
	})
}

// Labels.

// seesLabel: a personal label belongs to one person, a shared one to everybody
// who may read the files of its project.
func seesLabel(c *core.Ctx, person, project string) bool {
	if project == "" {
		return person == c.Person.ID
	}
	return c.MayIn("files.read", project)
}

func changesLabel(c *core.Ctx, person, project string) bool {
	if project == "" {
		return person == c.Person.ID
	}
	return c.MayIn("files.write", project)
}

func (m *module) labels(c *core.Ctx) ([]label, error) {
	rows, err := m.k.DB().QueryContext(c, `SELECT id, person, project, name, colour, (SELECT count(*) FROM fil_labelled WHERE label=id) FROM fil_labels ORDER BY project<>'', name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := map[string]string{}
	if w, ok := m.where(); ok {
		for _, p := range w.All() {
			names[p.ID] = p.Name
		}
	}
	out := []label{}
	for rows.Next() {
		var l label
		var person string
		if err := rows.Scan(&l.ID, &person, &l.Project, &l.Name, &l.Colour, &l.Count); err != nil {
			return nil, err
		}
		if seesLabel(c, person, l.Project) {
			l.ProjectName, l.Mine = names[l.Project], changesLabel(c, person, l.Project)
			out = append(out, l)
		}
	}
	return out, rows.Err()
}

// ownLabel returns the project of a label that the person may change.
func (m *module) ownLabel(c *core.Ctx, id string) (project string, err error) {
	var person string
	err = m.k.DB().QueryRowContext(c, `SELECT person, project FROM fil_labels WHERE id=?`, id).Scan(&person, &project)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !changesLabel(c, person, project) {
		return "", fault.NotFound()
	}
	return project, err
}

func (m *module) saveLabel(c *core.Ctx, in labelIn) (*label, error) {
	name, err := markName(in.Name, 40)
	if err != nil {
		return nil, fault.Invalid("name", "Enter a name of 1 to 40 characters.")
	}
	if !slices.Contains(labelColours, in.Colour) {
		return nil, fault.Invalid("colour", "Choose one of the offered colours.")
	}
	if in.ID != "" {
		if in.Project, err = m.ownLabel(c, in.ID); err != nil {
			return nil, err
		}
	} else if in.Project != "" {
		if w, ok := m.where(); !ok || w.Folder(in.Project) == "" || !c.MayIn("files.write", in.Project) {
			return nil, fault.NotFound()
		}
	}
	l := &label{ID: in.ID, Name: name, Colour: in.Colour, Project: in.Project, Mine: true}
	return l, m.k.Tx(c, func(tx *sql.Tx) error {
		// Two labels with one name could not be told apart.
		who, arg := "person", c.Person.ID
		if in.Project != "" {
			who, arg = "project", in.Project
		}
		var n, same int
		if err := tx.QueryRow(`SELECT count(*), coalesce(sum(name=? COLLATE NOCASE AND id<>?),0) FROM fil_labels WHERE `+who+`=? AND (project='')=?`, name, in.ID, arg, in.Project == "").Scan(&n, &same); err != nil {
			return err
		}
		if same > 0 {
			return fault.New(409, "FIL-LABEL-TAKEN", "There is already a label with this name.", "Use that one, or choose another name.")
		}
		if in.ID != "" {
			_, err := tx.Exec(`UPDATE fil_labels SET name=?, colour=? WHERE id=?`, name, in.Colour, in.ID)
			return err
		}
		if n >= mostLabels {
			return fault.New(409, "FIL-LABELS-FULL", "There are already 100 labels.", "Remove one that you no longer need.")
		}
		l.ID = core.NewID()
		_, err := tx.Exec(`INSERT INTO fil_labels VALUES (?,?,?,?,?)`, l.ID, c.Person.ID, in.Project, name, in.Colour)
		return err
	})
}

func (m *module) setLabel(c *core.Ctx, in labelSet) (struct{}, error) {
	if len(in.Paths) == 0 || len(in.Paths) > 1000 {
		return struct{}{}, fault.Invalid("paths", "Choose 1 to 1,000 items.")
	}
	project, err := m.ownLabel(c, in.Label)
	if err != nil {
		return struct{}{}, err
	}
	w, ok := m.where()
	for _, p := range in.Paths {
		if p.CheckPath() != nil {
			return struct{}{}, fault.Invalid("paths", "This is not a full path.")
		}
		if !c.May("files.read", ref(p)) {
			return struct{}{}, fault.NotFound()
		}
		if project != "" && in.On {
			at, found := core.Object{}, false
			if ok {
				at, found = w.Of(string(p))
			}
			if !found || at.ID != project {
				return struct{}{}, fault.New(409, "FIL-LABEL-ELSEWHERE", "This label belongs to a project, and the item is not in it.", "Use a label of your own for this item.")
			}
		}
	}
	return struct{}{}, m.k.Tx(c, func(tx *sql.Tx) error {
		for _, p := range in.Paths {
			q := `DELETE FROM fil_labelled WHERE label=? AND path=?`
			if in.On {
				q = `INSERT OR IGNORE INTO fil_labelled VALUES (?,?)`
			}
			if _, err := tx.Exec(q, in.Label, p.Wire()); err != nil {
				return err
			}
		}
		var n int
		if err := tx.QueryRow(`SELECT count(*) FROM fil_labelled WHERE label=?`, in.Label).Scan(&n); err != nil {
			return err
		}
		if in.On && n > mostLabelled {
			return fault.New(409, "FIL-LABEL-FULL", "A label can hold 5,000 items.", "Use a second label, or label the folder instead of its files.")
		}
		return nil
	})
}

func (m *module) labelItems(c *core.Ctx, in undoIn) ([]labelledItem, error) {
	var person, project string
	err := m.k.DB().QueryRowContext(c, `SELECT person, project FROM fil_labels WHERE id=?`, in.ID).Scan(&person, &project)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !seesLabel(c, person, project) {
		return nil, fault.NotFound()
	}
	if err != nil {
		return nil, err
	}
	rows, err := m.k.DB().QueryContext(c, `SELECT path FROM fil_labelled WHERE label=? ORDER BY path`, in.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []labelledItem{}
	ask := []Name{}
	for rows.Next() {
		var wire string
		if err := rows.Scan(&wire); err != nil {
			return nil, err
		}
		if p, err := safefs.FromWire(wire); err == nil && c.May("files.read", ref(p)) {
			out, ask = append(out, labelledItem{Path: p}), append(ask, p)
		}
	}
	if err := rows.Err(); err != nil || len(out) == 0 {
		return out, err
	}
	is := m.there(c, ask)
	for i := range out {
		e := is[out[i].Path]
		out[i].Folder, out[i].Gone = e.Folder, !e.Is
	}
	return out, nil
}

// labelled gives the labels of the items in one folder.
func (m *module) labelled(c *core.Ctx, in pathIn) (map[string][]string, error) {
	if in.Path.CheckPath() != nil {
		return nil, fault.Invalid("path", "This is not a full path.")
	}
	if !c.May("files.read", ref(in.Path)) {
		return nil, fault.NotFound()
	}
	folder := strings.TrimSuffix(in.Path.Wire(), "/") + "/"
	rows, err := m.k.DB().QueryContext(c, `SELECT i.path, l.id, l.person, l.project FROM fil_labelled i JOIN fil_labels l ON l.id=i.label
		WHERE i.path > ?1 AND i.path < ?2 ORDER BY l.name COLLATE NOCASE`, folder, strings.TrimSuffix(folder, "/")+"0")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var path, id, person, project string
		if err := rows.Scan(&path, &id, &person, &project); err != nil {
			return nil, err
		}
		// Functions of SQLite stop at U+0000, which names can hold.
		name := strings.TrimPrefix(path, folder)
		if !strings.Contains(name, "/") && seesLabel(c, person, project) {
			out[name] = append(out[name], id)
		}
	}
	return out, rows.Err()
}

// Following renames that happen in NOVA.

type step struct{ from, to string }

func wireOf(v any) string {
	switch x := v.(type) {
	case Name:
		return x.Wire()
	case string:
		return x
	}
	return ""
}

func (m *module) followRename(ctx context.Context, e core.Event) {
	var l []step
	items, _ := e.Data["items"].([]core.Data)
	for _, i := range items {
		l = append(l, step{wireOf(i["from"]), wireOf(i["to"])})
	}
	m.follow(ctx, l)
}

func (m *module) followMove(ctx context.Context, e core.Event) {
	if copied, _ := e.Data["copy"].(bool); copied {
		return
	}
	from, _ := e.Data["sources"].([]Name)
	to, _ := e.Data["new"].([]Name)
	if from == nil && to == nil { // one item, taken back
		m.follow(ctx, []step{{wireOf(e.Data["from"]), wireOf(e.Data["to"])}})
		return
	}
	var l []step
	for i, f := range from {
		switch j := slices.IndexFunc(to, func(t Name) bool { return t.Base() == f.Base() }); {
		case j >= 0:
			l = append(l, step{f.Wire(), to[j].Wire()})
		case len(from) == len(to):
			l = append(l, step{f.Wire(), to[i].Wire()}) // it got another name there
		}
	}
	m.follow(ctx, l)
}

// follow changes remembered places. Names can be exchanged in one step, so
// everything goes to a place in between first, which no path can have.
func (m *module) follow(ctx context.Context, l []step) {
	l = slices.DeleteFunc(l, func(s step) bool { return s.from == "" || s.to == "" || s.from == s.to })
	if len(l) == 0 {
		return
	}
	err := m.k.Tx(ctx, func(tx *sql.Tx) error {
		for _, t := range []string{"fil_favourites", "fil_recent", "fil_labelled"} {
			news := map[string]string{}
			for _, s := range l {
				paths, err := column(tx, `SELECT DISTINCT path FROM `+t+` WHERE path=? OR path>? AND path<?`, s.from, s.from+"/", s.from+"0")
				if err != nil {
					return err
				}
				for _, p := range paths {
					news[p] = s.to + strings.TrimPrefix(p, s.from)
				}
			}
			i, between := 0, map[string]string{}
			for p, to := range news {
				i++
				tmp := fmt.Sprintf("\x01%d", i)
				between[tmp] = to
				if _, err := tx.Exec(`UPDATE `+t+` SET path=? WHERE path=?`, tmp, p); err != nil { //nolint:gosec // names from the list above
					return err
				}
			}
			for tmp, to := range between {
				if _, err := tx.Exec(`UPDATE OR REPLACE `+t+` SET path=? WHERE path=?`, to, tmp); err != nil { //nolint:gosec // names from the list above
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		m.k.Log.Error("favourites could not follow a renamed item", "err", err)
	}
}

func column(tx *sql.Tx, q string, args ...any) ([]string, error) {
	rows, err := tx.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
