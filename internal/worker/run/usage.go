package run

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/worker/run/rt"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Kinds of what can be cleaned up.
const (
	KindVersion     = "version"
	KindStore       = "store"
	KindEnvironment = "environment"
)

// Owner is a project as Core knows it, with the versions that it was given.
type Owner struct {
	ID   string            `json:"id"`
	Name string            `json:"name"`
	Dir  safefs.Name       `json:"dir"`
	Use  map[string]string `json:"use"`
}

type UsageIn struct {
	Projects []Owner `json:"projects"`
}

// Use is somebody who needs a version.
type Use struct {
	Kind string `json:"kind"` // project, service, schedule, process, file
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
}

// Item is a version, a store of packages or an environment.
type Item struct {
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	Lang    string `json:"lang,omitempty"`
	Version string `json:"version,omitempty"`
	Name    string `json:"name"`
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	// LastUse is a day; empty if the disk does not note it.
	LastUse string `json:"lastUse,omitempty"`
	Users   []Use  `json:"users"`
	// State: used, unused (certainly), perhaps (probably unused: something
	// that NOVA does not know might still need it).
	State string `json:"state"`
	// Why an environment counts as old: project-gone, broken, foreign.
	Why string `json:"why,omitempty"`
}

const (
	Used    = "used"
	Unused  = "unused"
	Perhaps = "perhaps"

	quiet     = 30 * 24 * time.Hour // without use for so long: certainly
	TrashDays = 7
)

// Trashed is something that waits in the trash.
type Trashed struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Lang    string `json:"lang,omitempty"`
	Version string `json:"version,omitempty"`
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	At      string `json:"at"`
	Until   string `json:"until"`
	// From is the place that it goes back to.
	From string `json:"from"`
}

type UsageOut struct {
	Items []Item    `json:"items"`
	Trash []Trashed `json:"trash"`
	Free  int64     `json:"free"`
}

// used finds the folder of a version in a text.
func (m *Module) finder() func(text string) []string {
	root := regexp.QuoteMeta(m.Store.Root)
	if real, err := filepath.EvalSymlinks(m.Store.Root); err == nil && real != m.Store.Root {
		root += "|" + regexp.QuoteMeta(real)
	}
	home, _ := os.UserHomeDir()
	if rel, ok := strings.CutPrefix(m.Store.Root, home+"/"); ok {
		root += `|(?:~|\$HOME|\$\{HOME\}|%h)/` + regexp.QuoteMeta(rel)
	}
	rule := regexp.MustCompile(`(?:` + root + `)/([a-z]+/\d+\.\d+\.\d+)(?:/|\b)`)
	return func(text string) (out []string) {
		for _, x := range rule.FindAllStringSubmatch(text, 200) {
			if !slices.Contains(out, x[1]) {
				out = append(out, x[1])
			}
		}
		return out
	}
}

// Usage looks at projects, services, schedules, running programs and the time
// of the last use. It only reads.
func (m *Module) Usage(ctx context.Context, in UsageIn) (UsageOut, error) {
	out := UsageOut{Items: []Item{}, Trash: m.trashed(), Free: freeSpace(existing(m.Store.Root))}
	users := map[string][]Use{} // by "lang/version"
	add := func(k string, u Use) {
		if !slices.Contains(users[k], u) && len(users[k]) < 100 {
			users[k] = append(users[k], u)
		}
	}
	find := m.finder()
	known := map[string]bool{}
	envs := []Item{}
	for _, p := range in.Projects {
		if !idRule.MatchString(p.ID) {
			continue
		}
		known[p.ID] = true
		for lang, v := range p.Use {
			add(lang+"/"+v, Use{"project", p.ID, p.Name})
		}
		e, ok := m.projectEnv(p)
		if !ok {
			continue
		}
		if e.Usable() {
			for _, k := range find(e.Home + "/") {
				add(k, Use{"project", p.ID, p.Name})
			}
		} else if !e.Yours {
			envs = append(envs, Item{Kind: KindEnvironment, ID: "project " + p.ID, Name: p.Name, Path: e.Path, Size: size(e.Path) + size(m.central(p.ID)), Users: []Use{}, State: Unused, Why: e.State})
		}
	}
	if l, err := os.ReadDir(m.envs()); err == nil {
		for _, x := range l {
			if !idRule.MatchString(x.Name()) || known[x.Name()] || !x.IsDir() {
				continue
			}
			path := filepath.Join(m.envs(), x.Name())
			// The project is no longer in NOVA, but its folder may still exist.
			envs = append(envs, Item{Kind: KindEnvironment, ID: "central " + x.Name(), Name: x.Name(), Path: path, Size: size(path), LastUse: day(newest(filepath.Join(path, "bin"))), Users: []Use{}, State: Perhaps, Why: "project-gone"})
		}
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	all := m.services(find, add)
	schedules(ctx, find, add)
	processes(find, add)
	home, _ := os.UserHomeDir()
	for _, n := range []string{".bashrc", ".bash_profile", ".profile", ".zshrc", ".zprofile", ".config/fish/config.fish"} {
		for _, k := range find(small(filepath.Join(home, n), 1<<20)) {
			add(k, Use{Kind: "file", Name: "~/" + n})
		}
	}
	noted := notesUse(m.Store.Root)
	now := time.Now()
	for _, lang := range []string{"node", "python"} {
		l, _ := m.Store.Catalogue.Language(lang)
		for _, i := range m.Store.Own(lang) {
			x := Item{Kind: KindVersion, ID: lang + " " + i.Version, Lang: lang, Version: i.Version, Name: l.Name + " " + i.Version, Path: filepath.Dir(i.Path), Size: i.Size, Users: users[lang+"/"+i.Version], State: Used}
			if x.Users == nil {
				x.Users = []Use{}
			}
			last := newest(i.Path)
			if made, err := time.Parse(time.RFC3339, i.At); err == nil && last.Before(made.Add(10*time.Minute)) {
				last = made // NOVA itself has tried it out
			}
			if noted {
				x.LastUse = day(last)
			}
			if len(x.Users) == 0 {
				x.State = Perhaps
				if all && noted && now.Sub(last) > quiet {
					x.State = Unused
				}
			}
			out.Items = append(out.Items, x)
		}
	}
	for _, n := range []string{"npm", "pip"} {
		d := m.cache(n)
		if s := size(d); s > 0 {
			x := Item{Kind: KindStore, ID: n, Name: n, Path: d, Size: s, Users: []Use{}, State: Unused}
			if i, err := os.Stat(d); err == nil {
				x.LastUse = day(i.ModTime())
			}
			out.Items = append(out.Items, x)
		}
	}
	out.Items = append(out.Items, envs...)
	return out, ctx.Err()
}

func (m *Module) projectEnv(p Owner) (Env, bool) {
	d, err := safefs.Open(p.Dir)
	if err != nil {
		return Env{}, false
	}
	defer d.Close()
	e := m.EnvOf(d, p.ID, "", "", "")
	return e, e.State != EnvNone
}

// services reads the files of systemd and the programs that NOVA keeps. all is
// false if a folder could not be read: then nothing is certainly unused.
func (m *Module) services(find func(string) []string, add func(string, Use)) (all bool) {
	all = true
	home, _ := os.UserHomeDir()
	for _, dir := range []string{"/etc/systemd/system", "/etc/systemd/user", filepath.Join(home, ".config/systemd/user")} {
		files := 0
		_ = filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if files++; err != nil || files > 5000 {
				all = false
				return nil //nolint:nilerr // the others are still read, and all tells it
			}
			if n := e.Name(); e.Type().IsRegular() && (strings.HasSuffix(n, ".service") || strings.HasSuffix(n, ".conf")) {
				unit := n
				if strings.HasSuffix(n, ".conf") { // a drop-in of x.service.d
					unit = strings.TrimSuffix(filepath.Base(filepath.Dir(p)), ".d")
				}
				for _, k := range find(small(p, 1<<20)) {
					add(k, Use{"service", unit, strings.TrimSuffix(unit, ".service")})
				}
			}
			return nil
		})
	}
	for _, id := range m.Units.List("") {
		s, err := m.Units.Spec(id)
		if err != nil || s.Once && !m.Units.State(id).Running() {
			continue
		}
		title := s.Title
		if title == "" {
			title = id
		}
		for _, k := range find(strings.Join(s.Command, " ") + " " + strings.ReplaceAll(s.Env["PATH"], ":", "/ ") + "/") {
			add(k, Use{"service", id, title})
		}
	}
	return all
}

func schedules(ctx context.Context, find func(string) []string, add func(string, Use)) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := os.Stat("/usr/bin/crontab"); err == nil {
		b, err := exec.CommandContext(ctx, "/usr/bin/crontab", "-l").Output()
		if err == nil {
			for _, k := range find(string(b)) {
				add(k, Use{Kind: "schedule", Name: "crontab"})
			}
		}
	}
	l, _ := os.ReadDir("/etc/cron.d")
	for _, e := range l {
		for _, k := range find(small(filepath.Join("/etc/cron.d", e.Name()), 1<<20)) {
			add(k, Use{Kind: "schedule", Name: "/etc/cron.d/" + e.Name()})
		}
	}
}

// processes looks which programs run from the folder of a version. Those of
// other accounts are not visible here; they could not use it either, unless
// the person has opened their folder.
func processes(find func(string) []string, add func(string, Use)) {
	l, _ := os.ReadDir("/proc")
	for _, e := range l {
		if e.Name()[0] < '0' || e.Name()[0] > '9' {
			continue
		}
		exe, err := os.Readlink("/proc/" + e.Name() + "/exe")
		if err != nil {
			continue
		}
		for _, k := range find(exe) {
			n := strings.TrimSpace(small("/proc/"+e.Name()+"/comm", 64))
			if n == "" {
				n = filepath.Base(exe)
			}
			add(k, Use{Kind: "process", ID: e.Name(), Name: n})
		}
	}
}

func day(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.DateOnly)
}

// newest is the last time that one of the programs in a folder was read.
func newest(dir string) (t time.Time) {
	d, err := safefs.Open(safefs.Name(dir))
	if err != nil {
		return t
	}
	defer d.Close()
	_ = d.Each(func(e safefs.Entry) error {
		if i, err := d.Target(e.Name); err == nil && i.Kind == safefs.File && i.Accessed.After(t) {
			t = i.Accessed
		}
		return nil
	})
	return t
}

// notesUse reports whether the disk notes when a file was read.
func notesUse(dir string) bool {
	var st unix.Statfs_t
	if unix.Statfs(existing(dir), &st) != nil {
		return false
	}
	return uint64(st.Flags)&noAccessTimes == 0 //nolint:unconvert // the type differs between systems
}

// ---- Trash -------------------------------------------------------------------

func (m *Module) trash() string { return filepath.Join(filepath.Dir(m.Store.Root), "trash") }

const label = "item.json"

func (m *Module) trashed() []Trashed {
	out := []Trashed{}
	l, _ := os.ReadDir(m.trash())
	for _, e := range l {
		if t, ok := m.inTrash(e.Name()); ok {
			out = append(out, t)
		}
	}
	slices.SortFunc(out, func(a, b Trashed) int { return cmp.Or(strings.Compare(b.At, a.At), strings.Compare(a.ID, b.ID)) })
	return out
}

func (m *Module) inTrash(id string) (t Trashed, ok bool) {
	if !idRule.MatchString(id) || json.Unmarshal([]byte(small(filepath.Join(m.trash(), id, label), 64<<10)), &t) != nil {
		return t, false
	}
	t.ID = id
	return t, true
}

// DiscardIn names what goes: a version "node 24.1.0", a store "npm", an
// environment "project <id>" or "central <id>" as Usage has named it.
type DiscardIn struct {
	UsageIn
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// InUse says by whom something is used.
func InUse(name string, u Use) error {
	f := fault.Spec("RUN-06-E1")
	what := map[string]string{"project": "the project", "service": "the service", "schedule": "the schedule", "process": "the running program", "file": "the file"}[u.Kind]
	f.Message = name + " is used by " + what + " “" + u.Name + "”."
	return f.With("kind", u.Kind).With("id", u.ID).With("name", u.Name)
}

// Discard moves something to the trash, where it stays for a week. Stores of
// packages are deleted at once: everything in them can be loaded again.
func (m *Module) Discard(ctx context.Context, in DiscardIn) (t Trashed, err error) {
	now, err := m.Usage(ctx, in.UsageIn)
	if err != nil {
		return t, err
	}
	i := slices.IndexFunc(now.Items, func(x Item) bool { return x.Kind == in.Kind && x.ID == in.ID })
	if i < 0 {
		return t, fault.NotFound()
	}
	x := now.Items[i]
	if len(x.Users) > 0 {
		return t, InUse(x.Name, x.Users[0])
	}
	t = Trashed{Kind: x.Kind, Lang: x.Lang, Version: x.Version, Name: x.Name, Size: x.Size, From: x.Path, At: time.Now().UTC().Format(time.RFC3339), Until: time.Now().UTC().AddDate(0, 0, TrashDays).Format(time.RFC3339)}
	if x.Kind == KindStore {
		t.At, t.Until = "", ""
		return t, os.RemoveAll(x.Path)
	}
	if x.Kind == KindEnvironment {
		// The link in the project is made anew with the environment.
		if to, err := os.Readlink(x.Path); err == nil {
			if filepath.Clean(to) != m.central(strings.TrimPrefix(x.ID, "project ")) {
				return t, fault.New(409, "RUN-ENV-YOURS", "You made this environment yourself.", "Delete it in the files if you no longer need it.")
			}
			if err := os.Remove(x.Path); err != nil {
				return t, err
			}
			if x.Path = filepath.Clean(to); !exists(x.Path) {
				t.At, t.Until = "", "" // there was only the link
				return t, nil
			}
			t.From = x.Path
		}
	}
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	t.ID = hex.EncodeToString(b)
	dir := filepath.Join(m.trash(), t.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return t, err
	}
	l, _ := json.Marshal(t)
	if err := os.WriteFile(filepath.Join(dir, label), l, 0o600); err != nil {
		return t, errors.Join(err, os.RemoveAll(dir))
	}
	if err := move(x.Path, filepath.Join(dir, "content")); err != nil {
		_ = os.RemoveAll(dir)
		if errors.Is(err, unix.EXDEV) {
			return t, fault.New(409, "RUN-OTHER-DISK", "This lies on another disk than the trash of NOVA.", "Delete the environment on the page of the project.")
		}
		return t, err
	}
	return t, nil
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

// move renames a folder that may be protected against writing. Its own right
// to write is needed for a moment, because “..” in it changes.
func move(from, to string) error {
	i, err := os.Lstat(from)
	if err != nil {
		return err
	}
	if !i.IsDir() {
		return fs.ErrInvalid
	}
	if err := os.Chmod(from, i.Mode().Perm()|0o200); err != nil {
		return err
	}
	err = os.Rename(from, to)
	at := to
	if err != nil {
		at = from
	}
	_ = os.Chmod(at, i.Mode().Perm())
	return err
}

type TrashIn struct {
	ID string `json:"id,omitempty"` // empty: everything
	// Old takes only what has been there for a week.
	Old bool `json:"old,omitempty"`
}

// Return brings something back from the trash.
func (m *Module) Return(id string) (Trashed, error) {
	t, ok := m.inTrash(id)
	if !ok {
		return t, fault.NotFound()
	}
	if t.Kind == KindVersion && filepath.Clean(t.From) != filepath.Join(m.Store.Root, t.Lang, t.Version) {
		return t, fault.NotFound()
	}
	// The label lies in a folder of the person; it still names no other place.
	if from := filepath.Clean(t.From); t.Kind == KindEnvironment && (from != t.From || filepath.Base(from) != venv && filepath.Dir(from) != m.envs()) {
		return t, fault.NotFound()
	}
	if exists(t.From) {
		return t, fault.New(409, "RUN-THERE-AGAIN", t.Name+" is there again already.", "Delete this one from the trash.")
	}
	if err := os.MkdirAll(filepath.Dir(t.From), 0o755); err != nil {
		return t, err
	}
	if err := move(filepath.Join(m.trash(), id, "content"), t.From); err != nil {
		return t, err
	}
	return t, os.RemoveAll(filepath.Join(m.trash(), id))
}

// Empty deletes for good and says how much that has freed.
func (m *Module) Empty(ctx context.Context, in TrashIn) (RemoveOut, error) {
	out := RemoveOut{}
	now := time.Now().UTC().Format(time.RFC3339)
	hit := false
	for _, t := range m.trashed() {
		if in.ID != "" && in.ID != t.ID || in.Old && t.Until > now {
			continue
		}
		if err := ctx.Err(); err != nil {
			return out, err
		}
		hit = true
		if err := rt.Delete(filepath.Join(m.trash(), t.ID)); err != nil {
			return out, err
		}
		out.Freed += t.Size
	}
	if in.ID != "" && !hit {
		return out, fault.NotFound()
	}
	return out, nil
}

func (m *Module) registerUsage(r *ops.Registry) {
	ops.Handle(r, "run.usage", func(c *ops.Call, in UsageIn) (UsageOut, error) { return m.Usage(c, in) })
	ops.Handle(r, "run.discard", func(c *ops.Call, in DiscardIn) (Trashed, error) { return m.Discard(c, in) })
	ops.Handle(r, "run.trash-return", func(_ *ops.Call, in TrashIn) (Trashed, error) { return m.Return(in.ID) })
	ops.Handle(r, "run.trash-empty", func(c *ops.Call, in TrashIn) (RemoveOut, error) { return m.Empty(c, in) })
}
