// Package copies makes, checks, lists and restores the copies of NOVA's own
// records (BKP-14). It knows only files, so that the console can use it while
// Core cannot start. Everything here runs with the rights of Core and never
// as root: the folder belongs to Core, and root must not follow its links.
package copies

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/seal"
)

// Why a copy exists.
const (
	Nightly = "nightly"
	ByHand  = "by-hand"
	Before  = "before-update"
	Aside   = "set-aside" // the records that a restore has replaced, sound or not
)

const (
	stamp   = "20060102T150405.000Z"
	purpose = "bkp.key"
	word    = "the same key"
	reserve = 20 << 20 // stays free on the disk
)

var (
	fileName  = regexp.MustCompile(`^records-(\d{8}T\d{6}\.\d{3}Z)-(nightly|by-hand|before-update)\.db$`)
	asideName = regexp.MustCompile(`^set-aside-(\d{8}T\d{6}\.\d{3}Z)$`)
)

// Dir holds the copies. Only Core reads it.
func Dir(d paths.Dirs) string { return filepath.Join(d.Core(), "copies") }

// Staging is a small state folder in which a copy is prepared and tried.
func Staging(d paths.Dirs) string { return filepath.Join(d.Core(), "restoring") }

// Copy is one stored state. A file with this name has passed its check when
// it was made.
type Copy struct {
	Name string `json:"name"`
	At   string `json:"at"`
	Why  string `json:"why"`
	Size int64  `json:"size"`
}

// List returns the copies, newest first. Records that were set aside follow
// the same order.
func List(d paths.Dirs) ([]Copy, error) {
	l, err := os.ReadDir(Dir(d))
	if errors.Is(err, fs.ErrNotExist) {
		return []Copy{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []Copy{}
	for _, e := range l {
		c := Copy{Name: e.Name()}
		at := ""
		if m := fileName.FindStringSubmatch(c.Name); m != nil && e.Type().IsRegular() {
			at, c.Why = m[1], m[2]
			if i, err := e.Info(); err == nil {
				c.Size = i.Size()
			}
		} else if m := asideName.FindStringSubmatch(c.Name); m != nil && e.IsDir() {
			at, c.Why = m[1], Aside
			files, _ := os.ReadDir(filepath.Join(Dir(d), c.Name))
			for _, f := range files {
				if i, err := f.Info(); err == nil {
					c.Size += i.Size()
				}
			}
		} else {
			continue
		}
		t, err := time.Parse(stamp, at)
		if err != nil {
			continue
		}
		c.At = core.FormatTime(t)
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b Copy) int { return strings.Compare(b.At, a.At) })
	return out, nil
}

// Report says what is in a copy and whether it is sound.
type Report struct {
	Sound   bool   `json:"sound"`
	Problem string `json:"problem,omitempty"`
	// ChainOK: the audit log inside holds. A copy of a changed log is still a
	// faithful copy.
	ChainOK bool   `json:"chainOK"`
	Entries int    `json:"entries"`
	LastAt  string `json:"lastAt,omitempty"` // the newest audit entry
	People  int    `json:"people"`
	// KeyFits: values sealed with the master key of this server open.
	KeyFits  bool `json:"keyFits"`
	KeyKnown bool `json:"keyKnown"`
}

// Check opens a copy only for reading. The error says that it is not sound.
func Check(ctx context.Context, d paths.Dirs, path string) (r Report, err error) {
	defer func() {
		if err != nil {
			r.Sound, r.Problem = false, err.Error()
		}
	}()
	s, err := core.OpenCopy(path)
	if err != nil {
		return r, err
	}
	defer s.Close()
	if err := s.Check(ctx); err != nil {
		return r, err
	}
	c, err := core.OpenAudit(s, d.MasterKey()).Examine(ctx, nil)
	if err != nil {
		return r, fmt.Errorf("the audit log in it cannot be read: %w", err)
	}
	r.ChainOK, r.Entries, r.LastAt = len(c.Breaks) == 0, c.Checked, c.To
	r.KeyFits, r.KeyKnown = keyFits(ctx, s.Read(), d)
	var n int
	if err := s.Read().QueryRowContext(ctx, `SELECT count(*) FROM bkp_fact`).Scan(&n); err != nil {
		return r, fmt.Errorf("this is no copy of NOVA's records: %w", err)
	}
	var people string
	if s.Read().QueryRowContext(ctx, `SELECT value FROM bkp_fact WHERE key='people'`).Scan(&people) == nil {
		_ = json.Unmarshal([]byte(people), &r.People)
	}
	r.Sound = true
	return r, nil
}

func box(d paths.Dirs) (*seal.Box, error) { return seal.Load(d.MasterKey(), purpose) }

// MarkKey puts a word into the records that only the present master key opens.
// The key itself is never part of a copy.
func MarkKey(ctx context.Context, s *core.Store, d paths.Dirs) error {
	if fits, known := keyFits(ctx, s.Read(), d); fits && known {
		return nil
	}
	b, err := box(d)
	if err != nil {
		return err
	}
	return Keep(ctx, s, "key", b.Seal([]byte(word), "key"))
}

func keyFits(ctx context.Context, db *sql.DB, d paths.Dirs) (fits, known bool) {
	var v string
	var sealed []byte
	if db.QueryRowContext(ctx, `SELECT value FROM bkp_fact WHERE key='key'`).Scan(&v) != nil || json.Unmarshal([]byte(v), &sealed) != nil {
		return false, false
	}
	b, err := box(d)
	if err != nil {
		return false, true
	}
	_, err = b.Open(sealed, "key")
	return err == nil, true
}

// Keep stores a fact of this module.
func Keep(ctx context.Context, s *core.Store, key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = s.Exec(ctx, `INSERT INTO bkp_fact VALUES (?,?) ON CONFLICT DO UPDATE SET value=excluded.value`, key, string(b))
	return err
}

// Space is what is free for this account.
func Space(path string) (int64, error) {
	var f syscall.Statfs_t
	if err := syscall.Statfs(path, &f); err != nil {
		return 0, err
	}
	return int64(f.Bavail) * int64(f.Bsize), nil //nolint:unconvert // the types differ between systems
}

func size(paths ...string) (n int64) {
	for _, p := range paths {
		if i, err := os.Stat(p); err == nil {
			n += i.Size()
		}
	}
	return n
}

// Make copies the records while they are used, checks the copy and only then
// gives it its name. If the check fails, it is made once more; after that the
// older copies stay as they are (BKP-14-E1).
func Make(ctx context.Context, d paths.Dirs, s *core.Store, why string, now time.Time) (Copy, Report, error) {
	dir := Dir(d)
	if err := errors.Join(os.MkdirAll(dir, 0o700), os.Chmod(dir, 0o700)); err != nil {
		return Copy{}, Report{}, err
	}
	need := size(s.Path(), s.Path()+"-wal")
	if free, err := Space(dir); err != nil || free < need+reserve {
		return Copy{}, Report{}, errors.Join(err, fault.New(507, "BKP-NO-SPACE", "There is not enough space for a copy of NOVA's records.", "Free some space; the older copies stay.").With("need", need).With("free", free))
	}
	c := Copy{At: core.FormatTime(now), Why: why, Name: "records-" + now.UTC().Format(stamp) + "-" + why + ".db"}
	to := filepath.Join(dir, c.Name)
	if _, err := os.Lstat(to); err == nil {
		return Copy{}, Report{}, fmt.Errorf("%s exists already", c.Name)
	}
	part := to + ".part"
	defer os.Remove(part)
	var r Report
	var err error
	for range 2 {
		if err = remove(part); err != nil {
			return Copy{}, r, err
		}
		if err = s.Copy(ctx, part); err == nil {
			r, err = Check(ctx, d, part)
		}
		if err == nil || ctx.Err() != nil {
			break
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			return Copy{}, r, ctx.Err()
		}
		return Copy{}, r, fault.Spec("BKP-14-E1").WithDetail(err.Error())
	}
	c.Size = size(part)
	return c, r, errors.Join(sync(part), os.Rename(part, to), sync(dir))
}

func remove(p string) error {
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func sync(p string) error {
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// Prune removes what is older than the kept time, but never the newest copy.
func Prune(d paths.Dirs, before time.Time) (removed int, err error) {
	l, err := List(d)
	if err != nil {
		return 0, err
	}
	newest := true
	for _, c := range l {
		if c.Why != Aside && newest {
			newest = false
			continue
		}
		if !core.ParseTime(c.At).Before(before) {
			continue
		}
		if e := os.RemoveAll(filepath.Join(Dir(d), c.Name)); e != nil {
			err = errors.Join(err, e)
		} else {
			removed++
		}
	}
	return removed, err
}

// Tidy removes what a cut off run has left behind.
func Tidy(d paths.Dirs) error {
	l, err := filepath.Glob(filepath.Join(Dir(d), "*.part*"))
	for _, p := range l {
		err = errors.Join(err, remove(p))
	}
	return err
}

// ErrLost says that the records are empty although copies of older ones exist.
var ErrLost = errors.New("NOVA's own records are missing or empty, but copies of them exist. Bring them back with: sudo nova records restore")

// Lost tells whether these records are new although this server has copies.
// To begin anew on purpose, the folder with the copies has to be moved away.
func Lost(ctx context.Context, d paths.Dirs, s *core.Store) error {
	var n int
	if err := s.Read().QueryRowContext(ctx, `SELECT count(*) FROM bkp_fact WHERE key='key'`).Scan(&n); err != nil || n > 0 {
		return err
	}
	l, err := List(d)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(l, func(c Copy) bool { return c.Why != Aside }) {
		return ErrLost
	}
	return nil
}

// Restored is left in restored records. The next start of Core records it in
// the audit log, ends all sessions and removes it.
type Restored struct {
	At     string `json:"at"`
	Copy   string `json:"copy"`
	CopyAt string `json:"copyAt,omitempty"`
	By     string `json:"by"` // the account on the console
}

// Prepare writes a copy into the staging folder, checks it there and lets try
// read it with this version of NOVA. The present records are not touched.
// from is the content of the copy; without it, the name of one in the folder
// is used.
func Prepare(ctx context.Context, d paths.Dirs, note Restored, from io.Reader, try func(context.Context, string) error) (r Report, err error) {
	st := Staging(d)
	if err := os.RemoveAll(st); err != nil {
		return r, err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(st)
		}
	}()
	inner := filepath.Join(st, "core")
	if err := os.MkdirAll(inner, 0o700); err != nil {
		return r, err
	}
	// Reading stored values needs the way to the key, not a copy of it.
	if err := os.Symlink(filepath.Dir(d.MasterKey()), filepath.Join(st, "keys")); err != nil {
		return r, err
	}
	to := filepath.Join(inner, "records.db")
	switch m := asideName.MatchString(note.Copy); {
	case from != nil:
		err = write(to, from)
	case m:
		for _, end := range []string{"", "-wal"} {
			f, e := os.Open(filepath.Join(Dir(d), note.Copy, "records.db"+end))
			if errors.Is(e, fs.ErrNotExist) && end != "" {
				continue
			}
			if e != nil {
				return r, e
			}
			err = errors.Join(err, write(to+end, f), f.Close())
		}
	case fileName.MatchString(note.Copy):
		f, e := os.Open(filepath.Join(Dir(d), note.Copy))
		if e != nil {
			return r, e
		}
		err = errors.Join(write(to, f), f.Close())
	default:
		return r, fmt.Errorf("%q is not the name of a copy", note.Copy)
	}
	if err != nil {
		return r, err
	}
	if err := settle(to, nil); err != nil {
		return r, err
	}
	if r, err = Check(ctx, d, to); err != nil {
		return r, err
	}
	if try != nil {
		if err := try(ctx, st); err != nil {
			return r, fmt.Errorf("this version of NOVA cannot use the copy: %w", err)
		}
	}
	err = settle(to, func(s *core.Store) error { return Keep(ctx, s, "restored", note) })
	return r, errors.Join(err, sync(to), sync(inner))
}

func write(to string, from io.Reader) error {
	f, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, from)
	return errors.Join(err, f.Sync(), f.Close())
}

// settle opens the records, does something and leaves one single file.
func settle(path string, fn func(*core.Store) error) error {
	s, err := core.OpenStore(path)
	if err != nil {
		return err
	}
	if fn != nil {
		err = fn(s)
	}
	if err == nil {
		_, err = s.Exec(context.Background(), `PRAGMA wal_checkpoint(TRUNCATE)`)
	}
	if err = errors.Join(err, s.Close()); err != nil {
		return err
	}
	if n := size(path + "-wal"); n > 0 {
		return errors.New("the records have an unfinished journal")
	}
	return errors.Join(remove(path+"-wal"), remove(path+"-shm"))
}

// Place exchanges the records for the prepared ones. Nothing may use them at
// that moment. The former files are kept, damaged or not, and can be restored
// in the same way.
func Place(d paths.Dirs, now time.Time) (aside string, err error) {
	ready := filepath.Join(Staging(d), "core", "records.db")
	if _, err := os.Stat(ready); err != nil {
		return "", fmt.Errorf("no copy is prepared: %w", err)
	}
	aside = Aside + "-" + now.UTC().Format(stamp)
	keep := filepath.Join(Dir(d), aside)
	if err := os.MkdirAll(keep, 0o700); err != nil {
		return "", err
	}
	// Second names first: from here on the former state is complete in its
	// folder, whatever happens next.
	had := false
	for _, e := range []string{"", "-wal"} {
		switch err := os.Link(d.Records()+e, filepath.Join(keep, "records.db"+e)); {
		case err == nil:
			had = true
		case !errors.Is(err, fs.ErrNotExist):
			return "", errors.Join(err, os.RemoveAll(keep))
		}
	}
	if err := sync(keep); err != nil {
		return "", errors.Join(err, os.RemoveAll(keep))
	}
	// A journal of the former records must never meet the new ones.
	if err := errors.Join(remove(d.Records()+"-wal"), remove(d.Records()+"-shm"), sync(d.Core())); err != nil {
		return aside, err
	}
	if err := os.Rename(ready, d.Records()); err != nil {
		return aside, err
	}
	if !had {
		aside = ""
		_ = os.Remove(keep)
	}
	_ = os.RemoveAll(Staging(d))
	return aside, errors.Join(sync(Dir(d)), sync(d.Core()))
}
