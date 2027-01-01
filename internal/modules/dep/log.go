package dep

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/rpc"
)

// The log of a run lies in files of Core, one folder for each run. A step
// writes pieces of a few megabytes; when it has written more than the limit,
// its oldest piece goes, so the end is always there (DEP-06-E1).

const (
	stepMax  = 50 << 20
	pieceMax = 5 << 20
	lineMax  = 16 << 10
)

// LogLine is one line as the interface gets it.
type LogLine struct {
	N    int64  `json:"n"`
	Step string `json:"step"`
	At   string `json:"at"`
	Bad  bool   `json:"bad,omitempty"`
	Text string `json:"text"`
}

// book writes the log of one run and tells those who read along.
type book struct {
	dir string
	pos map[string]int // place of a step in the order of the run

	mu    sync.Mutex
	n     int64
	step  string
	piece int
	size  int
	kept  []string // pieces of the step
	f     *os.File
	w     *bufio.Writer
	cut   bool
	lines int64
	eye   finder
	last  time.Time
	news  chan struct{} // closed and replaced with every change
	over  bool
}

func (m *Module) logDir(run string) string {
	return filepath.Join(m.k.Dirs.Core(), "releases", run)
}

func (m *Module) openBook(run string) (*book, error) {
	d := m.logDir(run)
	if err := os.MkdirAll(d, 0o700); err != nil {
		return nil, err
	}
	b := &book{dir: d, pos: map[string]int{}, news: make(chan struct{}), last: time.Now()}
	// After a restart the numbers go on behind the last line.
	_ = b.read(context.Background(), "", 0, func(l LogLine) bool { b.n = max(b.n, l.N); return true })
	for _, p := range b.pieces() {
		b.pos[p.step] = p.pos
	}
	m.mu.Lock()
	m.books[run] = b
	m.mu.Unlock()
	return b, nil
}

func (m *Module) book(run string) *book {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.books[run]
}

func (m *Module) closeBook(run string) {
	m.mu.Lock()
	b := m.books[run]
	delete(m.books, run)
	m.mu.Unlock()
	if b != nil {
		b.mu.Lock()
		b.shut()
		b.over = true
		close(b.news)
		b.mu.Unlock()
	}
}

func (b *book) shut() {
	if b.f != nil {
		_ = b.w.Flush()
		b.f.Close()
		b.f = nil
	}
}

type piece struct {
	pos, n     int
	step, path string
}

// pieces are the files of a log in the order in which they are read.
func (b *book) pieces() []piece {
	l, _ := os.ReadDir(b.dir)
	out := []piece{}
	for _, e := range l {
		f := strings.SplitN(strings.TrimSuffix(e.Name(), ".log"), "_", 3) // 003_npm-ci_0001.log
		if len(f) != 3 {
			continue
		}
		pos, err1 := strconv.Atoi(f[0])
		n, err2 := strconv.Atoi(f[2])
		if err1 == nil && err2 == nil {
			out = append(out, piece{pos, n, f[1], filepath.Join(b.dir, e.Name())})
		}
	}
	slices.SortFunc(out, func(x, y piece) int {
		if x.pos != y.pos {
			return x.pos - y.pos
		}
		return x.n - y.n
	})
	return out
}

// begin starts the part of a step.
func (b *book) begin(step string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.shut()
	if _, ok := b.pos[step]; !ok {
		b.pos[step] = len(b.pos)
	}
	b.step, b.piece, b.size, b.kept, b.cut, b.lines, b.eye, b.last = step, 0, 0, nil, false, 0, finder{}, time.Now()
}

// end returns what is known about the text of the step.
func (b *book) end() (lines int64, cut bool, cause *Cause) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.w != nil && b.f != nil {
		_ = b.w.Flush()
	}
	b.tell()
	return b.lines, b.cut, b.eye.best()
}

func (b *book) tell() {
	if !b.over {
		close(b.news)
		b.news = make(chan struct{})
	}
}

func (b *book) write(l []release.Line) error {
	if len(l) == 0 {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, x := range l {
		if len(x.Text) > lineMax {
			x.Text = strings.ToValidUTF8(x.Text[:lineMax], "") + " …"
		}
		if b.f == nil || b.size > pieceMax {
			if err := b.turn(); err != nil {
				return err
			}
		}
		b.n++
		b.lines++
		y := LogLine{b.n, b.step, core.FormatTime(x.At), x.Bad, x.Text}
		b.eye.look(y)
		s, err := json.Marshal(y)
		if err != nil {
			return err
		}
		if _, err := b.w.Write(append(s, '\n')); err != nil {
			return err
		}
		b.size += len(s) + 1
	}
	b.last = time.Now()
	err := b.w.Flush()
	b.tell()
	return err
}

func (b *book) turn() error {
	b.shut()
	b.piece++
	b.size = 0
	p := filepath.Join(b.dir, fmt.Sprintf("%03d_%s_%04d.log", b.pos[b.step], b.step, b.piece))
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	b.f, b.w = f, bufio.NewWriterSize(f, 64<<10)
	if b.kept = append(b.kept, p); len(b.kept) > stepMax/pieceMax {
		_ = os.Remove(b.kept[0])
		b.kept, b.cut = b.kept[1:], true
	}
	return nil
}

// say writes one line of NOVA itself.
func (b *book) say(format string, a ...any) {
	_ = b.write([]release.Line{{At: time.Now(), Text: fmt.Sprintf(format, a...)}})
}

// read calls fn for every line behind after; fn returns false to stop.
func (b *book) read(ctx context.Context, step string, after int64, fn func(LogLine) bool) error {
	for _, p := range b.pieces() {
		if step != "" && p.step != step {
			continue
		}
		more, err := readPiece(ctx, p.path, after, fn)
		if err != nil && !errors.Is(err, os.ErrNotExist) { // the oldest piece may go meanwhile
			return err
		}
		if !more {
			return nil
		}
	}
	return nil
}

func readPiece(ctx context.Context, path string, after int64, fn func(LogLine) bool) (more bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return true, err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 64<<10)
	for ctx.Err() == nil {
		s, err := r.ReadBytes('\n')
		if err != nil {
			// A line that is just being written is read the next time.
			if errors.Is(err, io.EOF) {
				err = nil
			}
			return true, err
		}
		var l LogLine
		if json.Unmarshal(s, &l) != nil || l.N <= after {
			continue
		}
		if !fn(l) {
			return false, nil
		}
	}
	return false, ctx.Err()
}

// ---- the line that looks like the cause -------------------------------------------

type known struct {
	key  string
	rule *regexp.Regexp
}

// The interface has a sentence for each key (releases.known.<key>).
var knowns = []known{
	{"memory", regexp.MustCompile(`(?i)heap out of memory|allocation failed.*memory|cannot allocate memory|\bMemoryError\b|signal: killed|ENOMEM`)},
	{"disk", regexp.MustCompile(`(?i)no space left on device|ENOSPC|disk quota exceeded`)},
	{"peer", regexp.MustCompile(`ERESOLVE|unable to resolve dependency tree|conflicting peer dependency`)},
	{"lock", regexp.MustCompile(`(?i)npm ci. can only install|package-lock\.json.*(not in sync|out of date)|lock file.*(not up to date|out of date|outdated)|frozen-lockfile`)},
	{"package", regexp.MustCompile(`(?i)E404|404 Not Found - GET|No matching distribution found|No matching version found|Could not find a version that satisfies`)},
	{"wheel", regexp.MustCompile(`(?i)failed building wheel|failed-wheel-build|error: command '.*(gcc|cc|clang)' failed|gyp ERR!`)},
	{"module", regexp.MustCompile(`(?i)cannot find module|module not found|ModuleNotFoundError|ERR_MODULE_NOT_FOUND|Cannot resolve ['"]`)},
	{"port", regexp.MustCompile(`EADDRINUSE|(?i)address already in use`)},
	{"variable", regexp.MustCompile(`(?i)(missing|required|undefined|not set).{0,40}(environment variable|env var)|(environment variable|env var).{0,60}(missing|required|not set|not found|undefined)|KeyError: '[A-Z_]{3,}'`)},
	{"database", regexp.MustCompile(`(?i)ECONNREFUSED.*(5432|3306|27017|6379)|could not connect to server|Can't connect to (MySQL|server)|connection refused.*(postgres|mysql)|password authentication failed|P100[01]\b`)},
	{"types", regexp.MustCompile(`error TS\d{3,5}|Type error:`)},
	{"network", regexp.MustCompile(`(?i)ENOTFOUND|EAI_AGAIN|ETIMEDOUT|ECONNRESET|Temporary failure in name resolution|network is unreachable`)},
	{"rights", regexp.MustCompile(`(?i)EACCES|permission denied|EROFS|read-only file system`)},
	{"command", regexp.MustCompile(`(?i)command not found|: not found$|npm (ERR!|error) [Mm]issing script`)},
	{"syntax", regexp.MustCompile(`\bSyntaxError\b`)},
}

var (
	looksBad = regexp.MustCompile(`(?i)\b(error|fatal|exception|failed|traceback|panic)\b`)
	harmless = regexp.MustCompile(`(?i)\b(0 errors?|no errors?|0 failed|error-|errors?\.(js|ts|py)|warn(ing)?)\b`)
)

// finder keeps the first line with a known cause, the first that looks bad
// and the last one with any text: the first is rarely wrong, the last often.
type finder struct{ known, bad, last *Cause }

func (f *finder) look(l LogLine) {
	t := strings.TrimSpace(l.Text)
	if t == "" {
		return
	}
	// What went wrong stands at the beginning of a line; whole bundles in one
	// line would only take time.
	if len(t) > 1000 {
		t = t[:1000]
	}
	text := t
	if len(text) > 500 {
		text = strings.ToValidUTF8(text[:500], "") + " …"
	}
	if f.known == nil {
		for _, k := range knowns {
			if k.rule.MatchString(t) {
				f.known = &Cause{l.N, k.key, text}
				break
			}
		}
	}
	if f.bad == nil && looksBad.MatchString(t) && !harmless.MatchString(t) {
		f.bad = &Cause{N: l.N, Text: text}
	}
	f.last = &Cause{N: l.N, Text: text}
}

func (f *finder) best() *Cause {
	if f.known != nil {
		return f.known
	}
	if f.bad != nil {
		return f.bad
	}
	return f.last
}

// ---- for the interface ---------------------------------------------------------------

type LogIn struct {
	Run   string `json:"run"`
	Step  string `json:"step,omitempty"`
	After int64  `json:"after,omitempty"`
	Only  string `json:"only,omitempty"`
}

type logMsg struct {
	Lines []LogLine `json:"lines,omitempty"`
	Step  *Step     `json:"step,omitempty"`
	Quiet int64     `json:"quiet,omitempty"` // ms since the last line
}

const pageMax = 1000

// follow streams the log of a run until it is over.
func (m *Module) followLog(c *core.Ctx, in LogIn, s *rpc.Stream) error {
	_, err := m.seenRun(c, in.Run)
	if err != nil {
		return err
	}
	if in.Only != "" && !slices.Contains([]string{"steps", "all", "errors"}, in.Only) {
		return fault.Invalid("only", "Choose steps, all or errors.")
	}
	told := map[string]Step{}
	states := func(r *Run) error {
		for _, x := range r.Steps {
			if old, ok := told[x.ID]; ok && old == x {
				continue
			}
			told[x.ID] = x
			if err := s.Send(logMsg{Step: &x}); err != nil {
				return err
			}
		}
		return nil
	}
	after := in.After
	quiet := time.NewTicker(10 * time.Second)
	defer quiet.Stop()
	for {
		b := m.book(in.Run)
		var news chan struct{}
		var last time.Time
		if b != nil {
			b.mu.Lock()
			news, last = b.news, b.last
			b.mu.Unlock()
		}
		r, err := m.run(c, in.Run)
		if err != nil {
			return err
		}
		if err := states(r); err != nil {
			return err
		}
		from := b
		if from == nil {
			from = &book{dir: m.logDir(in.Run)}
		}
		if in.Only != "steps" {
			page := []LogLine{}
			var sent error
			flush := func() bool {
				if len(page) > 0 {
					sent = s.Send(logMsg{Lines: page})
					page = page[:0]
				}
				return sent == nil
			}
			err := from.read(c, in.Step, after, func(l LogLine) bool {
				after = max(after, l.N)
				if in.Only == "errors" && !l.Bad && !looksBad.MatchString(l.Text) {
					return true
				}
				page = append(page, l)
				return len(page) < pageMax || flush()
			})
			flush()
			if err := errors.Join(err, sent); err != nil {
				return err
			}
		}
		if b == nil {
			return nil
		}
		select {
		case <-c.Done():
			return c.Err()
		case <-news:
			// Lines come in groups; five looks a second are enough for the eye.
			select {
			case <-c.Done():
				return c.Err()
			case <-time.After(200 * time.Millisecond):
			}
		case <-quiet.C:
			if err := s.Send(logMsg{Quiet: time.Since(last).Milliseconds()}); err != nil {
				return err
			}
		}
	}
}

// saveLog writes the whole text of a run for a file.
func (m *Module) saveLog(c *core.Ctx, in RunIn, s *rpc.Stream) error {
	r, err := m.seenRun(c, in.Run)
	if err != nil {
		return err
	}
	a := m.get(r.App)
	name := "release"
	if a != nil {
		name = a.Name
	}
	if err := s.Send(core.Data{"name": name + "-" + r.StartedAt[:10] + ".log", "size": -1, "type": "text/plain; charset=utf-8", "inline": false}); err != nil {
		return err
	}
	w := bufio.NewWriterSize(s, 64<<10)
	step := ""
	err = (&book{dir: m.logDir(r.ID)}).read(c, "", 0, func(l LogLine) bool {
		if l.Step != step {
			step = l.Step
			title := step
			if x := r.step(step); x != nil {
				title = x.Title
			}
			fmt.Fprintf(w, "\n== %s\n", title)
		}
		_, err := fmt.Fprintf(w, "%s %s\n", l.At, l.Text)
		return err == nil
	})
	return errors.Join(err, w.Flush())
}
