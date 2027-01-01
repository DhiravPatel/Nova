package run

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/run/rt"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// CheckIn asks for the project's own check.
type CheckIn struct {
	Project string      `json:"project"`
	Dir     safefs.Name `json:"dir"`
	// Use are the versions of the project by language.
	Use    map[string]string `json:"use"`
	Place  string            `json:"place,omitempty"`
	Memory int64             `json:"memory,omitempty"`
}

// CheckOut is its result. None: the project has no check of its own.
type CheckOut struct {
	Command string `json:"command"`
	None    bool   `json:"none"`
	OK      bool   `json:"ok"`
	Output  string `json:"output"`
	Ms      int64  `json:"ms"`
}

type CheckMsg struct {
	Step *Step     `json:"step,omitempty"`
	Out  *CheckOut `json:"out,omitempty"`
}

type EnvMsg struct {
	Step *Step `json:"step,omitempty"`
	Env  *Env  `json:"env,omitempty"`
}

const (
	checkMax   = 20 * time.Minute
	outputMax  = 32 << 10
	outputLast = 200
)

// placeholder is what npm writes into every new package.json.
var placeholder = regexp.MustCompile(`^echo\s+\\?["']?Error: no test specified`)

// checkOf finds the command of the check: the script "check" or "test" of
// package.json, or pytest in the environment of the project.
func (m *Module) checkOf(d *safefs.Dir, in CheckIn) (lang, shown string, args func(t *task) []string, e Env) {
	var p struct {
		Scripts map[string]string `json:"scripts"`
	}
	if b, err := rt.ReadFile(d, "package.json", 4<<20); err == nil && json.Unmarshal(b, &p) == nil {
		for _, n := range []string{"check", "test"} {
			if s := strings.TrimSpace(p.Scripts[n]); s != "" && !placeholder.MatchString(s) {
				return "node", "npm run " + n, func(t *task) []string { return []string{filepath.Join(t.bin, "npm"), "run", n} }, e
			}
		}
	}
	if e = m.EnvOf(d, in.Project, in.Place, "", ""); e.Usable() {
		if _, err := os.Stat(filepath.Join(e.Path, "bin", "pytest")); err == nil {
			return "python", "pytest", func(*task) []string {
				return []string{filepath.Join(e.Path, "bin", "python"), "-m", "pytest", "-q", "-p", "no:cacheprovider"}
			}, e
		}
	}
	return "", "", nil, e
}

// Check runs the project's own check like an installation: with a limit for
// memory and, where the kernel can do it, without the person's other files.
func (m *Module) Check(ctx context.Context, in CheckIn, step func(Step)) (out CheckOut, err error) {
	d, err := safefs.Open(in.Dir)
	if err != nil {
		return out, safefs.Fault(err, in.Dir)
	}
	defer d.Close()
	lang, shown, args, env := m.checkOf(d, in)
	if lang == "" {
		return CheckOut{None: true, OK: true}, nil
	}
	if in.Memory <= 0 {
		in.Memory = Limit()
	}
	t, err := m.begin(DepsIn{Project: in.Project, Dir: in.Dir, Manager: "check", Runtime: in.Use[lang], Memory: in.Memory}, lang)
	if err != nil {
		return out, err
	}
	defer t.close()
	t.limit = checkMax
	dir := string(in.Dir)
	path := t.bin + ":/usr/local/bin:/usr/bin:/bin"
	read, write := []string{}, []string{dir}
	if env.Usable() {
		path = filepath.Join(env.Path, "bin") + ":" + path
		if real, err := filepath.EvalSymlinks(env.Path); err == nil {
			read = append(read, real)
		}
	}
	step(Step{Step: "check"})
	began := time.Now()
	r, err := t.run(ctx, dir, map[string]string{"PATH": path, "PYTHONDONTWRITEBYTECODE": "1"}, read, write, args(t)...)
	if err != nil {
		return out, err
	}
	out = CheckOut{Command: shown, OK: r.state.Reason == unit.ByExit, Output: last(r.all, outputLast), Ms: time.Since(began).Milliseconds()}
	if r.state.Reason == unit.ByTime {
		out.Output += "\nStopped after " + checkMax.String() + "."
	}
	if n := len(out.Output) - outputMax; n > 0 {
		out.Output = strings.ToValidUTF8(out.Output[n:], "")
	}
	return out, nil
}

// Relock writes package-lock.json anew from package.json, keeping what the
// present lock file says where it still fits. No script is run.
func (m *Module) Relock(ctx context.Context, in DepsIn, step func(Step)) error {
	if in.Manager != "npm" {
		return fault.New(409, "RUN-NO-RELOCK", "NOVA can write only the lock file of npm anew.", "Write the lock file of this project anew in a terminal.").With("manager", in.Manager)
	}
	if in.Memory <= 0 {
		in.Memory = Limit()
	}
	step(Step{Step: "locking"})
	p, err := m.plan(ctx, in, "install", nil)
	if err != nil {
		return err
	}
	d, err := safefs.Open(in.Dir)
	if err != nil {
		return safefs.Fault(err, in.Dir)
	}
	defer d.Close()
	in.Plan = p.Plan
	return m.usePlan(in, d, false)
}
