package pkg

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/helper/pkg/pkgapi"
)

// apt speaks with apt and dpkg of Debian and Ubuntu. Their answers are asked
// for in English and in the forms that scripts rely on.
type apt struct {
	s system
	at
}

const (
	aptGet    = "/usr/bin/apt-get"
	aptCache  = "/usr/bin/apt-cache"
	aptMark   = "/usr/bin/apt-mark"
	aptConfig = "/usr/bin/apt-config"
	dpkgQuery = "/usr/bin/dpkg-query"
)

func (*apt) name() string { return pkgapi.Apt }

type debian struct {
	pkgapi.Installed
	status string
}

// dpkg reads the list of dpkg itself.
func (a *apt) dpkg(ctx context.Context) ([]debian, error) {
	out, err := a.s.ask(ctx, dpkgQuery, "--show", "--showformat=${db:Status-Status}\\t${db:Status-Want}\\t${binary:Package}\\t${Architecture}\\t${Version}\\t${Installed-Size}\\t${Essential}\\t${Protected}\\t${Priority}\\t${binary:Summary}\\n")
	if err != nil {
		return nil, err
	}
	l := []debian{}
	for s := range strings.Lines(out) {
		w := strings.SplitN(strings.TrimSuffix(s, "\n"), "\t", 10)
		if len(w) < 10 || w[0] == "not-installed" || w[0] == "config-files" {
			continue
		}
		kb, _ := strconv.ParseInt(w[5], 10, 64)
		l = append(l, debian{pkgapi.Installed{Name: native(w[2], w[3]), Arch: w[3], Version: w[4], Summary: w[9], Size: kb << 10, Held: w[1] == "hold",
			Vital: w[6] == "yes" || w[7] == "yes" || w[8] == "required" || pkgapi.Vital(w[2])}, w[0]})
	}
	return l, nil
}

// native leaves out the architecture that dpkg adds to libraries, if it is the
// one of this system: apt does not say it either.
func native(name, arch string) string {
	n, a, ok := strings.Cut(name, ":")
	if ok && (a == goArch() || a == "all" || a == arch && a == goArch()) {
		return n
	}
	return name
}

func (a *apt) present(ctx context.Context) (map[string]string, error) {
	l, err := a.dpkg(ctx)
	if err != nil {
		return nil, err
	}
	m := map[string]string{}
	for _, p := range l {
		m[p.Name] = p.Version
	}
	return m, nil
}

func (a *apt) auto(ctx context.Context) (map[string]bool, error) {
	out, err := a.s.ask(ctx, aptMark, "showauto")
	if err != nil {
		return nil, err
	}
	m := map[string]bool{}
	for n := range strings.FieldsSeq(out) {
		m[native(n, "")] = true
	}
	return m, nil
}

func (a *apt) installed(ctx context.Context) ([]pkgapi.Installed, error) {
	l, err := a.dpkg(ctx)
	if err != nil {
		return nil, err
	}
	auto, err := a.auto(ctx)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(l))
	for _, p := range l {
		names = append(names, p.Name)
	}
	pol, err := a.policy(ctx, names)
	if err != nil {
		return nil, err
	}
	src, err := a.sources0()
	if err != nil {
		return nil, err
	}
	out := make([]pkgapi.Installed, 0, len(l))
	for _, p := range l {
		p.Chosen = !auto[p.Name]
		if o := pol[p.Name]; o != nil {
			p.Source = sourceOf(src, o.from(p.Version))
		}
		out = append(out, p.Installed)
	}
	return out, nil
}

// offer is a version of a package and where it can be had.
type offer struct {
	version string
	from    []origin
	phased  string
}
type origin struct{ address, suite, part string }

type policy struct {
	installed, candidate string
	offers               []offer
}

func (p *policy) from(version string) []origin {
	for _, o := range p.offers {
		if o.version == version {
			return o.from
		}
	}
	return nil
}

var (
	policyVersion = regexp.MustCompile(`^ (?:\*\*\*|   ) (\S+) -?\d+(?: \(phased (\d+%)\))?$`)
	policyOrigin  = regexp.MustCompile(`^ +-?\d+ (\S+) (\S+)(?: \S+)? Packages$`)
)

// policy asks which versions exist and from where.
func (a *apt) policy(ctx context.Context, names []string) (map[string]*policy, error) {
	out := map[string]*policy{}
	for part := range slices.Chunk(names, 1000) {
		s, err := a.s.ask(ctx, append([]string{aptCache, "policy", "--"}, part...)...)
		if err != nil {
			return nil, err
		}
		readPolicy(s, out)
	}
	return out, nil
}

func readPolicy(s string, out map[string]*policy) {
	var p *policy
	for l := range strings.Lines(s) {
		l = strings.TrimRight(l, "\n")
		switch {
		case l != "" && l[0] != ' ' && strings.HasSuffix(l, ":"):
			p = &policy{}
			out[native(strings.TrimSuffix(l, ":"), "")] = p
		case p == nil:
		case strings.HasPrefix(l, "  Installed: "):
			p.installed = none(l[13:])
		case strings.HasPrefix(l, "  Candidate: "):
			p.candidate = none(l[13:])
		default:
			if m := policyVersion.FindStringSubmatch(l); m != nil {
				p.offers = append(p.offers, offer{version: m[1], phased: m[2]})
			} else if m := policyOrigin.FindStringSubmatch(l); m != nil && len(p.offers) > 0 {
				suite, comp, _ := strings.Cut(m[2], "/")
				o := &p.offers[len(p.offers)-1]
				if suite == "." { // a flat source: "./"
					suite, comp = "./", ""
				}
				o.from = append(o.from, origin{strings.TrimRight(m[1], "/"), suite, comp})
			}
		}
	}
}

func none(s string) string {
	if s == "(none)" {
		return ""
	}
	return s
}

func secure(o origin) bool {
	return strings.HasSuffix(o.suite, "-security") || strings.HasSuffix(o.suite, "/updates") || strings.Contains(o.address, "security.debian.org") || strings.Contains(o.address, "/debian-security") || strings.Contains(o.address, "esm.ubuntu.com")
}

// kind: an update counts as one for security if any version between the
// present and the new one came from the source for security. So a later
// correction never hides it (PKG-R1).
func (p *policy) kind() string {
	for _, o := range p.offers {
		if newer(o.version, p.installed) > 0 && newer(o.version, p.candidate) <= 0 && slices.ContainsFunc(o.from, secure) {
			return pkgapi.Security
		}
	}
	_, a := epoch(p.installed)
	_, b := epoch(p.candidate)
	a, _ = upstream(a)
	b, _ = upstream(b)
	if a == b {
		return pkgapi.Repair
	}
	return pkgapi.Version
}

func (a *apt) updates(ctx context.Context) ([]pkgapi.Update, error) {
	l, err := a.dpkg(ctx)
	if err != nil {
		return nil, err
	}
	names, held := []string{}, map[string]bool{}
	for _, p := range l {
		names = append(names, p.Name)
		held[p.Name] = p.Held
	}
	pol, err := a.policy(ctx, names)
	if err != nil {
		return nil, err
	}
	names = slices.DeleteFunc(names, func(n string) bool {
		p := pol[n]
		return p == nil || p.installed == "" || p.candidate == "" || newer(p.candidate, p.installed) <= 0 || n == pkgapi.Own
	})
	out := []pkgapi.Update{}
	if len(names) == 0 {
		return out, nil
	}
	sim, err := a.s.ask(ctx, aptGet, "--simulate", "--with-new-pkgs", "upgrade")
	if x := tooSlow(err); x != nil {
		return nil, x
	}
	if err != nil {
		return nil, cannot(said(sim, err))
	}
	_, now, _ := a.read(sim)
	can := map[string]bool{}
	for _, p := range now {
		can[p.Name] = true
	}
	later := section(sim, "deferred due to phasing:")
	src, err := a.sources0()
	if err != nil {
		return nil, err
	}
	facts, err := a.show(ctx, names, nil)
	if err != nil {
		return nil, err
	}
	for _, n := range names {
		p := pol[n]
		f := facts[n]
		u := pkgapi.Update{Name: n, Arch: f.arch, From: p.installed, To: p.candidate, Kind: p.kind(), Size: f.size, Summary: f.summary, Kernel: pkgapi.Kernel(n), Source: sourceOf(src, p.from(p.candidate)), Users: []pkgapi.User{}}
		switch {
		case held[n]:
			u.Waits = "held"
		case can[n]:
		case later[n]:
			u.Waits = "steps"
		default:
			u.Waits = "needs-more"
		}
		out = append(out, u)
	}
	return out, nil
}

// section reads the names below a headline of apt.
func section(s, head string) map[string]bool {
	m := map[string]bool{}
	in := false
	for l := range strings.Lines(s) {
		switch {
		case strings.Contains(l, head):
			in = true
		case in && strings.HasPrefix(l, "  "):
			for n := range strings.FieldsSeq(l) {
				m[native(n, "")] = true
			}
		default:
			in = false
		}
	}
	return m
}

type fact struct {
	arch, summary string
	size, disk    int64
}

// show reads the records of packages, in the given versions or the newest.
func (a *apt) show(ctx context.Context, names []string, versions map[string]string) (map[string]fact, error) {
	out := map[string]fact{}
	for part := range slices.Chunk(names, 500) {
		argv := []string{aptCache, "show"}
		if versions == nil {
			argv = append(argv, "--no-all-versions")
		}
		argv = append(argv, "--")
		for _, n := range part {
			if v := versions[n]; v != "" {
				n += "=" + v
			}
			argv = append(argv, n)
		}
		s, err := a.s.ask(ctx, argv...)
		if err != nil && s == "" {
			return nil, err
		}
		for rec := range strings.SplitSeq(s, "\n\n") {
			var n, v string
			var f fact
			for l := range strings.Lines(rec) {
				k, x, ok := strings.Cut(strings.TrimRight(l, "\n"), ": ")
				if !ok || l[0] == ' ' {
					continue
				}
				switch k {
				case "Package":
					n = x
				case "Version":
					v = x
				case "Architecture":
					f.arch = x
				case "Size":
					f.size, _ = strconv.ParseInt(x, 10, 64)
				case "Installed-Size":
					f.disk, _ = strconv.ParseInt(x, 10, 64)
					f.disk <<= 10
				case "Description", "Description-en":
					f.summary = x
				}
			}
			if n == "" {
				continue
			}
			for _, key := range []string{n, n + ":" + f.arch} {
				if _, there := out[key]; there || !slices.Contains(part, key) || versions[key] != "" && versions[key] != v {
					continue
				}
				out[key] = f
			}
		}
	}
	return out, nil
}

var (
	instLine = regexp.MustCompile(`^Inst (\S+)(?: \[([^\]]*)\])? \((\S+) .*?\[([^\]]+)\]\)`)
	remvLine = regexp.MustCompile(`^(?:Remv|Purg) (\S+)(?: \[([^\]]*)\])?`)
)

func (a *apt) read(s string) (install, update, remove []pkgapi.Part) {
	for l := range strings.Lines(s) {
		if m := instLine.FindStringSubmatch(l); m != nil {
			p := pkgapi.Part{Name: native(m[1], m[4]), Arch: m[4], From: m[2], To: m[3]}
			if p.From == "" {
				install = append(install, p)
			} else {
				update = append(update, p)
			}
		} else if m := remvLine.FindStringSubmatch(l); m != nil {
			p := pkgapi.Part{Name: native(m[1], ""), From: m[2]}
			if !slices.ContainsFunc(remove, func(x pkgapi.Part) bool { return x.Name == p.Name }) { // Purg follows Remv
				remove = append(remove, p)
			}
		}
	}
	return install, update, remove
}

func (a *apt) plan(ctx context.Context, in pkgapi.PreviewIn) (*pkgapi.Plan, error) {
	p := &pkgapi.Plan{Do: in.Do, Recommended: in.Recommended, Purge: in.Purge}
	argv := []string{aptGet, "--simulate", "-o", "APT::Install-Recommends=" + strconv.FormatBool(in.Recommended), "-o", "APT::Get::AutomaticRemove=false"}
	switch in.Do {
	case pkgapi.Install, pkgapi.Updates:
		argv = append(argv, "install")
	case pkgapi.Back:
		argv = append(argv, "--allow-downgrades", "install")
	case pkgapi.Remove:
		argv = append(argv, "remove")
	}
	argv = append(argv, "--")
	names := []string{}
	for _, x := range in.Packages {
		names = append(names, x.Name)
		if x.Version != "" && in.Do != pkgapi.Remove {
			x.Name += "=" + x.Version
		}
		argv = append(argv, x.Name)
	}
	ask := func(argv []string) (i, u, r []pkgapi.Part, err error) {
		s, err := a.sim(ctx, argv)
		if err != nil {
			return nil, nil, nil, err
		}
		i, u, r = a.read(s)
		return i, u, r, nil
	}
	var err error
	if p.Install, p.Update, p.Remove, err = ask(argv); err != nil {
		return nil, err
	}
	if in.Do == pkgapi.Remove {
		if err := a.idle(ctx, p, names, ask); err != nil {
			return nil, err
		}
		if in.Unused {
			for _, x := range p.Idle {
				x.Unused = true
				p.Remove = append(p.Remove, x)
			}
			p.Idle = nil
		}
	}
	versions, all := map[string]string{}, []string{}
	for _, l := range [][]pkgapi.Part{p.Install, p.Update} {
		for _, x := range l {
			versions[x.Name] = x.To
			all = append(all, x.Name)
		}
	}
	facts := map[string]fact{}
	if len(all) > 0 {
		if facts, err = a.show(ctx, all, versions); err != nil {
			return nil, err
		}
	}
	have, err := a.dpkg(ctx)
	if err != nil {
		return nil, err
	}
	old := map[string]pkgapi.Installed{}
	for _, x := range have {
		old[x.Name] = x.Installed
	}
	var pol map[string]*policy
	if len(all) > 0 {
		if pol, err = a.policy(ctx, all); err != nil {
			return nil, err
		}
	}
	src, err := a.sources0()
	if err != nil {
		return nil, err
	}
	for _, l := range [][]pkgapi.Part{p.Install, p.Update} {
		for i := range l {
			x := &l[i]
			f := facts[x.Name]
			x.Size, x.Disk, x.Summary = f.size, f.disk, f.summary
			p.Download += f.size
			p.Disk += f.disk - old[x.Name].Size
			if o := pol[x.Name]; o != nil {
				x.Source = sourceOf(src, o.from(x.To))
				x.Returns = x.From != "" && len(o.from(x.From)) > 0
			}
		}
	}
	for _, l := range [][]pkgapi.Part{p.Remove, p.Idle} {
		for i := range l {
			o := old[l[i].Name]
			l[i].Disk, l[i].Summary, l[i].Arch = o.Size, o.Summary, o.Arch
		}
	}
	for _, x := range p.Remove {
		p.Disk -= x.Disk
	}
	return p, nil
}

func (a *apt) sim(ctx context.Context, argv []string) (string, error) {
	s, err := a.s.ask(ctx, argv...)
	if x := tooSlow(err); x != nil {
		return "", x
	}
	if err != nil {
		return "", cannot(said(s, err))
	}
	return s, nil
}

// idle finds what came along with the packages and is needed by nothing else
// afterwards. What was unused before is not counted.
func (a *apt) idle(ctx context.Context, p *pkgapi.Plan, names []string, ask func([]string) (i, u, r []pkgapi.Part, err error)) error {
	_, _, before, err := ask([]string{aptGet, "--simulate", "autoremove"})
	if err != nil {
		return err
	}
	_, _, all, err := ask(append([]string{aptGet, "--simulate", "--auto-remove", "remove", "--"}, names...))
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for _, x := range append(before, p.Remove...) {
		known[x.Name] = true
	}
	for _, x := range all {
		if !known[x.Name] {
			p.Idle = append(p.Idle, x)
		}
	}
	return nil
}

// parents names the installed packages that need one.
func (a *apt) parents(ctx context.Context, name string) []string {
	s, err := a.s.ask(ctx, aptCache, "rdepends", "--installed", "--no-suggests", "--no-conflicts", "--no-breaks", "--no-replaces", "--no-enhances", "--", name)
	if err != nil {
		return nil
	}
	l := []string{}
	for x := range strings.Lines(s) {
		if !strings.HasPrefix(x, " ") {
			continue
		}
		n := strings.TrimLeft(strings.TrimSpace(x), "|")
		if n != "" && !slices.Contains(l, n) {
			l = append(l, n)
		}
	}
	return l
}

// words carries out a plan: every package of it by name and version, so that
// nothing else can come. What is to go has a minus behind its name.
func (a *apt) words(p *pkgapi.Plan, w pkgapi.ApplyIn, how string) []string {
	argv := []string{aptGet, "--quiet", "--yes", "-o", "DPkg::Lock::Timeout=600", "-o", "APT::Get::AutomaticRemove=false", "-o", "APT::Install-Recommends=false"}
	switch how {
	case simulate:
		argv = []string{aptGet, "--simulate", "-o", "APT::Get::AutomaticRemove=false", "-o", "APT::Install-Recommends=false"}
	case fetch:
		argv = append(argv, "--download-only")
	}
	if how != simulate {
		argv = append(argv, "-o", "APT::Status-Fd=3")
		// A file that a person has changed is never overwritten (PKG-R3): the
		// new one is put beside it, or the old one if they chose the new.
		keep := "--force-confold"
		if w.New {
			keep = "--force-confnew"
		}
		argv = append(argv, "-o", "Dpkg::Options::=--force-confdef", "-o", "Dpkg::Options::="+keep)
	}
	if p.Do == pkgapi.Remove {
		if p.Purge {
			argv = append(argv, "--purge")
		}
		argv = append(argv, "remove", "--")
		for _, x := range p.Remove {
			argv = append(argv, x.Name)
		}
		return argv
	}
	if len(p.Remove) == 0 {
		argv = append(argv, "--no-remove")
	}
	if p.Do == pkgapi.Back {
		argv = append(argv, "--allow-downgrades")
	}
	argv = append(argv, "install", "--")
	for _, l := range [][]pkgapi.Part{p.Install, p.Update} {
		for _, x := range l {
			argv = append(argv, x.Name+"="+x.To)
		}
	}
	for _, x := range p.Remove {
		argv = append(argv, x.Name+"-")
	}
	return argv
}

func (a *apt) files(_ context.Context, names []string) (map[string][]string, error) {
	out := map[string][]string{}
	for _, n := range names {
		b, err := os.ReadFile(a.path("/var/lib/dpkg/info/" + n + ".list"))
		if err != nil {
			l, _ := filepath.Glob(a.path("/var/lib/dpkg/info/" + n + ":*.list"))
			if len(l) == 0 {
				continue
			}
			if b, err = os.ReadFile(l[0]); err != nil {
				continue
			}
		}
		out[n] = strings.Split(strings.TrimSpace(string(b)), "\n")
	}
	return out, nil
}

func (a *apt) search(ctx context.Context, words, names []string) ([]pkgapi.Found, error) {
	by := map[string]string{}
	order := []string{}
	add := func(n, why string) {
		if _, ok := by[n]; !ok && pkgapi.ValidName(n) && len(order) < mostFound {
			by[n] = why
			order = append(order, n)
		}
	}
	for _, n := range names {
		add(n, "words")
	}
	if len(words) > 0 {
		quoted := []string{}
		for _, w := range words {
			quoted = append(quoted, regexp.QuoteMeta(w))
		}
		if len(words) == 1 {
			for _, n := range a.command(ctx, words[0]) {
				add(n, "command")
			}
		}
		for _, only := range []bool{true, false} {
			argv := []string{aptCache, "search"}
			if only {
				argv = append(argv, "--names-only")
			}
			s, err := a.s.ask(ctx, append(append(argv, "--"), quoted...)...)
			if err != nil {
				return nil, err
			}
			l := []string{}
			for x := range strings.Lines(s) {
				n, _, _ := strings.Cut(x, " - ")
				l = append(l, strings.TrimSpace(n))
			}
			rank(l, words)
			why := "name"
			if !only {
				why = "words"
			}
			for _, n := range l {
				add(n, why)
			}
		}
	}
	if len(order) == 0 {
		return []pkgapi.Found{}, nil
	}
	pol, err := a.policy(ctx, order)
	if err != nil {
		return nil, err
	}
	facts, err := a.show(ctx, order, nil)
	if err != nil {
		return nil, err
	}
	src, err := a.sources0()
	if err != nil {
		return nil, err
	}
	out := []pkgapi.Found{}
	for _, n := range order {
		p := pol[n]
		if p == nil || p.candidate == "" {
			continue // only a name that others mention
		}
		f := pkgapi.Found{Name: n, Summary: facts[n].summary, Version: p.candidate, Installed: p.installed, Size: facts[n].disk, By: by[n], Source: sourceOf(src, p.from(p.candidate))}
		f.Foreign = foreign(src, f.Source)
		out = append(out, f)
	}
	return out, nil
}

// command finds the packages with a program of this name. Ubuntu has lists of
// them; elsewhere the name of the package has to do.
func (a *apt) command(ctx context.Context, name string) []string {
	files, _ := filepath.Glob(a.path("/var/lib/apt/lists/*_cnf_Commands-*"))
	out := []string{}
	for _, f := range files {
		if ctx.Err() != nil || len(out) > 20 {
			break
		}
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		pkg := ""
		for l := range strings.Lines(string(b)) {
			k, v, _ := strings.Cut(strings.TrimSpace(l), ": ")
			switch k {
			case "name":
				pkg = v
			case "commands":
				if slices.Contains(strings.Split(v, ","), name) && !slices.Contains(out, pkg) {
					out = append(out, pkg)
				}
			}
		}
	}
	slices.SortFunc(out, func(x, y string) int { return len(x) - len(y) })
	return out
}

const mostFound = 80

// rank puts exact and short names first.
func rank(names, words []string) {
	score := func(n string) int {
		if len(words) == 1 && n == words[0] {
			return 0
		}
		s := len(n) + 10
		if strings.HasPrefix(n, words[0]) {
			s -= 5
		}
		for _, suffix := range []string{"-dev", "-doc", "-dbg", "-dbgsym"} {
			if strings.HasSuffix(n, suffix) {
				s += 100
			}
		}
		if strings.HasPrefix(n, "lib") {
			s += 50
		}
		return s
	}
	slices.SortStableFunc(names, func(a, b string) int { return score(a) - score(b) })
}

var hole = regexp.MustCompile(`CVE-\d{4}-\d{4,7}`)

// changes fetches the history of a package from the address that the source
// names for it.
func (a *apt) changes(ctx context.Context, name string) ([]pkgapi.Change, error) {
	pol, err := a.policy(ctx, []string{name})
	if err != nil {
		return nil, err
	}
	p := pol[name]
	if p == nil || p.candidate == "" {
		return nil, cannot("Unable to locate package " + name)
	}
	s, err := a.s.run(ctx, 40*time.Second, "nobody", aptGet, "--quiet", "changelog", "--", name+"="+p.candidate)
	if err != nil {
		return nil, silentHistory(said(s, err))
	}
	return history(s, p.installed), nil
}

var historyHead = regexp.MustCompile(`^\S+ \(([^)]+)\) .*;`)

// history reads the entries that are newer than the present version.
func history(s, than string) []pkgapi.Change {
	out := []pkgapi.Change{}
	var c *pkgapi.Change
	for l := range strings.Lines(s) {
		l = strings.TrimRight(l, "\n")
		if m := historyHead.FindStringSubmatch(l); m != nil {
			if than != "" && newer(m[1], than) <= 0 || len(out) >= 20 {
				break
			}
			out = append(out, pkgapi.Change{Version: m[1], Text: []string{}, Holes: []string{}})
			c = &out[len(out)-1]
			continue
		}
		if c == nil || strings.HasPrefix(l, " -- ") {
			continue
		}
		for _, h := range hole.FindAllString(l, -1) {
			if !slices.Contains(c.Holes, h) {
				c.Holes = append(c.Holes, h)
			}
		}
		t := strings.TrimSpace(l)
		if b, ok := strings.CutPrefix(t, "* "); ok && len(c.Text) < 12 {
			c.Text = append(c.Text, clip(b, 300))
		} else if t != "" && len(c.Text) > 0 && !strings.HasPrefix(t, "-") && !strings.HasPrefix(t, "[") && len(c.Text[len(c.Text)-1]) < 300 && strings.HasPrefix(l, "    ") {
			c.Text[len(c.Text)-1] = clip(c.Text[len(c.Text)-1]+" "+t, 300)
		}
	}
	return out
}

func clip(s string, n int) string {
	if len(s) > n {
		return strings.ToValidUTF8(s[:n], "") + "…"
	}
	return s
}

func (a *apt) refresh(ctx context.Context) (pkgapi.Refreshed, error) {
	s, err := a.s.run(ctx, 5*time.Minute, "", aptGet, "--quiet", "-o", "DPkg::Lock::Timeout=60", "-o", "Acquire::Retries=1", "-o", "Acquire::http::Timeout=20", "-o", "Acquire::https::Timeout=20", "update")
	out := refreshed(s)
	if err != nil && len(out.Silent) == 0 {
		return out, trouble(said(s, err))
	}
	return out, nil
}

var (
	aptHit  = regexp.MustCompile(`^(?:Hit|Get|Ign|Err):\d+ (\S+) (\S+)`)
	aptErr  = regexp.MustCompile(`^(?:W|E): (?:GPG error: |Failed to fetch |The repository '|An error occurred during the signature verification\. .*?GPG error: )?(\S+?://\S+|file:\S+) ?(.*)$`)
	aptFail = regexp.MustCompile(`^Err:\d+ (\S+) (\S+)`)
)

func refreshed(s string) pkgapi.Refreshed {
	out := pkgapi.Refreshed{At: time.Now(), Silent: []pkgapi.Silent{}}
	seen, bad := map[string]bool{}, map[string]string{}
	detail := ""
	for l := range strings.Lines(s) {
		l = strings.TrimSpace(l)
		if m := aptHit.FindStringSubmatch(l); m != nil {
			seen[strings.TrimRight(m[1], "/")+" "+strings.Split(m[2], "/")[0]] = true
		}
		if m := aptFail.FindStringSubmatch(l); m != nil {
			bad[strings.TrimRight(m[1], "/")+" "+strings.Split(m[2], "/")[0]] = ""
		}
		if m := aptErr.FindStringSubmatch(l); m != nil {
			detail += l + "\n"
			hit := false
			for k := range bad {
				adr, suite, _ := strings.Cut(k, " ")
				if strings.HasPrefix(m[1], adr) && (strings.Contains(l, suite) || suite == "./") {
					bad[k] += l + "\n"
					hit = true
				}
			}
			if !hit && strings.Contains(l, "does not have a Release file") {
				w := strings.Fields(m[2])
				if len(w) > 0 {
					bad[strings.TrimRight(m[1], "/")+" "+w[0]] += l + "\n"
				}
			}
		}
	}
	out.Sources = max(len(seen), len(bad))
	for k, d := range bad {
		if d == "" {
			d = detail
		}
		adr, suite, _ := strings.Cut(k, " ")
		out.Silent = append(out.Silent, pkgapi.Silent{Address: safeAddress(adr) + " " + suite, Why: why(d), Detail: clip(strings.TrimSpace(d), 600)})
	}
	slices.SortFunc(out.Silent, func(a, b pkgapi.Silent) int { return strings.Compare(a.Address, b.Address) })
	return out
}

// why sorts what went wrong with a source.
func why(s string) string {
	switch {
	case strings.Contains(s, "EXPKEYSIG") || strings.Contains(s, "KEYEXPIRED") || strings.Contains(s, "key expired") || strings.Contains(s, "has expired"):
		return "key-expired"
	case strings.Contains(s, "NO_PUBKEY") || strings.Contains(s, "BADSIG") || strings.Contains(s, "REVKEYSIG") || strings.Contains(s, "is not signed") || strings.Contains(s, "not valid: ") || strings.Contains(s, "GPG"):
		return "key-missing"
	case strings.Contains(s, "404") || strings.Contains(s, "does not have a Release file") || strings.Contains(s, "File not found") || strings.Contains(s, "No such file"):
		return "other-system"
	case strings.Contains(s, "401") || strings.Contains(s, "403"):
		return "refused"
	}
	return "no-answer"
}

func (a *apt) state(ctx context.Context) (*pkgapi.State, error) {
	l, err := a.dpkg(ctx)
	if err != nil {
		return nil, err
	}
	st := &pkgapi.State{Family: pkgapi.Apt, Half: []string{}}
	st.System, _, _, _ = a.osName()
	for _, p := range l {
		switch p.status {
		case "installed", "triggers-awaited", "triggers-pending":
		default:
			st.Half = append(st.Half, p.Name)
		}
	}
	// An operation that was cut off leaves its journal.
	if d, err := os.ReadDir(a.path("/var/lib/dpkg/updates")); err == nil && len(st.Half) == 0 {
		for _, f := range d {
			if strings.Trim(f.Name(), "0123456789") == "" {
				st.Half = append(st.Half, "dpkg")
				break
			}
		}
	}
	// The stamp is only there on some systems; the folder also changes when
	// an attempt fails.
	if st.ListsAt = a.time("/var/lib/apt/periodic/update-success-stamp"); st.ListsAt.IsZero() {
		st.ListsAt = a.time("/var/lib/apt/lists/partial")
	}
	st.Busy = holder(a.path("/var/lib/dpkg/lock-frontend"), a.path("/var/lib/dpkg/lock"), a.path("/var/lib/apt/lists/lock"))
	if st.Busy != "" {
		st.Half = []string{} // it is being worked on
	}
	st.Auto = a.automatic(ctx, slices.ContainsFunc(l, func(p debian) bool { return p.Name == "unattended-upgrades" && p.status == "installed" }))
	return st, nil
}
