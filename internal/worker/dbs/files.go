package dbs

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"os/user"
	"strconv"
	"strings"
	"time"

	"modernc.org/sqlite"

	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/lite"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/sto/disks"
)

const (
	lookTime = 2 * time.Second
	spare    = 64 << 20 // stays free on the disk
)

// Register adds the operations.
func Register(r *ops.Registry) {
	// Usually, closing any descriptor of a file ends all locks that a process
	// has on it, also those of SQLite. This process opens files for many
	// reasons, so it uses the other kind of locks, which knows no such trap.
	// Only Linux has them.
	_, _ = sqlite.OFDLocking(true)
	ops.Handle(r, db.OpTest, func(c *ops.Call, a db.Address) (db.Test, error) {
		if err := address(&a); err != nil {
			return db.Test{}, err
		}
		return lite.Test(c, a), nil
	})
	ops.Stream(r, db.OpSession, func(c *ops.Call, a db.Address, s *rpc.Stream) error {
		if err := address(&a); err != nil {
			return err
		}
		return db.ServeSession(c, lite.Open, a, s)
	})
	ops.Handle(r, OpFileLook, func(c *ops.Call, in FileIn) (FileLook, error) { return look(c, in.Path) })
	ops.Handle(r, OpFileCheck, func(c *ops.Call, in FileIn) (FileCheck, error) { return check(c, in.Path) })
	ops.Handle(r, OpFileCopy, func(c *ops.Call, in FileTo) (FileMade, error) { return copyFile(c, in) })
	ops.Handle(r, OpFileRescue, func(c *ops.Call, in FileTo) (FileRescued, error) { return rescue(c, in) })
	ops.Handle(r, OpFilesFind, func(c *ops.Call, in FindIn) (Found, error) { return find(c, in, findTime) })
	RegisterSteps(r)
	RegisterExport(r)
}

// address refuses servers: this process does not go to the network for them.
func address(a *db.Address) error {
	if a.Kind != db.SQLite || a.Host != "" || a.Via != nil {
		return fault.NotFound()
	}
	n, err := safefs.FromWire(a.File)
	if err != nil || n.CheckPath() != nil {
		return fault.Invalid("file", "This is not the path of a file.")
	}
	a.File = string(n)
	return nil
}

// words turns a failure into a sentence for a person.
func words(err error, n safefs.Name) error {
	f := db.Failed(err)
	if f == nil {
		return safefs.Fault(err, n)
	}
	detail := f.Message
	if f.Hint != "" {
		detail += "\n" + f.Hint
	}
	switch f.Class {
	case db.FailStopped:
		return context.Canceled
	case db.FailTimeout:
		return context.DeadlineExceeded
	case db.FailLock:
		return fault.Spec("DBS-21-E1").With("again", true).WithDetail(detail)
	case db.FailDamaged:
		return fault.Spec("DBS-21-E2").WithDetail(detail)
	case db.FailDenied:
		return safefs.Fault(fs.ErrPermission, n)
	case db.FailDatabase, db.FailConnection:
		return safefs.Fault(fs.ErrNotExist, n)
	}
	return fault.New(422, "DBS-FILE", "NOVA could not work with this file.", "Read what SQLite says about it.").WithDetail(detail)
}

// target is the file behind a path, in its opened folder.
type target struct {
	dir  *safefs.Dir
	name safefs.Name
	path safefs.Name // without links
	st   safefs.Info
}

func at(path safefs.Name) (t target, err error) {
	if t.dir, t.name, err = safefs.Resolve(path); err != nil {
		return t, safefs.Fault(err, path.Base())
	}
	if t.st, err = t.dir.Lstat(t.name); err == nil && t.st.Kind != safefs.File {
		err = safefs.ErrSpecial
		if t.st.Kind == safefs.Folder {
			err = fs.ErrNotExist
		}
	}
	var in safefs.Name
	if err == nil {
		in, err = t.dir.Path()
	}
	if err != nil {
		t.dir.Close()
		return t, safefs.Fault(err, path.Base())
	}
	t.path = in.Join(t.name)
	return t, nil
}

func ownerName(uid uint32) string {
	s := strconv.FormatUint(uint64(uid), 10)
	if u, err := user.LookupId(s); err == nil {
		return u.Username
	}
	return s
}

func look(ctx context.Context, path safefs.Name) (out FileLook, err error) {
	t, err := at(path)
	if err != nil {
		return out, err
	}
	defer t.dir.Close()
	out = FileLook{Path: t.path, Size: t.st.Size, Modified: t.st.Modified, Owner: ownerName(t.st.UID), Writable: t.dir.Access(t.name, 2), Companions: []string{}}
	size := map[string]int64{}
	for _, s := range []string{"-wal", "-shm", "-journal"} {
		if i, err := t.dir.Lstat(t.name + safefs.Name(s)); err == nil && i.Kind == safefs.File {
			out.Companions = append(out.Companions, s)
			size[s] = i.Size
		}
	}
	if s, err := disks.Of(t.dir.FD()); err == nil {
		out.Network = disks.Network(s.Type) || strings.HasPrefix(s.Type, "fuse")
	}
	f, _, err := t.dir.OpenFile(t.name)
	if err != nil {
		return out, safefs.Fault(err, t.name)
	}
	b := make([]byte, 4096)
	n, err := io.ReadFull(f, b)
	f.Close()
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return out, safefs.Fault(err, t.name)
	}
	b = b[:n]
	if n == 0 { // a new database, still without content
		out.Journal = "rollback"
		return out, nil
	}
	h, ok := lite.ParseHeader(b)
	if !ok {
		out.NotADatabase = true
		out.Encrypted = t.st.Size%1024 == 0 && noise(b)
		return out, nil
	}
	if v := binary.BigEndian.Uint32(b[96:]); v > 3_000_000 {
		out.Version = fmt.Sprintf("%d.%d.%d", v/1_000_000, v/1000%1000, v%1000)
	}
	out.PageSize, out.Journal = h.PageSize, "rollback"
	if h.PageSize > 0 {
		out.Pages = t.st.Size / h.PageSize
	}
	if h.Log {
		out.Journal = "wal"
		_, wal := size["-wal"]
		out.CompanionsMissing = !wal
	}
	// With content, this file takes back a change that did not end.
	out.Unsettled = size["-journal"] > 0
	if size["-wal"] == 0 && h.Pages > out.Pages {
		out.Damaged = true // cut off
		return out, nil
	}
	if _, shm := size["-shm"]; size["-wal"] > 0 && !shm {
		return out, nil // looking inside would leave a file here
	}
	ctx, cancel := context.WithTimeout(ctx, lookTime)
	defer cancel()
	e, err := lite.Open(ctx, db.Address{Kind: db.SQLite, File: string(t.path), ReadOnly: true})
	if err == nil {
		e.Close()
		return out, nil
	}
	switch {
	case db.Is(err, db.FailDamaged):
		out.Damaged = true
	case db.Is(err, db.FailLock, db.FailTimeout):
		out.Busy = true
	case db.Is(err, db.FailReadOnly) && out.Unsettled:
	default:
		return out, words(err, t.name)
	}
	return out, nil
}

// noise tells whether bytes look like chance, as encrypted ones do. Other
// files begin with something that repeats.
func noise(b []byte) bool {
	if len(b) < 1024 {
		return false
	}
	var count [256]float64
	for _, x := range b {
		count[x]++
	}
	bits, n := 0.0, float64(len(b))
	for _, c := range count {
		if c > 0 {
			bits -= c / n * math.Log2(c/n)
		}
	}
	return bits > 7.75
}

func check(ctx context.Context, path safefs.Name) (out FileCheck, err error) {
	t, err := at(path)
	if err != nil {
		return out, err
	}
	defer t.dir.Close()
	l, err := lite.Check(ctx, string(t.path))
	if db.Is(err, db.FailDamaged) { // not even the beginning can be read
		l, err = []string{db.Failed(err).Message}, nil
	}
	if err != nil {
		return out, words(err, t.name)
	}
	if l == nil {
		l = []string{}
	}
	return FileCheck{OK: len(l) == 0, Lines: l}, nil
}

// create lets fill write a new file. It gets its name only when it is
// complete, and never takes the place of another one.
func create(in FileTo, fill func(from, to string, token int32) error) (out FileMade, err error) {
	t, err := at(in.Path)
	if err != nil {
		return out, err
	}
	defer t.dir.Close()
	d, name, err := safefs.Locate(in.To)
	if err != nil {
		return out, safefs.Fault(err, in.To.Base())
	}
	defer d.Close()
	if _, err := d.Lstat(name); err == nil {
		return out, safefs.Fault(fs.ErrExist, name)
	}
	for _, s := range []safefs.Name{"-wal", "-journal"} {
		// They would be taken for the log of the new file and change it.
		if _, err := d.Lstat(name + s); err == nil {
			return out, safefs.Fault(fs.ErrExist, name+s)
		}
	}
	need := t.st.Size
	if i, err := t.dir.Lstat(t.name + "-wal"); err == nil {
		need += i.Size
	}
	if s, err := disks.Of(d.FD()); err == nil && s.Free < need+spare {
		return out, noSpace(need, s.Free)
	}
	h := lite.Header{PageSize: 4096, Encoding: 1}
	if f, _, err := t.dir.OpenFile(t.name); err != nil {
		return out, safefs.Fault(err, t.name)
	} else {
		b := make([]byte, 100)
		if _, err := io.ReadFull(f, b); err == nil {
			if x, ok := lite.ParseHeader(b); ok {
				h = x
			}
		}
		f.Close()
	}
	var r [4]byte
	if _, err := rand.Read(r[:]); err != nil {
		return out, err
	}
	token := int32(binary.BigEndian.Uint32(r[:])>>1) | 1
	temp := safefs.TempName()
	f, err := d.Create(temp, 0o600)
	if err != nil {
		return out, safefs.Fault(err, name)
	}
	defer f.Close()
	done := false
	defer func() {
		if !done {
			_ = d.Unlink(temp)
		}
	}()
	if _, err := f.Write(lite.Blank(h, token)); err != nil {
		return out, safefs.Fault(err, name)
	}
	folder, err := d.Path()
	if err != nil {
		return out, safefs.Fault(err, name)
	}
	if err := fill(string(t.path), string(folder.Join(temp)), token); err != nil {
		if db.Is(err, db.FailSpace) {
			s, _ := disks.Of(d.FD())
			return out, noSpace(need, s.Free)
		}
		return out, words(err, t.name)
	}
	// Whoever could not read the original cannot read the new file either.
	if err := f.Chmod(os.FileMode(t.st.Mode&0o777 | 0o600)); err != nil {
		return out, safefs.Fault(err, name)
	}
	if err := f.Sync(); err != nil {
		return out, safefs.Fault(err, name)
	}
	st, err := safefs.StatFile(f)
	if err != nil {
		return out, safefs.Fault(err, name)
	}
	if err := d.Rename(temp, d, name); err != nil {
		return out, safefs.Fault(err, name)
	}
	done = true
	d.Sync()
	return FileMade{Path: folder.Join(name), Size: st.Size}, nil
}

func noSpace(need, free int64) error {
	return fault.New(507, "DBS-NO-SPACE", "There is not enough space on this disk.", "Free some space or choose another disk. The file was not changed.").With("need", need).With("free", free)
}

func copyFile(ctx context.Context, in FileTo) (FileMade, error) {
	return create(in, func(from, to string, token int32) error { return lite.Copy(ctx, from, to, token) })
}

func rescue(ctx context.Context, in FileTo) (out FileRescued, err error) {
	out.FileMade, err = create(in, func(from, to string, token int32) error {
		r, err := lite.Rescue(ctx, from, to, token)
		out.Tables, out.Left = make([]RescuedTable, len(r.Tables)), r.Left
		for i, t := range r.Tables {
			out.Tables[i] = RescuedTable(t)
		}
		return err
	})
	return out, err
}
