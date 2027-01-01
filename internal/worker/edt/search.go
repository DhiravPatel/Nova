package edt

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path"
	"regexp"
	"regexp/syntax"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Pattern is what is looked for.
type Pattern struct {
	Text  string `json:"text"`
	Regex bool   `json:"regex,omitempty"`
	Case  bool   `json:"case,omitempty"` // capital letters matter
	Word  bool   `json:"word,omitempty"` // whole words only
}

type SearchIn struct {
	Path Name `json:"path"` // the folder
	Pattern
	// Only and Without are folders or patterns such as "src" and "*.ts".
	Only    []string `json:"only,omitempty"`
	Without []string `json:"without,omitempty"`
	// Deps includes dependencies and build results.
	Deps bool `json:"deps,omitempty"`
}

// Hit is one place. Columns count as the browser counts, from 0.
type Hit struct {
	Line int `json:"line"` // from 1
	Col  int `json:"col"`
	Len  int `json:"len"`
	// Text is the line, or a part of it, in which the hit begins at At.
	Text string `json:"text"`
	At   int    `json:"at"`
	// Groups are the parts in brackets, for the preview of a replacement.
	// The first one is the whole hit.
	Groups []string `json:"groups,omitempty"`
}

type HitFile struct {
	Path    Name   `json:"path"` // relative to the folder
	Version string `json:"version"`
	Hits    []Hit  `json:"hits"`
	// More: the file has more hits than are shown.
	More bool `json:"more,omitempty"`
	// Protected: the account may not write this file.
	Protected bool `json:"protected,omitempty"`
}

// SearchDone is the last message of a search.
type SearchDone struct {
	Searched int `json:"searched"`
	Files    int `json:"files"`
	Hits     int `json:"hits"`
	// Partial: there are more hits than the list can hold.
	Partial bool `json:"partial,omitempty"`
	// Left counts dependency folders, Large files that were too large.
	Left  int `json:"left"`
	Large int `json:"large"`
	// Slow are files in which the pattern took too long.
	Slow []Name `json:"slow"`
}

const (
	hitsInFile = 1000
	hitsMax    = 10_000
	searchFile = 4 << 20
	lineShown  = 240
)

// perFile is how long a pattern may take in one file.
var perFile = time.Second

type finder struct {
	re     *regexp.Regexp
	quick  []byte // must be in the file, or nothing matches
	fold   bool   // quick is in small letters
	word   bool
	groups bool
}

func badPattern(msg string, at int) error {
	f := fault.Spec("EDT-04-E2").WithStatus(422).With("at", at)
	f.Message, f.Next = msg, "Correct the marked place."
	return f
}

// compile prepares a pattern. Its errors name the place in the text.
func compile(p Pattern) (*finder, error) {
	if p.Text == "" {
		return nil, fault.Invalid("text", "Type what you are looking for.")
	}
	if len(p.Text) > 2000 || !utf8.ValidString(p.Text) || strings.ContainsAny(p.Text, "\r\n\x00") {
		return nil, fault.Invalid("text", "The pattern must be one line with at most 2,000 characters.")
	}
	f := &finder{word: p.Word, groups: p.Regex}
	src := p.Text
	if !p.Regex {
		src = regexp.QuoteMeta(src)
		f.quick = []byte(p.Text)
		if !p.Case {
			f.fold, f.quick = true, lower(f.quick)
			if bytes.ContainsFunc(f.quick, func(c rune) bool { return c >= utf8.RuneSelf }) {
				f.quick = nil
			}
		}
	}
	if !p.Case {
		src = "(?i)" + src
	}
	re, err := regexp.Compile(src)
	if err != nil {
		return nil, explain(p.Text, err)
	}
	if p.Regex {
		if l, _ := re.LiteralPrefix(); l != "" {
			f.quick = []byte(l)
		}
	}
	f.re = re
	return f, nil
}

func units16(s []byte) (n int) {
	for len(s) > 0 {
		if s[0] < utf8.RuneSelf {
			n, s = n+1, s[1:]
			continue
		}
		r, k := utf8.DecodeRune(s)
		n++
		if r > 0xFFFF {
			n++
		}
		s = s[k:]
	}
	return n
}

// openBracket finds the first bracket that is not closed, or the first one
// that closes nothing.
func openBracket(p string, a, b byte) int {
	var open []int
	set := false
	for i := 0; i < len(p); i++ {
		switch c := p[i]; {
		case c == '\\':
			i++
		case set:
			set = c != ']'
		case c == '[' && a != '[':
			set = true
		case c == a:
			open = append(open, i)
			set = a == '['
		case c == b && a != '[':
			if len(open) == 0 {
				return i
			}
			open = open[:len(open)-1]
		}
	}
	if len(open) == 0 {
		return 0
	}
	return open[len(open)-1]
}

func explain(p string, err error) error {
	var x *syntax.Error
	if !errors.As(err, &x) {
		return badPattern("This pattern is not valid.", 0)
	}
	at, msg := max(strings.Index(p, x.Expr), 0), ""
	switch x.Code {
	case syntax.ErrMissingParen:
		at, msg = openBracket(p, '(', ')'), "This pattern is not complete: a bracket is not closed."
	case syntax.ErrUnexpectedParen:
		at, msg = openBracket(p, '(', ')'), "A bracket is closed here that was never opened."
	case syntax.ErrMissingBracket:
		msg = "This pattern is not complete: a bracket is not closed."
	case syntax.ErrMissingRepeatArgument:
		msg = "There is nothing before this sign that could be repeated."
	case syntax.ErrInvalidRepeatOp:
		msg = "These signs for repeating cannot stand together."
	case syntax.ErrInvalidRepeatSize:
		msg = "This number of repetitions is not possible. The largest is 1,000."
	case syntax.ErrInvalidCharRange, syntax.ErrInvalidCharClass:
		msg = "This range of characters is not valid."
	case syntax.ErrTrailingBackslash:
		at, msg = len(p)-1, "This pattern is not complete: a character is missing after the backslash."
	case syntax.ErrInvalidEscape:
		msg = "The search does not know " + x.Expr + "."
		if len(x.Expr) == 2 && x.Expr[1] >= '1' && x.Expr[1] <= '9' {
			msg = "The search cannot look back at an earlier bracket with " + x.Expr + "."
		}
	case syntax.ErrInvalidPerlOp, syntax.ErrInvalidNamedCapture:
		msg = "The search cannot look ahead or back with " + x.Expr + "."
	case syntax.ErrLarge, syntax.ErrNestingDepth:
		at, msg = 0, "This pattern is too large."
	default:
		msg = "This pattern is not valid."
	}
	return badPattern(msg, units16([]byte(p[:min(at, len(p))])))
}

func letter(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }

// whole tells whether b[i:j] is not a part of a longer word.
func whole(b []byte, i, j int) bool {
	before, _ := utf8.DecodeLastRune(b[:i])
	first, _ := utf8.DecodeRune(b[i:j])
	last, _ := utf8.DecodeLastRune(b[i:j])
	after, _ := utf8.DecodeRune(b[j:])
	return !(i > 0 && letter(before) && letter(first)) && !(j < len(b) && letter(after) && letter(last))
}

var errSlow = errors.New("slow pattern")

// each calls fn for every hit in the lines of a text, in order. m are the
// places of the hit and its groups in the line.
func (f *finder) each(text []byte, fn func(no int, line []byte, m []int) bool) error {
	hay := text // as text, in small letters if size does not matter
	if f.quick != nil {
		if f.fold {
			hay = lower(bytes.Clone(text))
		}
		if !bytes.Contains(hay, f.quick) {
			return nil
		}
	}
	end := time.Now().Add(perFile)
	for no := 1; len(text) > 0; no++ {
		n, e := len(text), 0
		if f.quick != nil {
			// Go on at the next line that can match at all.
			k := bytes.Index(hay, f.quick)
			if k < 0 {
				return nil
			}
			if lf := bytes.LastIndexAny(text[:k], "\r\n"); lf >= 0 {
				a, b, c := ends(text[:lf+1])
				no, text, hay = no+a+b+c, text[lf+1:], hay[lf+1:]
				n = len(text)
			}
		}
		if k := bytes.IndexByte(text, '\n'); k >= 0 {
			n, e = k, 1
		}
		if k := bytes.IndexByte(text[:n], '\r'); k >= 0 {
			if k == n-1 && e == 1 {
				n, e = k, 2
			} else {
				n, e = k, 1
			}
		}
		line := text[:n]
		text, hay = text[n+e:], hay[n+e:]
		for _, m := range f.re.FindAllSubmatchIndex(line, -1) {
			if m[0] == m[1] || f.word && !whole(line, m[0], m[1]) {
				continue
			}
			if !fn(no, line, m) {
				return nil
			}
		}
		if no%16 == 0 || n > 4096 {
			if time.Now().After(end) {
				return errSlow
			}
		}
	}
	return nil
}

// hit prepares a place for the screen. Of a very long line only the
// surroundings are sent.
func (f *finder) hit(no int, line []byte, m []int) Hit {
	h := Hit{Line: no, Col: units16(line[:m[0]]), Len: units16(line[m[0]:m[1]])}
	a, b := 0, len(line)
	if b > lineShown {
		a = max(0, m[0]-60)
		b = min(len(line), max(m[1]+60, a+lineShown))
		b = min(b, a+4*lineShown)
		for a > 0 && !utf8.RuneStart(line[a]) {
			a--
		}
		for b < len(line) && !utf8.RuneStart(line[b]) {
			b--
		}
	} else {
		for a < m[0] && (line[a] == ' ' || line[a] == '\t') {
			a++
		}
	}
	h.Text, h.At = string(line[a:b]), units16(line[a:m[0]])
	if f.groups && len(m) > 2 {
		for i := 0; i < min(len(m), 20); i += 2 {
			s := ""
			if m[i] >= 0 {
				s = string(line[m[i]:m[i+1]])
			}
			if len(s) > 1000 {
				s = strings.ToValidUTF8(s[:1000], "")
			}
			h.Groups = append(h.Groups, s)
		}
	}
	return h
}

// sieve decides by name which files are searched.
type sieve struct{ only, without []*regexp.Regexp }

func newSieve(only, without []string) (s sieve, err error) {
	add := func(field string, in []string) (out []*regexp.Regexp) {
		if len(in) > 50 {
			err = fault.Invalid(field, "At most 50 entries are possible.")
			return nil
		}
		for _, p := range in {
			p = strings.TrimSuffix(strings.TrimSpace(p), "/")
			if p == "" || p == "." {
				continue
			}
			if p = strings.TrimPrefix(p, "./"); strings.HasPrefix(p, "../") || p == ".." {
				err = fault.Invalid(field, "Only folders inside this project are possible.")
				return nil
			}
			if strings.HasPrefix(p, ".") && !strings.ContainsAny(p, "/*?") && len(p) > 1 && p != ".env" && p != ".github" {
				// ".ts" is how many people write "*.ts"; names with a dot in
				// front are meant as well.
				p = "{" + p + ",*" + p + "}"
			}
			if !strings.Contains(p, "/") {
				p = "**/" + p
			}
			r := glob(p)
			if r == nil {
				err = fault.Invalid(field, "This entry is not valid: "+p)
				return nil
			}
			out = append(out, r)
		}
		return out
	}
	s.only, s.without = add("only", only), add("without", without)
	return s, err
}

func anyOf(l []*regexp.Regexp, rel string) bool {
	// "**/src" must also match at the top.
	return slices.ContainsFunc(l, func(r *regexp.Regexp) bool { return r.MatchString(rel) || r.MatchString("/"+rel) })
}

func (s sieve) leaves(rel string) bool { return anyOf(s.without, rel) }

// takes is asked for files. A folder in only stands for everything in it.
func (s sieve) takes(rel string) bool {
	if s.leaves(rel) {
		return false
	}
	if len(s.only) == 0 {
		return true
	}
	for p := rel; p != "." && p != "/"; p = path.Dir(p) {
		if anyOf(s.only, p) {
			return true
		}
	}
	return false
}

// walk calls fn for every file below root from several workers. fn gets the
// opened folder. It stops when ctx ends.
func walk(ctx context.Context, root *safefs.Dir, deps bool, s sieve, fn func(d *safefs.Dir, rel, n Name)) (left int) {
	var mu sync.Mutex
	wake := sync.NewCond(&mu)
	queue, busy := []Name{""}, 0
	stop := context.AfterFunc(ctx, func() { mu.Lock(); wake.Broadcast(); mu.Unlock() })
	defer stop()
	one := func(rel Name) (more []Name, skipped int) {
		d, err := root.Walk(rel, nil)
		if err != nil {
			return nil, 0
		}
		defer d.Close()
		var names []Name
		_ = d.Each(func(e safefs.Entry) error {
			p := e.Name
			if rel != "" {
				p = rel.Join(e.Name)
			}
			switch {
			case strings.HasPrefix(string(e.Name), safefs.TempPrefix):
			case e.Kind == safefs.Folder && heavy[e.Name] && !deps:
				skipped++
			case e.Kind == safefs.Folder && !s.leaves(string(p)):
				more = append(more, p)
			case e.Kind == safefs.File && s.takes(string(p)):
				names = append(names, e.Name)
			}
			return ctx.Err()
		})
		for _, n := range names {
			if ctx.Err() != nil {
				break
			}
			p := n
			if rel != "" {
				p = rel.Join(n)
			}
			fn(d, p, n)
		}
		return more, skipped
	}
	var wg sync.WaitGroup
	for range min(4, max(2, runtime.NumCPU())) {
		wg.Go(func() {
			mu.Lock()
			defer mu.Unlock()
			for {
				for len(queue) == 0 && busy > 0 && ctx.Err() == nil {
					wake.Wait()
				}
				if len(queue) == 0 || ctx.Err() != nil {
					wake.Broadcast()
					return
				}
				rel := queue[0]
				queue = queue[1:]
				busy++
				mu.Unlock()
				more, skipped := one(rel)
				mu.Lock()
				busy--
				left += skipped
				queue = append(queue, more...)
				wake.Broadcast()
			}
		})
	}
	wg.Wait()
	return left
}

// small reads a file that is not larger than most.
func small(d *safefs.Dir, n Name, most int64) (b []byte, st safefs.Info, large bool, err error) {
	f, st, err := d.OpenFile(n)
	if err != nil {
		return nil, st, false, err
	}
	defer f.Close()
	if st.Size > most {
		return nil, st, true, nil
	}
	b, err = readAll(f, st, most)
	if err == nil {
		st, err = safefs.StatFile(f)
	}
	return b, st, false, err
}

func search(c *ops.Call, in SearchIn, s *rpc.Stream) error {
	go func() { _, _ = io.Copy(io.Discard, s.Reader()) }()
	return searchIn(c, in, s.Send)
}

func searchIn(c context.Context, in SearchIn, send func(any) error) error {
	f, err := compile(in.Pattern)
	if err != nil {
		return err
	}
	sv, err := newSieve(in.Only, in.Without)
	if err != nil {
		return err
	}
	root, err := safefs.Open(in.Path)
	if err != nil {
		return safefs.Fault(err, in.Path.Base())
	}
	defer root.Close()

	ctx, cancel := context.WithCancel(c)
	defer cancel()
	done := SearchDone{Slow: []Name{}}
	var mu sync.Mutex
	var batch []HitFile
	var sent time.Time
	flush := func() {
		if len(batch) > 0 {
			if send(map[string]any{"files": batch}) != nil {
				cancel()
			}
			batch, sent = nil, time.Now()
		}
	}
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	over := make(chan struct{})
	var sender sync.WaitGroup
	sender.Go(func() {
		for {
			select {
			case <-tick.C:
				mu.Lock()
				flush()
				mu.Unlock()
			case <-over:
				return
			}
		}
	})
	left := walk(ctx, root, in.Deps, sv, func(d *safefs.Dir, rel, n Name) {
		b, st, large, err := small(d, n, searchFile)
		mu.Lock()
		done.Searched++
		if large {
			done.Large++
		}
		mu.Unlock()
		if err != nil || large || len(b) == 0 {
			return
		}
		form, text, _ := guess(b)
		if !text {
			return
		}
		t, exact := decode(b, form)
		x := HitFile{Path: rel, Hits: []Hit{}}
		err = f.each(t, func(no int, line []byte, m []int) bool {
			if len(x.Hits) == hitsInFile {
				x.More = true
				return false
			}
			x.Hits = append(x.Hits, f.hit(no, line, m))
			return ctx.Err() == nil
		})
		if err != nil {
			mu.Lock()
			if len(done.Slow) < 100 {
				done.Slow = append(done.Slow, rel)
			}
			mu.Unlock()
		}
		if len(x.Hits) == 0 {
			return
		}
		x.Version = version(b)
		x.Protected = !exact || !d.Access(n, unix.W_OK) || st.Kind != safefs.File
		mu.Lock()
		defer mu.Unlock()
		if room := hitsMax - done.Hits; room < len(x.Hits) {
			done.Partial = true
			cancel()
			if room <= 0 {
				return
			}
			x.Hits, x.More = x.Hits[:room], true
		}
		done.Files++
		done.Hits += len(x.Hits)
		batch = append(batch, x)
		if len(batch) >= 50 || time.Since(sent) > 50*time.Millisecond {
			flush()
		}
	})
	close(over)
	sender.Wait()
	if c.Err() != nil {
		return c.Err()
	}
	mu.Lock()
	defer mu.Unlock()
	flush()
	done.Left = left
	return send(map[string]any{"done": done})
}

// expander writes the new text of a hit. The browser does the same for the
// preview, see web/src/apps/editor/expand.ts.
func expand(with string, regex bool, line []byte, m []int, lineEnd string) []byte {
	if !regex {
		return []byte(with)
	}
	var out []byte
	group := func(i int) bool {
		if 2*i >= len(m) {
			return false
		}
		if m[2*i] >= 0 {
			out = append(out, line[m[2*i]:m[2*i+1]]...)
		}
		return true
	}
	for i := 0; i < len(with); i++ {
		c := with[i]
		if i+1 == len(with) || c != '$' && c != '\\' {
			out = append(out, c)
			continue
		}
		n := with[i+1]
		switch {
		case c == '\\' && n == 'n':
			out = append(out, lineEnd...)
			i++
		case c == '\\' && n == 't':
			out = append(out, '\t')
			i++
		case c == '\\' && n == '\\', c == '$' && n == '$':
			out = append(out, n)
			i++
		case c == '$' && n == '&':
			group(0)
			i++
		case c == '$' && n >= '0' && n <= '9':
			if i+2 < len(with) && with[i+2] >= '0' && with[i+2] <= '9' {
				if k, _ := strconv.Atoi(with[i+1 : i+3]); k > 0 && group(k) {
					i += 2
					continue
				}
			}
			if group(int(n - '0')) {
				i++
				continue
			}
			out = append(out, c)
		default:
			out = append(out, c)
		}
	}
	return out
}
