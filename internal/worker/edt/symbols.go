package edt

import (
	"bytes"
	"cmp"
	"context"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// The text index knows lines that look like the definition of a name. It is
// made with a few expressions for each language, lives in memory only and is
// always there; what is certain only a language helper can tell.

type Symbol struct {
	Name string `json:"name"`
	Kind string `json:"kind"` // function, type, value, heading, target, table
	Path Name   `json:"path"`
	Line int    `json:"line"` // from 1
	Col  int    `json:"col"`  // from 0
	// Text is the line, for lists with a preview.
	Text string `json:"text,omitempty"`
	// Dep: the place lies in a dependency.
	Dep bool `json:"dep,omitempty"`
}

type rule struct {
	kind string
	re   *regexp.Regexp
}

func rules(kv ...string) (out []rule) {
	for i := 0; i < len(kv); i += 2 {
		out = append(out, rule{kv[i], regexp.MustCompile(kv[i+1])})
	}
	return out
}

var (
	rulesJS = rules(
		"function", `^\s*(?:export\s+)?(?:default\s+)?(?:declare\s+)?(?:async\s+)?function\s*\*?\s*([\w$]+)`,
		"type", `^\s*(?:export\s+)?(?:default\s+)?(?:declare\s+)?(?:abstract\s+)?(?:class|interface|enum|const\s+enum|namespace)\s+([\w$]+)`,
		"type", `^\s*(?:export\s+)?(?:declare\s+)?type\s+([\w$]+)\s*(?:<.*)?=`,
		"function", `^\s*(?:export\s+)?(?:const|let|var)\s+([\w$]+)\s*(?::[^=]+)?=\s*(?:async\s*)?(?:function\b|\([^)]*\)[^=]*=>|[\w$]+\s*=>)`,
		"value", `^(?:export\s+)?(?:declare\s+)?(?:const|let|var)\s+([\w$]+)`,
		"function", `^\s+(?:(?:public|private|protected|static|async|override|get|set)\s+)*\*?#?([\w$]+)\s*(?:<[^>]*>)?\([^;]*\{\s*$`,
	)
	rulesC = rules(
		"type", `^\s*(?:typedef\s+)?(?:struct|class|enum(?:\s+class)?|union|namespace)\s+(\w+)\s*(?:final\s*)?(?::[^;]*)?\{?\s*$`,
		"value", `^#\s*define\s+(\w+)`,
		"function", `^[A-Za-z_][\w\s*&:<>,]*?[\s*&](?:\w+::)?(~?\w+)\s*\([^;]*$`,
	)
	rulesJava = rules(
		"type", `^\s*(?:(?:public|private|protected|internal|static|final|abstract|sealed|partial|data|open|inner|readonly)\s+)*(?:class|interface|enum|record|struct|object|trait)\s+(\w+)`,
		"function", `^\s*(?:(?:public|private|protected|internal|static|final|abstract|synchronized|override|virtual|async|suspend|inline|open)\s+)*fun\s+(?:<[^>]*>\s*)?(?:\w+\.)?(\w+)`,
		"function", `^\s*(?:(?:public|private|protected|internal|static|final|abstract|synchronized|override|virtual|async)\s+)+[\w<>\[\],.?\s]+\s(\w+)\s*\(`,
	)
	rulesShell = rules("function", `^\s*(?:function\s+)?([\w-]+)\s*\(\)`, "function", `^\s*function\s+([\w-]+)`, "value", `^(?:export\s+|readonly\s+)?([A-Z_][A-Z0-9_]*)=`)
)

var languages = map[string][]rule{
	"go": rules(
		"function", `^func\s+(?:\([^)]*\)\s*)?(\w+)`,
		"type", `^(?:type\s+|\t)(\w+)(?:\[[^\]]*\])?\s+(?:struct|interface)\b`,
		"type", `^type\s+(\w+)`,
		"value", `^(?:var|const)\s+(\w+)`,
	),
	"py": rules("function", `^\s*(?:async\s+)?def\s+(\w+)`, "type", `^\s*class\s+(\w+)`, "value", `^([A-Za-z_]\w*)\s*(?::[^=]+)?=[^=]`),
	"rb": rules("function", `^\s*def\s+(?:self\.)?([\w?!]+)`, "type", `^\s*(?:class|module)\s+(?:\w+::)*(\w+)`, "value", `^\s*([A-Z][A-Z0-9_]+)\s*=`),
	"rs": rules(
		"function", `^\s*(?:pub(?:\([^)]*\))?\s+)?(?:const\s+|async\s+|unsafe\s+|extern\s+(?:"[^"]*"\s+)?)*fn\s+(\w+)`,
		"type", `^\s*(?:pub(?:\([^)]*\))?\s+)?(?:struct|enum|trait|union|type|mod)\s+(\w+)`,
		"value", `^\s*(?:pub(?:\([^)]*\))?\s+)?(?:const|static)\s+(?:mut\s+)?(\w+)\s*:`,
		"function", `^\s*macro_rules!\s+(\w+)`,
	),
	"php": rules(
		"function", `^\s*(?:(?:public|private|protected|static|final|abstract)\s+)*function\s+&?(\w+)`,
		"type", `^\s*(?:(?:final|abstract|readonly)\s+)*(?:class|interface|trait|enum)\s+(\w+)`,
		"value", `^\s*(?:(?:public|private|protected|final)\s+)*const\s+(?:\w+\s+)?(\w+)\s*=`,
	),
	"java": rulesJava, "kt": rulesJava, "cs": rulesJava, "scala": rulesJava,
	"c": rulesC, "h": rulesC, "cc": rulesC, "cpp": rulesC, "hpp": rulesC, "cxx": rulesC,
	"js": rulesJS, "jsx": rulesJS, "ts": rulesJS, "tsx": rulesJS, "mjs": rulesJS, "cjs": rulesJS, "mts": rulesJS, "cts": rulesJS, "vue": rulesJS, "svelte": rulesJS, "astro": rulesJS,
	"sh": rulesShell, "bash": rulesShell, "zsh": rulesShell,
	"swift": rules("function", `^\s*(?:\w+\s+)*func\s+(\w+)`, "type", `^\s*(?:\w+\s+)*(?:class|struct|enum|protocol|extension|actor)\s+(\w+)`),
	"dart":  rules("type", `^\s*(?:abstract\s+)?(?:class|mixin|enum|extension)\s+(\w+)`, "function", `^\s*(?:static\s+)?[\w<>?,\s]+\s(\w+)\s*\([^;]*\{\s*$`),
	"lua":   rules("function", `^\s*(?:local\s+)?function\s+(?:\w+[.:])*(\w+)`),
	"ex":    rules("function", `^\s*defp?\s+(\w+[?!]?)`, "type", `^\s*defmodule\s+([\w.]+)`),
	"sql":   rules("table", "(?i)^\\s*create\\s+(?:or\\s+replace\\s+)?(?:unique\\s+|materialized\\s+|temp(?:orary)?\\s+)?(?:table|view|index|function|procedure|trigger|type)\\s+(?:if\\s+not\\s+exists\\s+)?(?:[\\w\"`]+\\.)?[\"`]?(\\w+)"),
	"md":    rules("heading", `^#{1,6}\s+(.+?)\s*#*\s*$`),
	"tf":    rules("value", `^\s*(?:resource|data)\s+"[^"]+"\s+"([^"]+)"`, "value", `^\s*(?:variable|output|module)\s+"([^"]+)"`),
	"mk":    rules("target", `^([\w./-]+)\s*:(?:[^=]|$)`),
	"proto": rules("type", `^\s*(?:message|service|enum)\s+(\w+)`, "function", `^\s*rpc\s+(\w+)`),
	"css":   rules("value", `^\s*(--[\w-]+)\s*:`), "scss": rules("value", `^\s*(\$[\w-]+|--[\w-]+)\s*:`, "function", `^\s*@mixin\s+([\w-]+)`),
}

// notNames are words that look like a method because something in brackets
// follows them.
var notNames = map[string]bool{"if": true, "for": true, "while": true, "switch": true, "catch": true, "return": true, "function": true, "else": true, "do": true, "with": true, "new": true, "await": true, "sizeof": true, "defined": true, "foreach": true, "using": true, "lock": true, "super": true}

func rulesFor(p Name) []rule {
	b := strings.ToLower(string(p.Base()))
	switch b {
	case "makefile", "gnumakefile":
		b = ".mk"
	case ".bashrc", ".profile", ".zshrc":
		b = ".sh"
	}
	return languages[strings.TrimPrefix(path.Ext(b), ".")]
}

// scan finds the definitions in a text.
func scan(p Name, t []byte, most int) (out []Symbol) {
	rs := rulesFor(p)
	if rs == nil {
		return nil
	}
	fence := false
	for i, l := range split(t) {
		if len(l.text) > 500 || len(l.text) < 3 {
			continue
		}
		if strings.HasSuffix(string(p), ".md") {
			if s := strings.TrimSpace(string(l.text)); strings.HasPrefix(s, "```") || strings.HasPrefix(s, "~~~") {
				fence = !fence
			}
			if fence {
				continue
			}
		}
		for _, r := range rs {
			m := r.re.FindSubmatchIndex(l.text)
			if m == nil || m[2] < 0 || notNames[string(l.text[m[2]:m[3]])] {
				continue
			}
			s := string(l.text[m[2]:m[3]])
			if !utf8.ValidString(s) || len(s) > 200 {
				continue
			}
			out = append(out, Symbol{Name: s, Kind: r.kind, Path: p, Line: i + 1, Col: units16(l.text[:m[2]])})
			break
		}
		if len(out) >= most {
			break
		}
	}
	return out
}

const (
	symbolsMax  = 200_000
	symbolsFile = 1 << 20
	indexIdle   = 10 * time.Minute
	indexFresh  = 3 * time.Second
)

type indexed struct {
	stat string
	syms []Symbol
	seen int
}

// index is the text index of one folder.
type index struct {
	mu      sync.Mutex
	files   map[Name]*indexed
	count   int
	partial bool
	round   int
	ready   chan struct{} // closed after the first complete round
	busy    bool
	checked time.Time
	used    time.Time
}

var indexes = struct {
	sync.Mutex
	m map[Name]*index
}{m: map[Name]*index{}}

// indexOf returns the index of a folder and brings it up to date in the
// background. At most two are kept, and an unused one is dropped.
func indexOf(root Name) *index {
	indexes.Lock()
	defer indexes.Unlock()
	now := time.Now()
	x := indexes.m[root]
	if x == nil {
		for len(indexes.m) >= 2 {
			var old Name
			for p, i := range indexes.m {
				if old == "" || i.used.Before(indexes.m[old].used) {
					old = p
				}
			}
			delete(indexes.m, old)
		}
		x = &index{files: map[Name]*indexed{}, ready: make(chan struct{})}
		indexes.m[root] = x
		time.AfterFunc(indexIdle, func() { dropIdle(root, x) })
	}
	x.used = now
	x.mu.Lock()
	defer x.mu.Unlock()
	if !x.busy && now.Sub(x.checked) > indexFresh {
		x.busy = true
		go x.update(root)
	}
	return x
}

func dropIdle(root Name, x *index) {
	indexes.Lock()
	defer indexes.Unlock()
	if indexes.m[root] != x {
		return
	}
	if left := indexIdle - time.Since(x.used); left > 0 {
		time.AfterFunc(left, func() { dropIdle(root, x) })
		return
	}
	delete(indexes.m, root)
}

// update looks at every file and reads those that have changed.
func (x *index) update(path Name) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	x.mu.Lock()
	x.round++
	round := x.round
	x.mu.Unlock()
	if root, err := safefs.Open(path); err == nil {
		walk(ctx, root, false, sieve{}, func(d *safefs.Dir, rel, n Name) {
			if rulesFor(n) == nil {
				return
			}
			st, err := d.Lstat(n)
			if err != nil || st.Size > symbolsFile {
				return
			}
			x.mu.Lock()
			f := x.files[rel]
			if f != nil && f.stat == st.Version() {
				f.seen = round
				x.mu.Unlock()
				return
			}
			room := symbolsMax - x.count
			x.mu.Unlock()
			if room <= 0 {
				x.mu.Lock()
				x.partial = true
				x.mu.Unlock()
				return
			}
			b, st, large, err := small(d, n, symbolsFile)
			if err != nil || large {
				return
			}
			form, text, _ := guess(b)
			if !text {
				return
			}
			t, _ := decode(b, form)
			syms := slices.Clip(scan(rel, t, 5000))
			x.mu.Lock()
			if f = x.files[rel]; f != nil {
				x.count -= len(f.syms)
			}
			x.files[rel] = &indexed{st.Version(), syms, round}
			x.count += len(syms)
			x.mu.Unlock()
		})
		root.Close()
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if ctx.Err() == nil {
		for p, f := range x.files {
			if f.seen != round {
				x.count -= len(f.syms)
				delete(x.files, p)
			}
		}
	}
	x.busy, x.checked = false, time.Now()
	select {
	case <-x.ready:
	default:
		close(x.ready)
	}
}

// wait gives a new index a moment.
func (x *index) wait(ctx context.Context, d time.Duration) (ready bool) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-x.ready:
		return true
	case <-ctx.Done():
	case <-t.C:
	}
	return false
}

type SymbolsIn struct {
	Path  Name   `json:"path"`
	Query string `json:"query"`
}

type SymbolsOut struct {
	Symbols []Symbol `json:"symbols"`
	// Building: the index is not complete yet, ask again.
	Building bool `json:"building,omitempty"`
	Partial  bool `json:"partial,omitempty"`
}

// fits rates how well letters fit a name, -1 if they do not. The letters may
// have gaps, and the beginnings of words count more.
func fits(query, name string) int {
	if query == "" {
		return 0
	}
	q := []rune(strings.ToLower(query))
	n := []rune(name)
	score, i, last := 0, 0, -2
	for j, r := range n {
		if i == len(q) {
			break
		}
		if unicode.ToLower(r) != q[i] {
			continue
		}
		score++
		if last == j-1 {
			score += 4
		}
		if j == 0 {
			score += 6
		} else if p := n[j-1]; !letter(p) || p == '_' || unicode.IsUpper(r) && !unicode.IsUpper(p) {
			score += 3
		}
		last = j
		i++
	}
	if i < len(q) {
		return -1
	}
	if strings.EqualFold(query, name) {
		score += 40
	}
	return score*4 - min(len(n), 60)/4
}

const symbolsShown = 100

func symbols(ctx context.Context, in SymbolsIn) (SymbolsOut, error) {
	out := SymbolsOut{Symbols: []Symbol{}}
	if len(in.Query) > 200 {
		return out, fault.Invalid("query", "This name is too long.")
	}
	if err := folderThere(in.Path); err != nil {
		return out, err
	}
	x := indexOf(in.Path)
	out.Building = !x.wait(ctx, 400*time.Millisecond)
	type rated struct {
		*Symbol
		score int
	}
	var all []rated
	x.mu.Lock()
	for _, f := range x.files {
		for i := range f.syms {
			if s := fits(in.Query, f.syms[i].Name); s >= 0 {
				all = append(all, rated{&f.syms[i], s})
			}
		}
	}
	out.Partial = x.partial
	x.mu.Unlock()
	slices.SortFunc(all, func(a, b rated) int {
		return cmp.Or(b.score-a.score, cmp.Compare(len(a.Name), len(b.Name)), cmp.Compare(a.Name, b.Name), cmp.Compare(a.Path, b.Path), a.Line-b.Line)
	})
	for _, s := range all[:min(len(all), symbolsShown)] {
		out.Symbols = append(out.Symbols, *s.Symbol)
	}
	return out, nil
}

func folderThere(p Name) error {
	d, err := safefs.Open(p)
	if err != nil {
		return safefs.Fault(err, p.Base())
	}
	return d.Close()
}

type OutlineIn struct {
	Path Name   `json:"path"` // the file, only its name matters
	Text string `json:"text"`
}

func outline(in OutlineIn) (SymbolsOut, error) {
	if len(in.Text) > inline {
		return SymbolsOut{Symbols: []Symbol{}}, fault.Invalid("text", "This file is too large for a list of its symbols.")
	}
	s := scan(in.Path, []byte(in.Text), 5000)
	if s == nil {
		s = []Symbol{}
	}
	return SymbolsOut{Symbols: s, Partial: len(s) == 5000}, nil
}

type DefineIn struct {
	Path Name   `json:"path"`
	Name string `json:"name"`
	// From is the file in which the name was clicked; near files come first.
	From Name `json:"from,omitempty"`
}

type DefineOut struct {
	Symbols  []Symbol `json:"symbols"`
	Building bool     `json:"building,omitempty"`
}

// define finds lines that look like the definition of a name, first in the
// project, then in its dependencies.
func define(ctx context.Context, in DefineIn) (DefineOut, error) {
	out := DefineOut{Symbols: []Symbol{}}
	if in.Name == "" || len(in.Name) > 200 || strings.ContainsAny(in.Name, "\r\n\x00") {
		return out, fault.Invalid("name", "Choose a name in the text.")
	}
	root, err := safefs.Open(in.Path)
	if err != nil {
		return out, safefs.Fault(err, in.Path.Base())
	}
	defer root.Close()
	x := indexOf(in.Path)
	out.Building = !x.wait(ctx, 3*time.Second)
	x.mu.Lock()
	for _, f := range x.files {
		for _, s := range f.syms {
			if s.Name == in.Name {
				out.Symbols = append(out.Symbols, s)
			}
		}
	}
	x.mu.Unlock()
	if len(out.Symbols) == 0 && !out.Building {
		out.Symbols = inDeps(ctx, root, in)
	}
	near := func(p Name) int {
		n := 0
		for n < len(p) && n < len(in.From) && p[n] == in.From[n] {
			n++
		}
		if p == in.From {
			n += 1000
		}
		if path.Ext(string(p)) == path.Ext(string(in.From)) {
			n += 500
		}
		return n
	}
	slices.SortFunc(out.Symbols, func(a, b Symbol) int {
		return cmp.Or(near(b.Path)-near(a.Path), cmp.Compare(a.Path, b.Path), a.Line-b.Line)
	})
	out.Symbols = out.Symbols[:min(len(out.Symbols), 50)]
	for i := range out.Symbols {
		out.Symbols[i].Text = lineOf(root, out.Symbols[i])
	}
	return out, nil
}

func lineOf(root *safefs.Dir, s Symbol) string {
	d, err := root.Walk(s.Path.Parent(), nil)
	if err != nil {
		return ""
	}
	defer d.Close()
	b, _, large, err := small(d, s.Path.Base(), symbolsFile)
	if err != nil || large {
		return ""
	}
	form, _, _ := guess(b)
	t, _ := decode(b, form)
	l := split(t)
	if s.Line > len(l) {
		return ""
	}
	x := l[s.Line-1].text
	return strings.TrimSpace(strings.ToValidUTF8(string(x[:min(len(x), lineShown)]), ""))
}

// inDeps looks through the dependency folders for a short while.
func inDeps(ctx context.Context, root *safefs.Dir, in DefineIn) []Symbol {
	ctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	out := []Symbol{}
	var mu sync.Mutex
	ext := path.Ext(string(in.From))
	want := []byte(in.Name)
	related := func(n Name) bool {
		a, b := rulesFor(n), rulesFor(in.From)
		return a != nil && (b == nil || &a[0] == &b[0] || path.Ext(string(n)) == ext)
	}
	walk(ctx, root, true, sieve{}, func(d *safefs.Dir, rel, n Name) {
		if !related(n) {
			return
		}
		b, _, large, err := small(d, n, symbolsFile)
		if err != nil || large || !bytes.Contains(b, want) {
			return
		}
		for _, s := range scan(rel, b, 5000) {
			if s.Name == in.Name {
				s.Dep = true
				mu.Lock()
				out = append(out, s)
				if len(out) >= 50 {
					cancel()
				}
				mu.Unlock()
			}
		}
	})
	return out
}
