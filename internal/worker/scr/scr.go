// Package scr is the part of the module Secrets that touches files of a
// person: it reads environment files as text, puts them away for a week, and
// looks for copies of values.
package scr

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/redact"
	"github.com/nova-desktop/nova/internal/worker/run/rt"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

type FileIn struct {
	Dir  safefs.Name `json:"dir"`
	File string      `json:"file"`
}

type FileOut struct {
	Text    string `json:"text"`
	Version string `json:"version"`
	Open    bool   `json:"open"` // others on this server can read it
}

type FilesOut struct {
	Files []string `json:"files"`
}

type AwayIn struct {
	FileIn
	Version string `json:"version"`
	Ignore  bool   `json:"ignore"` // add it to .gitignore
}

type AwayOut struct {
	Kept string `json:"kept"` // name in the folder of kept files
}

type CreateIn struct {
	FileIn
	Text string `json:"text"`
}

type BackIn struct {
	FileIn
	Kept string `json:"kept"`
}

type FindIn struct {
	Dir    safefs.Name   `json:"dir"`
	Prints redact.Prints `json:"prints"` // the kind of each is an identity
}

// Copy is a place that holds a value in readable form.
type Copy struct {
	Kind string `json:"kind"`
	File string `json:"file"`
	Line int    `json:"line"`
}

type FindOut struct {
	Copies []Copy `json:"copies"`
	Files  int    `json:"files"`
	Whole  bool   `json:"whole"` // nothing was left out because of the limits
}

type None struct{}

const (
	// Kept is how long an environment file stays after its values were taken over.
	Kept      = 7 * 24 * time.Hour
	findFiles = 20000
	findFile  = 1 << 20
	findAll   = 100
	findTime  = 20 * time.Second
)

// Examples hold no values, so they are not offered.
var examples = []string{".example", ".sample", ".template", ".dist"}

func envFile(n string) bool {
	return (n == ".env" || strings.HasPrefix(n, ".env.")) && len(n) < 100 && !strings.ContainsAny(n, "/\x00") &&
		!slices.ContainsFunc(examples, func(x string) bool { return strings.HasSuffix(n, x) })
}

func (in FileIn) open() (*safefs.Dir, error) {
	if !envFile(in.File) {
		return nil, fault.Invalid("file", "Choose a file such as .env or .env.production.")
	}
	d, err := safefs.Open(in.Dir)
	if err != nil {
		return nil, safefs.Fault(err, in.Dir)
	}
	return d, nil
}

func store() (string, error) {
	d := filepath.Join(filepath.Dir(unit.Root()), "env-files")
	return d, os.MkdirAll(d, 0o700)
}

// Register adds the operations.
func Register(r *ops.Registry) {
	ops.Handle(r, "scr.files", func(_ *ops.Call, in FindIn) (FilesOut, error) {
		d, err := safefs.Open(in.Dir)
		if err != nil {
			return FilesOut{}, safefs.Fault(err, in.Dir)
		}
		defer d.Close()
		out := FilesOut{Files: []string{}}
		err = d.Each(func(e safefs.Entry) error {
			if e.Kind == safefs.File && envFile(string(e.Name)) && len(out.Files) < 50 {
				out.Files = append(out.Files, string(e.Name))
			}
			return nil
		})
		slices.Sort(out.Files)
		return out, err
	})
	ops.Handle(r, "scr.read", func(_ *ops.Call, in FileIn) (FileOut, error) {
		d, err := in.open()
		if err != nil {
			return FileOut{}, err
		}
		defer d.Close()
		b, err := rt.ReadFile(d, safefs.Name(in.File), unit.EnvMax)
		if err != nil {
			return FileOut{}, safefs.Fault(err, safefs.Name(in.File))
		}
		i, err := d.Lstat(safefs.Name(in.File))
		if err != nil {
			return FileOut{}, safefs.Fault(err, safefs.Name(in.File))
		}
		return FileOut{string(b), i.Version(), i.Mode&0o044 != 0}, nil
	})
	ops.Handle(r, "scr.put-away", func(_ *ops.Call, in AwayIn) (AwayOut, error) { return away(in, time.Now()) })
	ops.Handle(r, "scr.create", func(_ *ops.Call, in CreateIn) (None, error) { return None{}, create(in) })
	ops.Handle(r, "scr.put-back", func(_ *ops.Call, in BackIn) (None, error) { return None{}, back(in) })
	ops.Handle(r, "scr.tidy", func(_ *ops.Call, _ None) (None, error) { return None{}, tidy(time.Now()) })
	ops.Handle(r, "scr.find", func(c *ops.Call, in FindIn) (FindOut, error) { return find(c, in) })
}

// away takes an environment file out of the project and keeps it for a week.
func away(in AwayIn, now time.Time) (out AwayOut, err error) {
	d, err := in.open()
	if err != nil {
		return out, err
	}
	defer d.Close()
	n := safefs.Name(in.File)
	i, err := d.Lstat(n)
	if err != nil {
		return out, safefs.Fault(err, n)
	}
	if i.Version() != in.Version {
		return out, fault.New(409, "SCR-FILE-CHANGED", "“"+in.File+"” has changed in the meantime.", "Read it again, so that no new value is lost.")
	}
	b, err := rt.ReadFile(d, n, unit.EnvMax)
	if err != nil {
		return out, safefs.Fault(err, n)
	}
	to, err := store()
	if err != nil {
		return out, err
	}
	if err := tidy(now); err != nil {
		return out, err
	}
	out.Kept = strconv.FormatInt(now.UnixNano(), 36) + in.File
	f, err := os.OpenFile(filepath.Join(to, out.Kept), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return out, err
	}
	_, err = f.Write(b)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		_ = os.Remove(filepath.Join(to, out.Kept))
		return out, err
	}
	if in.Ignore {
		if err := ignore(d, in.File); err != nil {
			return out, err
		}
	}
	if err := d.Unlink(n); err != nil {
		return out, safefs.Fault(err, n)
	}
	return out, nil
}

// create writes a new environment file. It is put on the ignore list first, so
// that there is no moment in which it could be recorded.
func create(in CreateIn) error {
	if len(in.Text) > unit.EnvMax {
		return fault.Invalid("text", "These are too many values for a file.")
	}
	d, err := in.open()
	if err != nil {
		return err
	}
	defer d.Close()
	if _, err := d.Lstat(safefs.Name(in.File)); err == nil {
		return fault.New(409, "SCR-FILE-THERE", "The file “"+in.File+"” exists already.", "Take it over first, or choose another name.")
	}
	if err := ignore(d, in.File); err != nil {
		return err
	}
	if _, err := d.WriteFile(safefs.Name(in.File), strings.NewReader(in.Text), safefs.WriteOptions{Mode: 0o600, New: true}); err != nil {
		return safefs.Fault(err, safefs.Name(in.File))
	}
	return nil
}

// ignore adds the file to the ignore list of the repository.
func ignore(d *safefs.Dir, file string) error {
	const list = ".gitignore"
	b, err := rt.ReadFile(d, list, 1<<20)
	o := safefs.WriteOptions{Mode: 0o644}
	if err == nil {
		if i, err := d.Lstat(list); err == nil {
			o.IfVersion = i.Version()
		}
	} else if _, e := d.Lstat(list); e == nil {
		return safefs.Fault(err, list)
	} else {
		o.New = true
	}
	for l := range strings.Lines(string(b)) {
		if l = strings.TrimSpace(l); l == file || l == "/"+file || l == ".env*" || l == ".env.*" && file != ".env" {
			return nil
		}
	}
	t := string(b)
	if t != "" && !strings.HasSuffix(t, "\n") {
		t += "\n"
	}
	_, err = d.WriteFile(list, strings.NewReader(t+file+"\n"), o)
	if err != nil {
		return safefs.Fault(err, list)
	}
	return nil
}

func back(in BackIn) error {
	d, err := in.open()
	if err != nil {
		return err
	}
	defer d.Close()
	from, err := store()
	if err != nil {
		return err
	}
	if in.Kept != filepath.Base(in.Kept) || !strings.HasSuffix(in.Kept, in.File) {
		return fault.NotFound()
	}
	f, err := os.Open(filepath.Join(from, in.Kept))
	if err != nil {
		return fault.New(410, "SCR-FILE-GONE", "The kept file is no longer there.", "It is kept for seven days.")
	}
	defer f.Close()
	if _, err := d.WriteFile(safefs.Name(in.File), f, safefs.WriteOptions{Mode: 0o600, New: true}); err != nil {
		return safefs.Fault(err, safefs.Name(in.File))
	}
	return os.Remove(f.Name())
}

// tidy removes files whose week is over.
func tidy(now time.Time) error {
	d, err := store()
	if err != nil {
		return err
	}
	l, err := os.ReadDir(d)
	for _, e := range l {
		at, _, _ := strings.Cut(e.Name(), ".")
		ns, bad := strconv.ParseInt(at, 36, 64)
		if bad == nil && now.Sub(time.Unix(0, ns)) > Kept {
			err = errors.Join(err, os.Remove(filepath.Join(d, e.Name())))
		}
	}
	return err
}

var skipped = []string{"node_modules", "vendor", ".git", ".venv", "venv", "__pycache__", ".next", "target"}

// find looks for values in the files of a project.
func find(ctx context.Context, in FindIn) (FindOut, error) {
	out := FindOut{Copies: []Copy{}, Whole: true}
	d, err := safefs.Open(in.Dir)
	if err != nil {
		return out, safefs.Fault(err, in.Dir)
	}
	defer d.Close()
	look, end := in.Prints.Finder(), time.Now().Add(findTime)
	var walk func(d *safefs.Dir, rel string, depth int)
	walk = func(d *safefs.Dir, rel string, depth int) {
		_ = d.Each(func(e safefs.Entry) error {
			if ctx.Err() != nil || out.Files >= findFiles || len(out.Copies) >= findAll || time.Now().After(end) {
				out.Whole = false
				return io.EOF
			}
			n := string(e.Name)
			switch e.Kind { //nolint:exhaustive // nothing else has a content
			case safefs.Folder:
				if slices.Contains(skipped, n) {
					return nil
				}
				if s, err := d.Sub(e.Name, true); err == nil && depth < 20 {
					walk(s, rel+n+"/", depth+1)
					s.Close()
				}
			case safefs.File:
				b, err := rt.ReadFile(d, e.Name, findFile)
				if err != nil || slices.Contains(b[:min(len(b), 4096)], 0) {
					return nil //nolint:nilerr // too large, not readable or not a text
				}
				out.Files++
				t := string(b)
				for _, k := range look(t) {
					// The value may have several lines, so the line is where the
					// first text that contains it begins.
					out.Copies = append(out.Copies, Copy{k, safefs.Name(rel + n).Display(), lineOf(t, k, look)})
				}
			}
			return nil
		})
	}
	walk(d, "", 0)
	return out, ctx.Err()
}

func lineOf(t, kind string, look func(string) []string) int {
	line := 0
	for l := range strings.Lines(t) {
		line++
		if slices.Contains(look(l), kind) {
			return line
		}
	}
	return 0
}
