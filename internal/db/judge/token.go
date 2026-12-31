package judge

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/db"
)

// TextMax is the longest text that is taken apart.
const TextMax = 16 << 20

// Error is a text that cannot be taken apart, with the place.
type Error struct {
	Pos  int // byte in the text, from 0
	Line int // from 1
	Msg  string
}

func (e *Error) Error() string { return fmt.Sprintf("line %d: %s", e.Line, e.Msg) }

func failAt(text string, pos int, msg string) *Error {
	pos = min(pos, len(text))
	return &Error{Pos: pos, Line: 1 + strings.Count(text[:pos], "\n"), Msg: msg}
}

type class uint8

const (
	tEnd     class = iota
	tWord          // bare; a is its first letter, b its length up to 255
	tName          // in the quotes of names
	tDouble        // "…" in MySQL: a text, or a name with ANSI_QUOTES
	tText          // a literal text
	tNumber        // a literal number
	tInput         // :name, a named input of a person
	tSlot          // the database's own placeholder: $1, ?
	tVar           // @x, @@x
	tSign          // with its first two bytes in a and b
	tComment       // says nothing to the database
	tOpen          // /*! begins a comment that MySQL executes; a is '?' if it depends on the version
	tClose         // and its end
	tOdd           // U&"…": a name written with codes, not worth decoding
)

type token struct {
	start, end int32
	class      class
	a, b       byte
}

// is tells whether the token is a sign of one or two bytes.
func (t token) is(sign string) bool {
	return t.class == tSign && t.a == sign[0] && (len(sign) == 1 && t.b == 0 || len(sign) == 2 && t.b == sign[1])
}

// low is a word in small letters, a sign, or the name of a placeholder or
// variable without its mark.
func (t token) low(src string) string {
	raw := src[t.start:t.end]
	switch t.class {
	case tWord:
		return lower(raw)
	case tVar:
		return lower(strings.TrimLeft(raw, "@"))
	case tInput:
		return raw[1:]
	case tSign:
		return raw
	}
	return ""
}

// same compares a word of a text with one in small letters.
func same(raw, low string) bool {
	if len(raw) != len(low) {
		return false
	}
	for i := 0; i < len(raw); i++ {
		if c := raw[i]; c != low[i] && (c < 'A' || c > 'Z' || c|0x20 != low[i]) {
			return false
		}
	}
	return true
}

// lexer cuts a text into tokens exactly where the database would. It follows
// the settings every session of NOVA has: standard_conforming_strings=on in
// PostgreSQL, neither NO_BACKSLASH_ESCAPES nor ANSI_QUOTES in MySQL, UTF-8.
type lexer struct {
	kind    string
	mysql   bool // or MariaDB
	src     string
	at      int
	prev    token  // the last one that is no comment
	groups  []byte // open brackets of PostgreSQL: ( a(rray) s(ubscript)
	depends bool   // the last executed comment depends on the version
	exec    int    // where the executed comment ends, 0 outside of one
}

func newLexer(kind, text string) (*lexer, error) {
	l := &lexer{kind: kind, src: text, mysql: kind == db.MySQL || kind == db.MariaDB}
	if !l.mysql && kind != db.Postgres && kind != db.SQLite {
		return nil, fmt.Errorf("judge: unknown kind of database %q", kind)
	}
	if len(text) > TextMax {
		return nil, &Error{Line: 1, Msg: "The text is too long to be checked."}
	}
	// PostgreSQL and SQLite stop reading at a NUL: what follows would be judged
	// but not executed, or the other way round.
	if i := strings.IndexByte(text, 0); i >= 0 {
		return nil, failAt(text, i, "There is an invisible NUL character here.")
	}
	if !utf8.ValidString(text) {
		i := 0
		for i < len(text) {
			r, n := utf8.DecodeRuneInString(text[i:])
			if r == utf8.RuneError && n == 1 {
				break
			}
			i += n
		}
		return nil, failAt(text, i, "There are bytes here that are not UTF-8.")
	}
	return l, nil
}

func isSpace(c byte) bool { return c == ' ' || c >= '\t' && c <= '\r' }
func isDigit(c byte) bool { return c >= '0' && c <= '9' }
func isAlpha(c byte) bool { return c|0x20 >= 'a' && c|0x20 <= 'z' || c == '_' || c >= 0x80 }
func isPart(c byte) bool  { return isAlpha(c) || isDigit(c) || c == '$' }

// lower changes only A to Z. Databases do the same for their words, so a
// Kelvin sign is not a k.
func lower(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' {
			b := []byte(s)
			for ; i < len(b); i++ {
				if b[i] >= 'A' && b[i] <= 'Z' {
					b[i] += 'a' - 'A'
				}
			}
			return string(b)
		}
	}
	return s
}

// peek is the byte n places ahead, 0 behind the end.
func (l *lexer) peek(n int) byte {
	if l.at+n < len(l.src) {
		return l.src[l.at+n]
	}
	return 0
}

// next returns the next token, comments included, and tEnd at the end.
func (l *lexer) next() (token, error) {
	for l.at < len(l.src) && isSpace(l.src[l.at]) {
		l.at++
	}
	start := l.at
	if start >= len(l.src) {
		return token{start: int32(start), end: int32(start)}, nil
	}
	if l.exec > 0 && start == l.exec {
		l.at, l.exec = start+2, 0
		return token{start: int32(start), end: int32(l.at), class: tClose}, nil
	}
	c, err := l.read()
	if err != nil {
		return token{}, err
	}
	if l.exec > 0 && l.at > l.exec {
		// A server that skips the comment would end it earlier than one that
		// executes it.
		return token{}, failAt(l.src, start, "This quote or comment reaches over the end of the comment around it.")
	}
	t := token{start: int32(start), end: int32(l.at), class: c}
	switch c {
	case tSign:
		if t.a = l.src[start]; l.at > start+1 {
			t.b = l.src[start+1]
		}
	case tWord: // so that most comparisons need no look at the text
		t.a, t.b = l.src[start]|0x20, byte(min(l.at-start, 255))
	case tOpen:
		if l.depends {
			t.a = '?'
		}
	}
	if c != tComment && c != tOpen {
		l.prev = t
	}
	return t, nil
}

func (l *lexer) read() (class, error) {
	start, c := l.at, l.src[l.at]
	pg, lite := l.kind == db.Postgres, l.kind == db.SQLite
	switch {
	case c == '-' && l.peek(1) == '-' && (!l.mysql || l.peek(2) <= ' ' || l.peek(2) == 0x7f):
		return l.line()
	case c == '#' && l.mysql:
		return l.line()
	case c == '/' && l.peek(1) == '*':
		return l.comment()
	case c == '\'':
		return l.quote(tText, '\'', l.mysql)
	case c == '"' && l.mysql:
		return l.quote(tDouble, '"', true)
	case c == '"':
		return l.quote(tName, '"', false)
	case c == '`' && !pg:
		return l.quote(tName, '`', false)
	case c == '[' && lite:
		n := strings.IndexByte(l.src[start:], ']')
		if n < 0 {
			return 0, failAt(l.src, start, "This bracket is not closed.")
		}
		l.at += n + 1
		return tName, nil
	case isDigit(c), c == '.' && isDigit(l.peek(1)) && !l.touchesName():
		return l.number()
	case isAlpha(c), c == '$' && l.mysql:
		return l.word()
	case c == '$' && pg:
		return l.dollar()
	case c == '?' && !pg:
		for l.at++; lite && isDigit(l.peek(0)); l.at++ {
		}
		return tSlot, nil
	case c == ':':
		return l.colon()
	case c == '@' && l.mysql:
		for l.at++; l.peek(0) == '@'; l.at++ {
		}
		for isPart(l.peek(0)) || l.peek(0) == '.' {
			l.at++
		}
		return tVar, nil
	case (c == '@' || c == '$') && lite:
		return l.liteSlot(tSlot)
	}
	return l.sign()
}

// touchesName tells whether the last token is a name that ends right here.
func (l *lexer) touchesName() bool {
	switch l.prev.class {
	case tWord, tName, tDouble, tNumber:
		return int(l.prev.end) == l.at
	}
	return false
}

// line is a comment up to the end of the line. For PostgreSQL a carriage
// return ends it too, for the others only a line feed does.
func (l *lexer) line() (class, error) {
	for l.at < len(l.src) && l.src[l.at] != '\n' && (l.kind != db.Postgres || l.src[l.at] != '\r') {
		l.at++
	}
	return tComment, nil
}

func (l *lexer) comment() (class, error) {
	start := l.at
	if l.exec > 0 {
		return 0, failAt(l.src, start, "A comment inside of a comment that is executed cannot be checked.")
	}
	if l.mysql && (l.peek(2) == '!' || l.peek(2) == 'M' && l.peek(3) == '!') {
		return l.executed()
	}
	depth := 0
	for l.at < len(l.src) {
		switch {
		case l.src[l.at] == '/' && l.peek(1) == '*' && (depth == 0 || l.kind == db.Postgres):
			depth++
			l.at += 2
		case l.src[l.at] == '*' && l.peek(1) == '/':
			depth--
			l.at += 2
			if depth == 0 {
				return tComment, nil
			}
		default:
			l.at++
		}
	}
	if l.kind == db.SQLite {
		return tComment, nil // SQLite closes it at the end
	}
	return 0, failAt(l.src, start, "This comment is not closed.")
}

// executed is /*! or /*M!. The server runs what is inside, with a number only
// from that version on.
func (l *lexer) executed() (class, error) {
	start := l.at
	l.depends = false
	l.at += 3
	if l.src[l.at-1] == 'M' {
		l.at++
		if l.kind == db.MySQL {
			l.depends = true // for MySQL it is a plain comment, for MariaDB not
		}
	}
	n := 0
	for isDigit(l.peek(n)) {
		n++
	}
	if n > 0 {
		l.depends = true
		if n != 5 && n != 6 {
			return 0, failAt(l.src, start, "The version in this comment cannot be read.")
		}
		l.at += n
	}
	end := strings.Index(l.src[l.at:], "*/")
	if end < 0 {
		return 0, failAt(l.src, start, "This comment is not closed.")
	}
	l.exec = l.at + end
	return tOpen, nil
}

// quote reads up to the closing quote; a doubled one belongs to the text.
func (l *lexer) quote(c class, q byte, escapes bool) (class, error) {
	start := l.at
	for l.at++; l.at < len(l.src); l.at++ {
		switch b := l.src[l.at]; {
		case b == '\\' && escapes:
			l.at++
		case b == q && l.peek(1) == q:
			l.at++
		case b == q:
			l.at++
			return c, nil
		}
	}
	l.at = len(l.src)
	return 0, failAt(l.src, start, "This quote is not closed.")
}

func (l *lexer) word() (class, error) {
	start := l.at
	for isPart(l.peek(0)) {
		l.at++
	}
	raw := l.src[start:l.at]
	if l.kind != db.Postgres {
		return tWord, nil
	}
	switch {
	case same(raw, "e") && l.peek(0) == '\'':
		// 'a' and 'b' on two lines are one text, and the escapes go on.
		for {
			if c, err := l.quote(tText, '\'', true); err != nil {
				return c, err
			}
			n := l.continued()
			if n == 0 {
				return tText, nil
			}
			l.at = n
		}
	case same(raw, "u") && l.peek(0) == '&' && l.peek(1) == '\'':
		l.at++
		return l.quote(tText, '\'', false)
	case same(raw, "u") && l.peek(0) == '&' && l.peek(1) == '"':
		l.at++
		return l.quote(tOdd, '"', false)
	}
	return tWord, nil
}

// continued finds the quote that goes on with a text after a line break.
func (l *lexer) continued() int {
	broken := false
	for i := l.at; i < len(l.src); i++ {
		switch c := l.src[i]; {
		case c == '\n' || c == '\r':
			broken = true
		case isSpace(c):
		case c == '-' && i+1 < len(l.src) && l.src[i+1] == '-':
			for i+1 < len(l.src) && l.src[i+1] != '\n' && l.src[i+1] != '\r' {
				i++
			}
		case c == '\'' && broken:
			return i
		default:
			return 0
		}
	}
	return 0
}

func (l *lexer) number() (class, error) {
	start := l.at
	digits := func(more string) {
		for isDigit(l.peek(0)) || l.peek(0) == '_' && !l.mysql || l.peek(0) != 0 && strings.IndexByte(more, l.peek(0)) >= 0 {
			l.at++
		}
	}
	if p := l.peek(1) | 0x20; l.src[l.at] == '0' && (p == 'x' || p == 'b' || p == 'o') {
		l.at += 2
		digits("abcdefABCDEF")
	} else {
		digits("")
		if l.peek(0) == '.' {
			l.at++
			digits("")
		}
		if l.peek(0)|0x20 == 'e' && (isDigit(l.peek(1)) || (l.peek(1) == '-' || l.peek(1) == '+') && isDigit(l.peek(2))) {
			l.at += 2
			digits("")
		}
	}
	// In MySQL a name may begin with a digit.
	if l.mysql && isPart(l.peek(0)) && strings.IndexByte(l.src[start:l.at], '.') < 0 {
		l.at = start
		return l.word()
	}
	return tNumber, nil
}

// dollar is $1 or $tag$…$tag$ in PostgreSQL.
func (l *lexer) dollar() (class, error) {
	start := l.at
	l.at++
	if isDigit(l.peek(0)) {
		for isDigit(l.peek(0)) {
			l.at++
		}
		return tSlot, nil
	}
	for isPart(l.peek(0)) && l.peek(0) != '$' {
		l.at++
	}
	if l.peek(0) != '$' {
		return 0, failAt(l.src, start, "A $ on its own has no meaning here.")
	}
	l.at++
	n := strings.Index(l.src[l.at:], l.src[start:l.at])
	if n < 0 {
		return 0, failAt(l.src, start, "This dollar quote is not closed.")
	}
	l.at += n + l.at - start
	return tText, nil
}

func (l *lexer) colon() (class, error) {
	next := l.peek(1)
	switch {
	case next == ':' || next == '=':
		return l.sign()
	case l.kind == db.SQLite && (isPart(next)):
		if isDigit(next) || next == '$' {
			return l.liteSlot(tSlot)
		}
		return l.liteSlot(tInput)
	case !isAlpha(next) || l.touchesName(): // label:begin
		return l.sign()
	case len(l.groups) > 0 && l.groups[len(l.groups)-1] == 's': // a[1:n]
		return l.sign()
	}
	for l.at++; isPart(l.peek(0)) && l.peek(0) != '$'; l.at++ {
	}
	return tInput, nil
}

// liteSlot is a placeholder with a name in SQLite, where even $a::b(c) is one.
func (l *lexer) liteSlot(c class) (class, error) {
	start := l.at
	for l.at++; isPart(l.peek(0)); l.at++ {
	}
	if l.peek(0) == '(' || l.peek(0) == ':' && l.peek(1) == ':' {
		return 0, failAt(l.src, start, "This placeholder cannot be read. Write :name with a blank behind it.")
	}
	return c, nil
}

func (l *lexer) sign() (class, error) {
	c := l.src[l.at]
	l.at++
	switch c {
	case ':':
		if l.peek(0) == ':' || l.peek(0) == '=' {
			l.at++
		}
	case '|', '&':
		if l.peek(0) == c {
			l.at++
		}
	case '<', '>', '=', '!':
		for n := l.peek(0); n == '<' || n == '>' || n == '=' || n == '!'; n = l.peek(0) {
			l.at++
		}
	case '(':
		l.groups = append(l.groups, '(')
	case '[':
		g := byte('a')
		switch p := l.prev; {
		case p.class == tWord && !same(l.src[p.start:p.end], "array"), p.class == tName, p.class == tSlot, p.class == tInput, p.is(")"), p.is("]"):
			g = 's'
		}
		l.groups = append(l.groups, g)
	case ')', ']':
		if len(l.groups) > 0 {
			l.groups = l.groups[:len(l.groups)-1]
		}
	}
	return tSign, nil
}
