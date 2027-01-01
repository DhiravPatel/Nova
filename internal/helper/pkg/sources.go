package pkg

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/helper/pkg/pkgapi"
)

// sourceFiles edits the lists of sources. Nothing is deleted: a source that is
// removed stays in its file and is switched off there, so that it can be put
// back as it was.
type sourceFiles interface {
	list() ([]place, error)
	// turn returns the text of the file with the source on or off.
	turn(p place, on bool) string
	// fresh returns the files of a new source, by path.
	fresh(in pkgapi.SourceIn, slug string, key []byte, ring string) map[string][]byte
	// test fetches only this source.
	test(ctx context.Context, slug string) (string, error)
}

// place is a source with its lines in a file.
type place struct {
	pkgapi.Source
	all      []string // addresses
	ring     string   // what the file says about the key
	from, to int      // lines
	text     string   // of the whole file
	keyErr   bool
	section  string // dnf
}

const offMark = "#nova-off "

func idOf(l ...string) string {
	h := sha256.Sum256([]byte(strings.Join(l, "\x00")))
	return hex.EncodeToString(h[:6])
}

// safeAddress leaves out an account and a password.
func safeAddress(s string) string {
	scheme, rest, ok := strings.Cut(s, "://")
	if !ok {
		return s
	}
	host, path, _ := strings.Cut(rest, "/")
	if i := strings.LastIndexByte(host, '@'); i >= 0 {
		host = host[i+1:]
	}
	if path != "" {
		host += "/" + path
	}
	if u, _, ok := strings.Cut(host, "?"); ok {
		host = u // tokens stand there, too
	}
	return scheme + "://" + host
}

func sourceOf(l []place, from []origin) string {
	// A package can be had from several; the one for security tells most.
	slices.SortStableFunc(from, func(a, b origin) int {
		return map[bool]int{true: 0, false: 1}[secure(a)] - map[bool]int{true: 0, false: 1}[secure(b)]
	})
	for _, o := range from {
		for _, p := range l {
			if p.On && slices.Contains(p.all, o.address) && slices.Contains(p.Suites, o.suite) && (o.part == "" || slices.Contains(p.Parts, o.part)) {
				return p.ID
			}
		}
	}
	return ""
}

func bySection(l []place, section string) string {
	for _, p := range l {
		if p.section == section && section != "" {
			return p.ID
		}
	}
	return ""
}

func foreign(l []place, id string) bool {
	for _, p := range l {
		if p.ID == id {
			return !p.Own
		}
	}
	return id != ""
}

// Names of versions, to recognise a source that was made for another one.
var codeNames = strings.Fields("xenial bionic focal jammy kinetic lunar mantic noble oracular plucky questing resolute stretch buster bullseye bookworm trixie forky sid")

func otherSystem(suites []string, code string) bool {
	if code == "" {
		return false
	}
	for _, s := range suites {
		b, _, _ := strings.Cut(strings.TrimSuffix(s, "/"), "-")
		b, _, _ = strings.Cut(b, "/")
		if b != code && slices.Contains(codeNames, b) {
			return true
		}
	}
	return false
}

// ---- apt

func (a *apt) sourceFiles() sourceFiles { return a }

var officialHost = regexp.MustCompile(`(^|\.)(ubuntu\.com|debian\.org)$`)

func (a *apt) list() ([]place, error) {
	files := []string{"/etc/apt/sources.list"}
	more, _ := filepath.Glob(a.path("/etc/apt/sources.list.d/*"))
	for _, f := range more {
		if r := strings.TrimPrefix(f, strings.TrimSuffix(a.path("/"), "/")); strings.HasSuffix(r, ".list") || strings.HasSuffix(r, ".sources") {
			files = append(files, r)
		}
	}
	out := []place{}
	for _, f := range files {
		b, err := os.ReadFile(a.path(f))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if strings.HasSuffix(f, ".sources") {
			out = append(out, deb822(f, string(b))...)
		} else {
			out = append(out, oneLine(f, string(b))...)
		}
	}
	return out, nil
}

// sources0 lists the sources with what their files say.
func (a *apt) sources0() ([]place, error) {
	l, err := a.list()
	if err != nil {
		return nil, err
	}
	for i := range l {
		a.know(&l[i])
	}
	return l, nil
}

func oneLine(file, text string) []place {
	out := []place{}
	for i, l := range strings.Split(text, "\n") {
		s, off := strings.CutPrefix(strings.TrimSpace(l), offMark)
		s = strings.TrimSpace(s)
		s, _, _ = strings.Cut(s, " #")
		rest, ok := strings.CutPrefix(s, "deb ")
		if !ok {
			continue
		}
		rest = strings.TrimSpace(rest)
		p := place{from: i, to: i + 1, text: text}
		p.File, p.On = file, !off
		if o, r, ok := strings.Cut(strings.TrimPrefix(rest, "["), "]"); ok && strings.HasPrefix(rest, "[") {
			for w := range strings.FieldsSeq(o) {
				k, v, _ := strings.Cut(w, "=")
				switch strings.ToLower(k) {
				case "signed-by":
					p.ring = v
				case "trusted":
					if v == "yes" {
						p.Warnings = append(p.Warnings, "no-key")
					}
				}
			}
			rest = strings.TrimSpace(r)
		}
		w := strings.Fields(rest)
		if len(w) < 2 {
			continue
		}
		p.all, p.Suites, p.Parts = []string{strings.TrimRight(w[0], "/")}, w[1:2], w[2:]
		p.finish()
		out = append(out, p)
	}
	return out
}

func deb822(file, text string) []place {
	out := []place{}
	lines := strings.Split(text, "\n")
	for i := 0; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "" {
			continue
		}
		from := i
		f, last := map[string]string{}, ""
		for ; i < len(lines) && strings.TrimSpace(lines[i]) != ""; i++ {
			l := lines[i]
			switch {
			case strings.HasPrefix(l, "#"):
			case l[0] == ' ' || l[0] == '\t':
				f[last] += "\n" + strings.TrimSpace(l)
			default:
				k, v, _ := strings.Cut(l, ":")
				last = strings.ToLower(strings.TrimSpace(k))
				f[last] = strings.TrimSpace(v)
			}
		}
		if !slices.Contains(strings.Fields(f["types"]), "deb") || f["uris"] == "" {
			continue
		}
		p := place{from: from, to: i, text: text, ring: strings.TrimSpace(f["signed-by"])}
		p.File, p.On, p.Name = file, f["enabled"] != "no" && f["enabled"] != "false", f["x-repolib-name"]
		if p.Name == "" {
			p.Name = f["x-nova-name"]
		}
		if f["trusted"] == "yes" {
			p.Warnings = append(p.Warnings, "no-key")
		}
		for u := range strings.FieldsSeq(f["uris"]) {
			p.all = append(p.all, strings.TrimRight(u, "/"))
		}
		p.Suites, p.Parts = strings.Fields(f["suites"]), strings.Fields(f["components"])
		p.finish()
		out = append(out, p)
	}
	return out
}

func (p *place) finish() {
	p.ID = idOf(p.File, p.all[0], strings.Join(p.Suites, " "), strings.Join(p.Parts, " "))
	p.Address = safeAddress(p.all[0])
	p.Added = strings.HasPrefix(filepath.Base(p.File), "nova-") && !strings.HasPrefix(filepath.Base(p.File), "nova-desktop")
	p.Nova = strings.HasPrefix(filepath.Base(p.File), "nova-desktop")
	for _, l := range []*[]string{&p.Suites, &p.Parts, &p.Warnings, &p.Only, &p.Names} {
		if *l == nil {
			*l = []string{}
		}
	}
	p.Keys = []pkgapi.Key{}
}

// release reads what the signed list of a source says about it.
func (a *apt) release(p *place) map[string]string {
	out := map[string]string{}
	if len(p.Suites) == 0 {
		return out
	}
	name := p.Address
	if _, r, ok := strings.Cut(name, "://"); ok {
		name = r
	} else {
		name = strings.TrimPrefix(name, "file:")
	}
	suite := p.Suites[0]
	if strings.HasSuffix(suite, "/") {
		name += "/" + strings.TrimPrefix(suite, "./")
	} else {
		name += "/dists/" + suite + "/"
	}
	name = strings.NewReplacer("_", "%5f", "/", "_").Replace(name)
	for _, f := range []string{"InRelease", "Release"} {
		s := a.head("/var/lib/apt/lists/"+name+f, 8<<10)
		for l := range strings.Lines(s) {
			if k, v, ok := strings.Cut(strings.TrimSpace(l), ": "); ok && out[k] == "" {
				out[k] = v
			}
		}
		if s != "" {
			break
		}
	}
	return out
}

func (r at) head(p string, most int) string {
	f, err := os.Open(r.path(p))
	if err != nil {
		return ""
	}
	defer f.Close()
	b := make([]byte, most)
	n, _ := f.Read(b)
	return string(b[:n])
}

// know completes a source with what can be said without asking apt.
func (a *apt) know(p *place) {
	rel := a.release(p)
	host := ""
	if u, err := url.Parse(p.Address); err == nil {
		host = u.Hostname()
	}
	distro := slices.Contains([]string{"Ubuntu", "Debian", "Debian Backports", "UbuntuESM", "UbuntuESMApps"}, rel["Origin"])
	ownRing := regexp.MustCompile(`^/usr/share/keyrings/(ubuntu|debian)-[a-z0-9-]+\.(gpg|pgp|asc)$`).MatchString(p.ring)
	p.Own = ownRing || officialHost.MatchString(host) || distro && p.ring == ""
	if p.Name == "" {
		for _, n := range []string{rel["Label"], rel["Origin"], host, p.Address} {
			if n != "" && n != "." {
				p.Name = n
				break
			}
		}
	}
	if rel["Date"] != "" {
		if t, err := time.Parse(time.RFC1123, rel["Date"]); err == nil {
			p.Lists = t.UTC().Format(time.RFC3339)
			if !p.Own && time.Since(t) > 365*24*time.Hour {
				p.Warnings = append(p.Warnings, "old")
			}
		}
	}
	_, code, _, _ := a.osName()
	if otherSystem(p.Suites, code) {
		p.Warnings = append(p.Warnings, "other-system")
	}
	if strings.HasPrefix(p.Address, "http://") || strings.HasPrefix(p.Address, "ftp://") {
		p.Warnings = append(p.Warnings, "not-encrypted")
	}
	switch {
	case strings.Contains(p.ring, "-----BEGIN"):
		p.keys([]byte(p.ring))
	case strings.HasPrefix(p.ring, "/"):
		for f := range strings.FieldsFuncSeq(p.ring, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' }) {
			if st, err := os.Stat(a.path(f)); err != nil || st.Size() > pkgapi.MostKey {
				p.keyErr = true
				continue
			}
			p.keys([]byte(a.at.read(f)))
		}
	case !p.Own && !slices.Contains(p.Warnings, "no-key"):
		p.Warnings = append(p.Warnings, "key-for-everything")
	}
	p.judge()
	p.Limited, p.Only = a.limits(host)
}

func (p *place) keys(b []byte) {
	l, err := pkgapi.ReadKeys(b, time.Now())
	if err != nil {
		p.keyErr = true
	}
	p.Keys = append(p.Keys, l...)
}

// judge warns about keys. Several keys may be there so that one can take over
// from the other, so all of them have to be over.
func (p *place) judge() {
	if len(p.Keys) == 0 {
		if p.keyErr {
			p.Warnings = append(p.Warnings, "key-unreadable")
		}
		return
	}
	if !slices.ContainsFunc(p.Keys, func(k pkgapi.Key) bool { return !k.Revoked }) {
		p.Warnings = append(p.Warnings, "key-revoked")
	} else if !slices.ContainsFunc(p.Keys, func(k pkgapi.Key) bool { return !k.Revoked && !k.Expired }) {
		p.Warnings = append(p.Warnings, "key-expired")
	}
}

// limits looks for a preference that puts all packages of an address behind
// those of the system.
func (a *apt) limits(host string) (bool, []string) {
	only := []string{}
	if host == "" {
		return false, only
	}
	files, _ := filepath.Glob(a.path("/etc/apt/preferences.d/*"))
	limited := false
	for _, f := range append(files, a.path("/etc/apt/preferences")) {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for s := range strings.SplitSeq(string(b), "\n\n") {
			var pkgs, pin, prio string
			for l := range strings.Lines(s) {
				k, v, _ := strings.Cut(l, ":")
				switch strings.ToLower(strings.TrimSpace(k)) {
				case "package":
					pkgs = strings.TrimSpace(v)
				case "pin":
					pin = strings.TrimSpace(v)
				case "pin-priority":
					prio = strings.TrimSpace(v)
				}
			}
			if pin != `origin "`+host+`"` && pin != "origin "+host {
				continue
			}
			if pkgs == "*" {
				limited = len(prio) < 3 || len(prio) == 3 && prio < "500"
			} else {
				only = append(only, strings.Fields(pkgs)...)
			}
		}
	}
	return limited, only
}

func (a *apt) sources(ctx context.Context) ([]pkgapi.Source, error) {
	l, err := a.sources0()
	if err != nil {
		return nil, err
	}
	have, err := a.installed(ctx)
	if err != nil {
		return nil, err
	}
	return count(l, have), nil
}

// count adds which packages of this server come from each source.
func count(l []place, have []pkgapi.Installed) []pkgapi.Source {
	out := make([]pkgapi.Source, 0, len(l))
	for _, p := range l {
		for _, x := range have {
			if x.Source != p.ID {
				continue
			}
			p.Used++
			if len(p.Names) < 50 {
				p.Names = append(p.Names, x.Name)
			}
		}
		if p.On && !p.Own && !p.Nova && p.Used == 0 {
			p.Warnings = append(p.Warnings, "not-used")
		}
		out = append(out, p.Source)
	}
	return out
}

func (*apt) turn(p place, on bool) string {
	l := strings.Split(p.text, "\n")
	if strings.HasSuffix(p.File, ".list") {
		s := strings.TrimPrefix(strings.TrimSpace(l[p.from]), offMark)
		if !on {
			s = offMark + s
		}
		l[p.from] = s
		return strings.Join(l, "\n")
	}
	word := "Enabled: " + map[bool]string{true: "yes", false: "no"}[on]
	for i := p.from; i < p.to; i++ {
		if strings.HasPrefix(strings.ToLower(l[i]), "enabled:") {
			l[i] = word
			return strings.Join(l, "\n")
		}
	}
	// Behind the field for the kinds, which every source has.
	for i := p.from; i < p.to; i++ {
		if strings.HasPrefix(strings.ToLower(l[i]), "types:") {
			l = slices.Insert(l, i+1, word)
			break
		}
	}
	return strings.Join(l, "\n")
}

func (a *apt) fresh(in pkgapi.SourceIn, slug string, key []byte, ring string) map[string][]byte {
	out := map[string][]byte{}
	if ring == "" {
		ring = "/etc/apt/keyrings/" + slug + ".gpg"
		out[ring] = key
	}
	s := "# Added with NOVA.\nX-Nova-Name: " + in.Name + "\nTypes: deb\nURIs: " + in.Address + "\nSuites: " + strings.Join(in.Suites, " ") + "\n"
	if len(in.Parts) > 0 {
		s += "Components: " + strings.Join(in.Parts, " ") + "\n"
	}
	out["/etc/apt/sources.list.d/"+slug+".sources"] = []byte(s + "Signed-By: " + ring + "\n")
	u, err := url.Parse(in.Address)
	if err != nil || in.Everything || len(in.Instead) > 0 {
		return out
	}
	// 100 is the weight of what is installed: packages that only this source
	// has are installed and updated, but it never replaces one of another.
	pin := "# Added with NOVA: this source may not replace packages of other sources.\nPackage: *\nPin: origin \"" + u.Hostname() + "\"\nPin-Priority: 100\n"
	if len(in.Only) > 0 {
		pin += "\nPackage: " + strings.Join(in.Only, " ") + "\nPin: origin \"" + u.Hostname() + "\"\nPin-Priority: 600\n"
	}
	out["/etc/apt/preferences.d/"+slug+".pref"] = []byte(pin)
	return out
}

func (a *apt) test(ctx context.Context, slug string) (string, error) {
	return a.s.run(ctx, 2*time.Minute, "", aptGet, "--quiet", "-o", "DPkg::Lock::Timeout=60", "-o", "Dir::Etc::sourcelist=/etc/apt/sources.list.d/"+slug+".sources", "-o", "Dir::Etc::sourceparts=-",
		"-o", "APT::Get::List-Cleanup=0", "-o", "APT::Update::Error-Mode=any", "-o", "Acquire::Retries=1", "update")
}

// ---- dnf

func (d *dnf) sourceFiles() sourceFiles { return d }

var (
	officialRepo = regexp.MustCompile(`(rockylinux\.org|almalinux\.org|centos\.org|fedoraproject\.org|redhat\.com|oracle\.com)([/:]|$)`)
	distroKey    = regexp.MustCompile(`RPM-GPG-KEY-(Rocky|rocky|AlmaLinux|centos|CentOS|fedora|redhat|oracle|EPEL)`)
)

func (d *dnf) list() ([]place, error) {
	files, _ := filepath.Glob(d.path("/etc/yum.repos.d/*.repo"))
	out := []place{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		out = append(out, repos(strings.TrimPrefix(f, strings.TrimSuffix(d.path("/"), "/")), string(b))...)
	}
	return out, nil
}

func repos(file, text string) []place {
	out := []place{}
	lines := strings.Split(text, "\n")
	for i := 0; i < len(lines); {
		s := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(s, "[") || !strings.HasSuffix(s, "]") {
			i++
			continue
		}
		p := place{from: i, text: text, section: s[1 : len(s)-1]}
		f, last := map[string]string{}, ""
		for i++; i < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[i]), "["); i++ {
			l := lines[i]
			if strings.HasPrefix(strings.TrimSpace(l), "#") || strings.TrimSpace(l) == "" {
				continue
			}
			if l[0] == ' ' || l[0] == '\t' {
				f[last] += " " + strings.TrimSpace(l)
				continue
			}
			k, v, _ := strings.Cut(l, "=")
			last = strings.ToLower(strings.TrimSpace(k))
			f[last] = strings.TrimSpace(v)
		}
		p.to = i
		if p.section == "main" {
			continue
		}
		p.File, p.Name, p.On, p.ring = file, f["name"], f["enabled"] != "0" && !strings.EqualFold(f["enabled"], "false"), f["gpgkey"]
		if p.Name == "" {
			p.Name = p.section
		}
		for _, k := range []string{"baseurl", "mirrorlist", "metalink"} {
			if f[k] != "" {
				p.all = append(p.all, strings.Fields(f[k])...)
			}
		}
		if len(p.all) == 0 {
			p.all = []string{"?"}
		}
		if f["gpgcheck"] == "0" || strings.EqualFold(f["gpgcheck"], "false") {
			p.Warnings = append(p.Warnings, "no-key")
		}
		p.Limited = len(f["priority"]) > 2 || f["includepkgs"] != ""
		p.Only = strings.FieldsFunc(f["includepkgs"], func(r rune) bool { return r == ',' || r == ' ' })
		p.finish()
		p.ID = idOf(file, p.section)
		p.Suites = []string{p.section}
		out = append(out, p)
	}
	return out
}

func (d *dnf) sources0() ([]place, error) {
	l, err := d.list()
	if err != nil {
		return nil, err
	}
	for i := range l {
		p := &l[i]
		p.Own = officialRepo.MatchString(p.Address) || distroKey.MatchString(p.ring) && !p.Added
		if strings.HasPrefix(p.Address, "http://") {
			p.Warnings = append(p.Warnings, "not-encrypted")
		}
		for f := range strings.FieldsFuncSeq(p.ring, func(r rune) bool { return r == ',' || r == ' ' }) {
			f, ok := strings.CutPrefix(f, "file://")
			if !ok || strings.Contains(f, "$") {
				continue // fetched when it is needed, or named with a variable
			}
			if st, err := os.Stat(d.path(f)); err != nil || st.Size() > pkgapi.MostKey {
				p.keyErr = true
				continue
			}
			p.keys([]byte(d.at.read(f)))
		}
		p.judge()
	}
	return l, nil
}

func (d *dnf) sources(ctx context.Context) ([]pkgapi.Source, error) {
	l, err := d.sources0()
	if err != nil {
		return nil, err
	}
	have, err := d.installed(ctx)
	if err != nil {
		return nil, err
	}
	return count(l, have), nil
}

func (*dnf) turn(p place, on bool) string {
	l := strings.Split(p.text, "\n")
	word := "enabled=" + map[bool]string{true: "1", false: "0"}[on]
	for i := p.from + 1; i < p.to; i++ {
		if k, _, ok := strings.Cut(l[i], "="); ok && strings.EqualFold(strings.TrimSpace(k), "enabled") {
			l[i] = word
			return strings.Join(l, "\n")
		}
	}
	return strings.Join(slices.Insert(l, p.from+1, word), "\n")
}

func (d *dnf) fresh(in pkgapi.SourceIn, slug string, key []byte, ring string) map[string][]byte {
	out := map[string][]byte{}
	if ring == "" {
		ring = "file:///etc/pki/rpm-gpg/RPM-GPG-KEY-" + slug
		out[strings.TrimPrefix(ring, "file://")] = key
	}
	s := "# Added with NOVA.\n[" + slug + "]\nname=" + in.Name + "\nbaseurl=" + in.Address + "\nenabled=1\ngpgcheck=1\ngpgkey=" + ring + "\n"
	if !in.Everything && len(in.Instead) == 0 {
		if len(in.Only) > 0 {
			s += "includepkgs=" + strings.Join(in.Only, ",") + "\npriority=90\n"
		} else {
			s += "priority=150\n" // behind all others, which have 99
		}
	}
	out["/etc/yum.repos.d/"+slug+".repo"] = []byte(s)
	return out
}

func (d *dnf) test(ctx context.Context, slug string) (string, error) {
	return d.s.run(ctx, 2*time.Minute, "", dnfProgram, "--assumeyes", "--refresh", "--repo", slug, "makecache")
}
