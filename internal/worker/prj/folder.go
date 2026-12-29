package prj

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/run/unpack"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Folder tells what NOVA must know about a folder before it becomes a project.
type Folder struct {
	Path     safefs.Name `json:"path"`
	Name     string      `json:"name"`
	Owner    string      `json:"owner"`
	Mine     bool        `json:"mine"`
	Writable bool        `json:"writable"`
	Repo     bool        `json:"repo"`
}

type PlaceIn struct {
	Parent string `json:"parent"` // absolute, or below the home folder
}

type Room struct {
	Parent safefs.Name `json:"parent"`
	Memory int64       `json:"memory"` // bytes that can be used now
	Total  int64       `json:"total"`
	Disk   int64       `json:"disk"`
}

// NameRule is the form of a project's name: part of folders and addresses.
var NameRule = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

// place resolves the folder for new projects.
func (m *Module) place(parent string) (safefs.Name, error) {
	p := parent
	if !filepath.IsAbs(p) {
		p = filepath.Join(m.Home, p)
	}
	n := safefs.Name(filepath.Clean(p))
	if err := n.CheckPath(); err != nil {
		return "", fault.Invalid("parent", "This is not a folder.")
	}
	return n, nil
}

func (m *Module) Room(parent string) (Room, error) {
	p, err := m.place(parent)
	if err != nil {
		return Room{}, err
	}
	r := Room{Parent: p, Memory: meminfo("MemAvailable:"), Total: total(), Disk: -1}
	for q := string(p); ; q = filepath.Dir(q) {
		var st unix.Statfs_t
		if unix.Statfs(q, &st) == nil {
			r.Disk = int64(st.Bavail) * int64(st.Bsize)
			break
		}
		if q == "/" {
			break
		}
	}
	return r, nil
}

func meminfo(field string) int64 {
	b, _ := os.ReadFile("/proc/meminfo")
	for l := range strings.Lines(string(b)) {
		if f := strings.Fields(l); len(f) > 1 && f[0] == field {
			n, _ := strconv.ParseInt(f[1], 10, 64)
			return n << 10
		}
	}
	return -1
}

func total() int64 {
	if n := meminfo("MemTotal:"); n > 0 {
		return n
	}
	return 4 << 30
}

func (m *Module) guard() *safefs.Guard { return safefs.NewGuard(safefs.Name(m.Home)) }

// Folder looks at a folder that shall become a project.
func (m *Module) Folder(n safefs.Name) (Folder, error) {
	if err := n.CheckPath(); err != nil {
		return Folder{}, fault.Invalid("dir", "This is not a path.")
	}
	d, err := safefs.Open(n)
	if err != nil {
		return Folder{}, safefs.Fault(err, n)
	}
	defer d.Close()
	real, err := d.Path()
	if err != nil {
		return Folder{}, err
	}
	st, err := d.Stat()
	if err != nil {
		return Folder{}, err
	}
	// The home folder and folders of the system hold more than one project.
	g := m.guard()
	if g.Is(st) || g.Inside(d) != nil {
		return Folder{}, fault.New(409, "PRJ-FOLDER", "This folder holds more than a single project.", "Choose a folder inside of it.")
	}
	f := Folder{Path: real, Name: real.Base().Display(), Mine: int(st.UID) == os.Getuid(), Owner: strconv.Itoa(int(st.UID)), Writable: unix.Access(string(real), unix.W_OK) == nil}
	if u, err := user.LookupId(f.Owner); err == nil {
		f.Owner = u.Username
	}
	if _, err := d.Lstat(".git"); err == nil {
		f.Repo = true
	}
	return f, nil
}

type NewFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

type CreateIn struct {
	Parent string    `json:"parent"`
	Name   string    `json:"name"`
	Files  []NewFile `json:"files"`
}

func exists(name string) *fault.Fault {
	f := fault.Spec("PRJ-01-E2").With("name", name)
	f.Message = "There is already a folder called “" + name + "”."
	return f
}

// fresh makes a new folder that appears under its name only when fill has
// succeeded.
func (m *Module) fresh(parent, name string, fill func(*os.Root) error) (Folder, error) {
	if !NameRule.MatchString(name) {
		return Folder{}, fault.Invalid("name", "Use letters, digits and dashes.")
	}
	p, err := m.place(parent)
	if err != nil {
		return Folder{}, err
	}
	if err := os.MkdirAll(string(p), 0o755); err != nil {
		return Folder{}, safefs.Fault(err, p)
	}
	d, err := safefs.Open(p)
	if err != nil {
		return Folder{}, safefs.Fault(err, p)
	}
	defer d.Close()
	real, err := d.Path()
	if err != nil {
		return Folder{}, err
	}
	n := safefs.Name(name)
	if _, err := d.Lstat(n); err == nil {
		return Folder{}, exists(name).With("path", real.Join(n))
	}
	tmp := safefs.TempName()
	if err := d.Mkdir(tmp, 0o755); err != nil {
		return Folder{}, safefs.Fault(err, p)
	}
	whole := filepath.Join(string(real), string(tmp))
	root, err := os.OpenRoot(whole)
	if err == nil {
		err = fill(root)
		root.Close()
	}
	if err == nil {
		err = d.Rename(tmp, d, n)
	}
	if err != nil {
		_ = os.RemoveAll(whole)
		if errors.Is(err, fs.ErrExist) {
			return Folder{}, exists(name)
		}
		if safefs.Full(err) {
			return Folder{}, fault.New(507, "PRJ-NO-SPACE", "The disk is full.", "Free some space and try again.")
		}
		return Folder{}, err
	}
	return m.Folder(real.Join(n))
}

// Create writes the files of a template into a new folder.
func (m *Module) Create(in CreateIn) (Folder, error) {
	return m.fresh(in.Parent, in.Name, func(r *os.Root) error {
		for _, f := range in.Files {
			if safefs.Name(f.Path).CheckRelative() != nil {
				return fault.Invalid("files", "A file of the template has no usable name.")
			}
			if d := filepath.Dir(f.Path); d != "." {
				if err := r.MkdirAll(d, 0o755); err != nil {
					return err
				}
			}
			w, err := r.OpenFile(f.Path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
			if err != nil {
				return err
			}
			_, err = w.WriteString(f.Content)
			if err = errors.Join(err, w.Close()); err != nil {
				return err
			}
		}
		return nil
	})
}

type UnpackIn struct {
	Archive safefs.Name `json:"archive"`
	Parent  string      `json:"parent"`
	Name    string      `json:"name"`
}

var unpackLimits = unpack.Limits{Bytes: 4 << 30, Files: 300_000}

// Unpack makes the folder of a project from an archive.
func (m *Module) Unpack(in UnpackIn) (Folder, error) {
	if err := in.Archive.CheckPath(); err != nil {
		return Folder{}, fault.Invalid("archive", "This is not a path.")
	}
	d, base, err := safefs.Resolve(in.Archive)
	if err != nil {
		return Folder{}, safefs.Fault(err, in.Archive)
	}
	defer d.Close()
	f, st, err := d.OpenFile(base)
	if err != nil {
		return Folder{}, safefs.Fault(err, in.Archive)
	}
	defer f.Close()
	name := strings.ToLower(string(in.Archive.Base()))
	out, err := m.fresh(in.Parent, in.Name, func(r *os.Root) error {
		var err error
		switch {
		case strings.HasSuffix(name, ".zip"):
			err = unpack.Zip(f, st.Size, r, 0, unpackLimits)
		case strings.HasSuffix(name, ".tar.gz"), strings.HasSuffix(name, ".tgz"):
			err = unpack.TarGz(f, r, 0, unpackLimits)
		case strings.HasSuffix(name, ".tar"):
			err = unpack.Tar(f, r, 0, unpackLimits)
		default:
			return fault.Invalid("archive", "NOVA can unpack .zip, .tar and .tar.gz.")
		}
		if err != nil {
			return err
		}
		return hoist(r)
	})
	switch {
	case errors.Is(err, unpack.ErrUnsafe):
		return out, fault.New(409, "PRJ-ARCHIVE", "This archive wants to write outside of its folder.", "Nothing of it was kept. Ask for a clean archive.").WithDetail(err.Error())
	case errors.Is(err, unpack.ErrTooLarge):
		return out, fault.New(413, "PRJ-ARCHIVE", "This archive holds too much.", "Unpack it in a terminal and bring in the folder.")
	}
	var fl *fault.Fault
	if err != nil && !errors.As(err, &fl) {
		return out, fault.New(409, "PRJ-ARCHIVE", "This archive cannot be read.", "It may be damaged. Nothing of it was kept.").WithDetail(err.Error())
	}
	return out, err
}

// hoist takes the content out of the single folder that many archives have.
func hoist(r *os.Root) error {
	f, err := r.Open(".")
	if err != nil {
		return err
	}
	l, err := f.ReadDir(-1)
	f.Close()
	if err != nil || len(l) != 1 || !l[0].IsDir() {
		return err
	}
	top := string(safefs.TempName())
	if err := r.Rename(l[0].Name(), top); err != nil {
		return err
	}
	f, err = r.Open(top)
	if err != nil {
		return err
	}
	l, err = f.ReadDir(-1)
	f.Close()
	if err != nil {
		return err
	}
	for _, e := range l {
		if err := r.Rename(top+"/"+e.Name(), e.Name()); err != nil {
			return err
		}
	}
	return r.Remove(top)
}

// Weight is what the dialog for deleting says about a folder.
type Weight struct {
	Path    safefs.Name   `json:"path"`
	Bytes   int64         `json:"bytes"`
	Files   int64         `json:"files"`
	Newest  time.Time     `json:"newest"`
	Foreign int64         `json:"foreign"` // entries of other accounts
	Mounts  int           `json:"mounts"`
	Partial bool          `json:"partial"`
	Open    []unit.Holder `json:"open"` // programs that listen and run in here
}

func (m *Module) Weigh(ctx context.Context, n safefs.Name) (Weight, error) {
	w := Weight{Path: n, Open: []unit.Holder{}}
	d, err := safefs.Open(n)
	if err != nil {
		return w, safefs.Fault(err, n)
	}
	defer d.Close()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	uid := uint32(os.Getuid())
	var walk func(d *safefs.Dir, depth int)
	walk = func(d *safefs.Dir, depth int) {
		_ = d.Each(func(e safefs.Entry) error {
			if ctx.Err() != nil {
				w.Partial = true
				return ctx.Err()
			}
			i, err := d.Lstat(e.Name)
			if err != nil {
				return nil //nolint:nilerr // it has just gone
			}
			if i.UID != uid {
				w.Foreign++
			}
			if i.Kind != safefs.Folder {
				w.Files++
				w.Bytes += i.Used
				if i.Modified.After(w.Newest) {
					w.Newest = i.Modified
				}
				return nil
			}
			if depth > 60 {
				w.Partial = true
				return nil
			}
			s, err := d.Sub(e.Name, true)
			if errors.Is(err, safefs.ErrOtherDisk) {
				w.Mounts++
			} else if err != nil {
				w.Partial = true
			} else {
				walk(s, depth+1)
				s.Close()
			}
			return nil
		})
	}
	walk(d, 0)
	for _, h := range unit.Holders() {
		if safefs.Name(h.Dir).Within(n) {
			w.Open = append(w.Open, h)
		}
	}
	return w, nil
}
