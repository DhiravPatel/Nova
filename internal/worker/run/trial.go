package run

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/run/cal"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

func (m *Module) calendar() *cal.Source {
	if m.Calendar != nil {
		return m.Calendar
	}
	return cal.NewSource()
}

// TrialIn runs a project with another version, in a copy.
type TrialIn struct {
	CheckIn
	Lang    string `json:"lang"`
	Version string `json:"version"`
	// Manager installs the packages in the copy; empty if there are none.
	Manager string   `json:"manager,omitempty"`
	Allow   []string `json:"allow,omitempty"`
	Scripts string   `json:"scripts,omitempty"`
	StoreMB int64    `json:"storeMb"`
}

// TrialOut tells how the check went with the other version, and, when it
// failed, how the same copy does with the present one: a check that fails
// with both says nothing about the version.
type TrialOut struct {
	Version string `json:"version"`
	// Stage at which it ended: install or check.
	Stage  string    `json:"stage"`
	Detail string    `json:"detail,omitempty"` // of a failed installation
	Check  CheckOut  `json:"check"`
	Before *CheckOut `json:"before,omitempty"`
}

type TrialMsg struct {
	Step *Step     `json:"step,omitempty"`
	Out  *TrialOut `json:"out,omitempty"`
}

const (
	copyFiles = 100_000
	copyBytes = 2 << 30
)

// leave are folders that are made anew in the copy or do not belong there.
var leave = map[string]bool{"node_modules": true, ".git": true, "venv": true, "__pycache__": true, ".next": true, ".nuxt": true, ".cache": true, ".tox": true, ".nox": true}

// secretFile: files with secrets stay out of the copy, so that a trial never
// reaches a real database or service by mistake.
func secretFile(n string) bool {
	return n == ".env" || n == ".envrc" || strings.HasPrefix(n, ".env.") && !strings.HasSuffix(n, ".example") && !strings.HasSuffix(n, ".sample")
}

// Trial copies the project, installs its packages there with the other
// version and runs the project's own check.
func (m *Module) Trial(ctx context.Context, in TrialIn, step func(Step)) (out TrialOut, err error) {
	out.Version = in.Version
	if !idRule.MatchString(in.Project) { // it names a folder below
		return out, fault.NotFound()
	}
	d, err := safefs.Open(in.Dir)
	if err != nil {
		return out, safefs.Fault(err, in.Dir)
	}
	defer d.Close()
	lang, _, _, _ := m.checkOf(d, in.CheckIn)
	hasCheck := lang != ""
	if err := os.MkdirAll(filepath.Join(m.State, "trials"), 0o700); err != nil {
		return out, err
	}
	// Left behind by a worker that was ended in the middle.
	_ = os.RemoveAll(filepath.Join(m.State, "trials", in.Project))
	dir := filepath.Join(m.State, "trials", in.Project, "copy")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return out, err
	}
	defer func() { _ = os.RemoveAll(filepath.Dir(dir)) }()
	step(Step{Step: "copying"})
	left := budget{copyFiles, copyBytes}
	if err := copyTree(ctx, d, dir, &left, 0); err != nil {
		return out, err
	}
	with := func(version string) (string, CheckOut, error) {
		use := map[string]string{}
		for k, v := range in.Use {
			use[k] = v
		}
		use[in.Lang] = version
		if in.Manager != "" {
			w := DepsIn{Project: in.Project, Dir: safefs.Name(dir), Manager: in.Manager, Runtime: version, Scripts: in.Scripts, Allow: in.Allow, StoreMB: in.StoreMB, Memory: in.Memory, Place: Inside, Fresh: true, Level: "high"}
			o, err := m.install(ctx, w, step)
			if err != nil {
				return "install", o, err
			}
		}
		c := in.CheckIn
		c.Dir, c.Use, c.Place = safefs.Name(dir), use, Inside
		o, err := m.Check(ctx, c, step)
		return "check", o, err
	}
	out.Stage, out.Check, err = with(in.Version)
	if err != nil {
		f := fault.From(err)
		if ctx.Err() != nil || out.Stage == "check" || f.Status >= 500 || f.Code == "BUSY" {
			return out, err
		}
		// The packages cannot be installed with this version: that is the
		// result of the trial and no failure of it.
		out.Detail = f.Message
		if f.Detail != "" {
			out.Detail += "\n" + f.Detail
		}
	}
	if out.Check.OK && out.Detail == "" || !hasCheck && out.Detail == "" {
		return out, nil
	}
	if now := in.Use[in.Lang]; now != "" && now != in.Version {
		step(Step{Step: "before"})
		if _, o, err := with(now); err == nil {
			out.Before = &o
		} else if ctx.Err() != nil {
			return out, err
		}
	}
	return out, nil
}

// install is an installation in a copy, which the project itself does not
// remember.
func (m *Module) install(ctx context.Context, in DepsIn, step func(Step)) (CheckOut, error) {
	note := m.noteFile(in.Project, in.Manager)
	old, err := os.ReadFile(note)
	defer func() {
		if err == nil {
			_ = os.WriteFile(note, old, 0o600)
		} else {
			_ = os.Remove(note)
		}
	}()
	_, e := m.Deps(ctx, in, step)
	return CheckOut{}, e
}

type budget struct {
	files int
	bytes int64
}

func copyTree(ctx context.Context, from *safefs.Dir, to string, left *budget, depth int) error {
	large := fault.New(409, "RUN-TRIAL-LARGE", "This project is too large for a trial in a copy.", "Try the version on a branch in a terminal instead.")
	if depth > 60 {
		return large
	}
	return from.Each(func(e safefs.Entry) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		n := string(e.Name)
		if left.files--; left.files < 0 {
			return large
		}
		path := filepath.Join(to, n)
		switch e.Kind {
		case safefs.Folder:
			if leave[n] || strings.HasPrefix(n, safefs.TempPrefix) {
				return nil
			}
			s, err := from.Sub(e.Name, true)
			if err != nil {
				return nil // another disk, or not readable: not part of it
			}
			defer s.Close()
			if _, err := s.Lstat(venvCfg); err == nil {
				return nil
			}
			if err := os.Mkdir(path, 0o700); err != nil {
				return err
			}
			return copyTree(ctx, s, path, left, depth+1)
		case safefs.File:
			if secretFile(n) {
				return nil
			}
			f, i, err := from.OpenFile(e.Name)
			if err != nil {
				return nil
			}
			defer f.Close()
			if left.bytes -= i.Size; left.bytes < 0 {
				return large
			}
			mode := os.FileMode(0o600)
			if i.Mode&0o100 != 0 {
				mode = 0o700
			}
			o, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
			if err != nil {
				return err
			}
			_, err = io.Copy(o, io.LimitReader(f, i.Size))
			if e := o.Close(); err == nil {
				err = e
			}
			return err
		case safefs.Link:
			t, err := from.Readlink(e.Name)
			if err != nil || filepath.IsAbs(string(t)) || !filepath.IsLocal(filepath.Join(strings.Repeat("x/", depth), string(t))) {
				return nil // leads out of the project
			}
			return os.Symlink(string(t), path)
		}
		return nil
	})
}
