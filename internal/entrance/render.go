package entrance

import (
	"bytes"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/fault"
)

// Render turns a state that Check has accepted into the files of a web server.
// Their names are relative to the folder of the version, without folders above.
// Everything that the web server has to read matches Glob(kind); tables that a
// file names itself do not. The caller writes them to
// Root/versions/<number, 12 digits>/ and moves the link Root/current there. The
// text refers to Root/current, never to a version.
//
// No file of them is needed after the web server has read its settings: the
// processes that answer visitors have no rights in Root.
func Render(kind string, s *State, l Layout) (map[string][]byte, error) {
	out := map[string][]byte{}
	var err error
	switch kind {
	case Nginx:
		err = nginx(s, l, out)
	case Caddy:
		err = caddy(s, l, out)
	case Apache:
		err = apache(s, l, out)
	default:
		return nil, fault.New(501, "DOM-KIND", "NOVA can only look at this kind of web server.", "Use Caddy, nginx or Apache.")
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Include is the content of the one file (nginx, Apache) or the line (Caddy)
// that makes a web server read the folder. For nginx and Apache the file has to be
// the last one, because the first site of a port also answers for unknown names.
func Include(kind string, l Layout) []byte {
	const why = "# Written by NOVA. It reads the addresses that are managed there.\n"
	switch kind {
	case Nginx:
		return []byte(why + "include " + l.Glob(kind) + ";\n")
	case Apache:
		return []byte(why + "IncludeOptional " + l.Glob(kind) + "\n")
	case Caddy:
		global := ""
		if l.AdminSocket != "" {
			// Requests for names that no site has would each become a line in the journal.
			global = "{\n"
			if l.Global != "" {
				global += "\timport " + l.Global + "\n"
			}
			global += "\tadmin unix/" + l.AdminSocket + "\n\tlog {\n\t\toutput stderr\n\t\texclude http.log.access\n\t}\n}\n"
		}
		return []byte(global + "import " + l.Glob(kind) + " # added by NOVA\n")
	}
	return nil
}

const head = "# Written by NOVA. Changes made here are lost; use the application Addresses.\n"

// maxWord is the longest word that all web servers read in their settings.
const maxWord = 3900

// page collects lines. Every value from State goes through q.
type page struct {
	bytes.Buffer
	depth int
	err   error
}

// put writes a line. "{" at its end opens a block and "}" closes one.
func (p *page) put(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	if strings.HasPrefix(line, "}") || strings.HasPrefix(line, "</") {
		p.depth--
	}
	p.WriteString(strings.Repeat("\t", max(p.depth, 0)) + line + "\n")
	if strings.HasSuffix(line, "{") || strings.HasPrefix(line, "<") && !strings.HasPrefix(line, "</") {
		p.depth++
	}
}

// q quotes a value. Check has let only harmless characters through; this is the
// second lock on the same door.
func (p *page) q(s string) string {
	if strings.ContainsAny(s, "\"\\`${}\n\r\x00") || !utf8.ValidString(s) || len(s) > maxWord {
		p.fail("a value has characters with a meaning: " + strconv.Quote(clip(s, 100)))
		return `""`
	}
	return `"` + s + `"`
}

func (p *page) fail(m string) {
	if p.err == nil {
		p.err = fault.New(500, "DOM-RENDER", "The settings for the web server could not be written.", "Report this; nothing was changed.").WithDetail(m)
	}
}

// site is a Site with everything understood.
type site struct {
	*Site
	n       int // its number, for names inside of the settings
	lanes   []lane
	table   *table
	open    []rule
	secured bool // port 443 is open
	main    string
	other   []string // names that only lead to the main one
	names   []string // names that show the site
}

func understand(s *State) ([]*site, error) {
	var out []*site
	for i := range s.Sites {
		x, err := understandSite(&s.Sites[i], i)
		if err != nil {
			return nil, faultOf(err).With("site", s.Sites[i].ID)
		}
		out = append(out, x)
	}
	return out, nil
}

func understandSite(s *Site, n int) (*site, error) {
	x := &site{Site: s, n: n}
	if len(x.Names) == 0 || !idRule.MatchString(x.ID) || x.Certificate != "" && !idRule.MatchString(x.Certificate) {
		return nil, wrong("sites", "This address is not valid.")
	}
	for _, n := range x.Names {
		if err := s.nameFits(n); err != nil {
			return nil, wrong("names", err.Error())
		}
	}
	x.main, x.names, x.secured = x.Names[0], x.Names, x.Certificate != ""
	if x.ToMain {
		x.names, x.other = x.Names[:1], x.Names[1:]
	}
	var err error
	if x.lanes, err = lanes(x.Routes); err != nil {
		return nil, err
	}
	if x.table, err = readTable(x.Redirects); err != nil {
		return nil, err
	}
	if x.Gate != nil {
		for _, o := range x.Gate.Open {
			at, err := routeOf(o)
			if err != nil {
				return nil, wrong("open", err.Error())
			}
			x.open = append(x.open, at)
		}
	}
	return x, nil
}

// has compares the version of a web server.
func (l Layout) has(major, minor, patch int) bool {
	v := [3]int{}
	for i, part := range strings.SplitN(l.Version, ".", 3) {
		n := 0
		for _, c := range part {
			if c < '0' || c > '9' {
				break
			}
			n = n*10 + int(c-'0')
		}
		v[i] = n
	}
	return slices.Compare(v[:], []int{major, minor, patch}) >= 0
}

// port is ":8443" where it is not the usual one.
func (l Layout) port() string {
	if l.HTTPS == 443 {
		return ""
	}
	return ":" + strconv.Itoa(l.HTTPS)
}

// at are the lines of present sites for single addresses of one port.
func (l Layout) at(p *page, port int) []string {
	var out []string
	for _, a := range l.Addresses {
		x, err := netip.ParseAddrPort(a)
		if err != nil || x.Addr().Zone() != "" {
			p.fail("not an address with a port: " + a)
			return nil
		}
		if int(x.Port()) == port && !slices.Contains(out, x.String()) {
			out = append(out, x.String())
		}
	}
	return out
}

func (b Backend) at() string {
	return netip.AddrPortFrom(netip.MustParseAddr(b.Address), uint16(b.Port)).String()
}

// Fields of a request that say something about the visitor or the address and
// that applications believe. They are set from the connection, or cut. The
// last ones make some frameworks answer for another path than the one that the
// gate and the routes have seen.
var believed = []string{
	"X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-IP",
	"Forwarded", "X-Forwarded-Port", "X-Forwarded-Server", "X-Forwarded-Scheme", "X-Forwarded-Ssl", "X-Forwarded-Prefix", "X-Forwarded-Uri", "X-Forwarded-Method",
	"X-Forwarded-User", "X-Scheme", "X-Url-Scheme", "Front-End-Https", "X-Original-Forwarded-For", "X-Original-Host", "X-Host",
	"Proxy", "X-Original-URL", "X-Original-URI", "X-Rewrite-URL",
}

// Fields of the gate, as internal/preview/gate/fields.go names them. That
// package builds on this one, so a test compares both.
const (
	gateCheck   = "/check"
	gatePrefix  = "Nova-Gate-"
	gateSite    = gatePrefix + "Site"
	gateMethod  = gatePrefix + "Method"
	gateURI     = gatePrefix + "Uri"
	gateAddress = gatePrefix + "Address"
	gateToken   = gatePrefix + "Token"
	gateTo      = gatePrefix + "To"
)

var gateFields = []string{gateSite, gateMethod, gateURI, gateAddress, gateToken, gateTo}

// spellings are a name of a field with each mixture of - and _. Many
// applications read both as the same.
func spellings(names ...string) []string {
	var out []string
	for _, n := range names {
		all := []string{""}
		for _, c := range n {
			next := make([]string, 0, 2*len(all))
			for _, a := range all {
				next = append(next, a+string(c))
				if c == '-' {
					next = append(next, a+"_")
				}
			}
			all = next
		}
		out = append(out, all...)
	}
	return out
}

// answerFields are the fields that protect visitors (dom.standard-protection-headers).
// A field that the application sets itself always counts.
//
//	basic   for every application: no guessing of types, the full address of a
//	        page only to the same site, no frames on foreign pages
//	strict  for applications that use neither frames nor windows of other
//	        sites, camera, microphone and place; browsers also refuse to open the
//	        address without encryption for half a year, which cannot be called back
func answerFields(preset string) [][2]string {
	basic := [][2]string{
		{"X-Content-Type-Options", "nosniff"},
		{"Referrer-Policy", "strict-origin-when-cross-origin"},
		{"X-Frame-Options", "SAMEORIGIN"},
	}
	switch preset {
	case HeadersBasic:
		return basic
	case HeadersStrict:
		return append(basic, [][2]string{
			{"Strict-Transport-Security", "max-age=15768000"},
			{"Cross-Origin-Opener-Policy", "same-origin"},
			{"Permissions-Policy", "camera=(), geolocation=(), microphone=(), payment=(), usb=()"},
			{"X-Permitted-Cross-Domain-Policies", "none"},
		}...)
	}
	return nil
}

// html is a page without any character that means something in settings, so it
// can stand inside of them.
func html(title, text string, more ...string) string {
	var b strings.Builder
	esc := func(s string) {
		for _, c := range s {
			switch {
			case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == ' ' || c == ',' || c == '.':
				b.WriteRune(c)
			case c == '\n':
				b.WriteString("<br>")
			default:
				b.WriteString("&#" + strconv.Itoa(int(c)) + ";")
			}
		}
	}
	b.WriteString("<!doctype html><html><head><meta charset=utf-8><meta name=viewport content='width=device-width,initial-scale=1'><meta name=robots content=noindex><meta name=color-scheme content='light dark'><title>")
	esc(title)
	b.WriteString("</title></head><body style='font-family:system-ui,sans-serif;line-height:1.5;max-width:36rem;margin:15vh auto;padding:0 1.5rem'><h1 style='font-size:1.6rem'>")
	esc(title)
	b.WriteString("</h1><p>")
	esc(text)
	for _, m := range more {
		if m != "" {
			b.WriteString("</p><p>")
			esc(m)
		}
	}
	b.WriteString("</p></body></html>")
	return b.String()
}

func waiting() (page, again string) {
	return html("This address is being prepared", "It has no certificate for encrypted connections yet. Try again in a few minutes."), "120"
}

func closed() (page, again string) {
	return html("This page is protected", "It cannot be checked right now who you are. Try again in a few seconds."), "5"
}

// kindOf says in one letter how a redirect answers: a and b are permanent;
// b and d have a query of their own already.
func (e entry) kind() string {
	k := byte('c')
	if e.permanent {
		k = 'a'
	}
	if e.to.asks() {
		k++
	}
	return string(rune(k))
}
