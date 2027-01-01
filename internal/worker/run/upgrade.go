package run

import (
	"context"
	"errors"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/run/rt"
	"github.com/nova-desktop/nova/internal/worker/run/weak"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// WeakOut is the comparison of a project with the known weaknesses. Locks
// name the files without their packages.
type WeakOut struct {
	Locks  []weak.Lock `json:"locks"`
	Total  int         `json:"total"`
	Result weak.Result `json:"result"`
}

type WeakMsg struct {
	Step *Step    `json:"step,omitempty"`
	Out  *WeakOut `json:"out,omitempty"`
}

// Weak reads the lock files and compares them. Nothing of the project is run.
func (m *Module) Weak(ctx context.Context, d *safefs.Dir, step func(Step)) (out WeakOut, err error) {
	step(Step{Step: "reading"})
	var home *safefs.Dir
	if h, err := os.UserHomeDir(); err == nil {
		if home, err = safefs.Open(safefs.Name(h)); err == nil {
			defer home.Close()
		}
	}
	out.Locks = weak.Read(d, home)
	var all []weak.Package
	for i, l := range out.Locks {
		all = append(all, l.Packages...)
		out.Locks[i].Packages = []weak.Package{}
	}
	out.Total = len(all)
	out.Result = weak.Result{Findings: []weak.Finding{}}
	if len(out.Locks) == 0 {
		return out, fault.New(409, "RUN-NO-LIST", "This project has no lock file, so nobody knows the exact versions.", "Install the dependencies once, then check again.")
	}
	if len(all) == 0 {
		out.Result.At = m.weak().Now().UTC()
		return out, nil
	}
	out.Result, err = m.weak().Compare(ctx, all, func(n string, done, total int) { step(Step{n, int64(done), int64(total)}) })
	if errors.Is(err, weak.ErrNever) {
		return out, fault.New(502, "RUN-NO-WEAKNESS-DATA", "The weakness data could not be loaded, and none are here from before.", "Look at the connection of the server to osv.dev and try again.").WithDetail(err.Error())
	}
	return out, err
}

func (m *Module) weak() *weak.Source {
	m.once.Do(func() {
		if m.Source == nil {
			m.Source = weak.New(m.Cache + "/weaknesses")
		}
	})
	return m.Source
}

// UpgradeIn asks for the files of a project with one package upgraded.
type UpgradeIn struct {
	Project string      `json:"project"`
	Dir     safefs.Name `json:"dir"`
	Manager string      `json:"manager"`
	Runtime string      `json:"runtime"`
	StoreMB int64       `json:"storeMb"`
	Package string      `json:"package"`
	From    string      `json:"from"`
	To      string      `json:"to"`
	Direct  bool        `json:"direct"`
	Through []string    `json:"through"`
}

type UpgradeFile struct {
	Path safefs.Name `json:"path"`
	Text string      `json:"text"`
}

// UpgradeOut holds the new content of the files; the project is unchanged.
type UpgradeOut struct {
	Files   []UpgradeFile `json:"files"`
	Changes []Change      `json:"changes"`
	// Parents are the direct packages that had to move for it.
	Parents []string `json:"parents"`
}

func noUpgrade(in UpgradeIn, why string) error {
	return fault.New(409, "RUN-NO-UPGRADE", "NOVA found no upgrade that replaces “"+in.Package+" "+in.From+"”.", why)
}

// Upgrade works out the smallest change in a copy.
func (m *Module) Upgrade(ctx context.Context, in UpgradeIn) (out UpgradeOut, err error) {
	if !packageRule.MatchString(in.Package) || slices.ContainsFunc(in.Through, func(s string) bool { return !packageRule.MatchString(s) }) || !exact.MatchString(in.To) || !exact.MatchString(in.From) {
		return out, fault.Invalid("package", "This is not the name of a package.")
	}
	d, err := safefs.Open(in.Dir)
	if err != nil {
		return out, safefs.Fault(err, in.Dir)
	}
	defer d.Close()
	out.Parents = []string{}
	switch in.Manager {
	case "npm":
	case "pip":
		return upgradePip(d, in)
	default:
		return out, fault.New(409, "RUN-NO-MANAGER", "NOVA can prepare upgrades for npm and pip only.", "Update the package in a terminal of the project.").With("manager", in.Manager)
	}
	w := DepsIn{Project: in.Project, Dir: in.Dir, Manager: "npm", Runtime: in.Runtime, StoreMB: in.StoreMB, Memory: Limit()}
	type attempt struct {
		what     string
		packages []string
		parents  []string
	}
	tries := []attempt{}
	if in.Direct { // exactly the smallest version that is enough
		tries = append(tries, attempt{"install", []string{in.Package + "@" + in.To}, nil})
	}
	tries = append(tries, attempt{"update", []string{in.Package}, nil})
	if len(in.Through) > 0 {
		a := attempt{what: "install", parents: in.Through}
		for _, t := range in.Through {
			a.packages = append(a.packages, t+"@latest")
		}
		tries = append(tries, a)
	}
	for _, a := range tries {
		p, e := m.plan(ctx, w, a.what, a.packages)
		if e != nil {
			if f := fault.From(e); f.Code == "RUN-03-E3" || f.Code == "RUN-FAILED" {
				err = e // this way does not exist; the next one may
				continue
			}
			return out, e
		}
		n, e := safefs.Open(safefs.Name(m.planDir(in.Project)))
		if e != nil {
			return out, e
		}
		l, lock, e := readLock(n)
		if e != nil {
			n.Close()
			return out, e
		}
		left := false
		for path, x := range l.Packages {
			left = left || packageName(path, x.Name) == in.Package && weak.Compare(weak.NPM, x.Version, in.To) < 0 && x.Version == in.From
		}
		if left {
			n.Close()
			continue
		}
		for _, f := range []string{"package.json", lock} {
			b, e := rt.ReadFile(n, safefs.Name(f), listMax)
			if e != nil {
				n.Close()
				return out, e
			}
			if old, e := rt.ReadFile(d, safefs.Name(f), listMax); e != nil || string(old) != string(b) {
				out.Files = append(out.Files, UpgradeFile{safefs.Name(f), string(b)})
			}
		}
		n.Close()
		out.Changes = p.Changes
		if a.parents != nil {
			out.Parents = a.parents
		}
		return out, nil
	}
	if err != nil {
		return out, err
	}
	return out, noUpgrade(in, "The packages that need it do not allow the corrected version yet. Look for a newer version of them, or reduce the risk until then.")
}

var exact = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.!+_-]{0,63}$`)

// upgradePip changes the one line that names the package.
func upgradePip(d *safefs.Dir, in UpgradeIn) (out UpgradeOut, err error) {
	b, err := rt.ReadFile(d, "requirements.txt", 4<<20)
	if err != nil {
		return out, safefs.Fault(err, "requirements.txt")
	}
	name := regexp.MustCompile(`[-_.]+`)
	same := func(a string) bool {
		return strings.EqualFold(name.ReplaceAllString(a, "-"), name.ReplaceAllString(in.Package, "-"))
	}
	line := regexp.MustCompile(`^(\s*)([A-Za-z0-9][A-Za-z0-9._-]*)(\s*(?:\[[^\]]*\])?\s*===?\s*)([0-9A-Za-z.!+_-]+)(.*)$`)
	hit := false
	var s strings.Builder
	for l := range strings.Lines(string(b)) {
		end := l[len(strings.TrimRight(l, "\r\n")):]
		x := line.FindStringSubmatch(strings.TrimRight(l, "\r\n"))
		if x == nil || !same(x[2]) || x[4] != in.From {
			s.WriteString(l)
			continue
		}
		if strings.Contains(x[5], "--hash") || strings.HasSuffix(strings.TrimSpace(x[5]), "\\") {
			return out, noUpgrade(in, "This list holds checksums, which only the tool that wrote it can make anew. Run it again with the new version.")
		}
		hit = true
		s.WriteString(x[1] + x[2] + x[3] + in.To + x[5] + end)
	}
	if !hit {
		return out, noUpgrade(in, "The version is not written in requirements.txt itself.")
	}
	return UpgradeOut{Files: []UpgradeFile{{"requirements.txt", s.String()}}, Changes: []Change{{in.Package, in.From, in.To}}, Parents: []string{}}, nil
}

func (m *Module) registerWeak(r *ops.Registry) {
	ops.Stream(r, "run.weak", func(c *ops.Call, in DirIn, s *rpc.Stream) error {
		o, err := inDir(in.Dir, func(d *safefs.Dir) (WeakOut, error) {
			return m.Weak(c, d, func(x Step) { _ = s.Send(WeakMsg{Step: &x}) })
		})
		if err != nil {
			return err
		}
		return s.Send(WeakMsg{Out: &o})
	})
	ops.Handle(r, "run.weak-upgrade", func(c *ops.Call, in UpgradeIn) (UpgradeOut, error) { return m.Upgrade(c, in) })
}
