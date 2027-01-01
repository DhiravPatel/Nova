package pkg

import (
	"context"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/pkg/pkgapi"
)

// dnf speaks with dnf and rpm of Fedora, Red Hat and their relatives. The
// lists that dnf has fetched belong to root, so it is called with root rights
// also to look, but then without the network (--cacheonly).
type dnf struct {
	s system
	at
}

const (
	dnfProgram = "/usr/bin/dnf"
	rpmProgram = "/usr/bin/rpm"
)

func (*dnf) name() string { return pkgapi.Dnf }

func goArch() string { return runtime.GOARCH }

func (d *dnf) look(ctx context.Context, words ...string) (string, error) {
	return d.s.run(ctx, 60*time.Second, "", append([]string{dnfProgram, "--quiet", "--cacheonly"}, words...)...)
}

// evr is a version as dnf takes it: the epoch is left out if it is 0.
func evr(epoch, version, release string) string {
	v := version + "-" + release
	if epoch != "" && epoch != "0" && epoch != "(none)" {
		v = epoch + ":" + v
	}
	return v
}

// split takes name-[epoch:]version-release.arch apart.
func split(s string) (name, version, arch string, ok bool) {
	i := strings.LastIndexByte(s, '.')
	if i < 0 {
		return "", "", "", false
	}
	s, arch = s[:i], s[i+1:]
	if i = strings.LastIndexByte(s, '-'); i < 0 {
		return "", "", "", false
	}
	if i = strings.LastIndexByte(s[:i], '-'); i < 0 {
		return "", "", "", false
	}
	return s[:i], strings.TrimPrefix(s[i+1:], "0:"), arch, true
}

// spec names exactly one package.
func spec(x pkgapi.Part, version string) string {
	if !strings.Contains(version, ":") {
		version = "0:" + version
	}
	s := x.Name + "-" + version
	if x.Arch != "" {
		s += "." + x.Arch
	}
	return s
}

func (d *dnf) rpms(ctx context.Context) ([]pkgapi.Installed, error) {
	out, err := d.s.ask(ctx, rpmProgram, "--query", "--all", "--queryformat", "%{NAME}\\t%{EPOCHNUM}\\t%{VERSION}\\t%{RELEASE}\\t%{ARCH}\\t%{SIZE}\\t%{SUMMARY}\\n")
	if err != nil {
		return nil, err
	}
	l := []pkgapi.Installed{}
	for s := range strings.Lines(out) {
		w := strings.SplitN(strings.TrimSuffix(s, "\n"), "\t", 7)
		if len(w) < 7 || w[0] == "gpg-pubkey" {
			continue
		}
		n, _ := strconv.ParseInt(w[5], 10, 64)
		l = append(l, pkgapi.Installed{Name: w[0], Version: evr(w[1], w[2], w[3]), Arch: w[4], Size: n, Summary: w[6], Vital: pkgapi.Vital(w[0])})
	}
	return l, nil
}

func (d *dnf) present(ctx context.Context) (map[string]string, error) {
	l, err := d.rpms(ctx)
	if err != nil {
		return nil, err
	}
	m := map[string]string{}
	for _, p := range l {
		m[p.Name] = p.Version // of several kernels the last one
	}
	return m, nil
}

func (d *dnf) installed(ctx context.Context) ([]pkgapi.Installed, error) {
	l, err := d.rpms(ctx)
	if err != nil {
		return nil, err
	}
	out, err := d.look(ctx, "repoquery", "--userinstalled", "--qf", "%{name}\n")
	if err != nil {
		return nil, trouble(said(out, err))
	}
	chosen := map[string]bool{}
	for n := range strings.FieldsSeq(out) {
		chosen[n] = true
	}
	// Where a package came from stands in the history of dnf.
	out, err = d.look(ctx, "repoquery", "--installed", "--qf", "%{name}|%{from_repo}\n")
	if err != nil {
		return nil, trouble(said(out, err))
	}
	repo := map[string]string{}
	for s := range strings.Lines(out) {
		if n, r, ok := strings.Cut(strings.TrimSpace(s), "|"); ok {
			repo[n] = r
		}
	}
	src, err := d.sources0()
	if err != nil {
		return nil, err
	}
	for i := range l {
		l[i].Chosen = chosen[l[i].Name]
		l[i].Source = bySection(src, repo[l[i].Name])
	}
	return l, nil
}

const queryForm = "%{name}|%{epoch}|%{version}|%{release}|%{arch}|%{reponame}|%{downloadsize}|%{installsize}|%{summary}\n"

type row struct {
	pkgapi.Part
	repo string
}

func rows(s string) []row {
	out := []row{}
	for l := range strings.Lines(s) {
		w := strings.SplitN(strings.TrimSpace(l), "|", 9)
		if len(w) < 9 {
			continue
		}
		size, _ := strconv.ParseInt(w[6], 10, 64)
		disk, _ := strconv.ParseInt(w[7], 10, 64)
		out = append(out, row{pkgapi.Part{Name: w[0], To: evr(w[1], w[2], w[3]), Arch: w[4], Size: size, Disk: disk, Summary: w[8]}, w[5]})
	}
	return out
}

func (d *dnf) query(ctx context.Context, words ...string) ([]row, error) {
	s, err := d.look(ctx, append([]string{"repoquery", "--latest-limit", "1", "--qf", queryForm}, words...)...)
	if err != nil {
		return nil, trouble(said(s, err))
	}
	return rows(s), nil
}

var severities = []string{"critical", "important", "moderate", "low"}

// advisories reads which updates close holes, and how dangerous they are.
func (d *dnf) advisories(ctx context.Context) (map[string]string, error) {
	s, err := d.look(ctx, "updateinfo", "list", "--updates", "--security")
	if err != nil {
		return nil, trouble(said(s, err))
	}
	return advisories(s), nil
}

func advisories(s string) map[string]string {
	out := map[string]string{}
	for l := range strings.Lines(s) {
		name, sev := "", ""
		for _, w := range strings.Fields(l) {
			low := strings.ToLower(strings.TrimSuffix(w, "/Sec."))
			if slices.Contains(severities, low) {
				sev = low
			} else if n, _, _, ok := split(w); ok && strings.Count(w, "-") >= 2 {
				name = n
			}
		}
		if name == "" {
			continue
		}
		if old, ok := out[name]; !ok || old == "" || sev != "" && slices.Index(severities, sev) < slices.Index(severities, old) {
			out[name] = sev
		}
	}
	return out
}

func (d *dnf) updates(ctx context.Context) ([]pkgapi.Update, error) {
	have, err := d.present(ctx)
	if err != nil {
		return nil, err
	}
	l, err := d.query(ctx, "--upgrades")
	if err != nil {
		return nil, err
	}
	out := []pkgapi.Update{}
	if len(l) == 0 {
		return out, nil
	}
	sec, err := d.advisories(ctx)
	if err != nil {
		return nil, err
	}
	src, err := d.sources0()
	if err != nil {
		return nil, err
	}
	// What cannot be installed now is not in the plan for everything.
	can := map[string]bool{}
	sim, _ := d.s.run(ctx, 60*time.Second, "", dnfProgram, "--cacheonly", "--assumeno", "upgrade")
	i, u, _ := d.read(sim)
	for _, x := range append(i, u...) {
		can[x.Name] = true
	}
	for _, x := range l {
		if x.Name == pkgapi.Own {
			continue
		}
		o := pkgapi.Update{Name: x.Name, Arch: x.Arch, From: have[x.Name], To: x.To, Size: x.Size, Summary: x.Summary, Kernel: pkgapi.Kernel(x.Name), Source: bySection(src, x.repo), Kind: pkgapi.Version, Users: []pkgapi.User{}}
		if s, ok := sec[x.Name]; ok {
			o.Kind, o.Severity = pkgapi.Security, s
		} else if sameUpstream(o.From, o.To) {
			o.Kind = pkgapi.Repair
		}
		if !can[x.Name] {
			o.Waits = "needs-more"
		}
		out = append(out, o)
	}
	return out, nil
}

func sameUpstream(a, b string) bool {
	_, a = epoch(a)
	_, b = epoch(b)
	a, _ = upstream(a)
	b, _ = upstream(b)
	return a == b
}

func (d *dnf) search(ctx context.Context, words, names []string) ([]pkgapi.Found, error) {
	by, order := map[string]string{}, []string{}
	add := func(n, why string) {
		if _, ok := by[n]; !ok && pkgapi.ValidName(n) && len(order) < mostFound {
			by[n] = why
			order = append(order, n)
		}
	}
	for _, n := range names {
		add(n, "words")
	}
	if len(words) == 1 && regexp.MustCompile(`^[A-Za-z0-9._+-]+$`).MatchString(words[0]) {
		s, err := d.look(ctx, "repoquery", "--qf", "%{name}\n", "--file", "/usr/bin/"+words[0], "--file", "/usr/sbin/"+words[0])
		if err == nil {
			for n := range strings.FieldsSeq(s) {
				add(n, "command")
			}
		}
	}
	if len(words) > 0 {
		s, err := d.look(ctx, append([]string{"search", "--"}, words...)...)
		if err != nil && !strings.Contains(s, "No matches found") && strings.TrimSpace(s) != "" {
			return nil, trouble(said(s, err))
		}
		l := []string{}
		for x := range strings.Lines(s) {
			n, _, ok := strings.Cut(x, " : ")
			if i := strings.LastIndexByte(n, '.'); ok && i > 0 {
				l = append(l, strings.TrimSpace(n[:i]))
			}
		}
		rank(l, words)
		for _, n := range l {
			why := "words"
			if strings.Contains(n, words[0]) {
				why = "name"
			}
			add(n, why)
		}
	}
	if len(order) == 0 {
		return []pkgapi.Found{}, nil
	}
	have, err := d.present(ctx)
	if err != nil {
		return nil, err
	}
	l, err := d.query(ctx, append([]string{"--"}, order...)...)
	if err != nil {
		return nil, err
	}
	src, err := d.sources0()
	if err != nil {
		return nil, err
	}
	at := map[string]row{}
	for _, r := range l {
		at[r.Name] = r
	}
	out := []pkgapi.Found{}
	for _, n := range order {
		r, ok := at[n]
		if !ok {
			continue
		}
		f := pkgapi.Found{Name: n, Summary: r.Summary, Version: r.To, Installed: have[n], Size: r.Disk, By: by[n], Source: bySection(src, r.repo)}
		f.Foreign = foreign(src, f.Source)
		out = append(out, f)
	}
	return out, nil
}

// changes reads what the distribution published about the update.
func (d *dnf) changes(ctx context.Context, name string) ([]pkgapi.Change, error) {
	s, err := d.look(ctx, "updateinfo", "info", "--updates", "--", name)
	if err != nil {
		return nil, silentHistory(said(s, err))
	}
	return notices(s), nil
}

// notices reads the blocks of updateinfo: a headline between two lines, then
// fields with a colon.
func notices(s string) []pkgapi.Change {
	out := []pkgapi.Change{}
	var c *pkgapi.Change
	rule, field := false, ""
	for l := range strings.Lines(s) {
		l = strings.TrimRight(l, "\n")
		if strings.HasPrefix(l, "=====") {
			rule = !rule
			field = ""
			continue
		}
		if rule {
			if len(out) >= 20 {
				break
			}
			out = append(out, pkgapi.Change{Text: []string{strings.TrimSpace(l)}, Holes: []string{}})
			c = &out[len(out)-1]
			continue
		}
		if c == nil {
			continue
		}
		k, v, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		if k = strings.TrimSpace(k); k != "" {
			field = k
		}
		v = strings.TrimSpace(v)
		switch field {
		case "Update ID":
			c.Version = v
		case "CVEs":
			c.Holes = append(c.Holes, hole.FindAllString(v, -1)...)
		case "Description":
			if v != "" && len(c.Text) < 12 {
				c.Text = append(c.Text, clip(v, 300))
			}
		}
	}
	return out
}

func (d *dnf) refresh(ctx context.Context) (pkgapi.Refreshed, error) {
	src, err := d.sources0()
	if err != nil {
		return pkgapi.Refreshed{}, err
	}
	out := pkgapi.Refreshed{At: time.Now(), Silent: []pkgapi.Silent{}}
	for _, s := range src {
		if s.On {
			out.Sources++
		}
	}
	// Each source that does not answer is named, and the others are used.
	s, err := d.s.run(ctx, 5*time.Minute, "", dnfProgram, "--assumeyes", "--refresh", "--setopt=*.skip_if_unavailable=True", "makecache")
	for _, m := range dnfSilent.FindAllStringSubmatch(s, -1) {
		id := strings.Trim(m[1]+m[2], "'")
		if !slices.ContainsFunc(out.Silent, func(x pkgapi.Silent) bool { return x.Address == id }) {
			out.Silent = append(out.Silent, pkgapi.Silent{Address: id, Why: why(s), Detail: clip(strings.TrimSpace(s), 600)})
		}
	}
	if err != nil && len(out.Silent) == 0 {
		return out, trouble(said(s, err))
	}
	return out, nil
}

var dnfSilent = regexp.MustCompile(`Errors during downloading metadata for repository '([^']+)'|Failed to download metadata for repo '([^']+)'`)

// The headlines of the table in which dnf shows a transaction.
var tableHeads = map[string]string{
	"Installing:": "install", "Installing dependencies:": "install", "Installing weak dependencies:": "install", "Installing group/module packages:": "install",
	"Upgrading:": "update", "Downgrading:": "update", "Reinstalling:": "update",
	"Removing:": "remove", "Removing dependent packages:": "remove", "Removing unused dependencies:": "remove", "Removing dependencies:": "remove",
}

// read takes the packages out of that table. Long names and versions push the
// rest of a line onto the next one.
func (d *dnf) read(s string) (install, update, remove []pkgapi.Part) {
	_, table, _ := strings.Cut(s, "Dependencies resolved.")
	table, _, _ = strings.Cut(table, "Transaction Summary")
	to := ""
	var held []string
	for l := range strings.Lines(table) {
		t := strings.TrimSpace(l)
		if k, ok := tableHeads[t]; ok {
			to, held = k, nil
			continue
		}
		if to == "" || t == "" || strings.HasPrefix(t, "===") || strings.HasPrefix(t, "replacing ") {
			if strings.HasPrefix(t, "replacing ") { // the new package takes the place of this one
				if w := strings.Fields(t); len(w) >= 3 {
					n, a, _ := cutLast(w[1])
					remove = append(remove, pkgapi.Part{Name: n, Arch: a, From: strings.TrimPrefix(w[2], "0:")})
				}
			}
			continue
		}
		w := append(held, strings.Fields(t)...)
		if len(w) < 6 { // name arch version repository size unit
			held = w
			continue
		}
		held = nil
		p := pkgapi.Part{Name: w[0], Arch: w[1]}
		v := strings.TrimPrefix(w[2], "0:")
		switch to {
		case "install":
			p.To = v
			install = append(install, p)
		case "update":
			p.To = v
			update = append(update, p)
		case "remove":
			p.From = v
			remove = append(remove, p)
		}
	}
	return install, update, remove
}

func cutLast(s string) (string, string, bool) {
	i := strings.LastIndexByte(s, '.')
	if i < 0 {
		return s, "", false
	}
	return s[:i], s[i+1:], true
}

func (d *dnf) plan(ctx context.Context, in pkgapi.PreviewIn) (*pkgapi.Plan, error) {
	p := &pkgapi.Plan{Do: in.Do, Recommended: in.Recommended}
	have, err := d.rpms(ctx)
	if err != nil {
		return nil, err
	}
	old := map[string]pkgapi.Installed{}
	for _, x := range have {
		old[x.Name] = x
	}
	argv := []string{dnfProgram, "--cacheonly", "--assumeno", "--setopt=install_weak_deps=" + map[bool]string{true: "True", false: "False"}[in.Recommended], "--setopt=clean_requirements_on_remove=False"}
	argv = append(argv, map[string][]string{pkgapi.Install: {"--allowerasing", "install"}, pkgapi.Updates: {"--allowerasing", "upgrade"}, pkgapi.Back: {"downgrade"}, pkgapi.Remove: {"remove"}}[in.Do]...)
	words := []string{}
	for _, x := range in.Packages {
		switch {
		case in.Do == pkgapi.Remove:
			o, ok := old[x.Name]
			if !ok {
				return nil, cannot("No match for argument: " + x.Name)
			}
			words = append(words, spec(pkgapi.Part{Name: x.Name, Arch: o.Arch}, o.Version))
		case x.Version != "":
			words = append(words, spec(pkgapi.Part{Name: x.Name}, x.Version))
		default:
			words = append(words, x.Name)
		}
	}
	s, err := d.sim(ctx, append(slices.Clone(argv), words...))
	if err != nil {
		return nil, err
	}
	p.Install, p.Update, p.Remove = d.read(s)
	if in.Do == pkgapi.Remove {
		clean := slices.Clone(argv)
		clean[slices.Index(clean, "--setopt=clean_requirements_on_remove=False")] = "--setopt=clean_requirements_on_remove=True"
		if s, err = d.sim(ctx, append(clean, words...)); err != nil {
			return nil, err
		}
		_, _, all := d.read(s)
		for _, x := range all {
			if !slices.ContainsFunc(p.Remove, func(y pkgapi.Part) bool { return x.Name == y.Name && x.Arch == y.Arch }) {
				x.Unused = in.Unused
				p.Idle = append(p.Idle, x)
			}
		}
		if in.Unused {
			p.Remove, p.Idle = append(p.Remove, p.Idle...), nil
		}
	}
	src, err := d.sources0()
	if err != nil {
		return nil, err
	}
	facts := map[string]row{}
	words = []string{"repoquery", "--qf", queryForm, "--"}
	for _, l := range [][]pkgapi.Part{p.Install, p.Update} {
		for _, x := range l {
			words = append(words, spec(x, x.To))
		}
	}
	if len(words) > 4 {
		if s, err = d.look(ctx, words...); err != nil {
			return nil, trouble(said(s, err))
		}
		for _, r := range rows(s) {
			facts[r.Name+" "+r.To+" "+r.Arch] = r
		}
	}
	for i, l := range [][]pkgapi.Part{p.Install, p.Update} {
		for j := range l {
			x := &l[j]
			f := facts[x.Name+" "+x.To+" "+x.Arch]
			x.Size, x.Disk, x.Summary, x.Source = f.Size, f.Disk, f.Summary, bySection(src, f.repo)
			p.Download += f.Size
			p.Disk += f.Disk
			if i == 1 {
				x.From = old[x.Name].Version
				p.Disk -= old[x.Name].Size
			}
		}
	}
	if len(p.Update) > 0 && in.Do != pkgapi.Back {
		words = []string{"repoquery", "--showduplicates", "--qf", queryForm, "--"}
		for _, x := range p.Update {
			words = append(words, x.Name)
		}
		if s, err := d.look(ctx, words...); err == nil {
			for _, r := range rows(s) {
				for j := range p.Update {
					if p.Update[j].Name == r.Name && p.Update[j].From == r.To {
						p.Update[j].Returns = true
					}
				}
			}
		}
	}
	for _, l := range [][]pkgapi.Part{p.Remove, p.Idle} {
		for i := range l {
			o := old[l[i].Name]
			l[i].Disk, l[i].Summary = o.Size, o.Summary
		}
	}
	for _, x := range p.Remove {
		p.Disk -= x.Disk
	}
	return p, nil
}

func (d *dnf) sim(ctx context.Context, argv []string) (string, error) {
	s, err := d.s.run(ctx, 60*time.Second, "", argv...)
	if x := tooSlow(err); x != nil {
		return "", x
	}
	// "Operation aborted" is the answer "no" to the question.
	if err != nil && !strings.Contains(s, "Operation aborted") {
		return "", cannot(said(s, err))
	}
	return s, nil
}

func (d *dnf) parents(ctx context.Context, name string) []string {
	s, err := d.look(ctx, "repoquery", "--installed", "--whatrequires", name, "--qf", "%{name}\n")
	if err != nil {
		return nil
	}
	l := []string{}
	for n := range strings.FieldsSeq(s) {
		if n != name && !slices.Contains(l, n) {
			l = append(l, n)
		}
	}
	return l
}

func (d *dnf) words(p *pkgapi.Plan, _ pkgapi.ApplyIn, how string) []string {
	argv := []string{dnfProgram, "--setopt=install_weak_deps=False", "--setopt=clean_requirements_on_remove=False"}
	switch how {
	case simulate:
		argv = append(argv, "--assumeno", "--cacheonly")
	case fetch:
		argv = append(argv, "--assumeyes", "--downloadonly")
	default:
		argv = append(argv, "--assumeyes")
	}
	if p.Do == pkgapi.Remove {
		argv = append(argv, "remove")
		for _, x := range p.Remove {
			argv = append(argv, spec(x, x.From))
		}
		return argv
	}
	if len(p.Remove) > 0 {
		argv = append(argv, "--allowerasing")
	}
	// install also takes newer versions of packages that are there.
	argv = append(argv, map[string]string{pkgapi.Install: "install", pkgapi.Updates: "install", pkgapi.Back: "downgrade"}[p.Do])
	for _, l := range [][]pkgapi.Part{p.Install, p.Update} {
		for _, x := range l {
			argv = append(argv, spec(x, x.To))
		}
	}
	return argv
}

func (d *dnf) files(ctx context.Context, names []string) (map[string][]string, error) {
	out := map[string][]string{}
	for part := range slices.Chunk(names, 300) {
		s, err := d.s.ask(ctx, append([]string{rpmProgram, "--query", "--queryformat", "[%{=NAME}\\t%{FILENAMES}\\n]"}, part...)...)
		if err != nil && s == "" {
			return nil, err
		}
		for l := range strings.Lines(s) {
			if n, f, ok := strings.Cut(strings.TrimSuffix(l, "\n"), "\t"); ok {
				out[n] = append(out[n], f)
			}
		}
	}
	return out, nil
}

func (d *dnf) state(ctx context.Context) (*pkgapi.State, error) {
	st := &pkgapi.State{Family: pkgapi.Dnf, Half: []string{}}
	st.System, _, _, _ = d.osName()
	l, err := d.present(ctx)
	if err != nil {
		return nil, err
	}
	// dnf touches this when it has asked the sources.
	times := []time.Time{d.time("/var/cache/dnf/last_makecache"), d.time("/var/cache/dnf/expired_repos.json")}
	files, _ := filepath.Glob(d.path("/var/cache/dnf/*.solv"))
	more, _ := filepath.Glob(d.path("/var/cache/libdnf5/*/repodata"))
	for _, f := range append(files, more...) {
		times = append(times, at("").time(f))
	}
	st.ListsAt = latest(times...)
	st.Busy = holder(d.path("/usr/lib/sysimage/rpm/.rpm.lock"), d.path("/var/lib/rpm/.rpm.lock"))
	if st.Busy == "" {
		st.Busy = pidOf(d.read0("/var/lib/dnf/rpmdb_lock.pid"), d.read0("/var/cache/dnf/metadata_lock.pid"))
	}
	_, there := l["dnf-automatic"]
	st.Auto = d.automatic(ctx, there)
	return st, nil
}

func (d *dnf) read0(p string) string { return d.at.read(p) }

// trouble sorts the failures that a person can do something about.
func trouble(out string) *fault.Fault {
	f := fault.New(502, "PKG-FAILED", "The package manager reported an error.", "The details show its words. Nothing was left out.")
	switch {
	case strings.Contains(out, "No space left on device") || strings.Contains(out, "not enough free space") || strings.Contains(out, "don't have enough free space") || strings.Contains(out, "At least") && strings.Contains(out, "more space needed"):
		f = fault.New(507, "PKG-DISK-FULL", "The disk is full.", "Free some space first. The guided clean-up shows where it went.")
	case strings.Contains(out, "dpkg was interrupted") || strings.Contains(out, "--fix-broken"):
		f = fault.Spec("PKG-04-E2")
	case strings.Contains(out, "Could not get lock") || strings.Contains(out, "Unable to acquire the dpkg frontend lock") || strings.Contains(out, "Unable to lock"):
		f = fault.New(409, "PKG-BUSY", "Another program is changing packages right now.", "Wait until it is finished, then try again.")
	case strings.Contains(out, "Temporary failure resolving") || strings.Contains(out, "Could not connect") || strings.Contains(out, "Could not resolve") || strings.Contains(out, "Unable to fetch some archives") || strings.Contains(out, "Failed to fetch") || strings.Contains(out, "Cannot download") || strings.Contains(out, "Failed to download") || strings.Contains(out, "Connection timed out"):
		f = fault.New(502, "PKG-NO-ANSWER", "A package source does not answer.", "Check the connection of the server, then try again. Nothing was changed.")
	case strings.Contains(out, "Cache-only enabled but no cache"):
		f = fault.New(409, "PKG-NO-LISTS", "The lists of the sources were never fetched.", "Check for updates first.")
	}
	return f.WithDetail(complaint(out))
}

func silentHistory(out string) *fault.Fault {
	return fault.New(502, "PKG-NO-HISTORY", "The history of this package cannot be fetched right now.", "Try again later. The update itself does not need it.").WithDetail(complaint(out))
}
