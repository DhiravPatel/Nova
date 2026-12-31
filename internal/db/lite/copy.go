package lite

import (
	"context"
	"encoding/binary"
	"errors"
	"net/url"
	"strconv"
	"time"

	sqlite3 "modernc.org/sqlite/lib"

	"github.com/nova-desktop/nova/internal/db"
)

const (
	pagesAtOnce = 1024
	restartsMax = 3
	linesMax    = 100
	lineMax     = 500
)

var (
	wholeSize int64 = 64 << 20 // copied in one go, although others cannot write meanwhile

	errAnother = errors.New("the path leads to another file now")
)

// Blank is the only page of an empty database. A file is made with it and then
// opened by its path; that token is found inside proves that the path still
// leads to the same file. Nothing else can be overwritten in this way.
func Blank(like Header, token int32) []byte {
	size := like.PageSize
	if size < 512 || size > 65536 || size&(size-1) != 0 {
		size = 4096
	}
	b := make([]byte, size)
	copy(b, Magic)
	binary.BigEndian.PutUint16(b[16:], uint16(size&0xffff|size>>16)) // 65536 is written as 1
	b[18], b[19] = 1, 1
	b[21], b[22], b[23] = 64, 32, 32
	binary.BigEndian.PutUint32(b[24:], 1)
	binary.BigEndian.PutUint32(b[28:], 1)
	binary.BigEndian.PutUint32(b[44:], 4)
	binary.BigEndian.PutUint32(b[56:], uint32(min(max(like.Encoding, 1), 3)))
	binary.BigEndian.PutUint32(b[60:], uint32(token))
	binary.BigEndian.PutUint32(b[92:], 1)
	binary.BigEndian.PutUint32(b[96:], sqlite3.SQLITE_VERSION_NUMBER)
	b[100] = 13                                              // a leaf of a table without rows
	binary.BigEndian.PutUint16(b[105:], uint16(size&0xffff)) // 0 means 65536
	return b
}

// fill opens a file that was made with Blank, to write it without a journal:
// nobody else knows it yet.
func fill(path string, token int32) (*conn, error) {
	c, err := openFile("file:"+(&url.URL{Path: path}).EscapedPath()+"?mode=rw", sqlite3.SQLITE_OPEN_READWRITE)
	if err != nil {
		return nil, err
	}
	c.free = true
	v, err := c.one("PRAGMA user_version")
	if err == nil && v != strconv.Itoa(int(token)) {
		err = errAnother
	}
	if err == nil {
		err = c.option(sqlite3.SQLITE_DBCONFIG_DEFENSIVE, 0)
	}
	for _, s := range []string{"locking_mode = EXCLUSIVE", "journal_mode = OFF", "synchronous = OFF", "cache_size = -8000"} {
		if err == nil {
			err = c.exec("PRAGMA " + s)
		}
	}
	if err != nil {
		c.close()
		return nil, err
	}
	return c, nil
}

// Copy writes one moment of the database into the file to, which was made with
// Blank. The application can go on: with a log it is never held up, without
// one only for a moment.
func Copy(ctx context.Context, from, to string, token int32) error {
	x, err := Open(ctx, db.Address{Kind: db.SQLite, File: from, ReadOnly: true})
	if err != nil {
		return err
	}
	e := x.(*engine)
	defer e.Close()
	d, err := fill(to, token)
	if err != nil {
		return failed(ctx, err, "")
	}
	defer d.close()
	mode, err := e.c.one("PRAGMA journal_mode")
	if err == nil {
		err = e.c.guard(ctx, func() error {
			hold := e.still || mode == "wal" || e.seen.info.Size() <= wholeSize
			return e.c.copyTo(ctx, d, hold)
		})
	}
	if err == nil {
		err = e.settled()
	}
	return failed(ctx, err, "")
}

func (c *conn) copyTo(ctx context.Context, d *conn, hold bool) (err error) {
	if hold {
		if err := c.exec("BEGIN"); err != nil {
			return err
		}
		defer c.exec("ROLLBACK") //nolint:errcheck // nothing was written
		if _, err := c.one("SELECT count(*) FROM sqlite_schema"); err != nil {
			return err
		}
	}
	main, err := d.put("main")
	if err != nil {
		return err
	}
	b := sqlite3.Xsqlite3_backup_init(d.tls, d.db, main, c.db, main)
	if b == 0 {
		return d.failed(sqlite3.Xsqlite3_errcode(d.tls, d.db))
	}
	open := true
	finish := func() error {
		if !open {
			return nil
		}
		open = false
		if rc := sqlite3.Xsqlite3_backup_finish(d.tls, b); rc != sqlite3.SQLITE_OK {
			return d.failed(rc)
		}
		return nil
	}
	defer finish() //nolint:errcheck // after an error
	left, restarts, since := int32(0), 0, time.Now()
	for first := true; ; first = false {
		if err := ctx.Err(); err != nil {
			return err
		}
		switch rc := sqlite3.Xsqlite3_backup_step(d.tls, b, pagesAtOnce); rc & 0xff {
		case sqlite3.SQLITE_DONE:
			return finish()
		case sqlite3.SQLITE_OK:
			since = time.Now()
		case sqlite3.SQLITE_BUSY, sqlite3.SQLITE_LOCKED:
			if time.Since(since) > lockTime {
				return &failure{code: rc, message: "database is locked", at: -1}
			}
			time.Sleep(5 * time.Millisecond)
			continue
		default:
			if err := finish(); err != nil {
				return err
			}
			return &failure{code: rc, message: "the file could not be copied", at: -1}
		}
		now := sqlite3.Xsqlite3_backup_remaining(d.tls, b)
		if !first && now >= left { // somebody wrote, and it began again
			if restarts++; restarts > restartsMax {
				return &db.Failure{Class: db.FailLock, Message: "the file is changed again and again while it is copied", Hint: hintWriting}
			}
		}
		if left = now; !hold {
			time.Sleep(time.Millisecond) // others get their turn
		}
	}
}

// Check reads the whole file and returns what is wrong with it.
func Check(ctx context.Context, path string) (lines []string, err error) {
	x, err := Open(ctx, db.Address{Kind: db.SQLite, File: path, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	e := x.(*engine)
	defer e.Close()
	add := func(l string) {
		if r := []rune(short(l)); len(lines) < linesMax {
			lines = append(lines, string(r[:min(len(r), lineMax)]))
		}
	}
	err = e.c.guard(ctx, func() error {
		err := e.c.each("PRAGMA integrity_check("+strconv.Itoa(linesMax)+")", func(s *stmt) error {
			if l := s.string(0); l != "ok" {
				add(l)
			}
			return nil
		})
		if err != nil {
			return err
		}
		return e.c.each("PRAGMA foreign_key_check", func(s *stmt) error {
			add("a row of " + s.string(0) + " belongs to one of " + s.string(2) + " that does not exist")
			if len(lines) == linesMax {
				return errEnough
			}
			return nil
		})
	})
	var f *failure
	switch {
	case errors.Is(err, errEnough):
		err = nil
	case errors.As(err, &f) && class(f) == db.FailDamaged:
		add(f.message)
		err = nil
	case errors.As(err, &f) && f.code&0xff == sqlite3.SQLITE_ERROR && len(lines) == 0:
		// The rules between tables name a table or column that is missing.
		add(f.message)
		err = nil
	}
	if err == nil {
		err = e.settled()
	}
	return lines, failed(ctx, err, "")
}

var errEnough = errors.New("enough lines")
