package upd

import (
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/redact"
)

// marks replaces names, addresses and paths by marks that are the same
// everywhere in one package, so that connections stay visible (UPD-10).
// Too much is replaced rather than too little.
type marks struct {
	secrets *redact.Redactor
	known   []knownName // longest first
	keep    map[string]bool
	seen    map[string]string
	count   map[string]int
}

type knownName struct {
	kind, text string
	expr       *regexp.Regexp
}

func newMarks(keep map[string]bool) *marks {
	return &marks{secrets: redact.New(nil), keep: keep, seen: map[string]string{}, count: map[string]int{}}
}

// name tells a value that must not appear, such as the name of a person.
func (m *marks) name(kind, text string) {
	text = strings.TrimSpace(text)
	if len([]rune(text)) < 2 || slices.ContainsFunc(m.known, func(k knownName) bool { return strings.EqualFold(k.text, text) }) {
		return
	}
	m.known = append(m.known, knownName{kind, text, regexp.MustCompile(`(?i)` + regexp.QuoteMeta(text))})
	slices.SortStableFunc(m.known, func(a, b knownName) int { return len(b.text) - len(a.text) })
}

// same gives several names of one thing the same mark.
func (m *marks) same(kind string, names ...string) {
	mark := ""
	for _, n := range names {
		if n = strings.TrimSpace(n); n == "" {
			continue
		}
		if mark == "" {
			mark = m.mark(kind, n)
		}
		m.seen[kind+"\x00"+strings.ToLower(n)] = mark
		m.name(kind, n)
	}
}

func (m *marks) mark(kind, text string) string {
	key := kind + "\x00" + strings.ToLower(text)
	if s := m.seen[key]; s != "" {
		return s
	}
	m.count[kind]++
	m.seen[key] = fmt.Sprintf("[%s %d]", kind, m.count[kind])
	return m.seen[key]
}

var (
	quoted   = regexp.MustCompile(`“[^”\n]{1,400}”`)
	mailAddr = regexp.MustCompile(`[\pL\pN._%+-]+@[\pL\pN-]+(\.[\pL\pN-]+)*`)
	macAddr  = regexp.MustCompile(`(?i)\b([0-9a-f]{2}:){5}[0-9a-f]{2}\b`)
	ipLike   = regexp.MustCompile(`(?i)[0-9a-f]*[:.][0-9a-f:.]*[0-9a-f:](%[a-z0-9]+)?`)
	hostLike = regexp.MustCompile(`[\pL\pN_]([\pL\pN_-]*[\pL\pN])?(\.[\pL\pN_]([\pL\pN_-]*[\pL\pN])?)+`)
	// A path may contain blanks. It ends where the sentence goes on.
	pathEnd = regexp.MustCompile(`: |:$|["'”)\]>]|, |;| [A-Za-z_]+=|\n| \[`)
	marked  = regexp.MustCompile(`\[(person|project|server|name|mail|address|path|hidden:) ?[^\]\n]*\]`)
)

// Paths that say something about NOVA and nothing about people.
var ownPaths = []string{"/usr/bin/", "/usr/sbin/", "/usr/lib/systemd/", "/usr/lib/nova/", "/run/nova/", "/var/lib/nova/", "/etc/nova/", "/run/systemd/"}

// Endings of names with a dot that are no addresses.
var notHosts = map[string]bool{"service": true, "socket": true, "timer": true, "slice": true, "scope": true, "target": true, "sock": true, "db": true, "json": true, "go": true, "conf": true, "key": true, "pub": true}

func (m *marks) clean(s string) string {
	s = m.secrets.Text(s)
	s = m.outside(s, func(t string) string {
		return quoted.ReplaceAllStringFunc(t, func(x string) string {
			in := strings.Trim(x, "“”")
			for _, k := range m.known {
				if strings.EqualFold(k.text, in) {
					return m.mark(k.kind, in)
				}
			}
			return m.mark("name", in)
		})
	})
	s = m.outside(s, func(t string) string {
		return mailAddr.ReplaceAllStringFunc(t, func(x string) string { return m.mark("mail", x) })
	})
	s = m.outside(s, m.paths)
	for _, k := range m.known {
		s = m.outside(s, func(t string) string { return k.replace(t, m.mark(k.kind, k.text)) })
	}
	s = m.outside(s, func(t string) string {
		return macAddr.ReplaceAllStringFunc(t, func(x string) string { return m.mark("address", x) })
	})
	s = m.outside(s, func(t string) string { return ipLike.ReplaceAllStringFunc(t, m.ip) })
	return m.outside(s, func(t string) string { return hostLike.ReplaceAllStringFunc(t, m.host) })
}

// outside applies fn to everything between marks that are already there.
func (m *marks) outside(s string, fn func(string) string) string {
	var b strings.Builder
	at := 0
	for _, l := range marked.FindAllStringIndex(s, -1) {
		b.WriteString(fn(s[at:l[0]]))
		b.WriteString(s[l[0]:l[1]])
		at = l[1]
	}
	b.WriteString(fn(s[at:]))
	return b.String()
}

func letter(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b >= 0x80
}

// replace changes whole words only: a person called "an" is not in "plan".
func (k knownName) replace(s, mark string) string {
	var b strings.Builder
	at := 0
	for _, l := range k.expr.FindAllStringIndex(s, -1) {
		if l[0] > 0 && letter(s[l[0]-1]) && letter(s[l[0]]) || l[1] < len(s) && letter(s[l[1]]) && letter(s[l[1]-1]) {
			continue
		}
		b.WriteString(s[at:l[0]] + mark)
		at = l[1]
	}
	return b.String() + s[at:]
}

func (m *marks) paths(s string) string {
	var b strings.Builder
	for {
		i := strings.IndexByte(s, '/')
		for i > 0 && letter(s[i-1]) { // "and/or", "text/html"
			n := strings.IndexByte(s[i+1:], '/')
			if n < 0 {
				i = -1
				break
			}
			i += n + 1
		}
		if i < 0 || i+1 >= len(s) {
			return b.String() + s
		}
		if i > 0 && (s[i-1] == '~' || s[i-1] == '.') {
			i--
		}
		b.WriteString(s[:i])
		s = s[i:]
		end := len(s)
		if l := pathEnd.FindStringIndex(s); l != nil {
			end = l[0]
		}
		p := s[:end]
		if own := slices.ContainsFunc(ownPaths, func(o string) bool { return strings.HasPrefix(p, o) }); own && !strings.Contains(p, "..") {
			b.WriteString(p)
		} else if strings.Trim(p, "/ ") == "" {
			b.WriteString(p)
		} else {
			b.WriteString(m.mark("path", p))
		}
		s = s[end:]
		if end == 0 {
			b.WriteString(s[:1])
			s = s[1:]
		}
	}
}

func (m *marks) ip(x string) string {
	tail := x
	for _, try := range []string{x, strings.TrimRight(x, ":."), ""} {
		if try == "" {
			break
		}
		host, port := try, ""
		if a, err := netip.ParseAddrPort(try); err == nil {
			host = a.Addr().String()
			port = try[strings.LastIndexByte(try, ':'):]
		}
		if a, err := netip.ParseAddr(host); err == nil {
			tail = x[len(try):]
			if a.IsLoopback() || a.IsUnspecified() {
				return x
			}
			return m.mark("address", a.String()) + port + tail
		}
	}
	return x
}

func (m *marks) host(x string) string {
	if m.keep[x] {
		return x
	}
	last := x[strings.LastIndexByte(x, '.')+1:]
	if notHosts[strings.ToLower(last)] || strings.Trim(last, "0123456789") == "" {
		return x
	}
	// Versions such as 1.2.3-beta.
	if x[0] >= '0' && x[0] <= '9' && strings.Count(x, ".") >= 1 && strings.Trim(strings.SplitN(x, ".", 3)[1], "0123456789") == "" {
		return x
	}
	return m.mark("address", x)
}
