package entrance

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// How paths are compared.
//
// Web servers and applications do not agree on what "/a//b", "/%61/b" or
// "/a/%2e%2e/b" mean, and each difference is a way around a longer route or the
// gate. So all three web servers and Match follow the same rule here:
//
//   - A path with a part "." or "..", also in disguise, with control
//     characters or with letters that have to be encoded in an address is
//     refused with 400. Browsers never send one.
//   - The rest is decoded once, repeated slashes count as one, and this form
//     decides. An encoded slash counts as a slash.
//   - The application receives the path exactly as it was sent.
//   - A path that applications may still read in another way (";", a doubled
//     slash, an encoded slash, dot, percent sign or backslash) never counts as
//     an open path of the gate.
//
// The expressions mean the same in Go (Caddy) and PCRE (nginx, Apache). They
// are written without backslashes and without {n}, which mean something in the
// settings of the web servers.
const (
	shapeExpr = `^/[][A-Za-z0-9._~!$&'()*+,;=:@%/-]*(?:[?]|$)`
	evilExpr  = `^[^?]*(?:%[01]|%7[Ff]|(?:/|%2[Ff])(?:[.]|%2[Ee])(?:[.]|%2[Ee])?(?:/|;|[?]|%2[Ff]|%3[Bb]|$))`
	oddExpr   = `^[^?]*(?:;|//|%2[EeFf5]|%5[Cc]|%3[Bb])`
	slashExpr = `(?:/|%2[Ff])+`
)

const (
	maxPath = 500 // bytes of a path in the state, decoded
	// maxRule is for routes, open paths and patterns. They become expressions
	// many times as long, and nginx reads no word of more than 4096 bytes.
	maxRule = 250
)

var (
	shape = regexp.MustCompile(shapeExpr)
	evil  = regexp.MustCompile(evilExpr)
	odd   = regexp.MustCompile(oddExpr)
)

// canon is the form of a request that decides, or false if it is refused.
// raw is the path with its query.
func canon(raw string) (string, bool) {
	p, _, _ := strings.Cut(raw, "?")
	if !harmless(p) && (!shape.MatchString(raw) || evil.MatchString(raw)) {
		return "", false
	}
	d, ok := decode(p)
	if !ok {
		return "", false
	}
	return merge(d), true
}

// harmless is a quick yes for usual paths; the expressions decide about the rest.
func harmless(p string) bool {
	if p == "" || p[0] != '/' {
		return false
	}
	for i := range len(p) {
		c := p[i]
		switch {
		case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '/':
		case c == '.':
			if p[i-1] == '/' {
				return false
			}
		case c == '%':
			if i+1 == len(p) || p[i+1] <= '3' || p[i+1] == '7' {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func merge(p string) string {
	if !strings.Contains(p, "//") {
		return p
	}
	b := make([]byte, 0, len(p))
	for i := range len(p) {
		if p[i] != '/' || i == 0 || p[i-1] != '/' {
			b = append(b, p[i])
		}
	}
	return string(b)
}

func decode(p string) (string, bool) {
	if strings.IndexByte(p, '%') < 0 {
		return p, true
	}
	b := make([]byte, 0, len(p))
	for i := 0; i < len(p); i++ {
		if p[i] != '%' {
			b = append(b, p[i])
			continue
		}
		if i+2 >= len(p) {
			return "", false
		}
		h, l := unhex(p[i+1]), unhex(p[i+2])
		if h < 0 || l < 0 {
			return "", false
		}
		b = append(b, byte(h<<4|l))
		i += 2
	}
	return string(b), true
}

func unhex(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}

// rule is a path of the state in its decoded form.
type rule struct {
	path string // without * at the end
	star bool   // something may follow path (patterns only)
	// Pattern: * stands for any characters. There is at most one inside, and
	// one at the end, so that no request can make a comparison slow.
	pattern bool
}

// refusedInPath have a meaning in the settings of a web server, or in an address.
const refusedInPath = "\"'`\\${}<>#?%;|^[]"

var errPath = errors.New("A path begins with / and has no query.")

// readPath understands what people write and what State holds: with letters
// of any language, or percent-encoded.
func readPath(s string) (rule, error) {
	if !strings.HasPrefix(s, "/") {
		return rule{}, errPath
	}
	if strings.ContainsAny(s, "?#") {
		return rule{}, errPath
	}
	d, ok := decode(s)
	if !ok || !utf8.ValidString(d) {
		return rule{}, errors.New("A percent sign in this path is not followed by a valid code.")
	}
	if strings.Count(d, "*") != strings.Count(s, "*") {
		return rule{}, errors.New("The character * cannot be part of a path.")
	}
	if len(d) > maxPath {
		return rule{}, fmt.Errorf("This path is longer than %d bytes.", maxPath)
	}
	for _, c := range d {
		if strings.ContainsRune(refusedInPath, c) || c != ' ' && !unicode.IsPrint(c) || c == utf8.RuneError {
			return rule{}, fmt.Errorf("The character %q cannot be used in a path here.", c)
		}
	}
	if strings.Contains(d, "//") {
		return rule{}, errors.New("This path has two slashes in a row.")
	}
	for part := range strings.SplitSeq(d, "/") {
		if part == "." || part == ".." {
			return rule{}, errors.New("This path has a part that is only dots.")
		}
	}
	r := rule{path: d}
	if strings.Contains(d, "*") {
		if len(d) > maxRule {
			return rule{}, fmt.Errorf("This pattern is longer than %d bytes.", maxRule)
		}
		r.pattern = true
		r.path = strings.TrimRight(d, "*")
		r.star = r.path != d
		if strings.Count(r.path, "*") > 1 {
			return rule{}, errors.New("A pattern can have one * inside and one at its end.")
		}
	}
	return r, nil
}

// routeOf is the meaning of Route.Path and Gate.Open. "/api/" and "/api/*" are the
// beginning "/api", which also matches "/api" itself.
func routeOf(s string) (rule, error) {
	r, err := readPath(s)
	if err != nil {
		return r, err
	}
	if len(r.path) > maxRule {
		return r, fmt.Errorf("This path is longer than %d bytes.", maxRule)
	}
	if !strings.Contains(r.path, "*") && (!r.pattern || strings.HasSuffix(r.path, "/")) {
		r = rule{path: strings.TrimSuffix(r.path, "/")}
		if r.path == "" {
			r.path = "/"
		}
	}
	return r, nil
}

// weight orders routes: the number of characters that have to be there.
func (r rule) weight() int { return len(strings.Replace(r.path, "*", "", 1)) }

func (r rule) String() string {
	if r.star {
		return r.path + "*"
	}
	return r.path
}

// matches tells whether a decoded path belongs to a route.
func (r rule) matches(p string) bool {
	if !r.pattern {
		return r.path == "/" || strings.HasPrefix(p, r.path) && (len(p) == len(r.path) || p[len(r.path)] == '/')
	}
	a, b, inner := strings.Cut(r.path, "*")
	if !strings.HasPrefix(p, a) {
		return false
	}
	switch rest := p[len(a):]; {
	case !inner:
		return r.star || rest == ""
	case r.star:
		return strings.Contains(rest, b)
	default:
		return strings.HasSuffix(rest, b)
	}
}

// expr is the same as matches, for decoded paths.
func (r rule) expr() string {
	if !r.pattern {
		if r.path == "/" {
			return "^/"
		}
		return "^" + literal(r.path) + "(?:/|$)"
	}
	a, b, inner := strings.Cut(r.path, "*")
	e := "^" + literal(a)
	if inner {
		e += ".*" + literal(b)
	}
	if !r.star {
		e += "$"
	}
	return e
}

// literal makes an expression for text that readPath accepted.
func literal(s string) string {
	var b strings.Builder
	for i := range len(s) {
		switch c := s[i]; c {
		case '.', '+', '(', ')', '*':
			b.WriteString("[" + s[i:i+1] + "]")
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// disguised is an expression for all ways in which a decoded text may be sent.
func disguised(s string) string {
	var b strings.Builder
	for i := range len(s) {
		c := s[i]
		if c == '/' {
			b.WriteString(slashExpr)
			continue
		}
		code := hexClass(c>>4) + hexClass(c&15)
		switch {
		case c >= 0x80 || c == ' ':
			b.WriteString("%" + code)
		default:
			b.WriteString("(?:" + literal(string(rune(c))) + "|%" + code + ")")
		}
	}
	return b.String()
}

func hexClass(n byte) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return "[" + string(rune('A'+n-10)) + string(rune('a'+n-10)) + "]"
}

// restExpr finds in a request what follows a beginning (without the slash in
// between), or what a * at the end stands for. It needs a request that matches.
func (r rule) restExpr() string {
	switch {
	case r.pattern:
		return "^" + disguised(r.path) + "([^?]*)"
	case r.path == "/":
		return "^" + slashExpr + "([^?]*)"
	}
	return "^" + disguised(r.path) + "(?:" + slashExpr + "([^?]*))?(?:[?]|$)"
}

// rest is the same as restExpr. It walks, as compiling an expression for each
// of 50,000 entries would be slow.
func (r rule) rest(raw string) string {
	raw, _, _ = strings.Cut(raw, "?")
	i := 0
	slash := func() bool {
		n := i
		for i < len(raw) && (raw[i] == '/' || len(raw) > i+2 && raw[i] == '%' && raw[i+1] == '2' && raw[i+2]|0x20 == 'f') {
			if raw[i] == '%' {
				i += 2
			}
			i++
		}
		return i > n
	}
	for j := range len(r.path) {
		switch {
		case r.path[j] == '/':
			slash()
		case i < len(raw) && raw[i] == '%':
			i += 3
		default:
			i++
		}
	}
	if !r.pattern {
		slash()
	}
	return raw[min(i, len(raw)):]
}

// encode writes a decoded path as it belongs into an address.
func encode(p string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := range len(p) {
		c := p[i]
		if c <= ' ' || c >= 0x7f || strings.IndexByte("\"'`\\${}<>#?%;|^[]", c) >= 0 {
			b.Write([]byte{'%', hex[c>>4], hex[c&15]})
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}
