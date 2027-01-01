package entrance

import (
	"net/netip"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/fault"
)

// More limits of Check.
const (
	MaxBackends = 16  // of one route
	MaxPatterns = 500 // redirects with * of one site; they are tested one by one
	maxTitle    = 200 // letters
	maxText     = 2000
	maxRetry    = 7 * 24 * 3600
	// maxTwins are redirects of one site that differ only in capital letters.
	// The table of nginx does not tell them apart, so they share an entry.
	maxTwins = 4
)

// Settings of Site.Headers and State.Oldest.
const (
	HeadersOff    = "off"
	HeadersBasic  = "basic"
	HeadersStrict = "strict"
	TLS12         = "1.2"
	TLS13         = "1.3"
)

var keyRule = regexp.MustCompile(`^[A-Za-z0-9_-]{16,128}$`)

// Check accepts only a State that Render can turn into settings without any
// doubt. Core uses it for its messages, and the Privileged Helper uses it again
// for every state it receives: it is the border of what Core can reach there.
func Check(s *State, r Rules) error {
	if s == nil || s.Version < 0 {
		return wrong("version", "This state has no valid version.")
	}
	if s.Oldest != TLS12 && s.Oldest != TLS13 {
		return wrong("oldest", "The oldest version of TLS is 1.2 or 1.3.")
	}
	if t := s.Traffic; t != nil {
		if t.Port < 1024 || t.Port > 65535 {
			return wrong("traffic.port", "The port for reports has to be from 1024 to 65535.")
		}
		if !keyRule.MatchString(t.Key) {
			return wrong("traffic.key", "The key for reports is not valid.")
		}
		if t.Visitors != Full && t.Visitors != Shortened && t.Visitors != NoVisitor {
			return wrong("traffic.visitors", "Addresses of visitors are reported in full, shortened or not at all.")
		}
	}
	if len(s.Sites) > MaxSites {
		return wrong("sites", "There can be at most "+strconv.Itoa(MaxSites)+" addresses.")
	}
	size := 0
	ids, names := map[string]bool{}, map[string]string{}
	var all []*Site
	if err := checkDoors(s, r); err != nil {
		return err
	}
	for i := range s.Sites {
		site := &s.Sites[i]
		// Names of files are made of it, and some disks do not tell capitals apart.
		if !idRule.MatchString(site.ID) || ids[strings.ToLower(site.ID)] {
			return wrong("id", "The id of an address is not valid or is there twice.").With("site", clip(site.ID, 64))
		}
		ids[strings.ToLower(site.ID)] = true
		if err := checkSite(site, r, names); err != nil {
			return faultOf(err).With("site", site.ID)
		}
		for _, x := range site.Redirects {
			size += len(x.From) + len(x.To) + 50
		}
		if size > MaxState {
			return wrong("redirects", "These are too many redirects together.").With("site", site.ID)
		}
		all = append(all, site)
	}
	w, err := newWeb(all...)
	if err != nil {
		return err
	}
	if l := w.loops(); len(l) > 0 {
		return fault.Spec("DOM-06-E1").With("from", l[:min(len(l), 50)])
	}
	return nil
}

func checkSite(s *Site, r Rules, names map[string]string) error {
	if len(s.Names) == 0 || len(s.Names) > MaxNames {
		return wrong("names", "An address has 1 to "+strconv.Itoa(MaxNames)+" names.")
	}
	for _, n := range s.Names {
		if err := s.nameFits(n); err != nil {
			return fault.New(422, "DOM-NAME", err.Error(), "Enter a name such as shop.example.com.").With("field", "names").With("name", clip(n, 253))
		}
		if other, ok := names[n]; ok {
			return fault.New(409, "DOM-USED", "“"+n+"” is already used by another address.", "Disconnect it there, or choose another name.").
				With("field", "names").With("name", n).With("by", "address").With("id", other)
		}
		names[n] = s.ID
	}
	if s.Certificate != "" {
		if !idRule.MatchString(s.Certificate) {
			return wrong("certificate", "The id of the certificate is not valid.")
		}
		if r.Certificates != nil && !r.Certificates[s.Certificate] {
			return wrong("certificate", "This certificate is not stored on this server.").With("certificate", s.Certificate)
		}
	}
	if s.Headers != HeadersOff && s.Headers != HeadersBasic && s.Headers != HeadersStrict {
		return wrong("headers", "Protection fields are off, basic or strict.")
	}
	if n := s.Notice; n != nil {
		if err := checkNotice(n, false); err != nil {
			return err
		}
	}
	if err := checkRoutes(s.Routes, r); err != nil {
		return err
	}
	if g := s.Gate; g != nil {
		if len(g.Open) > MaxOpen {
			return wrong("open", "There can be at most "+strconv.Itoa(MaxOpen)+" open paths.")
		}
		for _, p := range g.Open {
			at, err := routeOf(p)
			if err != nil {
				return wrong("open", err.Error()).With("path", clip(p, 200))
			}
			if at.weight() < 2 {
				return wrong("open", "This open path would leave everything without protection.").With("path", clip(p, 200))
			}
		}
	}
	return checkRedirects(s.Redirects)
}

func checkRoutes(rs []Route, r Rules) error {
	if len(rs) > MaxRoutes {
		return wrong("routes", "There can be at most "+strconv.Itoa(MaxRoutes)+" routes.")
	}
	ids := map[string]bool{}
	for i := range rs {
		x := &rs[i]
		if !idRule.MatchString(x.ID) || ids[x.ID] {
			return wrong("routes", "The id of a route is not valid or is there twice.").With("route", clip(x.ID, 64))
		}
		ids[x.ID] = true
	}
	ls, err := lanes(rs)
	if err != nil {
		return err
	}
	if c := Same(rs); len(c) > 0 {
		return fault.Spec("DOM-02-E2").With("routes", []string{c[0].Wins, c[0].Loses}).With("wins", c[0].Wins)
	}
	for _, l := range ls {
		if err := checkLane(l, r); err != nil {
			return faultOf(err).With("route", l.route.ID)
		}
	}
	return nil
}

// reserved are paths that never reach an application, or that belong to the authority.
func reserved(p string) bool {
	for _, own := range []string{GatePath, ProofPath, HookPath} {
		if p == strings.TrimSuffix(own, "/") || strings.HasPrefix(p, own) {
			return true
		}
	}
	return false
}

func checkLane(l lane, r Rules) error {
	if reserved(l.path) {
		return wrong("path", "This path is used by NOVA itself.")
	}
	if l.route.Strip && l.pattern {
		return wrong("strip", "Only a beginning can be left out, not a pattern with *.")
	}
	if n := l.route.Notice; n != nil {
		if err := checkNotice(n, true); err != nil {
			return err
		}
	}
	t := l.route.Target
	if t.Kind != Ports && (len(t.Ports) > 0 || t.Sticky) || t.Kind != Folder && (t.Folder != "" || t.Whole || t.Release) || !t.Release && len(t.Assets) > 0 || t.Kind != Leads && (t.To != "" || t.Permanent) {
		return wrong("target", "This target has values that belong to another kind.")
	}
	switch t.Kind {
	case Ports:
		if len(t.Ports) == 0 || len(t.Ports) > MaxBackends {
			return wrong("target", "A route leads to 1 to "+strconv.Itoa(MaxBackends)+" ports.")
		}
		seen := map[Backend]bool{}
		for _, b := range t.Ports {
			if err := checkBackend(b, r); err != nil {
				return err
			}
			b.Weight = 0
			if seen[b] {
				return wrong("target", "The same port is there twice.").With("port", b.Port)
			}
			seen[b] = true
		}
	case Folder:
		if t.Release {
			return checkRelease(t, r)
		}
		return checkFolder(t.Folder, r)
	case Leads: // was read by lanes
	case Gone, Door: // see checkDoors
	default:
		return wrong("target", "A route leads to ports, a folder or another address.")
	}
	return nil
}

// Private networks, as container engines use them. Everything else could be a
// service of the cloud provider that trusts this server, or somebody else's.
var private = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"), netip.MustParsePrefix("192.168.0.0/16"), netip.MustParsePrefix("fc00::/7"),
}

// Services of cloud providers that hand out rights lie in the private range, too.
var clouds = []netip.Prefix{netip.MustParsePrefix("fd00:ec2::/32"), netip.MustParsePrefix("fd20:ce::/32")}

func checkBackend(b Backend, r Rules) error {
	bad := func(field, m string) *fault.Fault {
		return wrong(field, m).With("address", clip(b.Address, 64)).With("port", b.Port)
	}
	a, err := netip.ParseAddr(b.Address)
	if err != nil || a.String() != b.Address || a.Zone() != "" || a.Is4In6() {
		return bad("address", "This is not a valid address of a target.")
	}
	in := func(list []netip.Prefix) bool {
		return slices.ContainsFunc(list, func(p netip.Prefix) bool { return p.Contains(a) })
	}
	if !a.IsLoopback() && (!in(private) || in(clouds)) {
		return bad("address", "A target has to be on this server or in a network of containers.")
	}
	if b.Port < 1 || b.Port > 65535 {
		return bad("port", "A port is a number from 1 to 65535.")
	}
	if b.Weight < 1 || b.Weight > 100 {
		return bad("weight", "A weight is a number from 1 to 100.")
	}
	if a.IsLoopback() {
		if slices.Contains(r.OwnPorts, b.Port) {
			return fault.New(422, "DOM-OWN", "Port "+strconv.Itoa(b.Port)+" belongs to NOVA itself.", "Choose the port of an application.").With("field", "port").With("port", b.Port)
		}
		if b.Port == 80 || b.Port == 443 {
			return fault.New(422, "DOM-OWN", "Port "+strconv.Itoa(b.Port)+" is the web server that receives the visitors, so they would go in a circle.", "Choose the port of an application.").With("field", "port").With("port", b.Port)
		}
	}
	return nil
}

// Folders that are never shown, whatever the caller permits.
var closedFolders = []string{"/etc", "/root", "/proc", "/sys", "/dev", "/run", "/boot", "/usr", "/bin", "/sbin", "/lib", "/lib64", "/var/run", "/var/lib/nova",
	"/var/lib/nova-entrance", "/var/lib/nova-gate", "/var/lib/docker", "/var/lib/containerd", "/var/lib/containers", "/var/log", "/var/spool", "/var/backups", "/var/cache"}

func checkFolder(f string, r Rules) error {
	if err := plainFolder(f); err != nil {
		return err
	}
	for _, own := range r.Folders {
		own = path.Clean(own)
		if own != "/" && f != own && below(f, own) {
			return nil
		}
	}
	return wrong("folder", "Folders can be shown only below: "+strings.Join(r.Folders, ", ")+".").With("folder", clip(f, 300))
}

// plainFolder refuses paths that no rule permits.
func plainFolder(f string) error {
	bad := func(m string) *fault.Fault { return wrong("folder", m).With("folder", clip(f, 300)) }
	if !strings.HasPrefix(f, "/") || path.Clean(f) != f || f == "/" || len(f) > 1000 || !utf8.ValidString(f) {
		return bad("Enter the full path of a folder, without “..”.")
	}
	for _, c := range f {
		if strings.ContainsRune(refusedInPath, c) || c != ' ' && !unicode.IsPrint(c) {
			return bad("The name of this folder has a character that cannot be used here.")
		}
	}
	for part := range strings.SplitSeq(f[1:], "/") {
		if part[0] == '.' {
			return bad("Folders with a dot at the beginning of their name are never shown.")
		}
		if strings.TrimSpace(part) != part {
			return bad("The name of this folder begins or ends with a space.")
		}
	}
	for _, c := range closedFolders {
		if below(strings.ToLower(f), c) || strings.HasPrefix(f, "/var/lib/nova") {
			return bad("This folder belongs to the system and is never shown.")
		}
	}
	return nil
}

func below(f, folder string) bool { return f == folder || strings.HasPrefix(f, folder+"/") }

func checkRedirects(rs []Redirect) error {
	if len(rs) > MaxRedirects {
		return wrong("redirects", "There can be at most "+strconv.Itoa(MaxRedirects)+" redirects.")
	}
	t, err := readTable(rs)
	if err != nil {
		return err
	}
	if len(t.stars) > MaxPatterns {
		return wrong("redirects", "There can be at most "+strconv.Itoa(MaxPatterns)+" redirects with *.")
	}
	twins, bytes := map[string]int{}, map[string]int{}
	for i, e := range t.all {
		if reserved(e.from.path) {
			return wrong("from", "This path is used by NOVA itself.").With("from", clip(e.text, 200)).With("index", i)
		}
		if !e.from.pattern {
			k := lower(e.from.path)
			twins[k]++
			bytes[k] += len(k) + len(e.to.String()) + 4
			if twins[k] > maxTwins || twins[k] > 1 && bytes[k] > maxWord {
				return wrong("from", "Too many redirects differ only in capital letters.").With("from", clip(e.text, 200)).With("index", i)
			}
		}
	}
	return nil
}

// lower is what nginx does: only ASCII.
func lower(s string) string {
	return strings.Map(func(c rune) rune {
		if c >= 'A' && c <= 'Z' {
			return c + 32
		}
		return c
	}, s)
}

func printable(s string, n int) bool {
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > n {
		return false
	}
	for _, c := range s {
		if c != '\n' && c != ' ' && !unicode.IsPrint(c) {
			return false
		}
	}
	return true
}
