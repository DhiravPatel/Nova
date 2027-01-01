// Package pkg holds the actions for packages of the closed list of the
// Privileged Helper (chapter 3.5 of the specification): refresh the lists,
// preview an installation, install, update or remove named packages, and add
// or remove a package source. Looking belongs to the preview: it changes
// nothing, and apart from the lists of dnf and the files of running programs
// it happens without any rights.
//
// Nothing is ever changed that a preview has not shown: the helper keeps the
// plan, a change names it by its number, and the run compares every name and
// version again before it begins.
package pkg

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/pkg/pkgapi"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/paths"
)

type helper struct {
	d     paths.Dirs
	root  at
	f     func() (family, error)
	scan  func(ctx context.Context, names []string) (*pkgapi.Running, error)
	begin func(ctx context.Context, id string) error
	free  func() int64
	now   func() time.Time
	mu    sync.Mutex // one change at a time
}

// Register adds the operations.
func Register(r *ops.Registry) {
	(&helper{d: paths.FromEnv(), f: func() (family, error) { return detect(real{}) }, scan: askScan, begin: begin, free: free, now: time.Now}).register(r)
}

func (h *helper) register(r *ops.Registry) {
	ops.Handle(r, pkgapi.OpLook, func(c *ops.Call, in pkgapi.LookIn) (pkgapi.Look, error) { return h.look(c, in) })
	ops.Handle(r, pkgapi.OpRefresh, func(c *ops.Call, _ struct{}) (pkgapi.Refreshed, error) {
		f, err := h.f()
		if err != nil {
			return pkgapi.Refreshed{}, err
		}
		return f.refresh(c)
	})
	ops.Handle(r, pkgapi.OpPreview, func(c *ops.Call, in pkgapi.PreviewIn) (pkgapi.Plan, error) {
		p, err := h.preview(c, in)
		if err != nil {
			return pkgapi.Plan{}, err
		}
		return *p, nil
	})
	ops.Handle(r, pkgapi.OpApply, func(c *ops.Call, in pkgapi.ApplyIn) (pkgapi.Run, error) { return h.apply(c, c.Claims.Person, in) })
	ops.Handle(r, pkgapi.OpSourceAdd, func(c *ops.Call, in pkgapi.SourceIn) (pkgapi.SourceOut, error) { return h.addSource(c, in) })
	ops.Handle(r, pkgapi.OpSourceRemove, func(c *ops.Call, in pkgapi.SourceRef) (pkgapi.SourceOut, error) { return h.turnSource(c, in.ID, false) })
	registerEngine(h, r)
}

func free() int64 {
	least := int64(-1)
	for _, p := range []string{"/usr", "/var"} {
		var st syscall.Statfs_t
		if syscall.Statfs(p, &st) == nil {
			if n := int64(st.Bavail) * int64(st.Bsize); least < 0 || n < least { //nolint:gosec // sizes of disks fit
				least = n
			}
		}
	}
	return least
}

func (h *helper) look(ctx context.Context, in pkgapi.LookIn) (pkgapi.Look, error) {
	var out pkgapi.Look
	if err := names(in.Names); err != nil {
		return out, err
	}
	if len(in.Words) > 8 {
		return out, fault.Invalid("words", "Search for at most eight words.")
	}
	for _, w := range in.Words {
		if w == "" || len(w) > 60 || strings.HasPrefix(w, "-") || strings.ContainsFunc(w, func(r rune) bool { return !unicode.IsPrint(r) || unicode.IsSpace(r) || strings.ContainsRune("*?[]", r) }) {
			return out, fault.Invalid("words", "Search with letters and numbers.")
		}
	}
	if in.What == pkgapi.LookRunning {
		r, err := h.scan(ctx, in.Names)
		out.Running = r
		return out, err
	}
	f, err := h.f()
	if err != nil {
		return out, err
	}
	switch in.What {
	case pkgapi.LookState:
		if out.State, err = f.state(ctx); err == nil {
			h.own(out.State)
		}
	case pkgapi.LookInstalled:
		out.Installed, err = f.installed(ctx)
	case pkgapi.LookUpdates:
		out.Updates, err = f.updates(ctx)
	case pkgapi.LookSearch:
		out.Found, err = f.search(ctx, in.Words, in.Names)
	case pkgapi.LookSources:
		out.Sources, err = f.sources(ctx)
	case pkgapi.LookChanges:
		if len(in.Names) != 1 {
			return out, fault.Invalid("names", "Name one package.")
		}
		out.Changes, err = f.changes(ctx, in.Names[0])
	default:
		return out, fault.Invalid("what", "This cannot be looked at.")
	}
	return out, err
}

// own adds what the record of the last run says.
func (h *helper) own(st *pkgapi.State) {
	r, err := pkgapi.Load(h.d)
	if err != nil || r == nil {
		return
	}
	if r.Result == "" && pkgapi.Live(h.d) {
		st.Busy, st.Half = "nova", []string{}
	} else if r.Dead(h.d) {
		st.Cut = true
	}
}

func names(l []string) error {
	if len(l) > pkgapi.MostNames {
		return fault.Invalid("names", "These are too many packages at once.")
	}
	for _, n := range l {
		if !pkgapi.ValidName(n) {
			return fault.Invalid("names", "This is not the name of a package.")
		}
	}
	return nil
}

func (h *helper) preview(ctx context.Context, in pkgapi.PreviewIn) (*pkgapi.Plan, error) {
	if !slices.Contains([]string{pkgapi.Install, pkgapi.Updates, pkgapi.Remove, pkgapi.Back}, in.Do) {
		return nil, fault.Invalid("do", "Choose install, update, remove or back.")
	}
	if len(in.Packages) == 0 {
		return nil, fault.Invalid("packages", "Choose at least one package.")
	}
	if in.Do != pkgapi.Remove && (in.Purge || in.Unused) || in.Do != pkgapi.Install && in.Recommended {
		return nil, fault.Invalid("do", "This choice does not belong to this step.")
	}
	l := []string{}
	for _, x := range in.Packages {
		l = append(l, x.Name)
		if x.Version != "" && !pkgapi.ValidVersion(x.Version) {
			return nil, fault.Invalid("packages", "This is not a version of a package.")
		}
		if x.Version == "" && in.Do == pkgapi.Back {
			return nil, fault.Invalid("packages", "Name the version to go back to.")
		}
		if x.Name == pkgapi.Own {
			return nil, fault.New(409, "PKG-NOVA", "This is NOVA itself.", "Use the page for updates of NOVA, or “nova remove” on the server.")
		}
	}
	if err := names(l); err != nil {
		return nil, err
	}
	f, err := h.f()
	if err != nil {
		return nil, err
	}
	have, err := f.present(ctx)
	if err != nil {
		return nil, err
	}
	for _, x := range in.Packages {
		if in.Do != pkgapi.Install && have[x.Name] == "" {
			return nil, fault.New(404, "PKG-NOT-HERE", "“"+x.Name+"” is not installed on this server.", "Look at the list again.")
		}
	}
	if in.Do == pkgapi.Remove {
		for _, x := range in.Packages {
			if pkgapi.Vital(x.Name) {
				return nil, essential(x.Name)
			}
		}
		if in.Purge && f.name() != pkgapi.Apt {
			return nil, fault.Invalid("purge", "This system always keeps settings that were changed.")
		}
	}
	p, err := f.plan(ctx, in)
	if x := fault.From(err); err != nil && in.Do == pkgapi.Remove && x.Code == "PKG-CANNOT" {
		// apt refuses by itself when something vital would go along, but only
		// says that it finds no solution.
		if marks, err := vitalMarks(ctx, f); err == nil {
			for _, m := range needsIt.FindAllStringSubmatch(x.Detail, -1) {
				if n := native(m[1], ""); marks[n] || pkgapi.Vital(n) {
					return nil, essential(n)
				}
			}
		}
	}
	if err != nil {
		return nil, err
	}
	if err := h.complete(ctx, f, p, in); err != nil {
		return nil, err
	}
	id := make([]byte, 12)
	if _, err := rand.Read(id); err != nil {
		return nil, err
	}
	p.ID, p.Made, p.Free = hex.EncodeToString(id), h.now().UTC(), h.free()
	return p, h.keep(p)
}

var needsIt = regexp.MustCompile(`(?m)^\s*(\S+) : (?:Pre)?Depends:`)

func essential(name string) error {
	return fault.Spec("PKG-02-E2").With("package", name).WithDetail(name)
}

// complete adds what packages mean for this server, and refuses what would
// harm it.
func (h *helper) complete(ctx context.Context, f family, p *pkgapi.Plan, in pkgapi.PreviewIn) error {
	wanted := map[string]bool{}
	for _, x := range in.Packages {
		wanted[x.Name] = true
	}
	for _, l := range []*[]pkgapi.Part{&p.Install, &p.Update, &p.Remove, &p.Idle} {
		if *l == nil {
			*l = []pkgapi.Part{}
		}
		for i := range *l {
			x := &(*l)[i]
			x.Asked, x.Kernel = wanted[x.Name], pkgapi.Kernel(x.Name)
			if x.Name == pkgapi.Own {
				return fault.New(409, "PKG-NOVA", "This would change NOVA itself.", "Use the page for updates of NOVA.")
			}
		}
		slices.SortStableFunc(*l, func(a, b pkgapi.Part) int {
			if a.Asked != b.Asked {
				return map[bool]int{true: -1, false: 1}[a.Asked]
			}
			return strings.Compare(a.Name, b.Name)
		})
	}
	if len(p.Install)+len(p.Update)+len(p.Remove) == 0 {
		return fault.New(409, "PKG-NOTHING", "There is nothing to do: everything is as wished already.", "Look at the list again.")
	}
	p.Services, p.Users, p.Parents, p.Left = []pkgapi.Brings{}, []pkgapi.User{}, []pkgapi.Parent{}, []pkgapi.Folder{}
	gone := []string{}
	marks := map[string]bool{}
	if len(p.Remove) > 0 {
		l, err := vitalMarks(ctx, f)
		if err != nil {
			return err
		}
		marks = l
	}
	for _, x := range p.Remove {
		gone = append(gone, x.Name)
		// There is no way around this, also not by way of an installation.
		if marks[x.Name] || pkgapi.Vital(x.Name) {
			return essential(x.Name)
		}
		if v, ok := pkgapi.Image(x.Name); ok && v == strings.TrimSpace(h.root.read("/proc/sys/kernel/osrelease")) {
			return essential(x.Name)
		}
	}
	files, err := f.files(ctx, gone)
	if err != nil {
		return err
	}
	for n, l := range files {
		for _, file := range l {
			if strings.HasSuffix(file, ".service") && strings.Contains(file, "/systemd/system/") {
				// The own list names the packages for the network; here it is
				// about a package with an unknown name.
				u := path.Base(file)
				if c := units.Vital(&units.Unit{Name: u, Names: []string{u}}, nil, ""); (c == units.Core && !strings.HasPrefix(u, "systemd-") || c == units.SSH || c == units.Nova) && !strings.Contains(u, "@.") {
					return essential(n)
				}
			}
		}
	}
	for _, x := range p.Install {
		if b, ok := pkgapi.BringsOf(x.Name); ok {
			p.Services = append(p.Services, b)
		}
		if k := keptAt(h.d, x.Name); k != "" && p.Kept < k {
			p.Kept = k
		}
	}
	for _, x := range p.Remove {
		for _, dir := range pkgapi.DataOf(x.Name) {
			if slices.ContainsFunc(p.Left, func(y pkgapi.Folder) bool { return y.Path == dir }) {
				continue
			}
			if s, ok := h.root.measure(dir); ok {
				p.Left = append(p.Left, s)
			}
			if p.Purge {
				return fault.New(409, "PKG-KEEPS-DATA", "The settings of “"+x.Name+"” stay, because removing them would remove its data as well.", "Remove only the package. Look at "+dir+" yourself afterwards.").With("package", x.Name).With("folder", dir)
			}
		}
	}
	if p.Do == pkgapi.Remove {
		for _, x := range in.Packages {
			for _, n := range f.parents(ctx, x.Name) {
				if have := slices.ContainsFunc(p.Parents, func(y pkgapi.Parent) bool { return y.Name == n && y.Of == x.Name }); !have && len(p.Parents) < 50 {
					p.Parents = append(p.Parents, pkgapi.Parent{Name: n, Of: x.Name})
				}
			}
		}
	}
	touched := gone
	for _, x := range p.Update {
		touched = append(touched, x.Name)
	}
	if len(touched) == 0 {
		return nil
	}
	r, err := h.scan(ctx, touched)
	if err != nil {
		return err
	}
	for _, n := range touched {
		for _, u := range r.Users[n] {
			if !slices.Contains(p.Users, u) {
				p.Users = append(p.Users, u)
			}
		}
	}
	return nil
}

// vitalMarks are the distribution's own marks.
func vitalMarks(ctx context.Context, f family) (map[string]bool, error) {
	out := map[string]bool{}
	a, ok := f.(*apt)
	if !ok {
		return out, nil // dnf refuses its protected packages by itself
	}
	l, err := a.dpkg(ctx)
	for _, x := range l {
		if x.Vital {
			out[x.Name] = true
		}
	}
	return out, err
}

// measure adds up a folder, for at most three seconds.
func (r at) measure(dir string) (pkgapi.Folder, bool) {
	out := pkgapi.Folder{Path: dir}
	st, err := os.Lstat(r.path(dir))
	if err != nil || !st.IsDir() {
		return out, false
	}
	out.Changed = st.ModTime().UTC()
	end := time.Now().Add(3 * time.Second)
	_ = filepath.WalkDir(r.path(dir), func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil //nolint:nilerr // what cannot be read is not counted
		}
		if time.Now().After(end) {
			return fs.SkipAll
		}
		if i, err := d.Info(); err == nil && d.Type().IsRegular() {
			out.Size += i.Size()
			if i.ModTime().After(out.Changed) {
				out.Changed = i.ModTime().UTC()
			}
		}
		return nil
	})
	return out, true
}

const planLife = time.Hour

func (h *helper) plans() string { return filepath.Join(pkgapi.Dir(h.d), "plans") }

// folder makes the place for the records. Core reads the one of the run.
func (h *helper) folder() error {
	if err := os.MkdirAll(h.plans(), 0o755); err != nil {
		return err
	}
	return errors.Join(os.Chmod(pkgapi.Dir(h.d), 0o755), os.Chmod(h.plans(), 0o700)) //nolint:gosec // nothing secret is in it
}

func (h *helper) keep(p *pkgapi.Plan) error {
	if err := h.folder(); err != nil {
		return err
	}
	old, _ := filepath.Glob(filepath.Join(h.plans(), "*.json"))
	for _, f := range old {
		if st, err := os.Stat(f); err == nil && h.now().Sub(st.ModTime()) > planLife {
			_ = os.Remove(f)
		}
	}
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return pkgapi.Write(filepath.Join(h.plans(), p.ID+".json"), b, 0o600)
}

var planID = regexp.MustCompile(`^[0-9a-f]{24}$`)

func (h *helper) load(id string) (*pkgapi.Plan, error) {
	old := fault.New(409, "PKG-PLAN-OLD", "This preview is too old.", "Look at it again and confirm it then.")
	if !planID.MatchString(id) {
		return nil, fault.Invalid("plan", "This is not a preview.")
	}
	b, err := os.ReadFile(filepath.Join(h.plans(), id+".json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, old
	}
	if err != nil {
		return nil, err
	}
	p := &pkgapi.Plan{}
	if err := json.Unmarshal(b, p); err != nil {
		return nil, err
	}
	if h.now().Sub(p.Made) > planLife {
		return nil, old
	}
	return p, nil
}

func busy() error {
	return fault.New(409, "PKG-BUSY", "Packages are being changed right now.", "Wait until this is finished. It goes on by itself.")
}

// Room is PKG-04-E3 with the numbers of this server.
func room(need, free int64) error {
	f := fault.Spec("PKG-04-E3").With("need", need).With("free", free)
	f.Message = "The update needs " + mb(need) + ", and " + mb(free) + " are free."
	return f
}

func mb(n int64) string {
	b, _ := json.Marshal((n + 999_999) / 1_000_000)
	return string(b) + " MB"
}

func (h *helper) apply(ctx context.Context, person string, in pkgapi.ApplyIn) (pkgapi.Run, error) {
	var none pkgapi.Run
	h.mu.Lock()
	defer h.mu.Unlock()
	last, err := pkgapi.Load(h.d)
	if err != nil {
		last = nil // a damaged record must not close the way
	}
	if pkgapi.Live(h.d) || last != nil && last.Result == "" && !last.Dead(h.d) {
		return none, busy()
	}
	f, err := h.f()
	if err != nil {
		return none, err
	}
	p := &pkgapi.Plan{Do: pkgapi.Finish, Install: []pkgapi.Part{}, Update: []pkgapi.Part{}, Remove: []pkgapi.Part{}}
	if in.Do != pkgapi.Finish {
		if p, err = h.load(in.Plan); err != nil {
			return none, err
		}
		if p.Do != in.Do {
			return none, fault.Invalid("do", "The preview was for something else.")
		}
		if p.Do != pkgapi.Remove && len(p.Remove) > 0 && !in.Removes {
			e := fault.Spec("PKG-01-E1").With("removes", p.Name())
			e.Message = strings.Replace(e.Message, "mail-server", p.Name(), 1)
			return none, e
		}
		if in.New && f.name() != pkgapi.Apt {
			return none, fault.Invalid("new", "This system decides by itself which settings files it replaces.")
		}
		st, err := f.state(ctx)
		if err != nil {
			return none, err
		}
		if len(st.Half) > 0 || last.Dead(h.d) {
			return none, fault.Spec("PKG-04-E2")
		}
		if n := h.free(); n >= 0 && p.Do != pkgapi.Remove && p.Need() > n {
			return none, room(p.Need(), n)
		}
	} else if in.Plan != "" {
		return none, fault.Invalid("plan", "Finishing takes no preview.")
	} else if last.Dead(h.d) {
		*p = last.Plan // so that dnf knows what was wanted, and the marks are set
	}
	if err := h.folder(); err != nil {
		return none, err
	}
	id := make([]byte, 12)
	if _, err := rand.Read(id); err != nil {
		return none, err
	}
	now := h.now().UTC()
	r := pkgapi.Run{ID: hex.EncodeToString(id), Do: in.Do, Plan: *p, Wish: in, Person: person, Phase: pkgapi.Waiting, Started: now, Changed: now, Parts: []pkgapi.Part{},
		Before: pkgapi.Before{Services: []string{}, Ports: []int{}}, Broken: []string{}, Quiet: []int{}, Brought: []pkgapi.NewService{}, Opened: []int{}, Settings: []pkgapi.Setting{}, Log: []string{}}
	if err := pkgapi.Save(h.d, &r); err != nil {
		return none, err
	}
	if err := h.begin(ctx, r.ID); err != nil {
		r.Result, r.Phase, r.Ended, r.Detail = pkgapi.Nothing, pkgapi.Over, now, err.Error()
		return none, errors.Join(err, pkgapi.Save(h.d, &r))
	}
	if in.Plan != "" {
		_ = os.Remove(filepath.Join(h.plans(), in.Plan+".json")) // for one time
	}
	return r, nil
}

// ---- sources

var (
	suiteRule = regexp.MustCompile(`^(\./|[A-Za-z0-9][A-Za-z0-9._/-]{0,60})$`)
	partRule  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,60}$`)
	pathRule  = regexp.MustCompile(`^[A-Za-z0-9/._~+%=@:-]*$`)
	repoRule  = regexp.MustCompile(`^(?:[A-Za-z0-9/._~+%=@:-]|\$releasever|\$basearch)*$`)
	hostRule  = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$`)
	printRule = regexp.MustCompile(`^[0-9A-F]{40}$`)
)

func (h *helper) checkSource(f family, in *pkgapi.SourceIn) error {
	in.Name = strings.TrimSpace(in.Name)
	if n := []rune(in.Name); len(n) < 1 || len(n) > 60 || strings.ContainsFunc(in.Name, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return fault.Invalid("name", "Enter the name of the publisher with 1 to 60 characters.")
	}
	bad := fault.Invalid("address", "Enter an address that begins with https://, without an account or a password in it.")
	// The variables of dnf are no part of an address for the check.
	u, err := url.Parse(strings.NewReplacer("$releasever", "9", "$basearch", "x").Replace(in.Address))
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" || len(in.Address) > 300 || strings.Contains(u.Path, "..") {
		return bad
	}
	rule := pathRule
	if f.name() == pkgapi.Dnf {
		rule = repoRule
	}
	rest := in.Address[strings.Index(in.Address, "://")+3:]
	if _, p, _ := strings.Cut(rest, "/"); !rule.MatchString(p) || !hostRule.MatchString(u.Hostname()) && !isIP(u.Hostname()) {
		return bad
	}
	// The key protects the content, encryption the rest. A mirror in an own
	// network may do without.
	if u.Scheme != "https" && (u.Scheme != "http" || !private(u.Hostname())) {
		return bad
	}
	in.Address = strings.TrimRight(in.Address, "/")
	if f.name() == pkgapi.Apt {
		if len(in.Suites) == 0 || len(in.Suites) > 10 || slices.ContainsFunc(in.Suites, func(s string) bool { return !suiteRule.MatchString(s) || strings.Contains(s, "..") }) {
			return fault.Invalid("suites", "Enter the version of the system that the publisher names, such as noble or stable.")
		}
		flat := strings.HasSuffix(in.Suites[0], "/")
		if len(in.Parts) > 10 || flat == (len(in.Parts) > 0) || slices.ContainsFunc(in.Parts, func(s string) bool { return !partRule.MatchString(s) }) {
			return fault.Invalid("parts", "Enter the parts that the publisher names, such as main. They are left out only if the version ends in a slash.")
		}
		if _, code, _, _ := h.root.osName(); otherSystem(in.Suites, code) {
			return fault.Spec("PKG-08-E2")
		}
	} else if len(in.Suites)+len(in.Parts) > 0 {
		return fault.Invalid("suites", "This system does not use versions and parts.")
	}
	if len(in.Only) > 100 {
		return fault.Invalid("only", "Name at most 100 packages.")
	}
	if names(in.Only) != nil || in.Everything && len(in.Only) > 0 {
		return fault.Invalid("only", "Name packages with their exact names.")
	}
	return nil
}

func isIP(s string) bool { _, err := netip.ParseAddr(s); return err == nil }

func private(host string) bool {
	a, err := netip.ParseAddr(host)
	if err != nil {
		return host == "localhost"
	}
	return a.IsPrivate() || a.IsLoopback()
}

var notSlug = regexp.MustCompile(`[^a-z0-9]+`)

func (h *helper) addSource(ctx context.Context, in pkgapi.SourceIn) (pkgapi.SourceOut, error) {
	var out pkgapi.SourceOut
	if in.Back != "" {
		b, _ := json.Marshal(in)
		if only, _ := json.Marshal(pkgapi.SourceIn{Back: in.Back}); string(b) != string(only) {
			return out, fault.Invalid("back", "A source is put back as it was.")
		}
		return h.turnSource(ctx, in.Back, true)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	f, err := h.f()
	if err != nil {
		return out, err
	}
	if err := h.checkSource(f, &in); err != nil {
		return out, err
	}
	files := f.sourceFiles()
	l, err := files.list()
	if err != nil {
		return out, err
	}
	if len(l) >= pkgapi.MostSources {
		return out, fault.New(409, "PKG-MANY-SOURCES", "This server has 100 sources already.", "Remove one that is not used.")
	}
	ring := ""
	instead := []place{}
	for _, id := range in.Instead {
		i := slices.IndexFunc(l, func(p place) bool { return p.ID == id && p.On })
		if i < 0 {
			return out, fault.Invalid("instead", "Choose sources that are in use.")
		}
		p := l[i]
		if p.ring == "" || ring != "" && p.ring != ring || strings.ContainsAny(p.ring, "\n") || p.Nova {
			return out, fault.New(409, "PKG-MIRROR-KEY", "A mirror can only stand in for sources that name the same key.", "Redirect them one after another.")
		}
		ring = p.ring
		instead = append(instead, p)
	}
	var key []byte
	if ring == "" {
		if key, err = h.checkKey(f, in); err != nil {
			return out, err
		}
	} else if in.Key != "" {
		return out, fault.Invalid("key", "A mirror uses the key of the sources that it replaces.")
	}
	for _, p := range l {
		if p.On && slices.Contains(p.all, in.Address) && (f.name() == pkgapi.Dnf || slices.ContainsFunc(p.Suites, func(s string) bool { return slices.Contains(in.Suites, s) })) {
			return out, fault.New(409, "PKG-SOURCE-THERE", "This source is there already, as “"+p.Name+"” in "+p.File+".", "Look at the list of sources.")
		}
	}
	slug := "nova-" + strings.Trim(notSlug.ReplaceAllString(strings.ToLower(in.Name), "-"), "-")
	if len(slug) > 40 || slug == "nova-" {
		slug = slug[:min(len(slug), 40)]
	}
	slug = strings.TrimRight(slug, "-") + "-" + idOf(in.Address, strings.Join(in.Suites, " "), strings.Join(in.Parts, " "))[:6]
	made := files.fresh(in, slug, key, ring)
	back := func() {
		for p := range made {
			_ = os.Remove(h.root.path(p))
		}
	}
	for p, b := range made {
		if _, err := os.Lstat(h.root.path(p)); err == nil {
			return out, fault.New(409, "PKG-SOURCE-THERE", "This source was added before.", "Look for it among the removed ones and put it back.")
		}
		if err := os.MkdirAll(filepath.Dir(h.root.path(p)), 0o755); err != nil {
			return out, err
		}
		_ = b
	}
	for p, b := range made {
		if err := pkgapi.Write(h.root.path(p), b, 0o644); err != nil {
			back()
			return out, err
		}
	}
	if s, err := files.test(ctx, slug); err != nil {
		back()
		return out, h.refused(in.Name, said(s, err))
	}
	for i, p := range instead {
		if err := h.write(p.File, files.turn(p, false)); err != nil {
			back()
			for _, q := range instead[:i] {
				_ = h.write(q.File, q.text)
			}
			return out, err
		}
		// Several may stand in one file, so their lines are read again.
		if now, err := files.list(); err == nil {
			for j := range instead {
				if k := slices.IndexFunc(now, func(q place) bool { return q.ID == instead[j].ID }); k >= 0 && j > i {
					instead[j] = now[k]
				}
			}
		}
	}
	l, err = f.sources0()
	if err != nil {
		return out, err
	}
	for _, p := range l {
		if strings.Contains(p.File, "/"+slug+".") {
			out.Source = p.Source
		}
	}
	return out, nil
}

func (h *helper) write(file, text string) error {
	mode := fs.FileMode(0o644)
	if st, err := os.Stat(h.root.path(file)); err == nil {
		mode = st.Mode().Perm()
	}
	return pkgapi.Write(h.root.path(file), []byte(text), mode)
}

func (h *helper) checkKey(f family, in pkgapi.SourceIn) ([]byte, error) {
	if !strings.Contains(in.Key, "-----BEGIN PGP PUBLIC KEY BLOCK-----") {
		return nil, fault.Invalid("key", "Paste the public key of the publisher, with its first and last line.")
	}
	l, err := pkgapi.ReadKeys([]byte(in.Key), h.now())
	if err != nil {
		return nil, err
	}
	if p := strings.ToUpper(strings.ReplaceAll(in.Print, " ", "")); !printRule.MatchString(p) || !slices.ContainsFunc(l, func(k pkgapi.Key) bool { return k.Print == p }) {
		return nil, fault.New(422, "PKG-KEY-OTHER", "The fingerprint does not belong to this key.", "Compare it with the one that the publisher shows on its own page. If they differ, do not add the source.").With("field", "print")
	}
	if !slices.ContainsFunc(l, func(k pkgapi.Key) bool { return !k.Expired && !k.Revoked }) {
		return nil, h.expired(in.Name)
	}
	if f.name() == pkgapi.Apt {
		return pkgapi.Dearmor([]byte(in.Key))
	}
	return []byte(strings.TrimSpace(in.Key) + "\n"), nil
}

func (h *helper) expired(name string) error {
	e := fault.Spec("PKG-08-E1")
	e.Message = strings.Replace(e.Message, "database vendor", name, 1)
	return e
}

// refused explains why a new source did not pass its test.
func (h *helper) refused(name, out string) error {
	switch why(out) {
	case "key-expired":
		return h.expired(name).(*fault.Fault).WithDetail(complaint(out)) //nolint:errorlint,forcetypeassert // made above
	case "key-missing":
		return fault.New(409, "PKG-KEY-OTHER", "The source is not signed with this key, so it was not added.", "Ask the publisher for the key of exactly this source.").WithDetail(complaint(out))
	case "other-system":
		return fault.Spec("PKG-08-E2").WithDetail(complaint(out))
	}
	return fault.New(502, "PKG-NO-ANSWER", "The source does not answer, so it was not added.", "Check the address, and the connection of the server.").WithDetail(complaint(out))
}

// turnSource switches a source off in its file, or on again.
func (h *helper) turnSource(ctx context.Context, id string, on bool) (pkgapi.SourceOut, error) {
	var out pkgapi.SourceOut
	h.mu.Lock()
	defer h.mu.Unlock()
	f, err := h.f()
	if err != nil {
		return out, err
	}
	l, err := f.sources0()
	if err != nil {
		return out, err
	}
	i := slices.IndexFunc(l, func(p place) bool { return p.ID == id })
	if i < 0 {
		return out, fault.New(404, "PKG-NO-SOURCE", "This source does not exist any more.", "Look at the list again.")
	}
	p := l[i]
	if p.On == on {
		out.Source = p.Source
		return out, nil
	}
	if !on {
		if p.Nova {
			return out, fault.New(409, "PKG-NOVA", "NOVA itself comes from this source.", "Remove NOVA instead, if you do not need it any more.")
		}
		if p.Own && !slices.ContainsFunc(l, func(q place) bool { return q.ID != id && q.Added && q.On && q.ring == p.ring && p.ring != "" }) {
			return out, fault.New(409, "PKG-SYSTEM-SOURCE", "The updates of the system itself come from this source.", "It can only be replaced by a mirror, not removed.")
		}
	}
	if err := h.write(p.File, f.sourceFiles().turn(p, on)); err != nil {
		return out, err
	}
	p.On = on
	out.Source = p.Source
	return out, ctx.Err()
}
