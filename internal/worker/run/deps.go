package run

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/run/rt"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Set is one list of dependencies in a project.
type Set struct {
	Manager string `json:"manager"` // npm, pip, or one that NOVA does not run: pnpm, yarn, bun, uv, poetry, pipenv
	File    string `json:"file"`
	Lock    string `json:"lock,omitempty"`
	Lang    string `json:"lang"`
	// State: ok, missing (never installed here), old (the lock file changed).
	State string `json:"state"`
	Works bool   `json:"works"` // NOVA can install it
}

type DepsIn struct {
	Project string      `json:"project"`
	Dir     safefs.Name `json:"dir"`
	Manager string      `json:"manager"`
	Runtime string      `json:"runtime"` // exact version
	// Scripts: allow (known packages may, others are named), ask (the same,
	// and the others are asked for), never.
	Scripts string   `json:"scripts"`
	Allow   []string `json:"allow,omitempty"` // name@version that a person allowed
	Plan    string   `json:"plan,omitempty"`  // of an update that was shown before
	Gentle  bool     `json:"gentle,omitempty"`
	Build   bool     `json:"build,omitempty"` // Python packages may be built from source
	Memory  int64    `json:"memory"`
	Level   string   `json:"level"`   // weaknesses from this severity on
	StoreMB int64    `json:"storeMb"` // largest size of the shared store
	// Place of the environment for Python, and whether it is made anew.
	Place string `json:"place,omitempty"`
	Fresh bool   `json:"fresh,omitempty"`
}

// Script is a package that wants to run something while it is installed.
type Script struct {
	Package  string   `json:"package"` // name@version
	Commands []string `json:"commands"`
	Known    bool     `json:"known"`
	Tools    []string `json:"tools,omitempty"` // needed for building and not on this server
}

type Weakness struct {
	Package  string `json:"package"`
	Severity string `json:"severity"`
	Fix      bool   `json:"fix"`
}

type DepsOut struct {
	Manager    string     `json:"manager"`
	Changed    int        `json:"changed"`
	Total      int        `json:"total"`
	Ms         int64      `json:"ms"`
	Ran        []string   `json:"ran"`
	Asks       []Script   `json:"asks"`
	Weaknesses []Weakness `json:"weaknesses"`
	Checked    bool       `json:"checked"` // the search for weaknesses worked
	Loose      bool       `json:"loose"`   // the list does not name exact versions
	Undo       bool       `json:"undo"`    // the earlier lock file is kept
}

type Change struct {
	Name string `json:"name"`
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
}

type PlanOut struct {
	Plan    string   `json:"plan"`
	Changes []Change `json:"changes"`
}

type Step struct {
	Step  string `json:"step"`
	Done  int64  `json:"done,omitempty"`
	Total int64  `json:"total,omitempty"`
}

var (
	idRule      = regexp.MustCompile(`^[a-z0-9]{8,40}$`)
	packageRule = regexp.MustCompile(`^(@[a-z0-9._~-]+/)?[A-Za-z0-9_~][A-Za-z0-9._~-]*$`)
)

const listMax = 32 << 20

// known packages fetch or place their own program and nothing else. The list
// is short on purpose; everything else causes a question.
var known = map[string]bool{"esbuild": true, "sharp": true, "@swc/core": true, "@parcel/watcher": true, "unrs-resolver": true, "fsevents": true}

// Sets finds the lists of dependencies of a folder. It only reads.
func (m *Module) Sets(dir *safefs.Dir, project string) []Set {
	has := func(n string) bool { i, err := dir.Lstat(safefs.Name(n)); return err == nil && i.Kind == safefs.File }
	folder := func(n string) bool { i, err := dir.Lstat(safefs.Name(n)); return err == nil && i.Kind == safefs.Folder }
	out := []Set{}
	if has("package.json") {
		s := Set{Manager: "npm", File: "package.json", Lang: "node", Works: true}
		for _, x := range [][2]string{{"npm-shrinkwrap.json", "npm"}, {"package-lock.json", "npm"}, {"pnpm-lock.yaml", "pnpm"}, {"yarn.lock", "yarn"}, {"bun.lock", "bun"}, {"bun.lockb", "bun"}} {
			if has(x[0]) {
				s.Lock, s.Manager, s.Works = x[0], x[1], x[1] == "npm"
				break
			}
		}
		if s.Lock != "" || needs(dir) {
			s.State = m.stateOf(dir, project, s, folder("node_modules"))
			out = append(out, s)
		}
	}
	for _, x := range [][2]string{{"uv.lock", "uv"}, {"poetry.lock", "poetry"}, {"Pipfile.lock", "pipenv"}} {
		if has(x[0]) && !has("requirements.txt") {
			s := Set{Manager: x[1], File: "pyproject.toml", Lock: x[0], Lang: "python"}
			s.State = m.stateOf(dir, project, s, folder(".venv"))
			return append(out, s)
		}
	}
	if has("requirements.txt") {
		s := Set{Manager: "pip", File: "requirements.txt", Lock: "requirements.txt", Lang: "python", Works: true}
		s.State = m.stateOf(dir, project, s, folder(".venv"))
		out = append(out, s)
	}
	return out
}

// needs reports whether package.json names any package at all.
func needs(dir *safefs.Dir) bool {
	var p struct {
		D   map[string]string `json:"dependencies"`
		Dev map[string]string `json:"devDependencies"`
	}
	b, err := rt.ReadFile(dir, "package.json", 4<<20)
	return err == nil && json.Unmarshal(b, &p) == nil && len(p.D)+len(p.Dev) > 0
}

type installed struct {
	Hash    string `json:"hash"`
	Runtime string `json:"runtime"`
	At      string `json:"at"`
}

func (m *Module) noteFile(project, manager string) string {
	return filepath.Join(m.State, "deps", project+"-"+manager+".json")
}

func hashOf(dir *safefs.Dir, n string) string {
	b, err := rt.ReadFile(dir, safefs.Name(n), listMax)
	if err != nil {
		return ""
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func (m *Module) stateOf(dir *safefs.Dir, project string, s Set, there bool) string {
	if !there {
		return "missing"
	}
	var i installed
	b, err := os.ReadFile(m.noteFile(project, s.Manager))
	if err != nil || json.Unmarshal(b, &i) != nil {
		return "ok" // installed by the person; nothing says that it is old
	}
	f := s.Lock
	if f == "" {
		f = s.File
	}
	if h := hashOf(dir, f); h != "" && h != i.Hash {
		return "old"
	}
	return "ok"
}

// task runs one command of a package manager as a limited unit.
type task struct {
	m    *Module
	in   DepsIn
	name string
	bin  string // folder of the runtime
	home string
	// limit ends the program after a time.
	limit time.Duration
}

func (m *Module) begin(in DepsIn, lang string) (*task, error) {
	if !idRule.MatchString(in.Project) {
		return nil, fault.NotFound()
	}
	bin := ""
	for _, i := range m.Store.List(context.Background()) {
		if i.Lang == lang && i.Version == in.Runtime {
			bin = i.Path
			break
		}
	}
	if bin == "" {
		return nil, fault.Spec("RUN-02-E1").With("lang", lang).With("version", in.Runtime)
	}
	t := &task{m: m, in: in, name: in.Project + "-task-" + in.Manager, bin: bin}
	base := filepath.Join(m.State, "tmp")
	if err := os.MkdirAll(base, 0o700); err != nil {
		return nil, err
	}
	home, err := os.MkdirTemp(base, "home-")
	if err != nil {
		return nil, err
	}
	t.home = home
	return t, os.Mkdir(filepath.Join(home, "tmp"), 0o700)
}

func (t *task) close() { _ = os.RemoveAll(t.home) }

// system is what programs of the system need for reading.
var system = []string{"/usr", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/libx32", "/etc", "/opt", "/proc", "/sys", "/run/systemd/resolve", "/run/resolvconf", "/run/NetworkManager",
	"/System", "/Library", "/private/etc", "/opt/homebrew"}

type result struct {
	state unit.State
	out   string // what the program wrote to its output
	bad   string
	all   string // both, in the order of time
}

func (t *task) run(ctx context.Context, dir string, env map[string]string, read, write []string, args ...string) (result, error) {
	e := map[string]string{"PATH": t.bin + ":/usr/local/bin:/usr/bin:/bin", "HOME": t.home, "TMPDIR": t.home + "/tmp", "LANG": "C.UTF-8", "NO_COLOR": "1", "CI": "1",
		"NO_UPDATE_NOTIFIER": "1", "npm_config_update_notifier": "false"}
	for _, k := range []string{"http_proxy", "https_proxy", "no_proxy", "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY"} {
		if v := os.Getenv(k); v != "" {
			e[k] = v
		}
	}
	for k, v := range env {
		e[k] = v
	}
	spec := unit.Spec{ID: t.name, Title: "dependencies", Dir: dir, Command: args, Env: e, Once: true, Memory: t.in.Memory, Tasks: 512, Low: true, Limit: t.limit,
		Sandbox: &unit.Sandbox{Must: unit.CanConfine(), Read: append(slices.Concat(system, read), filepath.Dir(t.bin)), Write: append([]string{t.home, "/dev"}, write...)}}
	if _, err := t.m.Units.Start(ctx, spec); err != nil {
		if errors.Is(err, unit.ErrRunning) {
			return result{}, fault.New(409, "BUSY", "Dependencies of this project are being installed already.", "Wait until it is finished.")
		}
		return result{}, err
	}
	st, err := t.m.Units.Wait(ctx, t.name, nil)
	if err != nil {
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer cancel()
		_, _ = t.m.Units.Stop(c, t.name)
		return result{}, err
	}
	d, _ := t.m.Units.Dir(t.name)
	lines, err := unit.Tail(d, 100_000)
	if err != nil {
		return result{}, err
	}
	from := 0
	for i, l := range lines {
		if l.S == "n" && l.T == "started" {
			from = i
		}
	}
	var o, b, all strings.Builder
	for _, l := range lines[from:] {
		if l.S == "o" || l.S == "e" {
			all.WriteString(l.T + "\n")
		}
		switch l.S {
		case "o":
			o.WriteString(l.T + "\n")
		case "e":
			b.WriteString(l.T + "\n")
		}
	}
	if st.Reason == unit.ByMemory {
		return result{}, fault.Spec("RUN-03-E2").With("limit", t.in.Memory)
	}
	if st.Reason == unit.ByStart {
		return result{}, fmt.Errorf("start: %s", st.Detail)
	}
	return result{st, o.String(), b.String(), all.String()}, nil
}

func last(s string, n int) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	return strings.Join(l[max(0, len(l)-n):], "\n")
}

var errNetwork = fault.New(502, "RUN-NETWORK", "The packages could not be downloaded.", "Look at the connection of the server and try again. The files of the project are unchanged.")

type npmError struct {
	Error *struct {
		Code    string `json:"code"`
		Summary string `json:"summary"`
		Detail  string `json:"detail"`
	} `json:"error"`
}

var goneRule = regexp.MustCompile(`((?:@[\w.~-]+/)?[\w.~-]+)@([\w.^~<>=*| -]+)`)

// npmFault turns the machine form of an error of npm into words.
func npmFault(r result) error {
	detail := last(r.bad, 20)
	var e npmError
	if i := strings.IndexByte(r.out, '{'); i >= 0 && json.Unmarshal([]byte(r.out[i:]), &e) == nil && e.Error != nil {
		text := e.Error.Summary + "\n" + e.Error.Detail
		switch c := e.Error.Code; {
		case c == "EUSAGE":
			return fault.Spec("RUN-03-E1").WithDetail(last(text, 20))
		case c == "E404" || c == "ETARGET" || c == "ENOVERSIONS":
			f := fault.Spec("RUN-03-E3").WithDetail(last(text, 20))
			if m := goneRule.FindStringSubmatch(text); m != nil {
				f.Message = "The package “" + m[1] + "” version " + strings.TrimSpace(m[2]) + " no longer exists."
				f = f.With("package", m[1])
			}
			return f
		case slices.Contains([]string{"ENOTFOUND", "ETIMEDOUT", "ECONNRESET", "ECONNREFUSED", "EAI_AGAIN", "ENETUNREACH", "EHOSTUNREACH", "ERR_SOCKET_TIMEOUT", "EIDLETIMEOUT"}, c):
			return errNetwork.WithDetail(last(text, 10))
		case c == "EINTEGRITY":
			return fault.New(409, "RUN-INTEGRITY", "A package does not match the checksum in the lock file.", "Nothing of it was used. Try again; if it stays, somebody has changed the package.").WithDetail(last(text, 10))
		case c == "ENOSPC":
			return fault.New(507, "RUN-NO-SPACE", "The disk is full.", "Free some space and try again.")
		}
		detail = last(text+"\n"+r.bad, 20)
	}
	return fault.New(409, "RUN-FAILED", "The package manager stopped with an error.", "Open the details; the last lines name the reason.").WithDetail(detail)
}

func (t *task) npm(ctx context.Context, dir string, read, write []string, args ...string) (result, error) {
	a := []string{filepath.Join(t.bin, "npm")}
	a = append(a, args...)
	return t.run(ctx, dir, nil, read, write, a...)
}

func (m *Module) cache(manager string) string { return filepath.Join(m.Cache, "packages", manager) }

func (t *task) store(manager string) (string, error) {
	d := t.m.cache(manager)
	if t.in.StoreMB == 0 {
		d = filepath.Join(t.home, "store")
	}
	return d, os.MkdirAll(d, 0o700)
}

type lockFile struct {
	Packages map[string]struct {
		Name      string `json:"name"`
		Version   string `json:"version"`
		Resolved  string `json:"resolved"`
		Integrity string `json:"integrity"`
		Script    bool   `json:"hasInstallScript"`
		Link      bool   `json:"link"`
	} `json:"packages"`
}

func readLock(dir *safefs.Dir) (lockFile, string, error) {
	var l lockFile
	for _, n := range []string{"npm-shrinkwrap.json", "package-lock.json"} {
		b, err := rt.ReadFile(dir, safefs.Name(n), listMax)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err == nil {
			err = json.Unmarshal(b, &l)
		}
		if err != nil {
			return l, n, fault.New(409, "RUN-LOCK", "The lock file cannot be read.", "Restore it from the version control.").WithDetail(err.Error())
		}
		return l, n, nil
	}
	return l, "", nil
}

func packageName(path, name string) string {
	if name != "" {
		return name
	}
	i := strings.LastIndex(path, "node_modules/")
	if i < 0 {
		return ""
	}
	return path[i+len("node_modules/"):]
}

// scripts names the packages that want to run something, and what.
func scripts(dir string, l lockFile) []Script {
	out := []Script{}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return out
	}
	defer root.Close()
	seen := map[string]bool{}
	for path, p := range l.Packages {
		if !p.Script || path == "" || p.Link {
			continue
		}
		b, err := root.ReadFile(path + "/package.json")
		if err != nil {
			continue // for another system, so it is not here
		}
		var j struct {
			Name    string            `json:"name"`
			Scripts map[string]string `json:"scripts"`
		}
		_ = json.Unmarshal(b, &j)
		n := packageName(path, p.Name)
		s := Script{Package: n + "@" + p.Version, Commands: []string{}}
		if seen[s.Package] || !packageRule.MatchString(n) {
			continue
		}
		seen[s.Package] = true
		for _, k := range []string{"preinstall", "install", "postinstall"} {
			if c := j.Scripts[k]; c != "" {
				s.Commands = append(s.Commands, c)
			}
		}
		builds := strings.Contains(strings.Join(s.Commands, " "), "gyp")
		if _, err := root.Stat(path + "/binding.gyp"); err == nil && len(s.Commands) == 0 {
			s.Commands, builds = []string{"node-gyp rebuild"}, true
		}
		if builds {
			for _, x := range []string{"make", "g++", "python3"} {
				if _, err := os.Stat("/usr/bin/" + x); err != nil {
					s.Tools = append(s.Tools, x)
				}
			}
		}
		// A known name counts only for the package of the public registry.
		s.Known = known[n] && j.Name == n && p.Integrity != "" && strings.HasPrefix(p.Resolved, "https://registry.npmjs.org/"+n+"/-/")
		out = append(out, s)
	}
	slices.SortFunc(out, func(a, b Script) int { return strings.Compare(a.Package, b.Package) })
	return out
}

func (m *Module) installNPM(ctx context.Context, in DepsIn, step func(Step)) (out DepsOut, err error) {
	t, err := m.begin(in, "node")
	if err != nil {
		return out, err
	}
	defer t.close()
	began := time.Now()
	dir := string(in.Dir)
	d, err := safefs.Open(in.Dir)
	if err != nil {
		return out, safefs.Fault(err, in.Dir)
	}
	defer d.Close()
	if in.Plan != "" {
		if err := m.usePlan(in, d, true); err != nil {
			return out, err
		}
		out.Undo = true
	}
	l, lock, err := readLock(d)
	if err != nil {
		return out, err
	}
	if lock == "" {
		return out, fault.New(409, "RUN-NO-LOCK", "This project has no lock file, so nobody knows the exact versions.", "Look at what would be installed and create the lock file.")
	}
	cache, err := t.store("npm")
	if err != nil {
		return out, err
	}
	// First everything is fetched and unpacked, and nothing of it is run. The
	// person's own access to private registries is only readable here.
	step(Step{Step: "installing"})
	args := []string{"ci", "--ignore-scripts", "--json", "--no-audit", "--no-fund", "--cache", cache, "--git", "/usr/bin/git"}
	home, _ := os.UserHomeDir()
	npmrc := filepath.Join(home, ".npmrc")
	if _, err := os.Stat(npmrc); err == nil {
		args = append(args, "--userconfig", npmrc)
	}
	if in.Gentle {
		args = append(args, "--maxsockets", "3")
	}
	r, err := t.npm(ctx, dir, []string{npmrc}, []string{dir, cache}, args...)
	if err != nil {
		return out, err
	}
	if r.state.Reason != unit.ByExit {
		return out, npmFault(r)
	}
	var sum struct {
		Added   int `json:"added"`
		Changed int `json:"changed"`
		Removed int `json:"removed"`
	}
	if i := strings.IndexByte(r.out, '{'); i >= 0 {
		_ = json.Unmarshal([]byte(r.out[i:]), &sum)
	}
	out.Manager, out.Changed, out.Total = "npm", sum.Added+sum.Changed+sum.Removed, sum.Added+sum.Changed
	// Then the scripts that are allowed, without access to the shared store.
	out.Ran, out.Asks, out.Weaknesses = []string{}, []Script{}, []Weakness{}
	for _, s := range scripts(dir, l) {
		switch {
		case slices.Contains(in.Allow, s.Package) || s.Known && in.Scripts != "never":
			out.Ran = append(out.Ran, s.Package)
		case in.Scripts != "never":
			out.Asks = append(out.Asks, s)
		}
	}
	if len(out.Ran) > 0 {
		step(Step{Step: "scripts"})
		a := append([]string{"rebuild", "--ignore-scripts=false", "--foreground-scripts", "--cache", filepath.Join(t.home, "store"), "--"}, out.Ran...)
		if r, err = t.npm(ctx, dir, nil, []string{dir}, a...); err != nil {
			return out, err
		}
		if r.state.Reason != unit.ByExit {
			return out, fault.New(409, "RUN-SCRIPT", "The script of a package stopped with an error.", "Open the details; the last lines name the reason.").
				WithDetail(last(r.out+r.bad, 25)).With("packages", out.Ran)
		}
	}
	step(Step{Step: "weaknesses"})
	out.Weaknesses, out.Checked = t.audit(ctx, dir, in.Level)
	m.remember(d, in, lock)
	m.trim(in.StoreMB)
	out.Ms = time.Since(began).Milliseconds()
	return out, nil
}

var severities = []string{"info", "low", "moderate", "high", "critical"}

func (t *task) audit(ctx context.Context, dir, level string) ([]Weakness, bool) {
	out := []Weakness{}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	r, err := t.npm(ctx, dir, []string{dir}, nil, "audit", "--json", "--package-lock-only", "--cache", filepath.Join(t.home, "store"))
	if err != nil {
		return out, false
	}
	var a struct {
		List map[string]struct {
			Severity string          `json:"severity"`
			Fix      json.RawMessage `json:"fixAvailable"`
		} `json:"vulnerabilities"`
	}
	i := strings.IndexByte(r.out, '{')
	if i < 0 || json.Unmarshal([]byte(r.out[i:]), &a) != nil || a.List == nil {
		return out, false
	}
	from := max(0, slices.Index(severities, level))
	for n, v := range a.List {
		if slices.Index(severities, v.Severity) >= from {
			out = append(out, Weakness{n, v.Severity, len(v.Fix) > 0 && string(v.Fix) != "false"})
		}
	}
	slices.SortFunc(out, func(a, b Weakness) int {
		if d := slices.Index(severities, b.Severity) - slices.Index(severities, a.Severity); d != 0 {
			return d
		}
		return strings.Compare(a.Package, b.Package)
	})
	return out[:min(len(out), 100)], true
}

func (m *Module) remember(d *safefs.Dir, in DepsIn, lock string) {
	f := m.noteFile(in.Project, in.Manager)
	b, _ := json.Marshal(installed{hashOf(d, lock), in.Runtime, time.Now().UTC().Format(time.RFC3339)})
	_ = os.MkdirAll(filepath.Dir(f), 0o700)
	_ = os.WriteFile(f, b, 0o600)
}

// trim empties the shared store when it has grown too large.
func (m *Module) trim(limitMB int64) {
	for _, n := range []string{"npm", "pip"} {
		var size int64
		d := m.cache(n)
		_ = filepath.WalkDir(d, func(_ string, e fs.DirEntry, err error) error {
			if err == nil && e.Type().IsRegular() {
				if i, err := e.Info(); err == nil {
					size += i.Size()
				}
			}
			return nil
		})
		if size > limitMB<<20 {
			_ = os.RemoveAll(d)
		}
	}
}

// ---- Updates ---------------------------------------------------------------

func (m *Module) planDir(project string) string { return filepath.Join(m.State, "plans", project) }

// Plan works out in a copy what an update would change.
func (m *Module) Plan(ctx context.Context, in DepsIn) (PlanOut, error) {
	return m.plan(ctx, in, "update", nil)
}

// plan runs npm in a copy of package.json and the lock file. With install the
// lock file is only aligned with package.json; packages limits an update or
// names what is installed. npm itself solves the marks of a conflict in a lock
// file, so for install a file that cannot be read is handed over as it is.
func (m *Module) plan(ctx context.Context, in DepsIn, what string, packages []string) (out PlanOut, err error) {
	if in.Manager != "npm" {
		return out, fault.New(409, "RUN-NO-UPDATE", "The versions of this project are written by hand.", "Change them in requirements.txt and install again.")
	}
	t, err := m.begin(in, "node")
	if err != nil {
		return out, err
	}
	defer t.close()
	d, err := safefs.Open(in.Dir)
	if err != nil {
		return out, safefs.Fault(err, in.Dir)
	}
	defer d.Close()
	was, lock, err := readLock(d)
	broken := err != nil && what == "install" && lock != ""
	if err != nil && !broken {
		return out, err
	}
	pj, err := rt.ReadFile(d, "package.json", 4<<20)
	if err != nil {
		return out, safefs.Fault(err, "package.json")
	}
	var ws struct {
		W json.RawMessage `json:"workspaces"`
	}
	if json.Unmarshal(pj, &ws) == nil && ws.W != nil {
		return out, fault.New(409, "RUN-WORKSPACES", "This project consists of several packages.", "Run npm update in a terminal, then install again here.")
	}
	dir := m.planDir(in.Project)
	_ = os.RemoveAll(dir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return out, err
	}
	err = os.WriteFile(filepath.Join(dir, "package.json"), pj, 0o600)
	for _, n := range []string{".npmrc", lock} {
		if n == "" {
			continue
		}
		if b, e := rt.ReadFile(d, safefs.Name(n), listMax); e == nil {
			err = errors.Join(err, os.WriteFile(filepath.Join(dir, n), b, 0o600))
		}
	}
	if err != nil {
		return out, err
	}
	cache, err := t.store("npm")
	if err != nil {
		return out, err
	}
	if lock == "" {
		what, lock = "install", "package-lock.json"
	}
	args := []string{what, "--package-lock-only", "--ignore-scripts", "--json", "--no-audit", "--no-fund", "--cache", cache, "--git", "/usr/bin/git"}
	if len(packages) > 0 {
		args = append(append(args, "--"), packages...)
	}
	r, err := t.npm(ctx, dir, nil, []string{dir, cache}, args...)
	if err != nil {
		return out, err
	}
	if r.state.Reason != unit.ByExit {
		return out, npmFault(r)
	}
	n, err := safefs.Open(safefs.Name(dir))
	if err != nil {
		return out, err
	}
	defer n.Close()
	now, _, err := readLock(n)
	if err != nil {
		return out, err
	}
	out.Changes = []Change{}
	for p, x := range now.Packages {
		if y, ok := was.Packages[p]; p != "" && (!ok || y.Version != x.Version) {
			out.Changes = append(out.Changes, Change{packageName(p, x.Name), y.Version, x.Version})
		}
	}
	for p, y := range was.Packages {
		if _, ok := now.Packages[p]; !ok && p != "" {
			out.Changes = append(out.Changes, Change{packageName(p, y.Name), y.Version, ""})
		}
	}
	slices.SortFunc(out.Changes, func(a, b Change) int { return strings.Compare(a.Name+a.To, b.Name+b.To) })
	out.Plan = hashOf(n, lock)
	return out, nil
}

// usePlan puts the lock file that was shown into the project. With keep the
// earlier one can be brought back.
func (m *Module) usePlan(in DepsIn, d *safefs.Dir, kept bool) error {
	gone := fault.New(409, "RUN-PLAN-OLD", "The preview of this update is out of date.", "Look at the changes again.")
	p, err := safefs.Open(safefs.Name(m.planDir(in.Project)))
	if err != nil {
		return gone
	}
	defer p.Close()
	name := "package-lock.json"
	if _, err := p.Lstat("npm-shrinkwrap.json"); err == nil {
		name = "npm-shrinkwrap.json"
	}
	if hashOf(p, name) != in.Plan || hashOf(p, "package.json") != hashOf(d, "package.json") {
		return gone
	}
	next, err := rt.ReadFile(p, safefs.Name(name), listMax)
	if err != nil {
		return gone
	}
	if kept {
		keep := filepath.Join(m.State, "locks", in.Project)
		if err := os.MkdirAll(keep, 0o700); err != nil {
			return err
		}
		old, err := rt.ReadFile(d, safefs.Name(name), listMax)
		if err == nil {
			err = os.WriteFile(filepath.Join(keep, name), old, 0o600)
		} else if errors.Is(err, fs.ErrNotExist) {
			err = os.WriteFile(filepath.Join(keep, name), nil, 0o600)
		}
		if err != nil {
			return err
		}
	}
	_, err = d.WriteFile(safefs.Name(name), strings.NewReader(string(next)), safefs.WriteOptions{})
	return err
}

// Restore brings the lock file from before the last update back.
func (m *Module) Restore(in DepsIn) error {
	if !idRule.MatchString(in.Project) {
		return fault.NotFound()
	}
	d, err := safefs.Open(in.Dir)
	if err != nil {
		return safefs.Fault(err, in.Dir)
	}
	defer d.Close()
	for _, n := range []string{"npm-shrinkwrap.json", "package-lock.json"} {
		f := filepath.Join(m.State, "locks", in.Project, n)
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if len(b) == 0 {
			err = d.Unlink(safefs.Name(n))
		} else {
			_, err = d.WriteFile(safefs.Name(n), strings.NewReader(string(b)), safefs.WriteOptions{})
		}
		if err != nil {
			return safefs.Fault(err, safefs.Name(n))
		}
		return os.Remove(f)
	}
	return fault.New(409, "RUN-NO-EARLIER", "No earlier lock file is kept.", "Use the version control to go back.")
}

// ---- Python ----------------------------------------------------------------

func (m *Module) installPip(ctx context.Context, in DepsIn, step func(Step)) (out DepsOut, err error) {
	t, err := m.begin(in, "python")
	if err != nil {
		return out, err
	}
	defer t.close()
	began := time.Now()
	dir := string(in.Dir)
	d, err := safefs.Open(in.Dir)
	if err != nil {
		return out, safefs.Fault(err, in.Dir)
	}
	defer d.Close()
	list, err := rt.ReadFile(d, "requirements.txt", 4<<20)
	if err != nil {
		return out, safefs.Fault(err, "requirements.txt")
	}
	cache, err := t.store("pip")
	if err != nil {
		return out, err
	}
	env, err := t.environment(ctx, d, step)
	if err != nil {
		return out, err
	}
	py := filepath.Join(env.Path, "bin", "python")
	write := []string{dir, cache}
	if real, err := filepath.EvalSymlinks(env.Path); err == nil {
		write = append(write, real)
	}
	step(Step{Step: "installing"})
	report := filepath.Join(t.home, "report.json")
	args := []string{py, "-I", "-m", "pip", "install", "--disable-pip-version-check", "--no-input", "--progress-bar", "off", "--quiet", "--cache-dir", cache, "--report", report}
	if !in.Build || in.Scripts == "never" {
		// Building from source runs code of the package.
		args = append(args, "--only-binary", ":all:")
	}
	args = append(args, "-r", "requirements.txt")
	r, err := t.run(ctx, dir, nil, nil, write, args...)
	if err != nil {
		return out, err
	}
	if r.state.Reason != unit.ByExit {
		return out, pipFault(r, in.Build)
	}
	var rep struct {
		Install []json.RawMessage `json:"install"`
	}
	if b, err := os.ReadFile(report); err == nil {
		_ = json.Unmarshal(b, &rep)
	}
	out = DepsOut{Manager: "pip", Changed: len(rep.Install), Ran: []string{}, Asks: []Script{}, Weaknesses: []Weakness{}, Loose: loose(string(list))}
	if r, err = t.run(ctx, dir, nil, write, nil, py, "-I", "-m", "pip", "list", "--format", "json", "--disable-pip-version-check"); err == nil {
		var l []json.RawMessage
		if json.Unmarshal([]byte(r.out), &l) == nil {
			out.Total = len(l)
		}
	}
	m.remember(d, in, "requirements.txt")
	m.trim(in.StoreMB)
	out.Ms = time.Since(began).Milliseconds()
	return out, nil
}

// loose reports whether a line names no exact version.
func loose(list string) bool {
	for l := range strings.Lines(list) {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") || strings.HasPrefix(l, "-") {
			continue
		}
		if !strings.Contains(l, "==") && !strings.Contains(l, "@") {
			return true
		}
	}
	return false
}

var (
	pipGone = regexp.MustCompile(`No matching distribution found for ([^\s;(]+)`)
	pipHash = regexp.MustCompile(`(?i)do not match the hashes`)
	pipNet  = regexp.MustCompile(`(?i)(Temporary failure in name resolution|Failed to establish a new connection|Max retries exceeded|Read timed out|Connection refused|NewConnectionError|Network is unreachable)`)
)

// pipFault reads the words of pip, because it has no machine form for errors.
func pipFault(r result, build bool) error {
	text := r.out + r.bad
	detail := last(text, 20)
	switch {
	case pipNet.MatchString(text):
		return errNetwork.WithDetail(detail)
	case pipHash.MatchString(text):
		return fault.New(409, "RUN-INTEGRITY", "A package does not match the checksum in the lock file.", "Nothing of it was used. Try again; if it stays, somebody has changed the package.").WithDetail(detail)
	}
	if m := pipGone.FindStringSubmatch(text); m != nil {
		if !build {
			return fault.New(409, "RUN-BUILD-NEEDED", "“"+m[1]+"” has no ready file for this server. Building it runs programs of the package.", "Allow building if you trust this package, or choose another version.").
				With("package", m[1]).WithDetail(detail)
		}
		f := fault.Spec("RUN-03-E3").With("package", m[1]).WithDetail(detail)
		f.Message = "The package “" + m[1] + "” no longer exists in this version."
		return f
	}
	return fault.New(409, "RUN-FAILED", "The package manager stopped with an error.", "Open the details; the last lines name the reason.").WithDetail(detail)
}

// Limit is a sensible amount of memory for an installation: most of what the
// server has, so that the rest of it stays usable.
func Limit() int64 {
	return max(512<<20, memory()/4*3)
}

func freeSpace(dir string) int64 {
	var st unix.Statfs_t
	if unix.Statfs(dir, &st) != nil {
		return -1
	}
	return int64(st.Bavail) * int64(st.Bsize)
}

func memory() int64 {
	b, _ := os.ReadFile("/proc/meminfo")
	for l := range strings.Lines(string(b)) {
		if f := strings.Fields(l); len(f) > 1 && f[0] == "MemTotal:" {
			n, _ := strconv.ParseInt(f[1], 10, 64)
			return n << 10
		}
	}
	return 4 << 30
}
