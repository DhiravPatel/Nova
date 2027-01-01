// Package trouble finds errors with file and line in the output of tools, for
// the list of problems of the editor. It knows the usual forms and never
// guesses: a line that fits none of them is no problem.
package trouble

import (
	"path"
	"regexp"
	"strconv"
	"strings"
)

// Problem is one place that a tool complains about.
type Problem struct {
	// Path is relative to the folder of the project. A file outside of it is
	// left out.
	Path     string `json:"path"`
	Line     int    `json:"line"`          // from 1
	Col      int    `json:"col,omitempty"` // from 1, 0 if unknown
	EndLine  int    `json:"endLine,omitempty"`
	EndCol   int    `json:"endCol,omitempty"`
	Severity string `json:"severity"` // error, warning or info
	Message  string `json:"message"`
	Code     string `json:"code,omitempty"`
	Source   string `json:"source"`
}

// Reader reads the output of a tool line by line.
type Reader struct {
	Root string // the folder of the project, absolute
	Dir  string // the folder in which the tool runs, "" for Root
	// Source is used where the form of a line does not tell the tool.
	Source string

	file    string   // eslint and others: a line with the file, then the problems
	head    *Problem // rustc and vite: the message, then the place
	headAge int
	trace   *Problem // Python: the last place counts, the message follows
	seen    map[string]bool
}

var (
	ansi    = regexp.MustCompile("\x1b\\[[0-9;?]*[ -/]*[@-~]|\x1b\\][^\x07\x1b]*(?:\x07|\x1b\\\\)")
	tsc     = regexp.MustCompile(`^(\S[^():]*)[(:](\d+)[,:](\d+)\)?(?:: | - )(error|warning) (TS\d+): (.+)$`)
	gcc     = regexp.MustCompile(`^(?:vet: )?((?:[A-Za-z0-9_.@~+-]|/)[^:\s]*(?: [^:\s]+)*):(\d+)(?::(\d+))?: (?:(fatal error|error|warning|note|info)(?:\[([\w-]+)\])?: )?(.+)$`)
	lint    = regexp.MustCompile(`^\s+(\d+):(\d+)\s+(error|warning)\s+(.+?)(?:\s{2,}([@\w/-]+))?$`)
	cargo   = regexp.MustCompile(`^(error|warning)(?:\[([A-Z]\d+)\])?: (.+)$`)
	arrow   = regexp.MustCompile(`^\s*(?:-->|╭─\[|at) ([^\s:\]][^:\]]*):(\d+):(\d+)\]?$`)
	pyFile  = regexp.MustCompile(`^\s*File "([^"]+)", line (\d+)`)
	pyErr   = regexp.MustCompile(`^(?:\w+\.)*([A-Z]\w*(?:Error|Exception|Warning|Interrupt|Exit)|AssertionError)(?:: (.*))?$`)
	ruff    = regexp.MustCompile(`^([A-Z]{1,4}\d{2,4})(?: \[\*\])? (.+)$`)
	php     = regexp.MustCompile(`^(?:PHP )?(Parse|Fatal|Warning|Notice|Deprecated)(?: error)?:\s+(.+) in (\S+?)(?: on line |:)(\d+)$`)
	goTest  = regexp.MustCompile(`^\s+(\w[\w-]*_test\.go):(\d+): (.+)$`)
	esbuild = regexp.MustCompile(`^\s*[✘▲]?\s*\[?(ERROR|WARNING)\]?:? (.+)$`)
	place   = regexp.MustCompile(`^\s+([\w@.][^:\s]*\.\w+):(\d+):(\d+):?$`)
	stack   = regexp.MustCompile(`^\s+(?:at (?:.*? \()?|❯ )(?:file://)?([^():\s][^():]*):(\d+):(\d+)\)?$`)
	jsErr   = regexp.MustCompile(`^(?:\s*(?:●|FAIL).*)?\s*(?:Uncaught )?(\w*Error)(?: \[\w+\])?: (.+)$`)
	// file is a line with nothing but a name, as eslint writes it.
	file = regexp.MustCompile(`^(\.{0,2}/?[^\s:][^:]*\.\w{1,8})$`)
)

// Strip removes colours and other codes for the terminal.
func Strip(l string) string { return strings.TrimRight(ansi.ReplaceAllString(l, ""), "\r\n ") }

func (r *Reader) rel(p string) string {
	p = strings.TrimPrefix(strings.TrimSpace(p), "file://")
	if p == "" || strings.ContainsAny(p, "\x00\n<>") {
		return ""
	}
	if !path.IsAbs(p) {
		dir := r.Dir
		if dir == "" {
			dir = r.Root
		}
		p = path.Join(dir, p)
	}
	p = path.Clean(p)
	rest, ok := strings.CutPrefix(p, strings.TrimSuffix(r.Root, "/")+"/")
	if !ok || rest == "" {
		return ""
	}
	return rest
}

// foreign places lie in dependencies; in a stack the place above counts.
func foreign(rel string) bool {
	for _, x := range []string{"node_modules/", "vendor/", "site-packages/", ".venv/", "venv/", ".cargo/"} {
		if strings.HasPrefix(rel, x) || strings.Contains(rel, "/"+x) {
			return true
		}
	}
	return false
}

func num(s string) int { n, _ := strconv.Atoi(s); return n }

func severity(s string) string {
	switch strings.ToLower(s) {
	case "warning", "notice", "deprecated":
		return "warning"
	case "note", "info":
		return "info"
	}
	return "error"
}

func (r *Reader) make(p, line, col, sev, code, msg, source string) []Problem {
	rel := r.rel(p)
	if rel == "" || num(line) < 1 {
		return nil
	}
	if r.Source != "" && source == "" {
		source = r.Source
	}
	if len(msg) > 2000 {
		msg = strings.ToValidUTF8(msg[:2000], "")
	}
	x := Problem{Path: rel, Line: num(line), Col: num(col), Severity: severity(sev), Message: strings.TrimSpace(msg), Code: code, Source: source}
	key := x.Path + "\x00" + line + "\x00" + col + "\x00" + x.Message
	if r.seen == nil {
		r.seen = map[string]bool{}
	}
	if r.seen[key] || len(r.seen) > 5000 {
		return nil
	}
	r.seen[key] = true
	return []Problem{x}
}

// Line reads the next line and returns what it makes complete.
func (r *Reader) Line(l string) []Problem {
	if len(l) > 8000 {
		return nil
	}
	l = Strip(l)
	if r.head != nil {
		if r.headAge++; r.headAge > 12 {
			r.head = nil
		}
	}
	if strings.TrimSpace(l) == "" {
		return nil
	}
	if r.trace != nil {
		if m := pyFile.FindStringSubmatch(l); m != nil {
			if p := r.rel(m[1]); p != "" && !foreign(p) || r.trace.Path == "" {
				r.trace.Path, r.trace.Line = m[1], num(m[2])
			}
			return nil
		}
		if m := pyErr.FindStringSubmatch(l); m != nil {
			t := r.trace
			r.trace = nil
			return r.make(t.Path, strconv.Itoa(t.Line), "", "error", m[1], strings.TrimSuffix(m[1]+": "+m[2], ": "), "python")
		}
		if strings.HasPrefix(l, " ") {
			return nil
		}
		r.trace = nil
	}
	if strings.HasPrefix(l, "Traceback (most recent call last)") {
		r.trace = &Problem{}
		return nil
	}
	if m := pyFile.FindStringSubmatch(l); m != nil { // a syntax error has no head
		r.trace = &Problem{Path: m[1], Line: num(m[2])}
		return nil
	}
	if m := tsc.FindStringSubmatch(l); m != nil {
		return r.make(m[1], m[2], m[3], m[4], m[5], m[6], "typescript")
	}
	if m := php.FindStringSubmatch(l); m != nil {
		return r.make(m[3], m[4], "", m[1], "", m[2], "php")
	}
	if r.file != "" {
		if m := lint.FindStringSubmatch(l); m != nil {
			return r.make(r.file, m[1], m[2], m[3], m[5], m[4], "eslint")
		}
		if !strings.HasPrefix(l, " ") {
			r.file = ""
		}
	}
	if r.head != nil {
		m := arrow.FindStringSubmatch(l)
		if m == nil {
			m = place.FindStringSubmatch(l)
		}
		if m == nil {
			m = stack.FindStringSubmatch(l)
		}
		if m != nil {
			rel := r.rel(m[1])
			if rel == "" || foreign(rel) {
				return nil
			}
			h := r.head
			r.head = nil
			return r.make(m[1], m[2], m[3], h.Severity, h.Code, h.Message, h.Source)
		}
	}
	if m := goTest.FindStringSubmatch(l); m != nil {
		return r.make(m[1], m[2], "", "error", "", m[3], "go test")
	}
	if m := gcc.FindStringSubmatch(l); m != nil && strings.ContainsAny(m[1], "./") {
		code, msg, source := m[5], m[6], ""
		if x := ruff.FindStringSubmatch(msg); x != nil && m[4] == "" {
			return r.make(m[1], m[2], m[3], "warning", x[1], x[2], "ruff")
		}
		if strings.HasSuffix(m[1], ".go") {
			source = "go"
		}
		return r.make(m[1], m[2], m[3], m[4], code, msg, source)
	}
	if m := cargo.FindStringSubmatch(l); m != nil {
		r.head, r.headAge = &Problem{Severity: m[1], Code: m[2], Message: m[3], Source: map[bool]string{true: "rust"}[m[2] != ""]}, 0
		return nil
	}
	if m := esbuild.FindStringSubmatch(l); m != nil {
		r.head, r.headAge = &Problem{Severity: m[1], Message: m[2]}, 0
		return nil
	}
	if m := jsErr.FindStringSubmatch(l); m != nil {
		r.head, r.headAge = &Problem{Severity: "error", Message: m[1] + ": " + m[2]}, 0
		return nil
	}
	if m := file.FindStringSubmatch(l); m != nil {
		r.file = m[1]
	}
	return nil
}
