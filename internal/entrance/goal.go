package entrance

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

const maxTo = 1500 // bytes of the place where a redirect leads, encoded

const restMark = "{rest}"

// goal is where a redirect leads, in the characters of an address.
type goal struct {
	origin string // "https://new.example", or "" for the same name
	head   string // path (and query) before {rest}
	rest   bool
	tail   string // after {rest}
}

func (g goal) String() string {
	if g.rest {
		return g.origin + g.head + restMark + g.tail
	}
	return g.origin + g.head
}

func (g goal) asks() bool { return strings.Contains(g.head+g.tail, "?") }

// at is the address for a visitor. The query that came along is kept.
func (g goal) at(rest, query string) string {
	s := g.origin + g.head
	if g.rest {
		s += rest + g.tail
	}
	switch {
	case query == "":
	case g.asks():
		s += "&" + query
	default:
		s += "?" + query
	}
	return s
}

// readGoal understands Redirect.To and Target.To. from is the rule that leads
// there; {rest} is only possible if it leaves something open.
func readGoal(to string, from rule) (goal, error) {
	var g goal
	if strings.HasPrefix(to, "http://") || strings.HasPrefix(to, "https://") {
		scheme, rest, _ := strings.Cut(to, "://")
		i := strings.IndexAny(rest, "/?")
		if i < 0 {
			i = len(rest)
		}
		host, port, withPort := strings.Cut(rest[:i], ":")
		if withPort {
			if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
				return g, errors.New("The port in this address is not valid.")
			}
			port = ":" + port
		}
		name, err := ASCII(host)
		if err != nil {
			return g, err
		}
		g.origin, to = scheme+"://"+name+port, rest[i:]
		if !strings.HasPrefix(to, "/") {
			to = "/" + to
		}
	} else if !strings.HasPrefix(to, "/") || strings.HasPrefix(to, "//") {
		return g, errors.New("Enter a full address with https://, or a path that begins with one /.")
	}
	g.head, g.tail, g.rest = strings.Cut(to, restMark)
	if g.rest {
		switch {
		case from.pattern && (!from.star || strings.Contains(from.path, "*")):
			return g, errors.New("{rest} needs a rule with one * at its end.")
		case !from.pattern && from.path == "":
			return g, errors.New("{rest} needs a rule with one * at its end.")
		case !strings.HasPrefix(g.head, "/"):
			return g, errors.New("{rest} belongs behind the first / of the address.")
		case g.origin == "" && g.head == "/" && from.pattern && !strings.HasSuffix(from.path, "/"):
			// "/old*" to "/{rest}" would make "//other.example" of "/old/other.example".
			return g, errors.New("With {rest} right after the first /, the rule has to end with /*.")
		}
	}
	var err error
	if g.head, err = address(g.head); err != nil {
		return g, err
	}
	if g.tail, err = address(g.tail); err != nil {
		return g, err
	}
	if strings.Count(g.head+g.tail, "?") > 1 {
		return g, errors.New("This address has two question marks.")
	}
	if path, _, _ := strings.Cut(g.head+"x"+g.tail, "?"); evil.MatchString(path) || g.origin == "" && strings.HasPrefix(path, "//") {
		return g, errors.New("The path of this address has a part that is only dots, or is not valid.")
	}
	if len(g.String()) > maxTo {
		return g, fmt.Errorf("This address is longer than %d characters.", maxTo)
	}
	return g, nil
}

// address encodes letters of other languages and refuses everything that has a
// meaning elsewhere.
func address(s string) (string, error) {
	const plain = "-._~!*(),:@&=+/?"
	var b strings.Builder
	for i, c := range s {
		switch {
		case c < 0x80 && (c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || strings.ContainsRune(plain, c)):
			b.WriteRune(c)
		case c == '%':
			if i+2 >= len(s) || unhex(s[i+1]) < 0 || unhex(s[i+2]) < 0 {
				return "", errors.New("A percent sign in this address is not followed by a valid code.")
			}
			b.WriteByte('%')
		case c == '#':
			return "", errors.New("A redirect cannot lead to a place inside of a page (#).")
		case c == ' ' || c >= 0x80 && c != unicode.ReplacementChar && unicode.IsPrint(c):
			b.WriteString(encode(string(c)))
		default:
			return "", fmt.Errorf("The character %q has to be percent-encoded here.", c)
		}
	}
	return b.String(), nil
}
