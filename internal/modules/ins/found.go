package ins

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
	scan "github.com/nova-desktop/nova/internal/worker/ins"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// What the search found (INS-13). Nothing here changes the server: adopting
// writes a reference, and only the module that owns a thing writes about it.

// foundStep is the second step of the records: references to adopted things,
// and what a person does not want to see again.
const foundStep = `
CREATE TABLE ins_adopted (
  key TEXT PRIMARY KEY, kind TEXT NOT NULL CHECK (kind IN ('projects','websites','containers','databases','services','schedules')),
  name TEXT NOT NULL, location TEXT NOT NULL,
  project TEXT NOT NULL,                     -- in which it was placed, or ''
  made INTEGER NOT NULL CHECK (made IN (0,1)), -- the entry of the project began here
  person TEXT NOT NULL, at TEXT NOT NULL
) STRICT;
CREATE INDEX ins_adopted_project ON ins_adopted(project);
CREATE TABLE ins_ignored (person TEXT NOT NULL, key TEXT NOT NULL, at TEXT NOT NULL, PRIMARY KEY (person, key)) STRICT;
`

const setFound = "ins.adoption-on-first-run"

// Kinds of things that are looked for.
const (
	projects   = "projects"
	websites   = "websites"
	containers = "containers"
	databases  = "databases"
	services   = "services"
	schedules  = "schedules"
)

var (
	allKinds  = []string{projects, websites, containers, databases, services, schedules}
	allPlaces = []string{"home", "web", "folders"}
)

const (
	soon      = 3 * time.Second // then a person is told that it takes longer
	keepScan  = 30 * time.Minute
	scansEach = 3 // of one person, for windows with other choices
	keyMax    = 1200
	ignoreMax = 5000 // of one person
)

// FindIn is where to look and what for.
type FindIn struct {
	Where   []string      `json:"where,omitempty"`   // home, web, folders; home and web without a choice
	Folders []safefs.Name `json:"folders,omitempty"` // with "folders"
	Kinds   []string      `json:"kinds,omitempty"`   // all without a choice
}

func (in *FindIn) check() error {
	if len(in.Where) == 0 {
		in.Where = []string{"home", "web"}
	}
	if len(in.Kinds) == 0 {
		in.Kinds = allKinds
	}
	tidy := func(l, all []string, field, says string) ([]string, error) {
		out := []string{}
		for _, x := range all {
			if slices.Contains(l, x) {
				out = append(out, x)
			}
		}
		if len(out) != len(l) {
			return nil, fault.Invalid(field, says)
		}
		return out, nil
	}
	var err error
	if in.Where, err = tidy(in.Where, allPlaces, "where", "Choose home folders, web folders or chosen folders."); err != nil {
		return err
	}
	if in.Kinds, err = tidy(in.Kinds, allKinds, "kinds", "Choose projects, websites, containers, databases, services or schedules."); err != nil {
		return err
	}
	chosen := slices.Contains(in.Where, "folders")
	switch {
	case chosen && len(in.Folders) == 0:
		return fault.Invalid("folders", "Choose at least one folder.")
	case !chosen && len(in.Folders) > 0:
		return fault.Invalid("where", "Choose “chosen folders” for folders of your own choice.")
	case len(in.Folders) > 20:
		return fault.Invalid("folders", "Choose at most 20 folders.")
	}
	for _, n := range in.Folders {
		if n.CheckPath() != nil {
			return fault.Invalid("folders", "Write the whole path of the folder.")
		}
		if scan.System(n) {
			return fault.Invalid("folders", "“"+n.Display()+"” belongs to the system. Choose a folder with your own things.")
		}
	}
	return nil
}

func (in FindIn) mark() string { b, _ := json.Marshal(in); return string(b) }

// search is one search of one person. It goes on without a window.
type search struct {
	in      FindIn
	session string
	began   time.Time
	stop    context.CancelFunc

	mu      sync.Mutex
	f       facts
	over    bool          // nothing more comes
	dropped bool          // another search took its place
	ended   bool          // with its session
	news    chan struct{} // closed at the next change
}

func (s *search) change(fn func(*facts)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if fn != nil {
		fn(&s.f)
	}
	close(s.news)
	s.news = make(chan struct{})
}

type finder struct {
	mu    sync.Mutex
	scans map[string][]*search // by person
	hooks []func()             // told when a reference comes or goes
	refs  map[string]string    // project by key, nil until somebody asks
	soon  time.Duration
}

func (m *Module) registerFound() error {
	if err := m.k.Setting(core.SettingDef{Key: setFound, Kind: core.Bool, Default: true}); err != nil {
		return err
	}
	m.find = &finder{scans: map[string][]*search{}, soon: soon}
	core.Stream(m.k, core.Action{Name: "ins.found.watch", Feature: "INS-13"}, m.watchFound)
	core.Handle(m.k, core.Action{Name: "ins.found.again", Feature: "INS-13"}, func(c *core.Ctx, _ struct{}) (struct{}, error) {
		m.find.drop(func(person string, _ *search) bool { return person == c.Person.ID })
		return struct{}{}, nil
	})
	// These write references, so they leave a record although the search itself
	// does not.
	core.Handle(m.k, core.Action{Name: "ins.found.adopt", Feature: "INS-13", Risk: core.Change, Timeout: 2 * time.Minute}, m.adoptFound)
	core.Handle(m.k, core.Action{Name: "ins.found.release", Feature: "INS-13", Risk: core.Change}, m.releaseFound)
	core.Handle(m.k, core.Action{Name: "ins.found.ignore", Feature: "INS-13", Risk: core.Change, Quiet: true}, m.ignoreFound)
	m.k.Provide("ins.found", Found{m})
	m.k.OnSessionEnd(func(session string) {
		m.find.drop(func(_ string, s *search) bool {
			if s.session != session {
				return false
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			s.ended = true
			return true
		})
	})
	m.k.Every(time.Minute, func(context.Context) {
		m.find.drop(func(_ string, s *search) bool { return time.Since(s.began) > keepScan })
	})
	m.k.On("project.deleted", func(ctx context.Context, e core.Event) {
		if e.Object.ID == "" {
			return
		}
		if _, err := m.k.Records.Exec(ctx, `DELETE FROM ins_adopted WHERE project = ?`, e.Object.ID); err != nil {
			m.k.Log.Warn("references of a deleted project stayed", "project", e.Object.ID, "err", err)
			return
		}
		m.find.tell()
	})
	return nil
}

func (f *finder) drop(which func(person string, s *search) bool) {
	f.mu.Lock()
	var gone []*search
	for p, l := range f.scans {
		left := []*search{}
		for _, s := range l {
			if which(p, s) {
				gone = append(gone, s)
			} else {
				left = append(left, s)
			}
		}
		if f.scans[p] = left; len(left) == 0 {
			delete(f.scans, p)
		}
	}
	f.mu.Unlock()
	for _, s := range gone {
		s.end()
	}
}

func (s *search) end() {
	s.stop()
	s.mu.Lock()
	s.dropped = true
	s.mu.Unlock()
	s.change(nil)
}

// tell wakes all windows and modules after a reference came or went.
func (f *finder) tell() {
	f.mu.Lock()
	f.refs = nil
	all, hooks := []*search{}, slices.Clone(f.hooks)
	for _, l := range f.scans {
		all = append(all, l...)
	}
	f.mu.Unlock()
	for _, s := range all {
		s.change(nil)
	}
	for _, fn := range hooks {
		fn()
	}
}

// searchFor joins the search with these choices, or begins it.
func (m *Module) searchFor(c *core.Ctx, in FindIn) *search {
	f := m.find
	f.mu.Lock()
	l := f.scans[c.Person.ID]
	for _, s := range l {
		if s.in.mark() == in.mark() {
			f.mu.Unlock()
			return s
		}
	}
	// It lives longer than this window, but not longer than the session.
	ctx, stop := context.WithCancel(context.WithoutCancel(c))
	s := &search{in: in, began: time.Now(), stop: stop, news: make(chan struct{})}
	if c.Session != nil {
		s.session = c.Session.ID
	}
	var old *search
	if l = append(l, s); len(l) > scansEach {
		old, l = l[0], l[1:]
	}
	f.scans[c.Person.ID] = l
	f.mu.Unlock()
	if old != nil {
		old.end()
	}
	run, token := c.With(ctx), c.Token()
	m.k.Go(func(root context.Context) {
		defer context.AfterFunc(root, stop)()
		m.gather(run, token, s)
	})
	return s
}

func (m *Module) watchFound(c *core.Ctx, in FindIn, out *rpc.Stream) error {
	if err := in.check(); err != nil {
		return err
	}
	var s *search
	last := ""
	for seq := 1; ; {
		if s == nil {
			s = m.searchFor(c, in)
		}
		s.mu.Lock()
		f, over, dropped, ended, news := s.f.copy(), s.over, s.dropped, s.ended, s.news
		s.mu.Unlock()
		if ended {
			return core.ErrWithdrawn
		}
		if dropped {
			s = nil
			if err := c.Err(); err != nil {
				return err
			}
			continue
		}
		v, err := m.viewFound(c, f)
		if err != nil {
			return err
		}
		v.Done = over
		if late := time.Since(s.began); !over && late >= m.find.soon {
			v.Late = fault.Spec("INS-13-E1")
		}
		b, _ := json.Marshal(v)
		if string(b) != last {
			last = string(b)
			v.Seq = seq
			seq++
			if err := out.Send(v); err != nil {
				return err
			}
		}
		var wake <-chan time.Time
		if !over && v.Late == nil {
			wake = time.After(m.find.soon - time.Since(s.began))
		}
		select {
		case <-c.Done():
			return c.Err()
		case <-news:
			// Results come in bunches.
			select {
			case <-c.Done():
				return c.Err()
			case <-time.After(150 * time.Millisecond):
			}
		case <-wake:
		}
	}
}

// ---- references ------------------------------------------------------------------

// Ref names a project.
type Ref struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type adopted struct {
	project string
	made    bool
}

type places interface {
	Of(path string) (core.Object, bool)
	Folder(project string) string
	All() []core.Object
}

func (m *Module) places() (places, bool) { return core.Use[places](m.k, "prj.where") }

// named gives the names of the projects that the person may see.
func (m *Module) named(c *core.Ctx) map[string]string {
	out := map[string]string{}
	if w, ok := m.places(); ok {
		for _, o := range w.All() {
			if c.Sees(o) {
				out[o.ID] = o.Name
			}
		}
	}
	return out
}

func (m *Module) references(ctx context.Context) (map[string]adopted, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT key, project, made FROM ins_adopted`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]adopted{}
	w, known := m.places()
	for rows.Next() {
		var k string
		var a adopted
		if err := rows.Scan(&k, &a.project, &a.made); err != nil {
			return nil, err
		}
		if a.project != "" && known && w.Folder(a.project) == "" {
			continue // its project went while nobody listened
		}
		out[k] = a
	}
	return out, rows.Err()
}

func (m *Module) ignoredBy(ctx context.Context, person string) (map[string]bool, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT key FROM ins_ignored WHERE person = ?`, person)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		out[k] = true
	}
	return out, rows.Err()
}

func (m *Module) viewFound(c *core.Ctx, f facts) (View, error) {
	refs, err := m.references(c)
	if err != nil {
		return View{}, err
	}
	ignored, err := m.ignoredBy(c, c.Person.ID)
	if err != nil {
		return View{}, err
	}
	v := join(f)
	names := m.named(c)
	w, known := m.places()
	for i := range v.Items {
		x := &v.Items[i]
		a, is := refs[x.Key]
		x.Adopted, x.Ignored = is, ignored[x.Key]
		id := a.project
		if x.Kind == projects && !is && known {
			if o, ok := w.Of(x.Location); ok && w.Folder(o.ID) == x.Location {
				id = o.ID // it was brought in another way
			}
		}
		if n, ok := names[id]; ok {
			x.Project = &Ref{id, n}
		}
	}
	return v, nil
}

// sighted finds a thing in what this person's searches have shown. Names and
// places always come from there and never from the browser.
func (m *Module) sighted(c *core.Ctx, keys ...string) (View, error) {
	m.find.mu.Lock()
	l := slices.Clone(m.find.scans[c.Person.ID])
	m.find.mu.Unlock()
	slices.Reverse(l)
	for _, s := range l {
		s.mu.Lock()
		f := s.f.copy()
		s.mu.Unlock()
		v, err := m.viewFound(c, f)
		if err != nil {
			return v, err
		}
		if !slices.ContainsFunc(keys, func(k string) bool { return v.item(k) == nil }) {
			return v, nil
		}
	}
	return View{}, fault.New(409, "INS-FOUND-OLD", "This is no longer among the things that were found.", "Search again.")
}

type keyIn struct {
	Key string `json:"key"`
}

func (in keyIn) Object() core.Object {
	kind, place, _ := strings.Cut(in.Key, ":")
	if len(place) > 300 || !slices.Contains(allKinds, kind) {
		return core.Object{Kind: "resource"}
	}
	return core.Object{Kind: "resource", ID: in.Key, Name: safefs.Name(place).Display()}
}

// AdoptIn names one thing. With are related things that come along.
type AdoptIn struct {
	keyIn
	With []string `json:"with,omitempty"`
}

// AdoptOut tells where it went.
type AdoptOut struct {
	Adopted []string `json:"adopted"` // keys
	Project *Ref     `json:"project,omitempty"`
}

func (m *Module) adoptFound(c *core.Ctx, in AdoptIn) (AdoptOut, error) {
	out := AdoptOut{Adopted: []string{}}
	if len(in.With) > 200 {
		return out, fault.Invalid("with", "These are too many at once.")
	}
	v, err := m.sighted(c, append([]string{in.Key}, in.With...)...)
	if err != nil {
		return out, err
	}
	x := v.item(in.Key)
	for _, k := range in.With {
		if !slices.Contains(x.With, k) {
			return out, fault.Invalid("with", "This does not belong to it.")
		}
	}
	made := false
	switch {
	case x.Project != nil:
		out.Project = x.Project
	case x.Kind == projects:
		if out.Project, made, err = m.bring(c, x); err != nil {
			return out, err
		}
	default:
		// A part goes to the project it belongs to, if that is here already.
		for i := range v.Items {
			if p := &v.Items[i]; p.Kind == projects && p.Project != nil && slices.Contains(p.With, x.Key) {
				out.Project = p.Project
				break
			}
		}
	}
	id := ""
	if out.Project != nil {
		id = out.Project.ID
	}
	done := []*Item{}
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		out.Adopted, done = []string{}, nil
		for _, k := range append([]string{in.Key}, in.With...) {
			y := v.item(k)
			if y.Adopted {
				continue
			}
			r, err := tx.ExecContext(c, `INSERT INTO ins_adopted (key, kind, name, location, project, made, person, at) VALUES (?,?,?,?,?,?,?,?) ON CONFLICT DO NOTHING`,
				y.Key, y.Kind, y.Name, y.Location, id, made && k == in.Key, c.Person.ID, core.Now())
			if err != nil {
				return err
			}
			if n, _ := r.RowsAffected(); n > 0 {
				done = append(done, y)
				out.Adopted = append(out.Adopted, y.Key)
			}
			if _, err := tx.ExecContext(c, `DELETE FROM ins_ignored WHERE person = ? AND key = ?`, c.Person.ID, y.Key); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	c.Note("kind", x.Kind)
	c.Note("count", len(done))
	for _, y := range done {
		c.EmitFor("resource.adopted", core.Object{Kind: "resource", ID: y.Key, Name: y.Name, Project: id}, core.Data{"kind": y.Kind, "location": y.Location, "project": id})
	}
	m.find.tell()
	return out, nil
}

// wish does an action of another module as this person, with all its checks.
func wish[T any](c *core.Ctx, token, action string, in any) (out T, err error) {
	raw, err := json.Marshal(in)
	if err != nil {
		return out, err
	}
	res, err := c.K.Do(c, core.Wish{Token: token, Action: action, Input: raw, Meta: c.Meta})
	if err != nil {
		return out, err
	}
	b, err := json.Marshal(res)
	if err != nil {
		return out, err
	}
	return out, json.Unmarshal(b, &out)
}

// bring lets PRJ make the entry for a folder. made: there was none before.
func (m *Module) bring(c *core.Ctx, x *Item) (r *Ref, made bool, err error) {
	o, err := wish[struct {
		Projects []string `json:"projects"`
	}](c, c.Token(), "projects.import", map[string]any{"source": "folder", "dir": safefs.Name(x.Location), "split": "one"})
	id := ""
	if f := (*fault.Fault)(nil); errors.As(err, &f) && f.Code == "PRJ-EXISTS" {
		id, _ = f.Data["project"].(string)
	} else if err != nil {
		return nil, false, err
	} else if len(o.Projects) > 0 {
		id, made = o.Projects[0], true
	}
	n, ok := m.named(c)[id]
	if !ok {
		return nil, false, fault.New(409, "INS-FOUND-OLD", "This project could not be taken over.", "Search again.")
	}
	return &Ref{id, n}, made, nil
}

type releaseOut struct {
	Released int `json:"released"`
}

// releaseFound removes references. The things themselves stay as they are.
func (m *Module) releaseFound(c *core.Ctx, in keyIn) (out releaseOut, err error) {
	var kind, project string
	var made bool
	err = m.k.DB().QueryRowContext(c, `SELECT kind, project, made FROM ins_adopted WHERE key = ?`, in.Key).Scan(&kind, &project, &made)
	if errors.Is(err, sql.ErrNoRows) {
		return out, fault.NotFound()
	}
	if err != nil {
		return out, err
	}
	c.Note("kind", kind)
	if kind == projects && made && project != "" {
		// PRJ takes away its entry, or says why it cannot be now.
		if _, err := wish[struct{}](c, c.Token(), "projects.forget", map[string]string{"project": project}); err != nil && fault.From(err).Status != 404 {
			return out, err
		}
	}
	query, arg := `DELETE FROM ins_adopted WHERE key = ?`, in.Key
	if kind == projects && project != "" {
		query, arg = `DELETE FROM ins_adopted WHERE project = ?`, project
	}
	var before, after int
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(c, `SELECT count(*) FROM ins_adopted`).Scan(&before); err != nil {
			return err
		}
		if _, err := tx.ExecContext(c, query, arg); err != nil {
			return err
		}
		return tx.QueryRowContext(c, `SELECT count(*) FROM ins_adopted`).Scan(&after)
	})
	out.Released = max(1, before-after) // the event of PRJ can have been faster
	m.find.tell()
	return out, err
}

type ignoreIn struct {
	keyIn
	On bool `json:"on"`
}

func (m *Module) ignoreFound(c *core.Ctx, in ignoreIn) (struct{}, error) {
	if !in.On {
		_, err := m.k.Records.Exec(c, `DELETE FROM ins_ignored WHERE person = ? AND key = ?`, c.Person.ID, in.Key)
		m.find.tell()
		return struct{}{}, err
	}
	if _, err := m.sighted(c, in.Key); err != nil {
		return struct{}{}, err
	}
	r, err := m.k.Records.Exec(c, `INSERT INTO ins_ignored (person, key, at) SELECT ?1, ?2, ?3 WHERE (SELECT count(*) FROM ins_ignored WHERE person = ?1) < ?4 ON CONFLICT DO UPDATE SET at = excluded.at`, c.Person.ID, in.Key, core.Now(), ignoreMax)
	if err != nil {
		return struct{}{}, err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return struct{}{}, fault.New(409, "INS-FOUND-MANY", "You ignore very many things already.", "Show the ignored ones and bring some back.")
	}
	m.find.tell()
	return struct{}{}, nil
}

// Found is offered as "ins.found": which things were adopted, for the modules
// that own them. It only marks; it gives nobody a right.
type Found struct{ m *Module }

// Placed tells in which project a thing was placed; project is empty for one
// that was adopted alone. ok is false for a thing that nobody adopted. Whoever
// shows the project asks whether the person may see it.
func (f Found) Placed(kind, location string) (project core.Object, ok bool) {
	x := f.m.find
	x.mu.Lock()
	if x.refs == nil {
		l, err := f.m.references(context.Background())
		if err != nil {
			x.mu.Unlock()
			f.m.k.Log.Warn("the adopted things could not be read", "err", err)
			return project, false
		}
		x.refs = map[string]string{}
		for k, a := range l {
			x.refs[k] = a.project
		}
	}
	id, ok := x.refs[keyOf(kind, location)]
	x.mu.Unlock()
	if w, known := f.m.places(); known && id != "" {
		if o, there := w.Of(w.Folder(id)); there && o.ID == id {
			project = o
		}
	}
	return project, ok
}

// OnChange runs fn whenever a reference comes or goes. Call it before the start.
func (f Found) OnChange(fn func()) {
	f.m.find.mu.Lock()
	defer f.m.find.mu.Unlock()
	f.m.find.hooks = append(f.m.find.hooks, fn)
}

// receive reads the messages of the worker until it is done.
func receive(c *core.Ctx, in scan.In, got func(scan.Batch)) error {
	call, err := core.Open(c, c.Worker(), scan.Op, in)
	if err != nil {
		return err
	}
	defer call.Close()
	for {
		f, err := call.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		var b scan.Batch
		if err := json.Unmarshal(f.Message, &b); err != nil {
			return err
		}
		got(b)
	}
}
