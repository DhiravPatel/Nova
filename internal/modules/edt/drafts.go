package edt

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/seal"
	"github.com/nova-desktop/nova/internal/worker/edt"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const (
	draftLife   = 30 * day
	discardLife = day
	draftMax    = 40 << 20  // of one text
	draftsMax   = 200 << 20 // of one person, as stored
	draftsCount = 500
)

// The text lies in a file of its own, because a large text is written anew
// every few seconds. The row says what belongs to it.
var steps = []string{`
CREATE TABLE edt_drafts (
  id TEXT PRIMARY KEY, person TEXT NOT NULL,
  about BLOB NOT NULL,         -- path and base version, encrypted
  bytes INTEGER NOT NULL,      -- of the stored file
  size INTEGER NOT NULL,       -- of the text
  rev INTEGER NOT NULL,        -- counts up in the browser; an older one never replaces a newer one
  updated_at TEXT NOT NULL, discarded_at TEXT
) STRICT;
CREATE INDEX edt_drafts_person ON edt_drafts(person, updated_at);
`, `
-- Folders outside of projects, and how helpers start in a folder.
CREATE TABLE edt_places (
  person TEXT NOT NULL, path TEXT NOT NULL, trusted INTEGER NOT NULL, start TEXT NOT NULL, at TEXT NOT NULL,
  PRIMARY KEY (person, path)
) STRICT, WITHOUT ROWID;
CREATE TABLE edt_tasks (
  id TEXT PRIMARY KEY, project TEXT NOT NULL, name TEXT NOT NULL, command TEXT NOT NULL, dir TEXT NOT NULL,
  person TEXT NOT NULL, at TEXT NOT NULL
) STRICT;
CREATE INDEX edt_tasks_project ON edt_tasks(project);
CREATE TABLE edt_style (
  person TEXT NOT NULL, path TEXT NOT NULL, -- '' for everywhere
  data TEXT NOT NULL, at TEXT NOT NULL,
  PRIMARY KEY (person, path)
) STRICT, WITHOUT ROWID;
`}

// Draft is unsaved text of a person.
type Draft struct {
	ID   string `json:"id"` // chosen by the browser
	Path Name   `json:"path"`
	// Base is the version of the file on which the text is based, "" for a
	// file that does not exist yet.
	Base string `json:"base"`
	edt.Form
	Size        int64  `json:"size"`
	Rev         int64  `json:"rev"`
	UpdatedAt   string `json:"updatedAt"`
	DiscardedAt string `json:"discardedAt,omitempty"`
}

type StoreIn struct {
	ID   string `json:"id"`
	Path Name   `json:"path"`
	Base string `json:"base"`
	edt.Form
	Size int64 `json:"size"`
	Rev  int64 `json:"rev"`
}

type DraftID struct {
	ID string `json:"id"`
}

type drafts struct {
	k   *core.Kernel
	dir string
	box *seal.Box
	mu  sync.Mutex
}

func newDrafts(k *core.Kernel) (*drafts, error) {
	d := &drafts{k: k, dir: filepath.Join(k.Dirs.Core(), "drafts")}
	return d, os.MkdirAll(d.dir, 0o700)
}

func (d *drafts) begin(ctx context.Context) error {
	box, err := seal.Load(d.k.Dirs.MasterKey(), "edt.draft")
	if errors.Is(err, fs.ErrNotExist) {
		// `nova setup` makes the key. Without it drafts stay in the browser.
		d.k.Log.Warn("no key for drafts, they are kept in the browser only")
	} else if err != nil {
		return err
	}
	d.box = box
	d.k.Every(time.Hour, d.clean)
	d.clean(ctx)
	return nil
}

func errNotStored(detail string) error {
	return fault.Spec("EDT-03-E2").WithStatus(507).WithWork("They stay in this browser.").WithDetail(detail)
}

var idRule = regexp.MustCompile(`^[A-Za-z0-9-]{8,64}$`)

func (d *drafts) path(id string) string { return filepath.Join(d.dir, id) }

func (d *drafts) store(c *core.Ctx, in StoreIn, s *rpc.Stream) error {
	if !idRule.MatchString(in.ID) {
		return fault.Invalid("id", "This draft has no valid name.")
	}
	if err := in.Path.CheckPath(); err != nil {
		return err
	}
	if in.Size < 0 || in.Size > draftMax {
		return errNotStored("the text is too large")
	}
	text, err := io.ReadAll(io.LimitReader(s.Reader(), in.Size+1))
	if err != nil {
		return err
	}
	if int64(len(text)) != in.Size || !utf8.Valid(text) {
		return fault.New(400, "INCOMPLETE", "The draft did not arrive completely.", "It is sent again by itself.")
	}
	if d.box == nil {
		return errNotStored("the key is missing")
	}
	var z bytes.Buffer
	w, _ := gzip.NewWriterLevel(&z, gzip.BestSpeed)
	_, _ = w.Write(text)
	_ = w.Close()
	sealed := d.box.Seal(z.Bytes(), "text", c.Person.ID, in.ID)
	about := d.box.Seal(aboutOf(in), "about", c.Person.ID, in.ID)

	d.mu.Lock()
	defer d.mu.Unlock()
	ctx := context.WithoutCancel(c.Context)
	var owner string
	var rev int64
	var had int64
	err = d.k.DB().QueryRowContext(ctx, `SELECT person, rev, bytes FROM edt_drafts WHERE id=?`, in.ID).Scan(&owner, &rev, &had)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return err
	case owner != c.Person.ID:
		return fault.NotFound()
	case rev >= in.Rev:
		return s.Send(map[string]any{"rev": rev}) // it overtook this one
	}
	var n, sum int64
	if err := d.k.DB().QueryRowContext(ctx, `SELECT count(*), coalesce(sum(bytes),0) FROM edt_drafts WHERE person=?`, c.Person.ID).Scan(&n, &sum); err != nil {
		return err
	}
	if sum-had+int64(len(sealed)) > draftsMax || n >= draftsCount && had == 0 {
		return errNotStored("the storage for drafts of one person is used up")
	}
	dir, err := safefs.Open(safefs.Name(d.dir))
	if err != nil {
		return errNotStored(err.Error())
	}
	defer dir.Close()
	if _, err := dir.WriteFile(safefs.Name(in.ID), bytes.NewReader(sealed), safefs.WriteOptions{Mode: 0o600}); err != nil {
		return errNotStored(err.Error())
	}
	_, err = d.k.Records.Exec(ctx, `INSERT INTO edt_drafts (id,person,about,bytes,size,rev,updated_at) VALUES (?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET about=excluded.about, bytes=excluded.bytes, size=excluded.size, rev=excluded.rev, updated_at=excluded.updated_at, discarded_at=NULL`,
		in.ID, c.Person.ID, about, len(sealed), in.Size, in.Rev, core.Now())
	if err != nil {
		return errNotStored(err.Error())
	}
	return s.Send(map[string]any{"rev": in.Rev})
}

// aboutOf keeps the fields apart with the one byte that none of them has.
func aboutOf(in StoreIn) []byte {
	bom := ""
	if in.BOM {
		bom = "1"
	}
	return []byte(strings.Join([]string{string(in.Path), in.Base, in.Encoding, bom, in.LineEnds}, "\x00"))
}

func (d *drafts) list(c *core.Ctx, _ struct{}) ([]Draft, error) {
	out := []Draft{}
	if d.box == nil {
		return out, nil // there are none on the server
	}
	rows, err := d.k.DB().QueryContext(c, `SELECT id, about, size, rev, updated_at, coalesce(discarded_at,'') FROM edt_drafts WHERE person=? ORDER BY updated_at DESC`, c.Person.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var x Draft
		var about []byte
		if err := rows.Scan(&x.ID, &about, &x.Size, &x.Rev, &x.UpdatedAt, &x.DiscardedAt); err != nil {
			return nil, err
		}
		b, err := d.box.Open(about, "about", c.Person.ID, x.ID)
		f := strings.Split(string(b), "\x00")
		if err != nil || len(f) != 5 {
			d.k.Log.Warn("a draft cannot be read", "id", x.ID)
			continue
		}
		x.Path, x.Base, x.Encoding, x.BOM, x.LineEnds = Name(f[0]), f[1], f[2], f[3] == "1", f[4]
		out = append(out, x)
	}
	return out, rows.Err()
}

func (d *drafts) mine(ctx context.Context, person, id string) error {
	var n int
	err := d.k.DB().QueryRowContext(ctx, `SELECT count(*) FROM edt_drafts WHERE id=? AND person=?`, id, person).Scan(&n)
	if err == nil && n == 0 {
		err = fault.NotFound()
	}
	return err
}

func (d *drafts) text(c *core.Ctx, in DraftID, s *rpc.Stream) error {
	if err := d.mine(c, c.Person.ID, in.ID); err != nil {
		return err
	}
	if d.box == nil {
		return fault.NotFound()
	}
	sealed, err := os.ReadFile(d.path(in.ID))
	if err != nil {
		return err
	}
	b, err := d.box.Open(sealed, "text", c.Person.ID, in.ID)
	if err != nil {
		return fault.New(500, "EDT-DRAFT-DAMAGED", "This draft can no longer be read.", "Look for it in the browser in which you typed it.")
	}
	z, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return err
	}
	t, err := io.ReadAll(z)
	if err != nil {
		return err
	}
	if err := s.Send(map[string]any{"name": "draft.txt", "size": len(t), "type": "text/plain", "inline": true}); err != nil {
		return err
	}
	_, err = s.Write(t)
	return err
}

// discard keeps the draft for a day, as the way back.
func (d *drafts) discard(c *core.Ctx, in DraftID) (DraftID, error) {
	return in, d.mark(c, in.ID, core.Now())
}

func (d *drafts) restore(c *core.Ctx, in DraftID) (DraftID, error) {
	return in, d.mark(c, in.ID, nil)
}

func (d *drafts) mark(c *core.Ctx, id string, at any) error {
	r, err := d.k.Records.Exec(c, `UPDATE edt_drafts SET discarded_at=? WHERE id=? AND person=?`, at, id, c.Person.ID)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return fault.NotFound()
	}
	return nil
}

// saved removes the draft of a file that was saved. The browser stops storing
// it before it saves, so nothing newer is lost.
func (d *drafts) saved(ctx context.Context, person, id string) {
	if d.mine(ctx, person, id) == nil {
		d.remove(ctx, id)
	}
}

func (d *drafts) remove(ctx context.Context, id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, err := d.k.Records.Exec(context.WithoutCancel(ctx), `DELETE FROM edt_drafts WHERE id=?`, id); err == nil {
		_ = os.Remove(d.path(id))
	}
}

func (d *drafts) clean(ctx context.Context) {
	now := time.Now()
	rows, err := d.k.DB().QueryContext(ctx, `SELECT id FROM edt_drafts WHERE updated_at < ? OR discarded_at < ?`,
		core.FormatTime(now.Add(-draftLife)), core.FormatTime(now.Add(-discardLife)))
	if err != nil {
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		d.remove(ctx, id)
	}
	// Files without a row are left over from an interruption.
	d.mu.Lock()
	defer d.mu.Unlock()
	names, _ := os.ReadDir(d.dir)
	for _, n := range names {
		var c int
		if err := d.k.DB().QueryRowContext(ctx, `SELECT count(*) FROM edt_drafts WHERE id=?`, n.Name()).Scan(&c); err == nil && c == 0 {
			_ = os.Remove(filepath.Join(d.dir, n.Name()))
		}
	}
}
