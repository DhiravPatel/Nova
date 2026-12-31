package bkp

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"modernc.org/sqlite"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// How a database of SQLite is copied while programs use it (BKP-R3). The copy
// is made page by page with SQLite's own backup into the private folder:
//
//   - With a write-ahead log a reader stops nobody. The copy is one moment.
//   - Without one, a reader holds up those who write. Small files are copied in
//     one go, large ones in short steps; SQLite begins again when somebody
//     writes in between, and after a few times NOVA holds the lock, but not
//     for longer than holdMost.
//   - Where opening would create files beside the original or is refused, the
//     bytes of the file and its log are taken without a lock. They count only
//     if nothing was written meanwhile, and SQLite then settles the log in the
//     private folder.
const (
	magic     = "SQLite format 3\x00"
	stepPages = 1024
	holdMost  = 10 * time.Second
	busyMs    = 3000
	mostNames = 5000
)

var (
	wholeSize int64 = 64 << 20 // copied in one go

	sideNames  = []Name{"-wal", "-shm", "-journal"}
	errMoving  = errors.New("the database changes all the time")
	errNoRoom  = errors.New("no room for the copy")
	errAnother = errors.New("somebody writes in between")
)

// Closing any descriptor of a file ends all locks that this process has on it,
// also those of SQLite. So nobody here opens a file that is being copied.
var copying struct {
	sync.Mutex
	m map[string]*sync.RWMutex
}

func lockOf(i safefs.Info) *sync.RWMutex {
	copying.Lock()
	defer copying.Unlock()
	if copying.m == nil {
		copying.m = map[string]*sync.RWMutex{}
	}
	l := copying.m[i.Ident()]
	if l == nil {
		l = &sync.RWMutex{}
		copying.m[i.Ident()] = l
	}
	return l
}

// isDatabase looks at the first bytes. The size of a database is a multiple of
// its pages, so most files need not be opened.
func isDatabase(d *safefs.Dir, n Name, st safefs.Info) bool {
	if st.Size < 512 || st.Size%512 != 0 {
		return false
	}
	copying.Lock()
	l := copying.m[st.Ident()]
	copying.Unlock()
	if l != nil {
		if !l.TryRLock() {
			return true
		}
		defer l.RUnlock()
	}
	_, ok := header(d, n)
	return ok
}

func header(d *safefs.Dir, n Name) (b [100]byte, ok bool) {
	f, _, err := d.OpenFile(n)
	if err != nil {
		return b, false
	}
	defer f.Close()
	_, err = io.ReadFull(f, b[:])
	return b, err == nil && string(b[:len(magic)]) == magic
}

// databaseVersion also changes with the log, which holds the newest changes.
func databaseVersion(d *safefs.Dir, n Name, st safefs.Info, now time.Time) string {
	v := version(st)
	fresh, _ := recent(st, now)
	if w, err := d.Lstat(n + "-wal"); err == nil && w.Size > 0 {
		v += "+" + version(w)
		r, _ := recent(w, now)
		fresh = fresh || r
	}
	if fresh {
		return once(v, now)
	}
	return v
}

type dbCopy struct {
	path   string
	tables map[string]int64
}

func dsn(path, more string) string {
	return "file:" + (&url.URL{Path: path}).EscapedPath() + "?_pragma=trusted_schema(OFF)&_pragma=cache_size(-4000)&" + more
}

// copyDatabase puts a consistent copy into the private folder.
func copyDatabase(ctx context.Context, d *safefs.Dir, n Name, k *desk) (dbCopy, error) {
	out := dbCopy{path: k.path("copy")}
	clean := func() {
		for _, s := range append([]Name{""}, sideNames...) {
			_ = os.Remove(out.path + string(s))
		}
	}
	var last error
	slow := false // holding the lock has taken too long; not again
	for try := range 3 {
		if try > 0 {
			time.Sleep(50 * time.Millisecond)
		}
		clean()
		st, err := d.Lstat(n)
		if err != nil {
			return out, err
		}
		size := st.Size
		sides := map[Name]int64{}
		for _, s := range sideNames {
			if i, err := d.Lstat(n + s); err == nil && i.Kind == safefs.File {
				sides[s] = i.Size
				size += i.Size
			}
		}
		if room := k.room(); room < size+spare {
			return out, errNoRoom
		}
		h, ok := header(d, n)
		if !ok {
			return out, fs.ErrNotExist
		}
		_, shm := sides["-shm"]
		switch wal := h[18] == 2 || h[19] == 2; {
		case wal && sides["-wal"] == 0:
			// The file is complete. It is written only when a log is folded in.
			err = still(ctx, d, n, out.path)
		case wal && !shm, slow:
			err = staged(ctx, d, n, out.path)
		default:
			if err = live(ctx, d, n, out.path, wal, st.Size); err != nil && ctx.Err() == nil {
				slow = errors.Is(err, context.DeadlineExceeded)
				clean()
				if e := staged(ctx, d, n, out.path); e == nil {
					err = nil
				}
			}
		}
		if err == nil {
			if out.tables, err = tables(ctx, out.path); err == nil {
				return out, nil
			}
		}
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		last = err
	}
	clean()
	return out, last
}

func pathOf(d *safefs.Dir, n Name) (string, error) {
	at, err := d.Path()
	return string(at.Join(n)), err
}

// still copies a file that nobody writes to, without a lock or a trace.
func still(ctx context.Context, d *safefs.Dir, n Name, to string) error {
	was, err := settled(func() (safefs.Info, error) { return d.Lstat(n) })
	if err != nil {
		return err
	}
	p, err := pathOf(d, n)
	if err != nil {
		return err
	}
	if err := backup(ctx, dsn(p, "mode=ro&immutable=1"), to, true, time.Hour); err != nil {
		return err
	}
	if now, err := d.Lstat(n); err != nil || version(now) != version(was) {
		return errMoving
	}
	return nil
}

func live(ctx context.Context, d *safefs.Dir, n Name, to string, wal bool, size int64) error {
	p, err := pathOf(d, n)
	if err != nil {
		return err
	}
	src := dsn(p, fmt.Sprintf("mode=ro&_pragma=query_only(ON)&_pragma=busy_timeout(%d)", busyMs))
	if wal {
		return backup(ctx, src, to, true, time.Hour)
	}
	if size > wholeSize {
		if err := backup(ctx, src, to, false, time.Hour); !errors.Is(err, errAnother) {
			return err
		}
		if err := os.Remove(to); err != nil {
			return err
		}
	}
	return backup(ctx, src, to, true, holdMost)
}

type backuper interface {
	NewBackup(string) (*sqlite.Backup, error)
}

// backup copies all pages. With hold, one transaction for reading lies around
// everything, so that the result is a single moment.
func backup(ctx context.Context, src, to string, hold bool, most time.Duration) (err error) {
	ctx, cancel := context.WithTimeout(ctx, most)
	defer cancel()
	db, err := sql.Open("sqlite", src)
	if err != nil {
		return err
	}
	defer db.Close()
	c, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	if hold {
		if _, err := c.ExecContext(ctx, "BEGIN"); err != nil {
			return err
		}
		defer c.ExecContext(context.WithoutCancel(ctx), "ROLLBACK") //nolint:errcheck // nothing was written
		var x int
		if err := c.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&x); err != nil {
			return err
		}
	}
	return c.Raw(func(dc any) (err error) {
		b, err := dc.(backuper).NewBackup(dsn(to, "_pragma=journal_mode(OFF)&_pragma=synchronous(OFF)"))
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, b.Finish()) }()
		left, restarts, busy := 0, 0, time.Now()
		for first := true; ; first = false {
			if err := ctx.Err(); err != nil {
				return err
			}
			more, err := b.Step(stepPages)
			var se *sqlite.Error
			if errors.As(err, &se) && se.Code()&0xff == 5 && time.Since(busy) < 2*busyMs*time.Millisecond {
				time.Sleep(5 * time.Millisecond)
				continue
			}
			if err != nil || !more {
				return err
			}
			if now := b.Remaining(); !first && now >= left {
				if restarts++; restarts > 3 {
					return errAnother
				}
			}
			left, busy = b.Remaining(), time.Now()
			if !hold {
				time.Sleep(time.Millisecond) // others get their turn
			}
		}
	})
}

// staged takes the bytes of the file and of its log. Nothing was written to the
// file meanwhile, and the log only grew: then both belong together.
func staged(ctx context.Context, d *safefs.Dir, n Name, to string) error {
	was, err := settled(func() (safefs.Info, error) { return d.Lstat(n) })
	if err != nil {
		return err
	}
	type side struct {
		n    Name
		head []byte
		st   safefs.Info
	}
	var sides []side
	for _, s := range []Name{"-wal", "-journal"} {
		head, st, err := start(d, n+s)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		sides = append(sides, side{s, head, st})
	}
	for _, s := range append(sides, side{}) {
		if err := bytesTo(ctx, d, n+s.n, to+string(s.n)); err != nil {
			return err
		}
	}
	for _, s := range sides {
		head, st, err := start(d, n+s.n)
		if err != nil || !st.Same(s.st) || st.Size < s.st.Size || string(head) != string(s.head) || (s.n == "-journal" && version(st) != version(s.st)) {
			return errMoving
		}
	}
	if _, err := d.Lstat(n + "-journal"); err == nil && len(sides) == 0 {
		return errMoving
	}
	if now, err := d.Lstat(n); err != nil || version(now) != version(was) {
		return errMoving
	}
	// Reading takes the changes over or back; closing removes the log.
	db, err := sql.Open("sqlite", dsn(to, "_pragma=synchronous(OFF)"))
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	var x int
	err = db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&x)
	if err == nil {
		_, err = db.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)")
	}
	return errors.Join(err, db.Close())
}

func start(d *safefs.Dir, n Name) ([]byte, safefs.Info, error) {
	f, st, err := d.OpenFile(n)
	if err != nil {
		return nil, st, err
	}
	defer f.Close()
	b := make([]byte, 32)
	c, err := io.ReadFull(f, b)
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		err = nil
	}
	return b[:c], st, err
}

func bytesTo(ctx context.Context, d *safefs.Dir, n Name, to string) error {
	f, _, err := d.OpenFile(n)
	if err != nil {
		return err
	}
	defer f.Close()
	w, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	buf := make([]byte, 256<<10)
	for err == nil {
		var c int
		if c, err = f.Read(buf); c > 0 {
			if _, e := w.Write(buf[:c]); e != nil {
				err = e
			}
		}
		if ctx.Err() != nil {
			err = ctx.Err()
		}
	}
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return errors.Join(err, w.Close())
}

// settled waits until a further change would be seen in the times of the file.
func settled(look func() (safefs.Info, error)) (safefs.Info, error) {
	for range 5 {
		i, err := look()
		if yes, coarse := recent(i, time.Now()); err != nil || !yes || coarse {
			return i, err
		}
		time.Sleep(tick)
	}
	return look()
}

// closed opens a database that nobody else uses, without a trace beside it.
func closed(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", dsn(path, "mode=ro&immutable=1&_pragma=query_only(ON)"))
	if err == nil {
		db.SetMaxOpenConns(1)
	}
	return db, err
}

func tables(ctx context.Context, path string) (map[string]int64, error) {
	db, err := closed(path)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	return countTables(ctx, db)
}

// countTables leaves out virtual tables, which need the program that made them,
// and those of SQLite itself.
func countTables(ctx context.Context, db *sql.DB) (map[string]int64, error) {
	rows, err := db.QueryContext(ctx, `SELECT name FROM sqlite_schema WHERE type='table' AND name NOT LIKE 'sqlite\_%' ESCAPE '\' AND sql NOT LIKE 'CREATE VIRTUAL%' ORDER BY name LIMIT ?`, mostNames)
	if err != nil {
		return nil, err
	}
	var names []string
	size := 0
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			break
		}
		if size += len(n); size > mostBytes {
			break
		}
		names = append(names, n)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	out := map[string]int64{}
	for _, n := range names {
		var c int64
		err := db.QueryRowContext(ctx, `SELECT count(*) FROM "`+strings.ReplaceAll(n, `"`, `""`)+`"`).Scan(&c)
		if damaged(err) || ctx.Err() != nil {
			return out, errors.Join(err, ctx.Err())
		}
		if err == nil {
			out[n] = c
		}
	}
	return out, nil
}

func damaged(err error) bool {
	var se *sqlite.Error
	return errors.As(err, &se) && (se.Code()&0xff == 11 || se.Code()&0xff == 26)
}

// refusal is the word for a database that gave no copy.
func refusal(err error) string {
	switch {
	case errors.Is(err, errNoRoom), safefs.Full(err):
		return "database-no-room"
	case damaged(err):
		return "database-damaged"
	}
	return "database-locked"
}

// count tries a database that comes from a copy (BKP-R1).
func count(c *ops.Call, in CountIn, s *rpc.Stream) error {
	low()
	if in.Size < 0 {
		return badStream()
	}
	k, err := newDesk()
	if err != nil {
		return deskFault(err)
	}
	defer k.Close()
	if room := k.room(); room < in.Size+spare {
		return noSpace(in.Size, room)
	}
	f, err := os.OpenFile(k.path("copy"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return safefs.Fault(err, "")
	}
	defer f.Close()
	for n := int64(0); n < in.Size; {
		fr, err := s.Recv()
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		if n += int64(len(fr.Data)); err != nil || fr.Message != nil || n > in.Size {
			return badStream()
		}
		if _, err := f.Write(fr.Data); err != nil {
			if safefs.Full(err) {
				return noSpace(in.Size, k.room())
			}
			return safefs.Fault(err, "")
		}
	}
	out, err := examine(c, f.Name())
	if err != nil {
		return err
	}
	return s.Send(out)
}

func examine(ctx context.Context, path string) (CountOut, error) {
	out := CountOut{Tables: map[string]int64{}}
	db, err := closed(path)
	if err != nil {
		return out, err
	}
	defer db.Close()
	var said []string
	rows, err := db.QueryContext(ctx, "PRAGMA quick_check(10)")
	if err == nil {
		for rows.Next() {
			var l string
			if err = rows.Scan(&l); err != nil {
				break
			}
			said = append(said, l)
		}
		err = errors.Join(err, rows.Err(), rows.Close())
	}
	if err == nil {
		var t map[string]int64
		if t, err = countTables(ctx, db); t != nil {
			out.Tables = t
		}
	}
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	if err != nil {
		said = append(said, err.Error())
	}
	out.OK = len(said) == 1 && said[0] == "ok"
	if !out.OK {
		out.Detail = strings.Join(said, "\n")
		out.Detail = strings.ToValidUTF8(out.Detail[:min(len(out.Detail), 4000)], "")
	}
	return out, nil
}

func deskFault(err error) error {
	return fault.New(500, "BKP-NO-FOLDER", "NOVA cannot write into its own folder of this account.", "Check who owns the folder .local/state in the home folder.").WithDetail(err.Error())
}
