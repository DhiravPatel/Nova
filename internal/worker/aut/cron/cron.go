// Package cron reads the classic tables of repeated jobs and exchanges single
// lines in one of them. Nothing else of a table is ever touched: every other
// byte stays as it is.
package cron

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"strings"
)

// Entry is one line that starts something.
type Entry struct {
	Line    int               `json:"line"` // from 1
	Text    string            `json:"text"` // as it stands there
	When    string            `json:"when,omitempty"`
	Account string            `json:"account,omitempty"`
	Command string            `json:"command,omitempty"`
	Input   string            `json:"input,omitempty"` // behind the first % sign
	Env     map[string]string `json:"env,omitempty"`   // what the lines above it set
	// Silent: its output goes into nothing.
	Silent bool `json:"silent,omitempty"`
	// Odd: the line has an unusual form and is only shown.
	Odd bool `json:"odd,omitempty"`
	// Taken is the schedule that runs it now; the line is a remark.
	Taken string `json:"taken,omitempty"`
}

var (
	setting = regexp.MustCompile(`^\s*(?:"([^"]*)"|'([^']*)'|([A-Za-z_][A-Za-z0-9_]*))\s*=\s*(.*?)\s*$`)
	envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,99}$`)
	silent  = regexp.MustCompile(`\s*(?:&>>?\s*/dev/null|>>?&\s*/dev/null|1?>>?\s*/dev/null\s*(?:2>\s*&1|2>\s*/dev/null))\s*$`)
	mark    = regexp.MustCompile(`^#nova:([a-z0-9]{1,40})# (.*)$`)
	account = regexp.MustCompile(`^[a-z_][a-zA-Z0-9_.-]{0,31}\$?$`)
)

// Audible is a command without the end that throws its output away.
func Audible(cmd string) string { return silent.ReplaceAllString(cmd, "") }

// Parse reads a table. With named, each line has an account before the
// command, as in the table of the system.
func Parse(table string, named bool) []Entry {
	out := []Entry{}
	env := map[string]string{}
	for i, l := range strings.Split(table, "\n") {
		e := Entry{Line: i + 1, Text: l}
		t := strings.TrimLeft(strings.TrimSuffix(l, "\r"), " \t")
		if f := mark.FindStringSubmatch(t); f != nil {
			x := read(f[2], named)
			x.Line, x.Text, x.Taken, x.Env = i+1, f[2], f[1], clone(env)
			out = append(out, x)
			continue
		}
		if t == "" || t[0] == '#' {
			continue
		}
		if f := setting.FindStringSubmatch(t); f != nil {
			n, v := f[1]+f[2]+f[3], f[4]
			if len(v) > 1 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
				v = v[1 : len(v)-1]
			}
			if envName.MatchString(n) {
				env[n] = v
				continue
			}
			e.Odd = true
			out = append(out, e)
			continue
		}
		x := read(t, named)
		x.Line, x.Text, x.Env = e.Line, e.Text, clone(env)
		out = append(out, x)
	}
	return out
}

func clone(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func word(s string) (head, rest string) {
	s = strings.TrimLeft(s, " \t")
	if i := strings.IndexAny(s, " \t"); i >= 0 {
		return s[:i], strings.TrimLeft(s[i:], " \t")
	}
	return s, ""
}

func read(l string, named bool) (e Entry) {
	l = strings.TrimLeft(strings.TrimSuffix(l, "\r"), " \t")
	n := 5
	if strings.HasPrefix(l, "@") {
		n = 1
	}
	if strings.HasPrefix(l, "-") { // of one distribution: less output in its log
		l = l[1:]
	}
	var f []string
	for range n {
		var h string
		if h, l = word(l); h == "" {
			return Entry{Odd: true}
		}
		f = append(f, h)
	}
	e.When = strings.Join(f, " ")
	if named {
		if e.Account, l = word(l); !account.MatchString(e.Account) {
			return Entry{Odd: true}
		}
	}
	if l == "" {
		return Entry{Odd: true}
	}
	// The first sign of percent ends the command, all later ones are ends of
	// lines of its input, unless a backslash stands before them.
	var b strings.Builder
	input := false
	for i := 0; i < len(l); i++ {
		switch {
		case l[i] == '\\' && i+1 < len(l) && l[i+1] == '%':
			b.WriteByte('%')
			i++
		case l[i] == '%' && !input:
			e.Command, input = b.String(), true
			b.Reset()
		case l[i] == '%':
			b.WriteByte('\n')
		default:
			b.WriteByte(l[i])
		}
	}
	if input {
		e.Input = b.String()
	} else {
		e.Command = b.String()
	}
	e.Command = strings.TrimSpace(e.Command)
	e.Silent = silent.MatchString(e.Command)
	e.Odd = e.Command == ""
	return e
}

// Print is the fingerprint of a table.
func Print(table string) string {
	h := sha256.Sum256([]byte(table))
	return hex.EncodeToString(h[:])
}

var (
	// ErrChanged: the table is not the one that was looked at.
	ErrChanged = errors.New("cron: the table has changed")
	errMark    = errors.New("cron: mark")
)

const remark = "# NOVA runs the next line since "

// Take turns a line into a remark that says where the job lives now. A line
// that carries the mark already stays as it is, so a second attempt is
// harmless.
func Take(table, print string, line int, text, id, since string) (string, error) {
	if !mark.MatchString("#nova:"+id+"# x") || strings.ContainsAny(since, "\r\n") {
		return "", errMark
	}
	l := strings.Split(table, "\n")
	for _, x := range l {
		if f := mark.FindStringSubmatch(strings.TrimSuffix(x, "\r")); f != nil && f[1] == id {
			return table, nil
		}
	}
	if Print(table) != print || line < 1 || line > len(l) || l[line-1] != text {
		return "", ErrChanged
	}
	out := append([]string{}, l[:line-1]...)
	out = append(out, remark+since+", as a schedule in Automation. It can be given back there.", "#nova:"+id+"# "+text)
	return strings.Join(append(out, l[line:]...), "\n"), nil
}

// Give puts the line back. If the remark is gone, because somebody has edited
// the table, the line is added at the end: appended tells so.
func Give(table, id, text string) (out string, appended bool) {
	l := strings.Split(table, "\n")
	for i, x := range l {
		f := mark.FindStringSubmatch(x)
		if f == nil || f[1] != id {
			continue
		}
		l[i] = f[2]
		if i > 0 && strings.HasPrefix(l[i-1], remark) {
			l = append(l[:i-1], l[i:]...)
		}
		return strings.Join(l, "\n"), false
	}
	for _, x := range l {
		if x == text { // it is back already
			return table, false
		}
	}
	if table != "" && !strings.HasSuffix(table, "\n") {
		table += "\n"
	}
	return table + text + "\n", true
}
