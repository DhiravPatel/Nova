package carry

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/vault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/sto/disks"
)

const (
	copiesDir = safefs.Name("nova-copies") // all that NOVA uses of a folder
	markFile  = safefs.Name(".nova-target")
)

var markForm = regexp.MustCompile(`^[0-9a-f]{32}$`)

// folders is what the helper knows about its own machine.
type folders struct {
	never  []safefs.Name // with everything inside
	except []safefs.Name
	system []safefs.Name // lie on the disk of the system
}

func newFolders() *folders {
	d := paths.FromEnv()
	f := &folders{system: []safefs.Name{"/", "/var", safefs.Name(d.State)}, except: []safefs.Name{"/run/media"},
		never: []safefs.Name{"/bin", "/boot", "/dev", "/etc", "/home", "/lib", "/lib32", "/lib64", "/libx32", "/lost+found", "/proc", "/root", "/run", "/sbin", "/snap", "/sys",
			"/tmp", "/usr", "/var/cache", "/var/lib", "/var/log", "/var/mail", "/var/spool", "/var/tmp", "/var/www"}}
	for _, p := range []string{d.State, d.Run, d.Config, d.Lib} {
		f.never = append(f.never, safefs.Name(p))
	}
	return f
}

// folder is the opened nova-copies on a disk or share. Everything happens
// below this opened folder, so a disk that goes away cannot be mistaken.
type folder struct {
	f      *folders
	at     safefs.Name
	mark   string
	prefix string
	d      *safefs.Dir
}

func (o *folder) close() { o.d.Close() }

func (f *folders) site(_ context.Context, p Place, op string) (site, error) {
	if p.Kind != Folder {
		return nil, otherKind()
	}
	at := safefs.Name(p.Folder)
	if err := at.CheckPath(); err != nil {
		return nil, fault.Invalid("folder", "Enter the complete path of a folder.")
	}
	if p.Mark != "" && !markForm.MatchString(p.Mark) {
		return nil, fault.Invalid("mark", "This is not the mark of a folder.")
	}
	prefix, err := folderOf(p.Prefix)
	if err != nil {
		return nil, err
	}
	in := func(p safefs.Name) bool { return at.Within(p) }
	if at == "/" || slices.ContainsFunc(f.never, in) && !slices.ContainsFunc(f.except, in) {
		return nil, fault.New(422, "BKP-SYSTEM-FOLDER", "This folder belongs to the system, to NOVA or to a person, so copies do not go there.", "Choose a folder on another disk or share, for example below /mnt.")
	}
	d, mark, err := f.open(at, p.Mark, op == OpLook)
	if err != nil {
		return nil, said(err)
	}
	return &folder{f, at, mark, prefix, d}, nil
}

func notMounted() error {
	return fault.New(409, "BKP-NOT-MOUNTED", "The disk or share of this target is not connected.", "Connect it again. Nothing was written to the empty folder.").With("again", true)
}

// open finds NOVA's folder by its mark. Only a visit without a mark may make
// it: later its absence means that the disk is not there.
func (f *folders) open(at safefs.Name, mark string, visit bool) (d *safefs.Dir, found string, err error) {
	root, err := safefs.Open("/")
	if err != nil {
		return nil, "", err
	}
	defer root.Close()
	// Step by step, so that a link on the way is refused.
	up, err := root.Walk(at[1:], nil)
	switch {
	case errors.Is(err, unix.ELOOP), errors.Is(err, unix.ENOTDIR):
		return nil, "", fault.New(422, "BKP-FOLDER-LINK", "This path leads over a link or is not a folder.", "Enter the real path of the folder.")
	case errors.Is(err, fs.ErrNotExist) && !visit:
		return nil, "", notMounted()
	case errors.Is(err, fs.ErrNotExist):
		return nil, "", fault.New(404, "BKP-FOLDER", "This folder does not exist.", "Connect the disk or share, and check the path.")
	case err != nil:
		return nil, "", err
	}
	defer up.Close()
	// The path was judged by its text; this is about other ways to the same place.
	if safefs.NewGuard().Inside(up) != nil {
		return nil, "", fault.New(422, "BKP-SYSTEM-FOLDER", "This folder belongs to the system.", "Choose a folder on another disk or share.")
	}
	d, err = up.Sub(copiesDir, false)
	if errors.Is(err, fs.ErrNotExist) {
		if !visit || mark != "" {
			return nil, "", notMounted()
		}
		if err = mkdir(up, copiesDir); err == nil || errors.Is(err, fs.ErrExist) {
			d, err = up.Sub(copiesDir, false)
		}
	}
	if err != nil {
		return nil, "", err
	}
	defer func() {
		if err != nil {
			d.Close()
		}
	}()
	if err = private(d); err != nil {
		return nil, "", err
	}
	found, err = readMark(d)
	if err != nil {
		return nil, "", err
	}
	switch {
	case found == "" && visit && mark == "":
		found, err = writeMark(d)
	case found == "":
		err = notMounted()
	case mark != "" && found != mark:
		err = fault.New(409, "BKP-OTHER-DISK", "Another disk or share is connected at this place, so nothing was written.", "Connect the one that was set up, or set up this one as a new target.")
	}
	return d, found, err
}

// private makes sure that nobody else gets at the folder. Shares decide about
// owners by themselves; there the encryption alone protects the copies.
func private(d *safefs.Dir) error {
	if s, err := disks.Of(d.FD()); err == nil && s.Network() {
		return nil
	}
	st, err := d.Stat()
	if err != nil {
		return err
	}
	if st.UID == uint32(os.Geteuid()) && st.Mode&0o777 != 0o700 {
		_ = d.Chmod(".", 0o700)
		if st, err = d.Stat(); err != nil {
			return err
		}
	}
	// Disks without rights, such as those for cameras, show others that may read.
	if st.UID != uint32(os.Geteuid()) || st.Mode&0o022 != 0 {
		return fault.New(409, "BKP-FOREIGN", "The folder nova-copies there belongs to somebody else.", "Rename it, or choose another folder.")
	}
	return nil
}

func readMark(d *safefs.Dir) (string, error) {
	f, _, err := d.OpenFile(markFile)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 64))
	if err != nil || !markForm.Match(b) {
		return "", err // an unfinished one is made again by a visit
	}
	return string(b), nil
}

func writeMark(d *safefs.Dir) (string, error) {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	m := hex.EncodeToString(b)
	return m, write(d, markFile, []byte(m))
}

func mkdir(d *safefs.Dir, n safefs.Name) error {
	err := d.Mkdir(n, 0o700)
	if err == nil {
		d.Sync()
	}
	return err
}

// write stores a file completely or not at all, also if the power fails.
func write(d *safefs.Dir, n safefs.Name, data []byte) error {
	part := safefs.TempName()
	f, err := d.Create(part, 0o600)
	if err != nil {
		return err
	}
	err = safefs.Reserve(f, int64(len(data)))
	if err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err == nil {
		err = d.Replace(part, d, n)
	}
	if err != nil {
		_ = d.Unlink(part)
		return err
	}
	d.Sync()
	return nil
}

// said puts errors of the system into words.
func said(err error) error {
	var f *fault.Fault
	switch {
	case err == nil, errors.As(err, &f), errors.Is(err, vault.ErrAbsent), errors.Is(err, vault.ErrKept):
		return err
	case safefs.Full(err):
		return full()
	case errors.Is(err, unix.EROFS), errors.Is(err, fs.ErrPermission):
		return noWrite()
	case errors.Is(err, unix.ELOOP), errors.Is(err, unix.ENOTDIR), errors.Is(err, safefs.ErrSpecial):
		return fault.New(409, "BKP-FOREIGN", "Something in the folder nova-copies was not made by NOVA.", "Look at the folder, and remove what does not belong there.")
	}
	return fault.New(502, "BKP-DISK", "The disk or share of this target reports an error.", "Check its cable, its network and its health in Disks.").With("again", true).WithDetail(short(reason(err)))
}

// reason leaves out the path.
func reason(err error) string {
	if p := new(fs.PathError); errors.As(err, &p) {
		err = p.Err
	}
	return err.Error()
}

// parent opens the folder in which an object lies.
func (o *folder) parent(name string, make bool) (*safefs.Dir, safefs.Name, error) {
	dir, base := path.Split(path.Join(o.prefix, name))
	fn := mkdir
	if !make {
		fn = nil
	}
	d, err := o.d.Walk(safefs.Name(strings.TrimSuffix(dir, "/")), fn)
	return d, safefs.Name(base), err
}

func (o *folder) Put(ctx context.Context, name string, data []byte) error {
	d, n, err := o.parent(name, true)
	if err != nil {
		return said(err)
	}
	defer d.Close()
	return said(write(d, n, data))
}

func (o *folder) Get(ctx context.Context, name string, off, n int64) ([]byte, error) {
	d, base, err := o.parent(name, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, vault.ErrAbsent
	}
	if err != nil {
		return nil, said(err)
	}
	defer d.Close()
	f, st, err := d.OpenFile(base)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, vault.ErrAbsent
	}
	if err != nil {
		return nil, said(err)
	}
	defer f.Close()
	size := max(0, st.Size-off)
	if n >= 0 {
		size = min(size, n)
	}
	if size > vault.ObjectMax {
		return nil, tooLarge()
	}
	out := make([]byte, size)
	if _, err := io.ReadFull(io.NewSectionReader(f, off, size), out); err != nil {
		return nil, said(err)
	}
	return out, nil
}

func (o *folder) List(ctx context.Context, prefix string, each func(vault.Object) error) error {
	from := start(prefix)
	d, err := o.d.Walk(safefs.Name(path.Join(o.prefix, from)), nil)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return said(err)
	}
	defer d.Close()
	var own error // of the caller, which is not about the disk
	var walk func(d *safefs.Dir, dir string) error
	walk = func(d *safefs.Dir, dir string) error {
		return d.Each(func(e safefs.Entry) error {
			if err := ctx.Err(); err != nil {
				own = err
				return err
			}
			name := path.Join(dir, string(e.Name))
			if strings.HasPrefix(string(e.Name), safefs.TempPrefix) {
				// Left by a power cut in the middle of writing.
				if st, err := d.Lstat(e.Name); err == nil && st.Kind == safefs.File && time.Since(st.Modified) > 24*time.Hour {
					_ = d.Unlink(e.Name)
				}
				return nil
			}
			st, err := d.Lstat(e.Name) // some file systems do not say the kind in a list
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			switch {
			case st.Kind == safefs.Folder && leads(name, prefix):
				sub, err := d.Sub(e.Name, false)
				if err != nil {
					return err
				}
				defer sub.Close()
				return walk(sub, name)
			case st.Kind == safefs.File && strings.HasPrefix(name, prefix):
				own = each(vault.Object{Name: name, Size: st.Size, At: st.Modified.UTC()})
				return own
			}
			return nil
		})
	}
	err = walk(d, from)
	if own != nil {
		return own
	}
	return said(err)
}

func (o *folder) Delete(ctx context.Context, name string) error {
	d, n, err := o.parent(name, false)
	if err == nil {
		defer d.Close()
		if err = d.Unlink(n); err == nil {
			d.Sync()
		}
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case errors.Is(err, fs.ErrPermission), errors.Is(err, unix.EROFS):
		return vault.ErrKept
	}
	return said(err)
}

func (o *folder) erase(ctx context.Context, name string) error { return o.Delete(ctx, name) }

func (o *folder) about(ctx context.Context, l *Look) error {
	l.Address, l.Mark, l.Lock = string(o.at), o.mark, "off"
	if s, err := disks.Of(o.d.FD()); err == nil {
		l.Free, l.Total = s.Free, s.Total
	}
	st, err := o.d.Stat()
	if err != nil {
		return said(err)
	}
	for _, p := range o.f.system {
		var s unix.Stat_t
		if unix.Stat(string(p), &s) == nil && sameDisk(st.Dev, uint64(s.Dev)) {
			l.SameDisk = true
		}
	}
	return nil
}
