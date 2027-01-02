// Package ins holds the operation of the Session Worker that looks for what
// already runs on the server (INS-13). It reads as the person's own account, so
// somebody finds only what this account may read, and it changes nothing.
package ins

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/accounts"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/prj"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const (
	// Op is the name of the operation.
	Op = "ins.scan"

	maxDepth   = 5      // below a home or web folder
	maxFolders = 50_000 // in one search
	maxWide    = 2_000  // folders directly inside one folder
	maxFound   = 300
	maxTime    = 15 * time.Minute
	share      = 14 // one part in so many of a processor; the limit is a tenth, and the runtime needs some, too
	fileMax    = 64 << 10
	every      = 400 * time.Millisecond
)

// In says where to look.
type In struct {
	Home    bool          `json:"home"`
	Web     bool          `json:"web"`
	Folders []safefs.Name `json:"folders"`
	// Files: search for projects. Tasks: read scheduled tasks.
	Files bool `json:"files"`
	Tasks bool `json:"tasks"`
}

// Project is a folder that looks like one.
type Project struct {
	Dir       safefs.Name    `json:"dir"`
	Name      string         `json:"name"`
	Account   string         `json:"account,omitempty"` // that owns the folder
	Language  string         `json:"language,omitempty"`
	Framework string         `json:"framework,omitempty"`
	Weight    int            `json:"weight"`
	Evidence  []prj.Evidence `json:"evidence"`
	Git       bool           `json:"git"`
	Compose   string         `json:"compose,omitempty"`
	Apps      int            `json:"apps"`
}

// Program is a program of this account that listens.
type Program struct {
	Port int         `json:"port"`
	Name string      `json:"name"`
	Dir  safefs.Name `json:"dir"`
}

// Unit tells in which folders a service of the system works. Nothing else of
// its definition is passed on, because start lines can contain secrets.
type Unit struct {
	Name string `json:"name"`
	// Own: of the account's own area, where only what the person has added
	// counts; every account has others there from the system.
	Own  bool          `json:"own,omitempty"`
	Dirs []safefs.Name `json:"dirs"`
}

// Task is one line of a table of scheduled tasks. Only the program is named,
// because the rest of the line can contain secrets.
type Task struct {
	File    string        `json:"file"` // "crontab" for the own table
	Line    int           `json:"line"`
	When    string        `json:"when"`
	Program string        `json:"program"`
	Account string        `json:"account,omitempty"`
	Dirs    []safefs.Name `json:"dirs"`
}

// Batch is one message: what was found since the last one.
type Batch struct {
	Projects []Project `json:"projects"`
	Programs []Program `json:"programs"`
	Units    []Unit    `json:"units"`
	Tasks    []Task    `json:"tasks"`
	Folders  int       `json:"folders"` // looked at so far
	Done     bool      `json:"done"`
	// Partial: a limit ended the search before everything was seen.
	Partial bool `json:"partial"`
}

// Scanner has the places of this server; tests use others.
type Scanner struct {
	Home  safefs.Name // of this account
	Homes []safefs.Name
	Web   []safefs.Name
	Units string // folder with the services that people have added
	Tabs  []string
	Owner func(uid int) string
	Table func(context.Context) []byte // own scheduled tasks
	// Rest gives the processor to others.
	Rest func()
	// Hold lists the programs that listen.
	Hold func() []unit.Holder
}

// Here is the scanner for this server and account.
func Here() *Scanner {
	s := &Scanner{Web: []safefs.Name{"/var/www", "/srv", "/usr/local/www"}, Units: "/etc/systemd/system", Tabs: []string{"/etc/crontab", "/etc/cron.d"}, Table: ownTable, Hold: unit.Holders}
	if h, err := os.UserHomeDir(); err == nil {
		s.Home = safefs.Name(h)
	}
	names := map[int]string{}
	r := accounts.Here()
	lo, hi := r.Range()
	all, _ := r.All()
	for _, a := range all {
		names[a.UID] = a.Name
		if a.UID >= lo && a.UID <= hi && !System(safefs.Name(a.Home)) {
			s.Homes = append(s.Homes, safefs.Name(a.Home))
		}
	}
	s.Owner = func(uid int) string { return names[uid] }
	return s
}

// system folders are never projects.
var system = []safefs.Name{"/bin", "/boot", "/dev", "/etc", "/lib", "/lib32", "/lib64", "/libx32", "/lost+found", "/proc", "/run", "/sbin", "/snap", "/sys", "/usr", "/var"}

// open are the folders inside them in which people keep their own things.
var open = []safefs.Name{"/usr/local/www", "/var/www", "/var/opt"}

// System tells whether a folder belongs to the operating system.
func System(n safefs.Name) bool {
	n = safefs.Name(path.Clean(string(n)))
	in := func(p safefs.Name) bool { return n.Within(p) }
	return n == "/" || n == "." || slices.ContainsFunc(system, in) && !slices.ContainsFunc(open, in)
}

// Register adds the operation.
func Register(r *ops.Registry) {
	ops.Stream(r, Op, func(c *ops.Call, in In, s *rpc.Stream) error {
		return Here().Scan(c, in, func(b Batch) error { return s.Send(b) })
	})
}

type step struct {
	rel   safefs.Name
	depth int
}

type search struct {
	*Scanner
	ctx     context.Context
	pace    *pace
	send    func(Batch) error
	next    Batch
	sent    time.Time
	folders int
	found   int
	partial bool
}

// Scan looks and passes on what it finds. Folders near the top come first,
// because most projects lie there.
func (s *Scanner) Scan(ctx context.Context, in In, send func(Batch) error) error {
	if len(in.Folders) > 20 {
		return fault.Invalid("folders", "Choose at most 20 folders.")
	}
	ctx, cancel := context.WithTimeout(ctx, maxTime)
	defer cancel()
	w := &search{Scanner: s, ctx: ctx, send: send}
	roots := []safefs.Name{}
	for _, n := range in.Folders {
		// The folder itself counts, not a link that leads to it.
		d, err := safefs.Open(n)
		if err != nil {
			return safefs.Fault(err, n)
		}
		p, err := d.Path()
		d.Close()
		if err != nil {
			return safefs.Fault(err, n)
		}
		if s.system(n) || s.system(p) {
			return fault.Invalid("folders", "“"+n.Display()+"” belongs to the system. Choose a folder with your own things.")
		}
		roots = append(roots, p)
	}
	if in.Home {
		roots = append(append(roots, s.Home), s.Homes...)
	}
	if in.Web {
		roots = append(roots, s.Web...)
	}
	w.pace = newPace()
	defer w.pace.end()

	w.next = empty()
	for _, h := range s.Hold() {
		if h.Dir != "" {
			w.next.Programs = append(w.next.Programs, Program{h.Port, short(h.Name, 100), safefs.Name(h.Dir)})
		}
	}
	w.next.Units = append(s.units(s.Units, false), s.units(path.Join(string(s.Home), ".config/systemd/user"), true)...)
	if in.Tasks {
		w.next.Tasks = s.tasks(ctx)
	}
	if err := w.flush(false); err != nil {
		return err
	}
	if in.Files {
		if err := w.all(outer(roots)); err != nil {
			return err
		}
	}
	return w.flush(true)
}

// system leaves out the places that were given to this scanner.
func (s *Scanner) system(n safefs.Name) bool {
	for _, x := range slices.Concat(s.Web, s.Homes, []safefs.Name{s.Home}) {
		if x != "" && x != "/" && n.Within(x) {
			return false
		}
	}
	return System(n)
}

// outer removes folders that lie in another one of the list.
func outer(l []safefs.Name) []safefs.Name {
	out := []safefs.Name{}
	for i, n := range l {
		inside := n == "" || n == "/"
		for j, o := range l {
			inside = inside || o != "" && o != "/" && n.Within(o) && (n != o || j < i)
		}
		if !inside {
			out = append(out, n)
		}
	}
	return out
}

func empty() Batch {
	return Batch{Projects: []Project{}, Programs: []Program{}, Units: []Unit{}, Tasks: []Task{}}
}

func (w *search) flush(done bool) error {
	w.next.Folders, w.next.Done, w.next.Partial = w.folders, done, w.partial
	err := w.send(w.next)
	w.next, w.sent = empty(), time.Now()
	return err
}

func (w *search) stop() bool {
	if w.ctx.Err() != nil || w.folders >= maxFolders || w.found >= maxFound {
		w.partial = true
		return true
	}
	return false
}

func (w *search) all(roots []safefs.Name) error {
	type tree struct {
		at   safefs.Name
		root *safefs.Dir
		line []step
	}
	trees := []*tree{}
	defer func() {
		for _, t := range trees {
			t.root.Close()
		}
	}()
	for _, r := range roots {
		if d, err := safefs.Open(r); err == nil { // others are not there, or not for this account
			trees = append(trees, &tree{r, d, []step{{"", 0}}})
		}
	}
	for depth := 0; depth <= maxDepth; depth++ {
		for _, t := range trees {
			line := t.line
			t.line = nil
			for _, x := range line {
				if w.stop() {
					return w.parent()
				}
				below, err := w.folder(t.at, t.root, x)
				if err != nil {
					return err
				}
				t.line = append(t.line, below...)
				w.rest()
				if time.Since(w.sent) > every {
					if err := w.flush(false); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

// parent tells an ended connection from the limit of time.
func (w *search) parent() error {
	if errors.Is(w.ctx.Err(), context.Canceled) {
		return w.ctx.Err()
	}
	return nil
}

func (w *search) rest() {
	if w.Rest != nil {
		w.Rest()
		return
	}
	w.pace.rest(w.ctx)
}

// folder looks at one folder and names those inside that come later.
func (w *search) folder(at safefs.Name, root *safefs.Dir, x step) ([]step, error) {
	d, err := walk(root, x.rel)
	if err != nil {
		return nil, nil // gone, a link, another disk, or not for this account
	}
	defer d.Close()
	w.folders++
	full := at
	if x.rel != "" {
		full = at.Join(x.rel)
	}
	if p, ok := w.project(d, full); ok {
		w.found++
		w.next.Projects = append(w.next.Projects, p)
		if !slices.Contains(w.Web, full) {
			return nil, nil
		}
		// A page right inside the folder of all websites: others lie below.
	}
	below := []step{}
	_ = d.Each(func(e safefs.Entry) error {
		if e.Kind != safefs.Folder || prj.Leave(e.Name) || w.system(full.Join(e.Name)) {
			return nil
		}
		rel := e.Name
		if x.rel != "" {
			rel = x.rel.Join(e.Name)
		}
		if len(below) >= maxWide {
			w.partial = true
			return io.EOF
		}
		below = append(below, step{rel, x.depth + 1})
		return nil
	})
	slices.SortFunc(below, func(a, b step) int { return strings.Compare(string(a.rel), string(b.rel)) })
	return below, nil
}

// walk opens a folder below root without a link or a mount on the way.
func walk(root *safefs.Dir, rel safefs.Name) (*safefs.Dir, error) {
	cur, err := root.Reopen()
	if err != nil || rel == "" {
		return cur, err
	}
	for part := range strings.SplitSeq(string(rel), "/") {
		next, err := cur.Sub(safefs.Name(part), true)
		cur.Close()
		if err != nil {
			return nil, err
		}
		cur = next
	}
	return cur, nil
}

const sure = 40 // weight from which files alone make a project

// project recognises a folder.
func (w *search) project(d *safefs.Dir, full safefs.Name) (Project, bool) {
	_, err := d.Lstat(".git")
	git := err == nil
	p := Project{Dir: full, Name: full.Base().Display(), Git: git, Evidence: []prj.Evidence{}, Apps: 1}
	if st, err := d.Stat(); err == nil && w.Owner != nil {
		p.Account = w.Owner(int(st.UID))
	}
	a, ok := prj.Recognise(d, "")
	home := full == w.Home || slices.Contains(w.Homes, full)
	switch {
	case home:
		return Project{}, false // it holds projects, even if it is a repository itself
	case ok && a.Weight >= sure:
	case git:
		// The applications of a repository can lie in folders below.
		apps := []prj.App{}
		prj.Walk(w.ctx, d, func(d *safefs.Dir, rel string) {
			w.folders++
			w.rest()
			if x, ok := prj.Recognise(d, rel); ok && len(apps) < 30 {
				apps = append(apps, x)
			}
		})
		apps = prj.Settle(apps, full)
		if p.Apps = max(1, len(apps)); len(apps) > 0 {
			a = slices.MaxFunc(apps, func(a, b prj.App) int { return a.Weight - b.Weight })
			for i := range a.Evidence {
				a.Evidence[i].File = path.Join(a.Dir, a.Evidence[i].File)
			}
		}
	default:
		return Project{}, false
	}
	p.Language, p.Framework, p.Weight, p.Compose = a.Language, a.Framework, a.Weight, a.Compose
	for _, e := range a.Evidence[:min(len(a.Evidence), 5)] {
		if e.Says == "script" {
			e.Value, _, _ = strings.Cut(e.Value, ":") // the line itself can contain anything
		}
		e.File, e.Value = safefs.Name(e.File).Display(), short(e.Value, 100)
		p.Evidence = append(p.Evidence, e)
	}
	return p, true
}

func short(s string, n int) string {
	s = safefs.Name(s).Display()
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// ---- services and scheduled tasks ------------------------------------------------

func readSmall(p string) ([]byte, bool) {
	d, err := safefs.Open(safefs.Name(path.Dir(p)))
	if err != nil {
		return nil, false
	}
	defer d.Close()
	f, st, err := d.OpenFile(safefs.Name(path.Base(p)))
	if err != nil {
		return nil, false
	}
	defer f.Close()
	if st.Size > fileMax {
		return nil, false
	}
	b, err := io.ReadAll(io.LimitReader(f, fileMax))
	return b, err == nil
}

// list names the ordinary files of a folder, or the file itself.
func list(p string) []string {
	d, err := safefs.Open(safefs.Name(p))
	if err != nil {
		return []string{p}
	}
	defer d.Close()
	out := []string{}
	_ = d.Each(func(e safefs.Entry) error {
		if len(out) >= 1000 {
			return io.EOF
		}
		if e.Kind == safefs.File && !e.Name.Hidden() {
			out = append(out, path.Join(p, string(e.Name)))
		}
		return nil
	})
	slices.Sort(out)
	return out
}

// folders finds the folders of the absolute paths in a command.
func folders(command string) []safefs.Name {
	out := []safefs.Name{}
	for _, f := range strings.FieldsFunc(command, func(r rune) bool { return strings.ContainsRune(" \t\"';&|()<>=", r) }) {
		n := safefs.Name(path.Clean(f))
		if !strings.HasPrefix(f, "/") || n.CheckPath() != nil || System(n) || len(out) >= 8 {
			continue
		}
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

func (s *Scanner) units(dir string, own bool) []Unit {
	out := []Unit{}
	for _, p := range list(dir) {
		if !strings.HasSuffix(p, ".service") {
			continue
		}
		b, ok := readSmall(p)
		if !ok {
			continue
		}
		u := Unit{Name: path.Base(p), Own: own, Dirs: []safefs.Name{}}
		for l := range strings.Lines(strings.ReplaceAll(string(b), "\\\n", " ")) {
			k, v, _ := strings.Cut(strings.TrimSpace(l), "=")
			switch strings.TrimSpace(k) {
			case "WorkingDirectory":
				if own {
					v = strings.ReplaceAll(v, "%h", string(s.Home))
				}
				v = strings.TrimPrefix(strings.Trim(strings.TrimSpace(v), `"`), "-")
				if n := safefs.Name(path.Clean(v)); strings.HasPrefix(v, "/") && n.CheckPath() == nil && !System(n) {
					u.Dirs = append([]safefs.Name{n}, u.Dirs...)
				}
			case "ExecStart":
				u.Dirs = append(u.Dirs, folders(strings.TrimLeft(strings.TrimSpace(v), "-@:+!|"))...)
			}
		}
		if (own || len(u.Dirs) > 0) && len(out) < 500 {
			u.Dirs = u.Dirs[:min(len(u.Dirs), 8)]
			out = append(out, u)
		}
	}
	return out
}

var (
	timing  = regexp.MustCompile(`^(@(?:reboot|yearly|annually|monthly|weekly|daily|midnight|hourly)|(?:` + `[0-9A-Za-z*/,\-~]+[ \t]+){4}[0-9A-Za-z*/,\-~]+)[ \t]+(\S.*)$`)
	setting = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*[ \t]*=`)
	assign  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
)

// parse reads a table of cron. The tables of the system name an account too.
func parse(file string, text []byte, system bool) []Task {
	out := []Task{}
	sc := bufio.NewScanner(strings.NewReader(string(text)))
	sc.Buffer(nil, fileMax)
	for n := 1; sc.Scan(); n++ {
		l := strings.TrimSpace(sc.Text())
		if l == "" || l[0] == '#' || setting.MatchString(l) {
			continue
		}
		m := timing.FindStringSubmatch(l)
		if m == nil || len(out) >= 200 {
			continue
		}
		t := Task{File: file, Line: n, When: strings.Join(strings.Fields(m[1]), " ")}
		rest := m[2]
		if system {
			var ok bool
			if t.Account, rest, ok = strings.Cut(strings.Join(strings.Fields(rest), " "), " "); !ok || !accounts.ValidName(t.Account) {
				continue
			}
		}
		t.Dirs = folders(rest)
		t.Program = program(rest)
		if t.Program != "" {
			out = append(out, t)
		}
	}
	return out
}

// wrappers only start what stands behind them.
var wrappers = []string{"cd", "env", "sudo", "nice", "ionice", "test", "[", "command", "flock", "timeout", "/usr/bin/env", "/usr/bin/flock", "/usr/bin/nice", "/usr/bin/timeout"}

// program names what a command starts, without its arguments.
func program(command string) string {
	for part := range strings.FieldsFuncSeq(command, func(r rune) bool { return r == ';' || r == '&' || r == '|' }) {
		behind := false
		for _, f := range strings.Fields(part) {
			if assign.MatchString(f) || f == "{" || f == "(" || f == "!" {
				continue
			}
			if slices.Contains(wrappers, f) {
				behind = !slices.Contains([]string{"cd", "test", "[", "command"}, f)
				if !behind {
					break
				}
				continue
			}
			if behind && !strings.HasPrefix(f, "/") {
				continue // an option of the wrapper, or its value
			}
			return short(strings.Trim(f, `"'()`), 200)
		}
	}
	// Only wrappers: naming the first one says at least something.
	for _, f := range strings.Fields(command) {
		if !assign.MatchString(f) {
			return short(f, 200)
		}
	}
	return ""
}

// usual are tables that packages of the system bring along. Nobody has made
// them, so a fresh server has nothing to adopt.
var usual = []string{"0hourly", "anacron", "certbot", "e2scrub_all", "geoipupdate", "mdadm", "ntpsec", "php", "popularity-contest", "raid-check", "sysstat", "zfsutils-linux"}

func (s *Scanner) tasks(ctx context.Context) []Task {
	out := []Task{}
	if s.Table != nil {
		out = append(out, parse("crontab", s.Table(ctx), false)...)
	}
	for _, t := range s.Tabs {
		for _, p := range list(t) {
			if slices.Contains(usual, path.Base(p)) {
				continue
			}
			if b, ok := readSmall(p); ok {
				for _, x := range parse(p, b, true) {
					if x.Program != "run-parts" { // its folders are for the system itself
						out = append(out, x)
					}
				}
			}
		}
	}
	return out[:min(len(out), 1000)]
}

// Key of a task stays the same when lines are added above it.
func (t Task) Key() string {
	b, _ := json.Marshal([]string{t.File, t.When, t.Account, t.Program})
	return strings.Trim(string(b), "[]")
}

// KeyOf is the key of one line of a table, as the search would give it. Nothing
// for a line that the search does not take.
func KeyOf(file, line string, system bool) string {
	if l := parse(file, []byte(line), system); len(l) == 1 {
		return l[0].Key()
	}
	return ""
}

// Place names the line for people.
func (t Task) Place() string { return t.File + ":" + strconv.Itoa(t.Line) }
