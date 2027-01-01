package safefs

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"

	"golang.org/x/sys/unix"
)

// TempPrefix begins the names of files that are not finished yet. They are
// never shown in listings.
const TempPrefix = ".nova-part-"

// TempName is a new hidden name for something unfinished.
func TempName() Name {
	b := make([]byte, 10)
	_, _ = rand.Read(b)
	return Name(TempPrefix + hex.EncodeToString(b))
}

type WriteOptions struct {
	// IfVersion refuses with ErrChanged if the file is not this version.
	IfVersion string
	// New refuses with fs.ErrExist if the file exists.
	New bool
	// Mode is for a new file; 0 means what is usual in the folder.
	Mode uint32
}

type Written struct {
	Info
	Created bool
	// InPlace: the content was written into the existing file, because an
	// exchange would have broken its hard links or its owner.
	InPlace bool
}

const inPlaceMax = 64 << 20

// WriteFile stores the whole content of r as the file behind path. See the
// package comment.
func WriteFile(path Name, r io.Reader, o WriteOptions) (Written, error) {
	d, n, err := Resolve(path)
	if err != nil {
		return Written{}, err
	}
	defer d.Close()
	return d.WriteFile(n, r, o)
}

// WriteFile is the same for a name in an opened folder; a link of this name
// is not followed.
func (d *Dir) WriteFile(n Name, r io.Reader, o WriteOptions) (w Written, err error) {
	if err := n.Check(); err != nil {
		return w, err
	}
	if o.New {
		// Only for a clear answer, also about folders; the last step below
		// refuses an existing name by itself.
		if _, err := d.Lstat(n); err == nil {
			return w, fail("create", n, unix.EEXIST)
		}
	}
	old, was, err := d.OpenFile(n)
	if errors.Is(err, fs.ErrPermission) {
		old, was, err = d.OpenFlags(n, unix.O_WRONLY, 0)
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if o.IfVersion != "" {
			return w, ErrChanged
		}
	case err != nil:
		return w, err
	default:
		defer old.Close()
		if o.New {
			return w, fail("create", n, unix.EEXIST)
		}
		if o.IfVersion != "" && o.IfVersion != was.Version() {
			return w, ErrChanged
		}
		// The right to change the file decides, not the right to exchange it.
		if !d.Access(n, unix.W_OK) {
			return w, fail("write", n, unix.EACCES)
		}
	}
	tmp := TempName()
	f, err := d.Create(tmp, 0o600)
	if err != nil {
		if old == nil || !(errors.Is(err, fs.ErrPermission) || errors.Is(err, unix.ENOSPC) || errors.Is(err, unix.EDQUOT)) {
			return w, err
		}
		b, err := io.ReadAll(io.LimitReader(r, inPlaceMax+1))
		if err != nil {
			return w, err
		}
		if len(b) > inPlaceMax {
			return w, fail("write", n, unix.EFBIG)
		}
		return d.writeInto(n, was, bytes.NewReader(b), int64(len(b)))
	}
	defer f.Close()
	keep := false
	defer func() {
		if !keep {
			_ = d.Unlink(tmp)
		}
	}()
	size, err := io.Copy(f, r)
	if err != nil {
		return w, err
	}
	if old == nil {
		if err := errors.Join(d.usual(f, false, o.Mode), f.Sync()); err != nil {
			return w, err
		}
		if err := d.Rename(tmp, d, n); err != nil {
			return w, err
		}
		keep = true
		d.Sync()
		st, err := statFile(f)
		return Written{Info: st, Created: true}, err
	}
	if was.Links > 1 || copyAttrs(f, old, was) != nil {
		if err := f.Sync(); err != nil {
			return w, err
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return w, err
		}
		w, err := d.writeInto(n, was, f, size)
		// After a failure in the middle the complete content stays beside it.
		keep = err != nil && !errors.Is(err, ErrChanged) && !errors.Is(err, fs.ErrPermission)
		return w, err
	}
	if err := f.Sync(); err != nil {
		return w, err
	}
	err = d.Exchange(tmp, d, n)
	switch {
	case err == nil:
		// Now tmp is what was there. If that is not the expected version,
		// somebody was faster and gets the place back.
		if st, err := d.Lstat(tmp); o.IfVersion != "" && (err != nil || st.Version() != o.IfVersion) {
			if err := d.Exchange(tmp, d, n); err != nil {
				keep = true
				return w, err
			}
			return w, ErrChanged
		}
	case errors.Is(err, errors.ErrUnsupported):
		if st, err := d.Lstat(n); o.IfVersion != "" && (err != nil || st.Version() != o.IfVersion) {
			return w, ErrChanged
		}
		if err := d.Replace(tmp, d, n); err != nil {
			return w, err
		}
		keep = true
	case errors.Is(err, fs.ErrNotExist) && o.IfVersion != "":
		return w, ErrChanged
	case errors.Is(err, fs.ErrNotExist): // deleted while saving: put it there
		if err := d.Rename(tmp, d, n); err != nil {
			return w, err
		}
		keep = true
	default:
		return w, err
	}
	d.Sync()
	st, err := statFile(f)
	return Written{Info: st}, err
}

// writeInto replaces the content of an existing file.
func (d *Dir) writeInto(n Name, was Info, r io.Reader, size int64) (w Written, err error) {
	f, st, err := d.OpenFlags(n, unix.O_WRONLY, 0)
	if err != nil {
		return w, err
	}
	defer f.Close()
	if st.Version() != was.Version() {
		return w, ErrChanged
	}
	// A full disk is noticed before the first byte is changed.
	if size > st.Used {
		if err := reserve(f, size); err != nil {
			return w, fail("write", n, err)
		}
	}
	if _, err := io.Copy(f, r); err != nil {
		return w, err
	}
	if err := errors.Join(f.Truncate(size), f.Sync()); err != nil {
		return w, err
	}
	st, err = statFile(f)
	return Written{Info: st, InPlace: true}, err
}

func statFile(f *os.File) (Info, error) {
	var s unix.Stat_t
	err := again(func() error { return unix.Fstat(int(f.Fd()), &s) })
	return infoOf(&s), err
}

// StatFD is about an opened descriptor of any kind.
func StatFD(fd int) (Info, error) {
	var s unix.Stat_t
	err := again(func() error { return unix.Fstat(fd, &s) })
	return infoOf(&s), err
}

// StatFile is about an opened file.
func StatFile(f *os.File) (Info, error) { return statFile(f) }

// usual gives a new item the group and the rights that are usual in its
// folder, so that shared project folders stay usable for everyone.
func (d *Dir) usual(f *os.File, folder bool, mode uint32) error {
	p, err := d.Stat()
	if err != nil {
		return err
	}
	fd := int(f.Fd())
	if st, err := statFile(f); err == nil && st.GID != p.GID {
		_ = unix.Fchown(fd, -1, int(p.GID)) // works only for own groups
	}
	if mode == 0 {
		if n, err := unix.Fgetxattr(d.fd, "system.posix_acl_default", nil); err == nil && n > 0 {
			mode = 0o666 // the list of the folder has the last word
			if folder {
				mode = 0o777
			}
			return unix.Fchmod(fd, mode&^0o002)
		}
		mode = p.Mode & 0o775
		if folder {
			mode |= 0o700
			mode |= p.Mode & 0o2000
		} else {
			mode = mode&0o664 | 0o600
		}
	}
	return unix.Fchmod(fd, mode)
}

// NewFolder makes a folder with the group and rights usual here.
func (d *Dir) NewFolder(n Name) error {
	if err := d.Mkdir(n, 0o700); err != nil {
		return err
	}
	sub, err := d.Sub(n, false)
	if err != nil {
		return err
	}
	defer sub.Close()
	f := os.NewFile(uintptr(sub.fd), "")
	sub.fd = -1
	defer f.Close()
	return d.usual(f, true, 0)
}

// NewFile makes an empty or small file with the group and rights usual here.
func (d *Dir) NewFile(n Name, content []byte) (Info, error) {
	w, err := d.WriteFile(n, bytes.NewReader(content), WriteOptions{New: true})
	return w.Info, err
}

// Usual gives a finished upload the rights that are usual in the folder.
func (d *Dir) Usual(f *os.File) error { return d.usual(f, false, 0) }

// copyAttrs gives dst owner, group, rights and extended attributes of src. It
// fails if owner or group cannot be kept.
func copyAttrs(dst, src *os.File, st Info) error {
	fd := int(dst.Fd())
	now, err := statFile(dst)
	if err != nil {
		return err
	}
	if now.UID != st.UID || now.GID != st.GID {
		if err := unix.Fchown(fd, int(st.UID), int(st.GID)); err != nil {
			return err
		}
	}
	copyXattrs(fd, int(src.Fd()))
	return unix.Fchmod(fd, st.Mode)
}

// copyXattrs copies what the account may copy, access control lists included.
func copyXattrs(dst, src int) {
	n, err := unix.Flistxattr(src, nil)
	if err != nil || n == 0 {
		return
	}
	list := make([]byte, n)
	if n, err = unix.Flistxattr(src, list); err != nil {
		return
	}
	for name := range bytes.SplitSeq(list[:n], []byte{0}) {
		a := string(name)
		// The right to act with powers of root belongs to the old content.
		if a == "" || a == "security.capability" {
			continue
		}
		n, err := unix.Fgetxattr(src, a, nil)
		if err != nil {
			continue
		}
		v := make([]byte, n)
		if n > 0 {
			if n, err = unix.Fgetxattr(src, a, v); err != nil {
				continue
			}
		}
		_ = unix.Fsetxattr(dst, a, v[:n], 0)
	}
}

// Reserve makes room for a file, so that a full disk is noticed before the
// content arrives. It does nothing where the file system does not offer this.
func Reserve(f *os.File, size int64) error { return reserve(f, size) }
