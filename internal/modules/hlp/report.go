package hlp

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/catalog"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/upd"
	"github.com/nova-desktop/nova/internal/redact"
)

// A report (HLP-08) is only text. NOVA writes it, the person reads all of it,
// and sends it in their own browser or stores it as a file. Nothing here opens
// a connection.

// Place says where reports go. The owner of the project fills it in before the
// first public version, together with SECURITY.md. While a field is empty, the
// page offers the file and says why.
type Place struct {
	Issues string `json:"issues"` // address of the public list, as https://host/owner/name/issues
	Mail   string `json:"mail"`   // the private way for security holes
	Key    string `json:"key"`    // fingerprint of its key
}

var place Place

// ReportIn are the answers to the three questions.
type ReportIn struct {
	Kind     string `json:"kind"` // problem, idea, question, hole
	Did      string `json:"did"`
	Expected string `json:"expected"`
	Happened string `json:"happened"`
	Code     string `json:"code,omitempty"`
	Module   string `json:"module,omitempty"` // of the window
}

// Report is the finished text.
type Report struct {
	Title string `json:"title"`
	Text  string `json:"text"`
	// Hole tells that it is or looks like a security hole: it does not belong
	// in public. Because names the word.
	Hole    bool   `json:"hole"`
	Because string `json:"because,omitempty"`
	Place   Place  `json:"place"`
	// Search finds equal reports and Open begins a new one, both in the
	// person's own browser.
	Search string `json:"search,omitempty"`
	Open   string `json:"open,omitempty"`
	// Hidden counts the names, addresses and secrets that were replaced.
	Hidden int `json:"hidden"`
}

const (
	mostAnswer = 4000
	mostAttach = 5 << 20
)

// Words that are typical for a security hole.
var hole = regexp.MustCompile(`(?i)\b(security (hole|issue|bug|problem|flaw)|vulnerab\w*|exploit\w*|cve-\d+|bypass\w*|privilege escalation|become root without|injection|xss|csrf|ssrf|rce|remote code|path traversal|without (a |the |my )?(password|permission|signing in|login|logging in)|other (people|person|user)s?['’]?s? (files?|password|secrets?|data)|leak\w*|brute.?force|backdoor)\b`)

func (m *module) prepare(c *core.Ctx, in ReportIn) (Report, error) {
	out := Report{Place: place}
	if !slices.Contains([]string{"problem", "idea", "question", "hole"}, in.Kind) {
		return out, fault.Invalid("kind", "Choose a problem, an idea, a question or a security hole.")
	}
	for f, t := range map[string]string{"did": in.Did, "expected": in.Expected, "happened": in.Happened} {
		if utf8.RuneCountInString(t) > mostAnswer {
			return out, fault.Invalid(f, fmt.Sprintf("Enter at most %d characters.", mostAnswer))
		}
	}
	if strings.TrimSpace(in.Did+in.Expected+in.Happened) == "" {
		return out, fault.Invalid("did", "Answer at least one of the questions.")
	}
	in.Code = strings.ToUpper(strings.TrimSpace(in.Code))
	if _, ok := m.lib.codes[in.Code]; !ok && in.Code != "" {
		return out, fault.Invalid("code", "This is no error number of NOVA.")
	}
	if _, ok := catalog.Features[in.Module+"-01"]; in.Module != "" && !ok {
		return out, fault.Invalid("module", "This is no module of NOVA.")
	}
	x, err := m.cover(c)
	if err != nil {
		return out, err
	}
	did, expected, happened := x.clean(in.Did), x.clean(in.Expected), x.clean(in.Happened)
	out.Hidden = x.hidden
	out.Hole = in.Kind == "hole"
	if w := hole.FindString(in.Did + "\n" + in.Expected + "\n" + in.Happened); w != "" && !out.Hole {
		out.Hole, out.Because = true, x.clean(w)
	}

	asks := [3]string{"What did you do?", "What did you expect?", "What happened?"}
	switch in.Kind {
	case "idea":
		asks = [3]string{"What do you want to do?", "What should NOVA offer?", "What do you do today instead?"}
	case "question":
		asks = [3]string{"What do you want to do?", "What did you try?", "What is not clear?"}
	}
	var b strings.Builder
	for i, t := range []string{did, expected, happened} {
		if t != "" {
			fmt.Fprintf(&b, "### %s\n\n%s\n\n", asks[i], t)
		}
	}
	fmt.Fprintf(&b, "### Facts\n\n- NOVA: %s\n- System: %s, %s\n", m.k.Version, m.system, runtime.GOARCH)
	if in.Module != "" {
		fmt.Fprintf(&b, "- Part: %s\n", in.Module)
	}
	if in.Code != "" {
		fmt.Fprintf(&b, "- Error: %s\n", in.Code)
	}
	out.Text = b.String()

	line, _, _ := strings.Cut(cmp.Or(happened, did, expected), "\n")
	out.Title = shorten(line, 80)
	if in.Code != "" {
		out.Title = in.Code + ": " + out.Title
	}
	if place.Issues != "" && !out.Hole {
		out.Search = place.Issues + "?" + url.Values{"q": {cmp.Or(in.Code, out.Title)}}.Encode()
		q := url.Values{"title": {out.Title}, "body": {out.Text}}
		if out.Open = place.Issues + "/new?" + q.Encode(); len(out.Open) > 7000 { // longer addresses are refused
			q.Set("body", "")
			out.Open = place.Issues + "/new?" + q.Encode()
		}
	}
	return out, nil
}

// AttachIn names a package of facts that a person has read and stored
// (UPD-10).
type AttachIn struct {
	Name string `json:"name"`
}

func (in AttachIn) Object() core.Object {
	return core.Object{Kind: "facts", ID: in.Name, Name: in.Name}
}

// Attached is the package as it goes into the report.
type Attached struct {
	Name   string `json:"name"`
	Text   string `json:"text"`
	Hidden int    `json:"hidden"`
}

// attach gives the text of a package for a report. It is cleaned once more:
// what was added to this server since, and names of things that the package
// does not know, are replaced as well.
func (m *module) attach(c *core.Ctx, in AttachIn) (Attached, error) {
	f, ok := core.Use[upd.SupportFacts](m.k, "upd.facts")
	if !ok {
		return Attached{}, fault.Unavailable("support facts")
	}
	t, err := f.FactsText(c, in.Name)
	if err != nil {
		return Attached{}, err
	}
	if len(t.Text) > mostAttach {
		return Attached{}, fault.New(413, "HLP-ATTACH-LARGE", "This package is too large for a report.", "Collect it again for fewer hours.")
	}
	x, err := m.cover(c)
	if err != nil {
		return Attached{}, err
	}
	out := Attached{Name: in.Name, Text: x.clean(t.Text)}
	out.Hidden = x.hidden
	c.Note("size", len(out.Text))
	return out, nil
}

func systemName() string {
	b, _ := os.ReadFile("/etc/os-release")
	id, version := "", ""
	for l := range bytes.Lines(b) {
		k, v, _ := strings.Cut(strings.TrimSpace(string(l)), "=")
		switch v = strings.Trim(v, `"`); k {
		case "NAME":
			id = v
		case "VERSION_ID":
			version = v
		}
	}
	return strings.TrimSpace(cmp.Or(id, runtime.GOOS) + " " + version)
}

// cover replaces secrets, names, addresses and paths. Without the complete
// list of names it refuses: then nothing may count as clean.
type cover struct {
	secrets *redact.Redactor
	names   map[string]string // each name: its kind
	sorted  []string          // the longest first
	words   *regexp.Regexp
	marks   map[string]string
	count   map[string]int
	hidden  int
}

func (m *module) cover(ctx context.Context) (*cover, error) {
	x := &cover{secrets: redact.New(nil), names: map[string]string{}, marks: map[string]string{}, count: map[string]int{}}
	add := func(kind string, names ...string) {
		for _, n := range names {
			n = strings.TrimSpace(n)
			// Both spellings: small letters can have another length.
			for _, n := range []string{n, strings.ToLower(n)} {
				if utf8.RuneCountInString(n) > 1 && x.names[n] == "" {
					x.names[n] = kind
				}
			}
		}
	}
	if h, err := os.Hostname(); err == nil {
		short, _, _ := strings.Cut(h, ".")
		add("server", h, short)
	}
	if look, ok := core.Use[func() core.Data](m.k, "server.look"); ok {
		if s, ok := look()["name"].(string); ok {
			add("server", s)
		}
	}
	for _, q := range []struct{ table, kind, query string }{
		{"iam_identity", "person", `SELECT name, login, account FROM iam_identity`},
		{"prj_projects", "project", `SELECT name, '', '' FROM prj_projects`},
	} {
		var n int
		if err := m.k.DB().QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`, q.table).Scan(&n); err != nil {
			return nil, err
		}
		if n == 0 {
			continue
		}
		rows, err := m.k.DB().QueryContext(ctx, q.query)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var a, b, c string
			if err = rows.Scan(&a, &b, &c); err != nil {
				break
			}
			add(q.kind, a, b, c)
			add(q.kind, strings.Fields(a)...) // the first name alone is a name as well
		}
		if err = errors.Join(err, rows.Err(), rows.Close()); err != nil {
			return nil, err
		}
	}
	for _, kind := range []string{"container", "app", "database", "address", "secret", "store-app"} {
		for _, o := range m.k.Listed(ctx, kind) {
			add(kind, o.Name)
		}
	}
	// The longest one first, so that "shop-test" is not taken for "shop".
	x.sorted = slices.SortedFunc(maps.Keys(x.names), func(a, b string) int { return cmp.Or(len(b)-len(a), strings.Compare(a, b)) })
	l := make([]string, len(x.sorted))
	for i, n := range x.sorted {
		l[i] = regexp.QuoteMeta(n)
	}
	if len(l) > 0 {
		x.words = regexp.MustCompile(`(?i)` + strings.Join(l, "|"))
	}
	return x, nil
}

var (
	done     = regexp.MustCompile(`\[[a-z-]+(?: \d+|: [^\]\n]*)\]`) // a mark
	mailLike = regexp.MustCompile(`[\pL\pN._%+-]+@[\pL\pN-]+(?:\.[\pL\pN-]+)*`)
	webLike  = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s"'<>\x60)\]]+`)
	ipLike   = regexp.MustCompile(`(?i)\b(?:\d{1,3}(?:\.\d{1,3}){3}|[0-9a-f]{0,4}(?::[0-9a-f]{0,4}){2,7})(?:/\d{1,3})?`)
	macLike  = regexp.MustCompile(`(?i)\b(?:[0-9a-f]{2}:){5}[0-9a-f]{2}\b`)
	hostLike = regexp.MustCompile(`(?i)\b(?:[\pL\pN_](?:[\pL\pN_-]*[\pL\pN])?\.)+\pL[\pL\pN-]*[\pL\pN]`)
	pathLike = regexp.MustCompile(`(^|[\s"'=(:,<>\x60“‘])(~?/[^\s"'<>\x60:;,)”’]+(?:/[^\s"'<>\x60:;,)”’]*)*)`)
)

// Paths of NOVA itself and the usual places of programs say nothing about
// people.
var plain = []string{"/usr/bin/", "/usr/sbin/", "/usr/lib/systemd/", "/usr/lib/nova/", "/run/nova/", "/var/lib/nova/", "/etc/nova/", "/run/systemd/"}

// Endings that make a word with a dot a file of a program and no address.
var file = regexp.MustCompile(`(?i)\.(service|socket|timer|slice|scope|target|mount|sock|db|json|go|conf|key|pub|txt|log|yml|yaml|toml|js|ts|tsx|py|sh|css|html|md|ini|cfg|lock|php|rb|rs|sql|xml)$`)

func (x *cover) clean(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(s, ""), "\r\n", "\n"))
	if t := x.secrets.Text(s); t != s {
		x.hidden++
		s = t
	}
	every := func(r *regexp.Regexp, fn func(string) string) {
		s = outside(s, func(t string) string { return r.ReplaceAllStringFunc(t, fn) })
	}
	mark := func(kind string) func(string) string {
		return func(v string) string { return x.mark(kind, v) }
	}
	every(webLike, mark("address"))
	every(mailLike, mark("mail"))
	s = outside(s, func(t string) string {
		return pathLike.ReplaceAllStringFunc(t, func(v string) string {
			g := pathLike.FindStringSubmatch(v)
			if !strings.Contains(g[2], "..") && slices.ContainsFunc(plain, func(p string) bool { return strings.HasPrefix(g[2], p) }) || strings.Trim(g[2], "/~") == "" {
				return v
			}
			return g[1] + x.mark("path", g[2])
		})
	})
	if x.words != nil {
		s = outside(s, x.named)
	}
	every(macLike, mark("address"))
	every(ipLike, func(v string) string {
		host, _, _ := strings.Cut(v, "/")
		if a, err := netip.ParseAddr(host); err != nil || a.IsLoopback() || a.IsUnspecified() {
			return v
		}
		return x.mark("address", v)
	})
	every(hostLike, func(v string) string {
		if file.MatchString(v) || x.ours(v) {
			return v
		}
		return x.mark("address", v)
	})
	return s
}

// ours tells whether a word with dots is a name out of NOVA itself, such as a
// setting or an action.
func (x *cover) ours(v string) bool {
	_, set := catalog.Settings[v]
	return set || commands[v] != nil
}

func (x *cover) mark(kind, v string) string {
	key := kind + "\x00" + strings.ToLower(v)
	if x.marks[key] == "" {
		x.count[kind]++
		x.hidden++
		x.marks[key] = fmt.Sprintf("[%s %d]", kind, x.count[kind])
	}
	return x.marks[key]
}

// named replaces names as whole words: a person called "an" is not in "plan".
func (x *cover) named(s string) string {
	var b strings.Builder
	at := 0
	for at < len(s) {
		l := x.words.FindStringIndex(s[at:])
		if l == nil {
			break
		}
		from := at + l[0]
		n := x.at(s, from)
		if n == 0 { // only a part of a word
			_, n = utf8.DecodeRuneInString(s[from:])
			b.WriteString(s[at : from+n])
		} else {
			v := s[from : from+n]
			b.WriteString(s[at:from] + x.mark(cmp.Or(x.names[v], x.names[strings.ToLower(v)], "name"), v))
		}
		at = from + n
	}
	return b.String() + s[at:]
}

// at is the length of the longest name that stands at a place as a whole word.
func (x *cover) at(s string, from int) int {
	before, _ := utf8.DecodeLastRuneInString(s[:from])
	first, _ := utf8.DecodeRuneInString(s[from:])
	if from > 0 && wordly(before) && wordly(first) {
		return 0
	}
	for _, n := range x.sorted {
		to := from + len(n)
		if to > len(s) || !strings.EqualFold(s[from:to], n) {
			continue
		}
		last, _ := utf8.DecodeLastRuneInString(s[:to])
		after, _ := utf8.DecodeRuneInString(s[to:])
		if to == len(s) || !wordly(after) || !wordly(last) {
			return len(n)
		}
	}
	return 0
}

func wordly(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r >= 0x80 && r != '“' && r != '”' && r != '’' && r != '‘' && r != '…' && r != '–'
}

// outside applies fn between the marks that are already there.
func outside(s string, fn func(string) string) string {
	var b strings.Builder
	at := 0
	for _, l := range done.FindAllStringIndex(s, -1) {
		b.WriteString(fn(s[at:l[0]]) + s[l[0]:l[1]])
		at = l[1]
	}
	return b.String() + fn(s[at:])
}
