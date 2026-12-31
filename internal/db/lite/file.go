package lite

import (
	"encoding/binary"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"time"

	sqlite3 "modernc.org/sqlite/lib"

	"github.com/nova-desktop/nova/internal/db"
)

// Magic is how every file begins.
const Magic = "SQLite format 3\x00"

const headerSize = 100

// Header is what the first bytes of a file tell.
type Header struct {
	PageSize int64
	Pages    int64 // that the file should have, 0 if it does not tell
	Log      bool  // changes first go into a log beside the file (WAL)
	Encoding int   // 1 UTF-8, 2 and 3 UTF-16
	Written  uint32
}

// ParseHeader returns false if this is no database of SQLite.
func ParseHeader(b []byte) (h Header, ok bool) {
	if len(b) < headerSize || string(b[:len(Magic)]) != Magic {
		return h, false
	}
	h.PageSize = int64(binary.BigEndian.Uint16(b[16:]))
	if h.PageSize == 1 {
		h.PageSize = 65536
	}
	h.Log = b[18] == 2 || b[19] == 2
	h.Written = binary.BigEndian.Uint32(b[24:])
	h.Encoding = int(binary.BigEndian.Uint32(b[56:]))
	// Old programs do not keep the number of pages up to date.
	if binary.BigEndian.Uint32(b[92:]) == h.Written {
		h.Pages = int64(binary.BigEndian.Uint32(b[28:]))
	}
	return h, true
}

// ReadHeader opens and closes the file. On systems other than Linux this ends
// the locks that this process has on it, see worker/dbs.
func ReadHeader(path string) (h Header, ok bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return h, false, err
	}
	defer f.Close()
	b := make([]byte, headerSize)
	n, err := io.ReadFull(f, b)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return h, false, err
	}
	h, ok = ParseHeader(b[:n])
	return h, ok, nil
}

// mark changes with every change of the file or its log.
type mark struct {
	info  os.FileInfo
	log   int64 // size, -1 without one
	logAt time.Time
}

func look(path string) (m mark, err error) {
	if m.info, err = os.Lstat(path); err != nil {
		return m, err
	}
	m.log = -1
	if i, err := os.Lstat(path + "-wal"); err == nil {
		m.log, m.logAt = i.Size(), i.ModTime()
	}
	return m, nil
}

func (m mark) file(o mark) bool {
	return os.SameFile(m.info, o.info) && m.info.Size() == o.info.Size() && m.info.ModTime().Equal(o.info.ModTime())
}

// resolve returns the path without links and refuses what is not a file.
func resolve(path string) (string, mark, error) {
	if !filepath.IsAbs(path) {
		return "", mark{}, fail(db.FailDatabase, "the path of the file has to be absolute")
	}
	p, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", mark{}, err
	}
	m, err := look(p)
	if err != nil {
		return "", m, err
	}
	if !m.info.Mode().IsRegular() {
		return "", m, fail(db.FailDatabase, "this is not an ordinary file")
	}
	return p, m, nil
}

// open opens an existing file. still tells that it was opened as one that
// nobody writes to: without locks and without files beside it. That is only
// true as long as its mark stays the same.
func open(path string, m mark, readOnly bool) (c *conn, still bool, err error) {
	h, ok, err := ReadHeader(path)
	if err != nil {
		return nil, false, err
	}
	if !ok && m.info.Size() > 0 {
		return nil, false, fail(db.FailDamaged, "this file is not a database of SQLite, or it is encrypted")
	}
	uri := "file:" + (&url.URL{Path: path}).EscapedPath()
	flags := int32(sqlite3.SQLITE_OPEN_READWRITE)
	if readOnly {
		flags = sqlite3.SQLITE_OPEN_READONLY
		uri += "?mode=ro"
		// A log is only read with the help of further files, which would be
		// made. Without a log the file is complete.
		if still = h.Log && m.log <= 0; still {
			uri += "&immutable=1"
		}
	} else {
		uri += "?mode=rw"
	}
	if c, err = openFile(uri, flags); err != nil {
		return nil, false, err
	}
	c.readOnly = readOnly
	return c, still, nil
}
