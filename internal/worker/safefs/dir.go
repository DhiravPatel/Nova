package safefs

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

type Kind string

const (
	File   Kind = "file"
	Folder Kind = "folder"
	Link   Kind = "link"
	FIFO   Kind = "fifo"
	Socket Kind = "socket"
	Device Kind = "device"
)

var (
	// ErrSpecial is returned for FIFOs, sockets and devices.
	ErrSpecial = errors.New("not an ordinary file")
	// ErrOtherDisk is returned where another file system begins.
	ErrOtherDisk = errors.New("another file system is mounted here")
	// ErrChanged is returned when a file is not the expected one any more.
	ErrChanged = errors.New("changed in the meantime")
)

// Info is what the system knows about an entry.
type Info struct {
	Kind              Kind
	Size              int64
	Used              int64  // bytes on the disk
	Mode              uint32 // rights with the three special bits
	UID, GID          uint32
	Dev, Ino          uint64
	Links             uint64
	Modified, Changed time.Time
	Accessed          time.Time
}

// Same reports whether both are the same object on the disk.
func (i Info) Same(o Info) bool { return i.Dev == o.Dev && i.Ino == o.Ino }

// Ident names the object, whatever it is called. It changes with nothing but
// the object.
func (i Info) Ident() string {
	return strconv.FormatUint(i.Dev, 36) + "-" + strconv.FormatUint(i.Ino, 36)
}

// Version changes with every change of content or attributes.
func (i Info) Version() string {
	return i.Ident() + "-" + strconv.FormatInt(i.Size, 36) + "-" + strconv.FormatInt(i.Modified.UnixNano(), 36)
}

func infoOf(s *unix.Stat_t) Info {
	i := Info{Size: s.Size, Used: int64(s.Blocks) * 512, Mode: uint32(s.Mode) & 0o7777, UID: s.Uid, GID: s.Gid,
		Dev: uint64(s.Dev), Ino: uint64(s.Ino), Links: uint64(s.Nlink),
		Modified: time.Unix(s.Mtim.Unix()), Changed: time.Unix(s.Ctim.Unix()), Accessed: time.Unix(s.Atim.Unix())}
	switch uint32(s.Mode) & unix.S_IFMT {
	case unix.S_IFREG:
		i.Kind = File
	case unix.S_IFDIR:
		i.Kind = Folder
	case unix.S_IFLNK:
		i.Kind = Link
	case unix.S_IFIFO:
		i.Kind = FIFO
	case unix.S_IFSOCK:
		i.Kind = Socket
	default:
		i.Kind = Device
	}
	return i
}

func kindOf(m fs.FileMode) Kind {
	switch {
	case m.IsRegular():
		return File
	case m&fs.ModeDir != 0:
		return Folder
	case m&fs.ModeSymlink != 0:
		return Link
	case m&fs.ModeNamedPipe != 0:
		return FIFO
	case m&fs.ModeSocket != 0:
		return Socket
	}
	return Device
}

func again(fn func() error) error {
	for {
		if err := fn(); err != unix.EINTR {
			return err
		}
	}
}

func fail(op string, n Name, err error) error {
	if err == nil {
		return nil
	}
	return &fs.PathError{Op: op, Path: n.Display(), Err: err}
}

func openat(dir int, n Name, flags int, mode uint32) (fd int, err error) {
	err = again(func() error { fd, err = unix.Openat(dir, string(n), flags|unix.O_CLOEXEC, mode); return err })
	return fd, fail("open", n, err)
}

// Dir is an opened folder. All methods take one plain name and never follow
// a link.
type Dir struct{ fd int }

// Open opens a folder by its absolute path. The system resolves links on the
// way; from then on the opened folder counts, not the path.
func Open(path Name) (*Dir, error) {
	if err := path.CheckPath(); err != nil {
		return nil, err
	}
	fd, err := openFolder(unix.AT_FDCWD, path, 0)
	if err != nil {
		return nil, err
	}
	return &Dir{fd}, nil
}

// openFolder also opens a folder that may be entered but not read.
func openFolder(dir int, n Name, flags int) (int, error) {
	fd, err := openat(dir, n, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NONBLOCK|flags, 0)
	if errors.Is(err, fs.ErrPermission) && openPath != 0 {
		if p, err2 := openat(dir, n, openPath|unix.O_DIRECTORY|flags, 0); err2 == nil {
			return p, nil
		}
	}
	return fd, err
}

// Locate opens the parent of a path and returns it with the last name.
func Locate(path Name) (*Dir, Name, error) {
	if err := path.CheckPath(); err != nil {
		return nil, "", err
	}
	if path == "/" {
		return nil, "", fail("open", path, unix.EBUSY)
	}
	d, err := Open(path.Parent())
	return d, path.Base(), err
}

// Resolve is Locate for the object behind a path: if the last name is a link,
// it follows it, step by step, up to the parent of the real object.
func Resolve(path Name) (*Dir, Name, error) {
	d, base, err := Locate(path)
	for range 40 {
		if err != nil {
			return nil, "", err
		}
		st, err := d.Lstat(base)
		if err != nil || st.Kind != Link {
			return d, base, nil //nolint:nilerr // a missing target may be created by the caller
		}
		to, err := d.Readlink(base)
		if err != nil {
			d.Close()
			return nil, "", err
		}
		t := string(to)
		dir := unix.AT_FDCWD
		if !strings.HasPrefix(t, "/") {
			dir = d.fd
		}
		// Only the last part is taken off; the system walks the rest.
		t = strings.TrimRight(t, "/")
		cut := strings.LastIndexByte(t, '/')
		next, last := ".", t[cut+1:]
		if cut >= 0 {
			next = t[:cut+1]
		}
		if last == "" || last == "." || last == ".." {
			d.Close()
			return nil, "", fail("open", path, unix.EISDIR)
		}
		fd, err := openFolder(dir, Name(next), 0)
		d.Close()
		if err != nil {
			return nil, "", err
		}
		d, base = &Dir{fd}, Name(last)
	}
	d.Close()
	return nil, "", fail("open", path, unix.ELOOP)
}

func (d *Dir) Close() error {
	if d == nil || d.fd < 0 {
		return nil
	}
	fd := d.fd
	d.fd = -1
	return unix.Close(fd)
}

// FD is the descriptor, valid until Close.
func (d *Dir) FD() int { return d.fd }

// Stat is about the opened folder itself.
func (d *Dir) Stat() (Info, error) {
	var s unix.Stat_t
	err := again(func() error { return unix.Fstat(d.fd, &s) })
	return infoOf(&s), fail("stat", ".", err)
}

func (d *Dir) stat(n Name, flags int) (Info, error) {
	var s unix.Stat_t
	if err := again(func() error { return unix.Fstatat(d.fd, string(n), &s, flags) }); err != nil {
		return Info{}, fail("stat", n, err)
	}
	return infoOf(&s), nil
}

// Lstat is about the entry itself.
func (d *Dir) Lstat(n Name) (Info, error) { return d.stat(n, unix.AT_SYMLINK_NOFOLLOW) }

// Target is about what a link leads to. Only for showing, never for deciding.
func (d *Dir) Target(n Name) (Info, error) { return d.stat(n, 0) }

// Access asks the system whether the account may read (4), write (2) or enter
// (1). Only for showing, never for deciding.
func (d *Dir) Access(n Name, mode uint32) bool {
	return unix.Faccessat(d.fd, string(n), mode, unix.AT_EACCESS) == nil
}

func (d *Dir) Readlink(n Name) (Name, error) {
	for size := 256; ; size *= 2 {
		b := make([]byte, size)
		var c int
		err := again(func() (err error) { c, err = unix.Readlinkat(d.fd, string(n), b); return err })
		if err != nil {
			return "", fail("readlink", n, err)
		}
		if c < size {
			return Name(b[:c]), nil
		}
	}
}

// Sub opens a folder inside. It refuses links, and with sameDisk also every
// mount, with ErrOtherDisk.
func (d *Dir) Sub(n Name, sameDisk bool) (*Dir, error) {
	fd, err := openSub(d.fd, n, sameDisk)
	if err != nil {
		return nil, err
	}
	return &Dir{fd}, nil
}

// OpenFile opens an ordinary file for reading and tells about what was really
// opened.
func (d *Dir) OpenFile(n Name) (*os.File, Info, error) { return d.OpenFlags(n, unix.O_RDONLY, 0) }

// OpenFlags opens an ordinary file, never through a link.
func (d *Dir) OpenFlags(n Name, flags int, mode uint32) (*os.File, Info, error) {
	fd, err := openat(d.fd, n, flags|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_NOCTTY, mode)
	if err != nil {
		if errors.Is(err, unix.ENXIO) || errors.Is(err, unix.EOPNOTSUPP) {
			err = ErrSpecial // a FIFO without a reader or a socket
		}
		return nil, Info{}, err
	}
	var s unix.Stat_t
	if err := again(func() error { return unix.Fstat(fd, &s) }); err != nil {
		unix.Close(fd)
		return nil, Info{}, fail("stat", n, err)
	}
	st := infoOf(&s)
	if st.Kind != File {
		unix.Close(fd)
		if st.Kind == Folder {
			return nil, st, fail("open", n, unix.EISDIR)
		}
		return nil, st, ErrSpecial
	}
	_ = unix.SetNonblock(fd, false)
	return os.NewFile(uintptr(fd), n.Display()), st, nil
}

// Create makes a new file and fails if the name exists.
func (d *Dir) Create(n Name, mode uint32) (*os.File, error) {
	f, _, err := d.OpenFlags(n, unix.O_RDWR|unix.O_CREAT|unix.O_EXCL, mode)
	return f, err
}

func (d *Dir) Mkdir(n Name, mode uint32) error {
	return fail("mkdir", n, again(func() error { return unix.Mkdirat(d.fd, string(n), mode) }))
}

func (d *Dir) Symlink(target, n Name) error {
	return fail("symlink", n, again(func() error { return unix.Symlinkat(string(target), d.fd, string(n)) }))
}

// HardLink gives an object of another folder a second name here.
func (d *Dir) HardLink(from *Dir, old, n Name) error {
	return fail("link", n, again(func() error { return unix.Linkat(from.fd, string(old), d.fd, string(n), 0) }))
}

// Unlink removes anything but a folder.
func (d *Dir) Unlink(n Name) error {
	return fail("delete", n, again(func() error { return unix.Unlinkat(d.fd, string(n), 0) }))
}

// Rmdir removes an empty folder.
func (d *Dir) Rmdir(n Name) error {
	return fail("delete", n, again(func() error { return unix.Unlinkat(d.fd, string(n), unix.AT_REMOVEDIR) }))
}

// Rename never replaces: it fails with fs.ErrExist if the new name is taken.
func (d *Dir) Rename(old Name, to *Dir, n Name) error {
	return fail("rename", old, again(func() error { return renameNew(d.fd, string(old), to.fd, string(n)) }))
}

// Replace renames and replaces a file of the new name in one step.
func (d *Dir) Replace(old Name, to *Dir, n Name) error {
	return fail("rename", old, again(func() error { return unix.Renameat(d.fd, string(old), to.fd, string(n)) }))
}

// Exchange swaps two entries in one step. It fails with ErrUnsupported on
// file systems that cannot do this.
func (d *Dir) Exchange(a Name, to *Dir, b Name) error {
	return fail("rename", a, again(func() error { return exchange(d.fd, string(a), to.fd, string(b)) }))
}

func (d *Dir) Chmod(n Name, mode uint32) error {
	return fail("chmod", n, again(func() error { return unix.Fchmodat(d.fd, string(n), mode, 0) }))
}

// Sync makes changes of names in this folder lasting.
func (d *Dir) Sync() {
	_ = again(func() error { return unix.Fsync(d.fd) })
}

// Entry is one name in a folder with the kind that the folder itself knows.
type Entry struct {
	Name Name
	Kind Kind
}

// Each calls fn for every entry, in the order of the disk, without keeping
// them in memory.
func (d *Dir) Each(fn func(Entry) error) error {
	fd, err := openat(d.fd, ".", unix.O_RDONLY|unix.O_DIRECTORY, 0)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), fdPath(fd))
	defer f.Close()
	for {
		list, err := f.ReadDir(1024)
		for _, e := range list {
			if err := fn(Entry{Name(e.Name()), kindOf(e.Type())}); err != nil {
				return err
			}
		}
		if err == io.EOF || (err == nil && len(list) == 0) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// Empty reports whether the folder has no entries.
func (d *Dir) Empty() (bool, error) {
	stop := errors.New("stop")
	err := d.Each(func(Entry) error { return stop })
	if errors.Is(err, stop) {
		return false, nil
	}
	return err == nil, err
}

// Path asks the system where the opened folder is now.
func (d *Dir) Path() (Name, error) {
	p, err := pathOf(d.fd)
	return Name(p), err
}

// Reopen returns a second handle of the same folder.
func (d *Dir) Reopen() (*Dir, error) {
	fd, err := openFolder(d.fd, ".", 0)
	if err != nil {
		return nil, err
	}
	return &Dir{fd}, nil
}

// Up opens the parent of the opened folder.
func (d *Dir) Up() (*Dir, error) {
	fd, err := openFolder(d.fd, "..", 0)
	if err != nil {
		return nil, err
	}
	return &Dir{fd}, nil
}

// Walk opens the folder at a relative path below d. Missing folders are made
// if make is given; it is called right after a new one was made.
func (d *Dir) Walk(rel Name, make func(parent *Dir, n Name) error) (*Dir, error) {
	cur, err := d.Reopen()
	if err != nil || rel == "" || rel == "." {
		return cur, err
	}
	for part := range strings.SplitSeq(string(rel), "/") {
		n := Name(part)
		if err := n.Check(); err != nil {
			cur.Close()
			return nil, err
		}
		next, err := cur.Sub(n, false)
		if errors.Is(err, fs.ErrNotExist) && make != nil {
			if err = make(cur, n); err == nil || errors.Is(err, fs.ErrExist) {
				next, err = cur.Sub(n, false)
			}
		}
		cur.Close()
		if err != nil {
			return nil, err
		}
		cur = next
	}
	return cur, nil
}

// FreeName finds "report (2).pdf" for "report.pdf". Another program can still
// be faster, so the caller creates with a method that fails on a taken name.
func (d *Dir) FreeName(n Name) (Name, error) {
	stem, ext := SplitExt(n)
	if st, err := d.Lstat(n); err == nil && st.Kind == Folder {
		stem, ext = string(n), ""
	}
	for i := 2; i < 100_000; i++ {
		s := stem
		tail := fmt.Sprintf(" (%d)%s", i, ext)
		if over := len(s) + len(tail) - MaxName; over > 0 && over < len(s) {
			s = strings.ToValidUTF8(s[:len(s)-over], "")
		}
		c := Name(s + tail)
		if _, err := d.Lstat(c); errors.Is(err, fs.ErrNotExist) {
			return c, nil
		} else if err != nil {
			return "", err
		}
	}
	return "", fail("create", n, unix.EEXIST)
}

// SplitExt takes the ending off, and knows double ones such as ".tar.gz".
// ".profile" has no ending.
func SplitExt(n Name) (stem, ext string) {
	s := string(n)
	ext = filepath.Ext(s)
	if ext == s || ext == "." {
		return s, ""
	}
	stem = strings.TrimSuffix(s, ext)
	if strings.HasSuffix(stem, ".tar") && len(stem) > 4 {
		stem, ext = stem[:len(stem)-4], ".tar"+ext
	}
	return stem, ext
}
