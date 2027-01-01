// Package fil is the File Manager (FIL) in Core. It knows people, rights,
// records and rules; the work itself is done by the Session Worker under the
// person's Linux account (internal/worker/fil). docs/api-files.md describes
// all actions.
package fil

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strconv"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

type Name = safefs.Name

const (
	keepUndo   = 30 * 24 * time.Hour
	keepParts  = 24 * time.Hour
	keepSizes  = 7 * 24 * time.Hour
	long       = 10 * time.Minute
	eventNames = 100
)

type module struct {
	k       *core.Kernel
	uploads uploads
	now     func() time.Time
}

var steps = []string{`
CREATE TABLE fil_undo (
  id TEXT PRIMARY KEY, person TEXT NOT NULL, kind TEXT NOT NULL, title TEXT NOT NULL, count INTEGER NOT NULL,
  at TEXT NOT NULL, done_at TEXT NOT NULL DEFAULT '', steps TEXT NOT NULL
) STRICT;
CREATE INDEX fil_undo_person ON fil_undo(person, at);
CREATE TABLE fil_trash_roots (person TEXT NOT NULL, root TEXT NOT NULL, PRIMARY KEY (person, root)) STRICT;
CREATE TABLE fil_transfers (
  id TEXT PRIMARY KEY, person TEXT NOT NULL, at TEXT NOT NULL, state TEXT NOT NULL, input TEXT NOT NULL
) STRICT;
CREATE TABLE fil_uploads (
  id TEXT PRIMARY KEY, person TEXT NOT NULL, folder TEXT NOT NULL, conflict TEXT NOT NULL,
  files INTEGER NOT NULL, bytes INTEGER NOT NULL, at TEXT NOT NULL, seen TEXT NOT NULL, state TEXT NOT NULL, job TEXT NOT NULL
) STRICT;
CREATE TABLE fil_upload_files (
  upload TEXT NOT NULL REFERENCES fil_uploads(id) ON DELETE CASCADE, path TEXT NOT NULL, state TEXT NOT NULL, size INTEGER NOT NULL, result TEXT NOT NULL,
  PRIMARY KEY (upload, path)
) STRICT;
CREATE TABLE fil_prefs (person TEXT NOT NULL, kind TEXT NOT NULL, value TEXT NOT NULL, PRIMARY KEY (person, kind)) STRICT;
CREATE TABLE fil_sweeps (day TEXT PRIMARY KEY) STRICT;
`, `
CREATE TABLE fil_rights (
  id TEXT PRIMARY KEY, person TEXT NOT NULL, at TEXT NOT NULL, paths TEXT NOT NULL, count INTEGER NOT NULL,
  raised INTEGER NOT NULL, done_at TEXT NOT NULL DEFAULT '', items BLOB NOT NULL
) STRICT;
CREATE INDEX fil_rights_person ON fil_rights(person, at);
CREATE TABLE fil_favourites (
  id TEXT PRIMARY KEY, person TEXT NOT NULL, path TEXT NOT NULL, name TEXT NOT NULL, folder INTEGER NOT NULL, pos INTEGER NOT NULL,
  UNIQUE (person, path)
) STRICT;
CREATE TABLE fil_recent (person TEXT NOT NULL, path TEXT NOT NULL, at TEXT NOT NULL, PRIMARY KEY (person, path)) STRICT;
CREATE TABLE fil_labels (
  id TEXT PRIMARY KEY, person TEXT NOT NULL, project TEXT NOT NULL, name TEXT NOT NULL, colour TEXT NOT NULL
) STRICT;
CREATE TABLE fil_labelled (label TEXT NOT NULL REFERENCES fil_labels(id) ON DELETE CASCADE, path TEXT NOT NULL, PRIMARY KEY (label, path)) STRICT;
CREATE INDEX fil_labelled_path ON fil_labelled(path);
`}

// What can be counted again is not kept for ever.
var volatileSteps = []string{`
CREATE TABLE fil_sizes (person TEXT NOT NULL, path TEXT NOT NULL, at TEXT NOT NULL, counted TEXT NOT NULL, PRIMARY KEY (person, path)) STRICT;
`}

// Register adds the module to Core.
func Register(k *core.Kernel) error { _, err := register(k); return err }

func register(k *core.Kernel) (*module, error) {
	m := &module{k: k, now: time.Now}
	m.uploads.live = map[string]*liveUpload{}
	err := errors.Join(
		k.Migrate("FIL", steps),
		k.MigrateVolatile("FIL", volatileSteps),
		k.Setting(core.SettingDef{Key: "fil.versions-kept", Kind: core.Int, Default: 20, Min: 5, Max: 100}),
		k.Setting(core.SettingDef{Key: "fil.hidden-files", Kind: core.Bool, Default: false, Personal: true}),
		k.Setting(core.SettingDef{Key: "fil.trash-keeping-time", Kind: core.Int, Default: 30, Min: 1, Max: 90, Unit: "days"}),
		k.Setting(core.SettingDef{Key: "fil.trash-size", Kind: core.Int, Default: 10, Min: 1, Max: 30, Unit: "percent"}),
		k.Setting(core.SettingDef{Key: "fil.largest-upload", Kind: core.Int, Default: 100_000, Min: 1, Max: 1_000_000, Unit: "MB"}),
	)
	if err != nil {
		return nil, err
	}
	k.EventsNeed("FIL", "files.read")
	k.Provide("files.back", Back{m})
	k.Locate("upload", m.locateUpload)
	m.look()
	m.change()
	m.trash()
	m.transfer()
	m.upload()
	m.search()
	m.archives()
	m.facts()
	m.rights()
	m.elevated()
	m.marks()
	k.Every(30*time.Minute, m.tidy)
	return m, nil
}

// ref is a file as other parts of NOVA name it.
func ref(p Name) core.Object {
	return core.Object{Kind: "file", ID: p.Wire(), Name: p.Base().Display()}
}

// some limits what goes into events and records.
func some(paths []Name) []Name { return paths[:min(len(paths), eventNames)] }

// emit tells the modules, and in the browser only the person: names of files
// are not for everybody who may see files of their own.
func emit(c *core.Ctx, name string, o core.Object, d core.Data) {
	d["by"] = c.Person.Name
	c.K.EmitTo(c.Person.ID, name, o, d)
}

func pass[In, Out any](op string) func(*core.Ctx, In) (Out, error) {
	return func(c *core.Ctx, in In) (Out, error) { return core.Call[Out](c, c.Worker(), op, in) }
}

type pathIn struct {
	Path Name `json:"path"`
}

func (i pathIn) Object() core.Object { return ref(i.Path) }

type previewIn struct {
	Path     Name   `json:"path"`
	Limit    int64  `json:"limit,omitempty"`
	Offset   int64  `json:"offset,omitempty"`
	Encoding string `json:"encoding,omitempty"`
}

func (i previewIn) Object() core.Object { return ref(i.Path) }

func (i previewIn) wire(reveal bool) filapi.PreviewIn {
	return filapi.PreviewIn{Path: i.Path, Limit: i.Limit, Offset: i.Offset, Encoding: i.Encoding, Reveal: reveal}
}

type prefs struct {
	View       string      `json:"view"` // list, grid, columns
	Sort       filapi.Sort `json:"sort"`
	Descending bool        `json:"descending"`
	Mixed      bool        `json:"mixed"`
}

type prefsIn struct {
	Kind string `json:"kind"` // of folder: usual, pictures
	// Hidden alone changes the person's setting fil.hidden-files.
	Hidden *bool `json:"hidden,omitempty"`
	// Two alone: whether the person likes two folders side by side.
	Two *bool `json:"two,omitempty"`
	prefs
}

// look registers everything that only reads (FIL-01, FIL-02, FIL-05).
func (m *module) look() {
	k := m.k
	core.Stream(k, core.Action{Name: "files.folder", Feature: "FIL-01"}, func(c *core.Ctx, in filapi.Listing, s *rpc.Stream) error {
		call, err := core.Open(c, c.Worker(), "fil.folder", in)
		if err != nil {
			return err
		}
		return core.Pipe(call, s)
	})
	core.Handle(k, core.Action{Name: "files.list", Feature: "FIL-01"}, pass[filapi.Listing, json.RawMessage]("fil.list"))
	core.Handle(k, core.Action{Name: "files.places", Feature: "FIL-01"}, m.places)
	core.Handle(k, core.Action{Name: "files.stat", Feature: "FIL-01"}, pass[filapi.PathIn, json.RawMessage]("fil.stat"))
	core.Handle(k, core.Action{Name: "files.measure", Feature: "FIL-01"}, pass[filapi.PathsIn, json.RawMessage]("fil.measure"))
	core.Handle(k, core.Action{Name: "files.prefs", Feature: "FIL-01"}, func(c *core.Ctx, _ struct{}) (map[string]json.RawMessage, error) {
		rows, err := k.DB().QueryContext(c, `SELECT kind, value FROM fil_prefs WHERE person=? AND kind IN ('usual','pictures','two')`, c.Person.ID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		hidden, _ := k.Settings.Get(c.Person.ID, "fil.hidden-files")
		b, _ := json.Marshal(hidden)
		out := map[string]json.RawMessage{"hidden": b}
		for rows.Next() {
			var kind, v string
			if err := rows.Scan(&kind, &v); err != nil {
				return nil, err
			}
			out[kind] = json.RawMessage(v)
		}
		return out, rows.Err()
	})
	core.Handle(k, core.Action{Name: "files.prefs.set", Feature: "FIL-01", Risk: core.Change, Quiet: true}, func(c *core.Ctx, in prefsIn) (struct{}, error) {
		if in.Hidden != nil {
			_, err := k.Settings.Set(c, c.Person.Name, c.Person.ID, "fil.hidden-files", *in.Hidden)
			return struct{}{}, err
		}
		put := func(kind, value string) error {
			return k.Tx(c, func(tx *sql.Tx) error {
				_, err := tx.Exec(`INSERT INTO fil_prefs VALUES (?,?,?) ON CONFLICT DO UPDATE SET value=excluded.value`, c.Person.ID, kind, value)
				return err
			})
		}
		if in.Two != nil { // FIL-22: two folders side by side
			return struct{}{}, put("two", strconv.FormatBool(*in.Two))
		}
		if !slices.Contains([]string{"usual", "pictures"}, in.Kind) {
			return struct{}{}, fault.Invalid("kind", "This kind of folder is not known.")
		}
		if !slices.Contains([]string{"list", "grid", "columns"}, in.View) {
			return struct{}{}, fault.Invalid("view", "Choose list, grid or columns.")
		}
		if !slices.Contains([]filapi.Sort{filapi.ByName, filapi.BySize, filapi.ByDate, filapi.ByKind}, in.Sort) {
			return struct{}{}, fault.Invalid("sort", "Choose name, size, date or kind.")
		}
		b, _ := json.Marshal(in.prefs)
		return struct{}{}, put(in.Kind, string(b))
	})

	core.Handle(k, core.Action{Name: "files.preview", Feature: "FIL-02"}, func(c *core.Ctx, in previewIn) (json.RawMessage, error) {
		return core.Call[json.RawMessage](c, c.Worker(), "fil.preview", in.wire(false))
	})
	// Showing the values of a secret leaves a trace.
	core.Handle(k, core.Action{Name: "files.reveal", Feature: "FIL-02", Sensitive: true}, func(c *core.Ctx, in previewIn) (json.RawMessage, error) {
		c.Note("path", in.Path)
		c.Note("secret", true)
		return core.Call[json.RawMessage](c, c.Worker(), "fil.preview", in.wire(true))
	})
	core.Stream(k, core.Action{Name: "files.follow", Feature: "FIL-02"}, func(c *core.Ctx, in filapi.FollowIn, s *rpc.Stream) error {
		call, err := core.Open(c, c.Worker(), "fil.follow", in)
		if err != nil {
			return err
		}
		return core.Pipe(call, s)
	})
	core.Stream(k, core.Action{Name: "files.view", Feature: "FIL-02"}, func(c *core.Ctx, in pathIn, s *rpc.Stream) error {
		return m.send(c, filapi.DownloadIn{Paths: []Name{in.Path}, Inline: true}, s, false)
	})
	core.Stream(k, core.Action{Name: "files.download", Feature: "FIL-05", Sensitive: true}, func(c *core.Ctx, in downloadIn, s *rpc.Stream) error {
		w := filapi.DownloadIn{Paths: in.Paths, Format: in.Format, LeaveOut: in.LeaveOut}
		if c.After != nil {
			w.Offset = *c.After // the browser continues
		}
		c.Note("paths", some(in.Paths))
		return m.send(c, w, s, true)
	})
}

type downloadIn struct {
	Paths    []Name   `json:"paths"`
	Format   string   `json:"format,omitempty"`
	LeaveOut []string `json:"leaveOut,omitempty"`
}

func (i downloadIn) Object() core.Object {
	if len(i.Paths) == 0 {
		return core.Object{Kind: "file"}
	}
	return ref(i.Paths[0])
}

// send passes bytes on and keeps the last message for the record.
func (m *module) send(c *core.Ctx, in filapi.DownloadIn, s *rpc.Stream, record bool) error {
	call, err := core.Open(c, c.Worker(), "fil.download", in)
	if err != nil {
		return err
	}
	defer call.Close()
	first := true
	for {
		f, err := call.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		switch {
		case f.Data != nil:
			_, err = s.Write(f.Data)
		case first:
			first = false
			err = s.Send(f.Message)
		default:
			var sent filapi.Sent
			if err := json.Unmarshal(f.Message, &sent); err == nil && record {
				c.Note("bytes", sent.Bytes)
				c.Note("files", sent.Files)
				if len(sent.Secrets) > 0 {
					c.Note("secrets", sent.Secrets)
				}
				emit(c, "file.downloaded", ref(in.Paths[0]), core.Data{"paths": some(in.Paths), "size": sent.Bytes, "count": sent.Files})
			}
		}
		if err != nil {
			return err
		}
	}
}

// Undo.

type undone struct {
	Undo string `json:"undo,omitempty"` // for files.undo
}

// remember stores the way back of an action.
func (m *module) remember(c *core.Ctx, kind, title string, count int, list []filapi.Step) undone {
	if len(list) == 0 {
		return undone{}
	}
	b, err := json.Marshal(list)
	if err != nil {
		return undone{}
	}
	id := core.NewID()
	err = m.k.Tx(context.WithoutCancel(c), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO fil_undo (id,person,kind,title,count,at,steps) VALUES (?,?,?,?,?,?,?)`, id, c.Person.ID, kind, title, count, core.FormatTime(m.now()), string(b))
		return err
	})
	if err != nil {
		// The action itself has succeeded. Without a record the notice shows
		// no way back, which is true.
		m.k.Log.Error("way back could not be stored", "err", err)
		return undone{}
	}
	return undone{Undo: id}
}

// Back is offered as "files.back": other modules store there how something
// that they did with files can be taken back with files.undo.
type Back struct{ m *module }

// Remember returns the identity for files.undo, or "" if there is no way back.
// roots are the trashes that were used.
func (b Back) Remember(c *core.Ctx, kind, title string, count int, steps []filapi.Step, roots []Name) string {
	b.m.roots(c, roots)
	return b.m.remember(c, kind, title, count, steps).Undo
}

func (m *module) roots(c *core.Ctx, roots []Name) {
	if len(roots) == 0 {
		return
	}
	if err := m.k.Tx(context.WithoutCancel(c), func(tx *sql.Tx) error {
		for _, r := range roots {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO fil_trash_roots VALUES (?,?)`, c.Person.ID, r.Wire()); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		m.k.Log.Error("place of a trash could not be stored", "err", err)
	}
}

func (m *module) rootsOf(ctx context.Context, person string) ([]Name, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT root FROM fil_trash_roots WHERE person=?`, person)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Name{}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		if n, err := safefs.FromWire(s); err == nil {
			out = append(out, n)
		}
	}
	return out, rows.Err()
}

type undoIn struct {
	ID string `json:"id"`
}

type undoOut struct {
	Kind string        `json:"kind"`
	Done int           `json:"done"`
	Left []filapi.Left `json:"left"`
}

type undoEntry struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Title string `json:"title"`
	Count int    `json:"count"`
	At    string `json:"at"`
}

func (m *module) undo(c *core.Ctx, in undoIn) (*undoOut, error) {
	var kind, title, raw string
	if !c.MayAll("files.write") {
		err := m.k.DB().QueryRowContext(c, `SELECT steps FROM fil_undo WHERE id=? AND person=? AND done_at=''`, in.ID, c.Person.ID).Scan(&raw)
		if err == nil {
			err = m.mayUndo(c, "files.write", raw)
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	err := m.k.Tx(c, func(tx *sql.Tx) error {
		err := tx.QueryRow(`SELECT kind, title, steps FROM fil_undo WHERE id=? AND person=? AND done_at=''`, in.ID, c.Person.ID).Scan(&kind, &title, &raw)
		if err == nil {
			// Taken before the work begins, so that two clicks undo once.
			_, err = tx.Exec(`UPDATE fil_undo SET done_at=? WHERE id=?`, core.FormatTime(m.now()), in.ID)
		}
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fault.New(404, "FIL-UNDONE", "This was already taken back, or its time is over.", "Look into the trash for deleted items.")
	}
	if err != nil {
		return nil, err
	}
	var list []filapi.Step
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return nil, err
	}
	c.Note("kind", kind)
	c.Note("item", title)
	out, err := core.Call[filapi.Undone](c, c.Worker(), "fil.undo", filapi.UndoIn{Steps: list})
	if err != nil || (out.Done == 0 && len(out.Left) > 0) {
		_ = m.k.Tx(context.WithoutCancel(c), func(tx *sql.Tx) error {
			_, err := tx.Exec(`UPDATE fil_undo SET done_at='' WHERE id=?`, in.ID)
			return err
		})
		if err == nil {
			err = fault.New(409, out.Left[0].Code, out.Left[0].Reason, "").With("left", out.Left)
		}
		return nil, err
	}
	m.roots(c, out.Roots)
	c.Note("count", out.Done)
	for i, st := range list {
		if i >= eventNames {
			break
		}
		switch st.Do {
		case "trash":
			emit(c, "file.trashed", ref(st.Item.Path), core.Data{"paths": []Name{st.Item.Path}, "count": 1})
		case "move":
			emit(c, "file.moved", ref(st.To), core.Data{"from": st.Item.Path, "to": st.To, "count": 1})
		case "rename":
			emit(c, "file.renamed", ref(st.Rename.Folder), renamedData(*st.Rename))
		}
	}
	return &undoOut{Kind: kind, Done: out.Done, Left: out.Left}, nil
}

// tidy runs every half hour: unfinished uploads and copies end after a day,
// ways back after a month, and at night the trash is emptied by its rules.
func (m *module) tidy(ctx context.Context) {
	now := m.now()
	if _, err := m.k.Records.Exec(ctx, `DELETE FROM fil_undo WHERE at < ?`, core.FormatTime(now.Add(-keepUndo))); err != nil {
		m.k.Log.Warn("old ways back were not removed", "err", err)
	}
	if _, err := m.k.Records.Exec(ctx, `DELETE FROM fil_rights WHERE at < ?`, core.FormatTime(now.Add(-keepUndo))); err != nil {
		m.k.Log.Warn("old owners and permissions were not removed", "err", err)
	}
	if _, err := m.k.Volatile.Exec(ctx, `DELETE FROM fil_sizes WHERE at < ?`, core.FormatTime(now.Add(-keepSizes))); err != nil {
		m.k.Log.Warn("old sizes were not removed", "err", err)
	}
	m.abandonUploads(ctx, now.Add(-keepParts))
	m.abandonTransfers(ctx, now.Add(-keepParts))
	if h := now.Local().Hour(); h >= 3 && h < 5 {
		m.sweepOnce(ctx, now.Local().Format("2006-01-02"))
	}
}
