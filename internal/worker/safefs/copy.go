package safefs

import (
	"context"
	"crypto/sha256"
	"errors"
	"hash"
	"io"
	"io/fs"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// Policy says what happens when a name is taken.
type Policy string

const (
	Skip     Policy = "skip"
	KeepBoth Policy = "keepBoth"
	Replace  Policy = "replace"
)

// ErrDamaged: the copy differs from the original.
var ErrDamaged = errors.New("the copy differs from the original")

// Copier copies trees with owner, rights, times, links, holes and extended
// attributes, as far as the account may.
type Copier struct {
	Ctx    context.Context
	Verify bool // read the copy again and compare
	// Resume leaves out files that an earlier attempt has finished.
	Resume bool
	// Inside is for files that exist in a folder that is merged.
	Inside Policy
	// Aside puts an existing entry away before it is replaced.
	Aside func(d *Dir, n Name) error
	// Bytes and Done report progress.
	Bytes func(n int64)
	Done  func(rel Name)
	// Left is told about everything that was not copied.
	Left func(rel Name, i Info, err error)

	links map[[2]uint64]Name // first copy of a file with several names, below top
	top   *Dir
	buf   []byte
}

// buffer is used again for every file; only one is copied at a time.
func (c *Copier) buffer() []byte {
	if c.buf == nil {
		c.buf = make([]byte, bufSize)
	}
	return c.buf
}

// Fatal errors concern the whole target and end the copy.
func fatal(err error) bool {
	for _, e := range []error{unix.ENOSPC, unix.EDQUOT, unix.EROFS, context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}

// Copy makes a copy of sn as dn. dn must not exist, unless Resume is set.
// Errors about single entries go to Left; the returned error ends everything.
func (c *Copier) Copy(sd *Dir, sn Name, dd *Dir, dn Name) error {
	c.links, c.top = map[[2]uint64]Name{}, dd
	return c.entry(sd, sn, dd, dn, sn, dn, 0, false)
}

// Merge copies the content of the folder sn into the existing folder dn.
func (c *Copier) Merge(sd *Dir, sn Name, dd *Dir, dn Name) error {
	c.links, c.top = map[[2]uint64]Name{}, dd
	return c.entry(sd, sn, dd, dn, sn, dn, 0, true)
}

func (c *Copier) left(rel Name, i Info, err error) error {
	if fatal(err) {
		return err
	}
	if c.Left != nil {
		c.Left(rel, i, err)
	}
	return nil
}

func (c *Copier) done(rel Name) {
	if c.Done != nil {
		c.Done(rel)
	}
}

// entry copies one thing. rel is its place in the source, out in the target.
func (c *Copier) entry(sd *Dir, sn Name, dd *Dir, dn, rel, out Name, depth int, merge bool) error {
	if err := c.Ctx.Err(); err != nil {
		return err
	}
	st, err := sd.Lstat(sn)
	if err != nil {
		return c.left(rel, st, err)
	}
	var there Info
	exists := false
	if merge || c.Resume {
		there, err = dd.Lstat(dn)
		exists = err == nil
	}
	if merge && exists && !(st.Kind == Folder && there.Kind == Folder) {
		switch c.Inside {
		case KeepBoth:
			if dn, err = dd.FreeName(dn); err != nil {
				return c.left(rel, st, err)
			}
		case Replace:
			return c.replace(sd, sn, dd, dn, rel, st)
		default:
			return c.left(rel, st, fs.ErrExist)
		}
		exists = false
	}
	switch st.Kind {
	case Folder:
		return c.folder(sd, sn, dd, dn, rel, out, st, depth, merge, exists)
	case File:
		if merge {
			// A file appears in a visible folder only when it is complete.
			tmp := TempName()
			if err := c.file(sd, sn, dd, tmp, rel, tmp, st, false); err != nil {
				_ = dd.Unlink(tmp)
				return err
			}
			if err := dd.Rename(tmp, dd, dn); err != nil && !errors.Is(err, fs.ErrNotExist) {
				_ = dd.Unlink(tmp)
				return c.left(rel, st, err)
			}
			return nil
		}
		return c.file(sd, sn, dd, dn, rel, out, st, exists)
	case Link:
		to, err := sd.Readlink(sn)
		if err == nil {
			if exists && there.Kind == Link {
				if old, err := dd.Readlink(dn); err == nil && old == to {
					return nil
				}
				_ = dd.Unlink(dn)
			}
			if err = dd.Symlink(to, dn); err == nil {
				_ = unix.Fchownat(dd.fd, string(dn), int(st.UID), int(st.GID), unix.AT_SYMLINK_NOFOLLOW)
				setTimes(dd, dn, st)
				c.done(rel)
				return nil
			}
		}
		return c.left(rel, st, err)
	case FIFO:
		if exists {
			return nil
		}
		if err := mkfifo(dd.fd, string(dn), st.Mode&0o777); err != nil {
			return c.left(rel, st, ErrSpecial)
		}
		c.done(rel)
		return nil
	}
	return c.left(rel, st, ErrSpecial)
}

// replace prepares the copy completely before the old entry is put away.
func (c *Copier) replace(sd *Dir, sn Name, dd *Dir, dn, rel Name, st Info) error {
	tmp := TempName()
	inner := *c
	inner.Resume = false
	missing := false
	inner.Left = func(r Name, i Info, err error) {
		missing = missing || r == rel
		_ = c.left(r, i, err)
	}
	inner.links, inner.top = map[[2]uint64]Name{}, dd
	err := inner.entry(sd, sn, dd, tmp, rel, tmp, 0, false)
	if err == nil && !missing {
		if err = c.Aside(dd, dn); err == nil {
			if err = dd.Rename(tmp, dd, dn); err == nil {
				return nil
			}
		}
		err2 := c.left(rel, st, err)
		err = err2
	}
	_ = (&Remover{Ctx: context.WithoutCancel(c.Ctx)}).Remove(dd, tmp)
	return err
}

func (c *Copier) folder(sd *Dir, sn Name, dd *Dir, dn, rel, out Name, st Info, depth int, merge, exists bool) error {
	if depth >= maxDepth {
		return c.left(rel, st, errDeep)
	}
	from, err := sd.Sub(sn, true)
	if err != nil {
		return c.left(rel, st, err)
	}
	defer from.Close()
	if !exists {
		if err := dd.Mkdir(dn, 0o700); err != nil {
			return c.left(rel, st, err)
		}
	}
	to, err := dd.Sub(dn, false)
	if err != nil {
		return c.left(rel, st, err)
	}
	defer to.Close()
	var inner error
	err = from.Each(func(e Entry) error {
		inner = c.entry(from, e.Name, to, e.Name, rel.Join(e.Name), out.Join(e.Name), depth+1, merge && exists)
		return inner
	})
	if inner != nil {
		return inner
	}
	if err != nil {
		if err := c.left(rel, st, err); err != nil {
			return err
		}
	}
	if !(merge && exists) {
		f := os.NewFile(uintptr(to.fd), "")
		to.fd = -1
		defer f.Close()
		c.attrs(f, from.fd, st)
		_ = unix.UtimesNanoAt(dd.fd, string(dn), times(st), unix.AT_SYMLINK_NOFOLLOW)
	}
	c.done(rel)
	return nil
}

func times(st Info) []unix.Timespec {
	a, err1 := unix.TimeToTimespec(st.Accessed)
	m, err2 := unix.TimeToTimespec(st.Modified)
	if err1 != nil || err2 != nil {
		a, _ = unix.TimeToTimespec(time.Unix(0, 0))
		m = a
	}
	return []unix.Timespec{a, m}
}

func setTimes(d *Dir, n Name, st Info) {
	_ = unix.UtimesNanoAt(d.fd, string(n), times(st), unix.AT_SYMLINK_NOFOLLOW)
}

func (c *Copier) attrs(f *os.File, src int, st Info) {
	fd := int(f.Fd())
	mode := st.Mode
	if now, err := statFile(f); err == nil && (now.UID != st.UID || now.GID != st.GID) {
		if unix.Fchown(fd, int(st.UID), int(st.GID)) != nil {
			_ = unix.Fchown(fd, -1, int(st.GID))
			// With another owner these bits would give away other rights.
			mode &^= 0o6000
			if now.Kind == Folder {
				mode |= st.Mode & 0o2000
			}
		}
	}
	copyXattrs(fd, src)
	_ = unix.Fchmod(fd, mode)
}

func (c *Copier) file(sd *Dir, sn Name, dd *Dir, dn, rel, out Name, st Info, exists bool) error {
	key := [2]uint64{st.Dev, st.Ino}
	if first, ok := c.links[key]; ok && st.Links > 1 && !exists {
		if d, err := c.top.Walk(first.Parent(), nil); err == nil {
			err = dd.HardLink(d, first.Base(), dn)
			d.Close()
			if err == nil {
				c.done(rel)
				return nil
			}
		}
	}
	if exists {
		old, err := dd.Lstat(dn)
		if err == nil && old.Kind == File && old.Size == st.Size && old.Modified.Equal(st.Modified) {
			c.bytes(st.Size)
			c.done(rel)
			return nil
		}
		if err := dd.Unlink(dn); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	in, st, err := sd.OpenFile(sn)
	if err != nil {
		return c.left(rel, st, err)
	}
	defer in.Close()
	f, err := dd.Create(dn, 0o600)
	if err != nil {
		return c.left(rel, st, err)
	}
	defer f.Close()
	if err := c.content(f, in, st); err != nil {
		_ = dd.Unlink(dn)
		return c.left(rel, st, err)
	}
	if now, err := statFile(in); err != nil || now.Version() != st.Version() {
		// The copy may be a mixture of old and new. It stays, but is named.
		if err := c.left(rel, st, ErrChanged); err != nil {
			return err
		}
	}
	c.attrs(f, int(in.Fd()), st)
	if err := again(func() error { return unix.UtimesNanoAt(dd.fd, string(dn), times(st), unix.AT_SYMLINK_NOFOLLOW) }); err != nil {
		return c.left(rel, st, err)
	}
	if st.Links > 1 {
		if len(c.links) < 1_000_000 {
			c.links[key] = out
		}
	}
	c.done(rel)
	return nil
}

func (c *Copier) bytes(n int64) {
	if c.Bytes != nil && n > 0 {
		c.Bytes(n)
	}
}

const (
	rangeSize = 16 << 20
	bufSize   = 256 << 10
)

func (c *Copier) content(dst, src *os.File, st Info) error {
	if !c.Verify && st.Size > 0 && cloneFile(dst, src) == nil {
		c.bytes(st.Size)
		return nil
	}
	var sum hash.Hash
	if c.Verify {
		sum = sha256.New()
	}
	if st.Size == 0 {
		// Files of the kernel say 0 although they have content.
		return c.plain(dst, io.LimitReader(src, 1<<30), sum)
	}
	if st.Used < st.Size {
		if sum == nil {
			return c.sparse(dst, src, st.Size)
		}
	} else if err := reserve(dst, st.Size); err != nil {
		return err
	}
	if sum != nil {
		if err := c.plain(dst, io.LimitReader(src, st.Size), sum); err != nil {
			return err
		}
		return c.compare(dst, sum)
	}
	return c.span(dst, src, 0, st.Size)
}

// compare reads the copy again. Only what has reached the disk counts, so the
// memory of the system is asked to forget it first.
func (c *Copier) compare(dst *os.File, sum hash.Hash) error {
	if err := dst.Sync(); err != nil {
		return err
	}
	forget(dst)
	if _, err := dst.Seek(0, io.SeekStart); err != nil {
		return err
	}
	again := sha256.New()
	buf := c.buffer()
	for {
		if err := c.Ctx.Err(); err != nil {
			return err
		}
		n, err := dst.Read(buf)
		again.Write(buf[:n])
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if string(again.Sum(nil)) != string(sum.Sum(nil)) {
		return ErrDamaged
	}
	return nil
}

func (c *Copier) plain(dst io.Writer, src io.Reader, sum hash.Hash) error {
	buf := c.buffer()
	for {
		if err := c.Ctx.Err(); err != nil {
			return err
		}
		n, err := src.Read(buf)
		if n > 0 {
			if sum != nil {
				sum.Write(buf[:n])
			}
			if _, err := dst.Write(buf[:n]); err != nil {
				return err
			}
			c.bytes(int64(n))
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// sparse copies only the parts with data and keeps the holes.
func (c *Copier) sparse(dst, src *os.File, size int64) error {
	if err := dst.Truncate(size); err != nil {
		return err
	}
	for off := int64(0); off < size; {
		data, err := src.Seek(off, seekData)
		if errors.Is(err, unix.ENXIO) {
			c.bytes(size - off)
			return nil
		}
		if err != nil {
			return c.span(dst, src, off, size)
		}
		hole, err := src.Seek(data, seekHole)
		if err != nil {
			hole = size
		}
		hole = min(hole, size)
		if data >= size {
			c.bytes(size - off)
			return nil
		}
		c.bytes(data - off)
		if err := c.span(dst, src, data, hole); err != nil {
			return err
		}
		off = hole
	}
	return nil
}

// span copies the bytes from off to end.
func (c *Copier) span(dst, src *os.File, off, end int64) error {
	if _, err := src.Seek(off, io.SeekStart); err != nil {
		return err
	}
	if _, err := dst.Seek(off, io.SeekStart); err != nil {
		return err
	}
	for off < end {
		if err := c.Ctx.Err(); err != nil {
			return err
		}
		n, err := copyRange(dst, src, int(min(end-off, rangeSize)))
		if err == unix.EINTR {
			continue
		}
		if err == unix.ENOSPC || err == unix.EDQUOT || err == unix.EIO {
			return err
		}
		if err != nil || n == 0 {
			// Not offered between these two; or the file became shorter.
			return c.plain(dst, io.LimitReader(src, end-off), nil)
		}
		off += int64(n)
		c.bytes(int64(n))
	}
	return nil
}
