package fields

import (
	"crypto/sha256"
	"encoding/base32"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Spot is a place in the code that an error trace names.
type Spot struct {
	File string `json:"file"`
	Line int    `json:"line"`
	In   string `json:"in,omitempty"` // the function
}

var spots = []*regexp.Regexp{
	regexp.MustCompile(`^\s*File "(?P<file>[^"]{1,500})", line (?P<line>\d{1,7})(?:, in (?P<in>.{1,200}))?`),                                       // Python
	regexp.MustCompile(`^\s*at (?:async )?(?:(?P<in>[^()]{1,200}) )?\(?(?:file://)?(?P<file>[^():]{1,500}):(?P<line>\d{1,7})(?::\d{1,7})?\)?\s*$`), // JavaScript
	regexp.MustCompile(`^\s*at (?P<in>[\w.$<>/@-]{1,300})\((?P<file>[\w$.-]{1,200}):(?P<line>\d{1,7})\)`),                                          // Java
	regexp.MustCompile(`^\s+(?P<file>/[^\s:]{1,500}\.go):(?P<line>\d{1,7})(?: \+0x[0-9a-f]+)?\s*$`),                                                // Go
	regexp.MustCompile(`^\s*#\d+ (?P<file>/[^()\s]{1,500})\((?P<line>\d{1,7})\)(?:: (?P<in>.{1,200}))?`),                                           // PHP
	regexp.MustCompile(`^\s*(?:from )?(?P<file>/?[\w./@-]{1,500}\.rb):(?P<line>\d{1,7})(?::in [` + "`" + `'](?P<in>[^']{1,200})')?`),               // Ruby
}

// Place reads the place in the code out of one line of a trace.
func Place(l string) (Spot, bool) {
	if len(l) > 1500 {
		return Spot{}, false
	}
	l = strings.TrimRight(l, "\r\n")
	for _, x := range spots {
		m := x.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		var s Spot
		for i, n := range x.SubexpNames() {
			switch n {
			case "file":
				s.File = m[i]
			case "line":
				s.Line, _ = strconv.Atoi(m[i])
			case "in":
				s.In = strings.TrimSpace(m[i])
			}
		}
		return s, true
	}
	return Spot{}, false
}

// foreign are parts of a path that hold the code of others.
var foreign = []string{"/node_modules/", "node:", "/site-packages/", "/dist-packages/", "/usr/lib/", "/usr/local/lib/", "/usr/local/go/", "/go/pkg/mod/", "/vendor/", "/gems/", "internal/", "<frozen", "<anonymous>"}

var foreignIn = []string{"java.", "javax.", "jdk.", "sun.", "org.springframework.", "org.apache.", "org.hibernate.", "kotlin.", "scala.", "io.netty."}

func own(s Spot) bool {
	for _, f := range foreign {
		if strings.Contains(s.File, f) || strings.HasPrefix(s.File, f) {
			return false
		}
	}
	for _, f := range foreignIn {
		if strings.HasPrefix(s.In, f) {
			return false
		}
	}
	return true
}

// nowish is only used to read and remove a time, never to tell one.
var nowish = time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)

// Problem is what stays of an error when everything that differs is removed.
type Problem struct {
	Key   string `json:"key"`
	Title string `json:"title"`
	Spot  *Spot  `json:"spot,omitempty"`
}

var (
	differs = regexp.MustCompile(`(?i)https?://[^\s"'<>]+` + // addresses
		`|[\w.+-]+@[\w-]+\.[\w.-]+` + // people
		`|[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}` +
		`|\b(?:\d{1,3}\.){3}\d{1,3}(?::\d+)?\b` +
		`|\[?\b(?:[0-9a-f]{1,4}:){3,7}[0-9a-f]{0,4}\b\]?(?::\d+)?` +
		`|0x[0-9a-f]+|\b[0-9a-f]{12,}\b` +
		`|(?:/[\w.@%+~-]+){2,}/?` + // files and paths
		`|\b\w*\d\w*\b`) // numbers and names with numbers
	quoted = regexp.MustCompile(`"(?:[^"\\]|\\.)*"|'[^'\s][^']*'|` + "`[^`]*`" + `|“[^”]*”`)
	runs   = regexp.MustCompile(`(?:…[\s,;]*){2,}`)
	pinned = regexp.MustCompile(`^(?:E[A-Z]{3,}\d*|[A-Z]{2,5}-?\d{3,5})$`)
	status = regexp.MustCompile(`^[45]\d\d$`)
	says   = regexp.MustCompile(`(?i)(?:status|code|http\S*|answered|returned|responded|response)\W{0,3}$`)
)

// Group finds the identity of an error (LOG-05). In a trace the place in the
// person's own code counts more than the words, because one mistake can carry
// different messages. fine keeps quoted names and numbers apart, for a group
// that people have split.
func Group(r *Reader, text string, fine bool) Problem {
	l, _ := r.Read(text)
	msg := l.Message
	if msg == "" {
		msg = l.get("error")
	}
	head, _, _ := strings.Cut(msg, "\n")
	trace := text
	if s := l.get("stack"); s != "" && !strings.Contains(text, "\n") {
		trace = strings.ReplaceAll(s, " ⏎ ", "\n")
	}
	lines := strings.Split(trace, "\n")
	var at *Spot
	python := strings.Contains(trace, "Traceback (most recent call last)")
	for _, x := range lines {
		s, ok := Place(x)
		if !ok {
			continue
		}
		if at == nil || own(s) && (!own(*at) || python) { // Python names the innermost place last
			at = &s
		}
	}
	if python {
		for i := len(lines) - 1; i > 0; i-- {
			if t := lines[i]; t != "" && t[0] != ' ' && t[0] != '\t' {
				if head == "" || strings.HasPrefix(head, "Traceback") {
					head = t
				}
				break
			}
		}
	}
	if m, ok := Time(head, nil, nowish); ok && m.From < 3 {
		head = strings.TrimLeft(head[m.To:], " ]-:")
	}
	title := pattern(head, false)
	p := Problem{Title: title, Spot: at}
	id := title
	if fine {
		id = pattern(head, true)
	} else if at != nil && own(*at) {
		kind, _, _ := strings.Cut(title, ":")
		id = kind + "\x00" + tail(at.File) + "\x00" + at.In
		if at.In == "" {
			id += strconv.Itoa(at.Line)
		}
	}
	h := sha256.Sum256([]byte(id))
	p.Key = strings.ToLower(base32.StdEncoding.EncodeToString(h[:15]))
	return p
}

// tail leaves out the folder of a release, which is another one every time.
func tail(p string) string {
	l := strings.Split(p, "/")
	return strings.Join(l[max(0, len(l)-3):], "/")
}

func pattern(s string, fine bool) string {
	if len(s) > 2000 {
		s = strings.ToValidUTF8(s[:2000], "")
	}
	if !fine {
		s = quoted.ReplaceAllString(s, "…")
		var b strings.Builder
		at := 0
		for _, m := range differs.FindAllStringIndex(s, -1) {
			b.WriteString(s[at:m[0]])
			at = m[1]
			w := s[m[0]:m[1]]
			// A status or a code says what happened.
			if pinned.MatchString(w) || status.MatchString(w) && says.MatchString(s[max(0, m[0]-20):m[0]]) {
				b.WriteString(w)
			} else {
				b.WriteString("…")
			}
		}
		b.WriteString(s[at:])
		s = b.String()
		s = runs.ReplaceAllString(s, "… ")
	}
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 300 {
		s = strings.ToValidUTF8(s[:300], "") + "…"
	}
	if s == "" {
		s = "…"
	}
	return s
}
