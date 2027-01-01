package trm

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/trm/keep"
	"github.com/nova-desktop/nova/internal/worker/trm/marks"
	"github.com/nova-desktop/nova/internal/worker/trm/past"
)

const (
	startMax = 4000
	textMax  = 4 << 20 // of a chosen part
	pathsMax = 500
	polite   = 10 * time.Second
)

// EndIn ends a shell: politely with ten seconds for the programs, or at once.
// Without either it is hung up and killed after three seconds.
type EndIn struct {
	ID  string `json:"id"`
	How string `json:"how,omitempty"` // politely, now
	// Reason is for an end that nobody asked for, such as a lost right.
	Reason string `json:"reason,omitempty"`
}

type TailIn struct {
	ID    string `json:"id"`
	Lines int    `json:"lines"`
}

type TailOut struct {
	Lines []string `json:"lines"`
	// Screen: a full-screen program is running; the lines are from before it.
	Screen bool `json:"screen"`
}

type OutputIn struct {
	ID      string `json:"id"`
	Colours bool   `json:"colours,omitempty"`
}

type SaveIn struct {
	OutputIn
	Folder safefs.Name `json:"folder,omitempty"` // that of the shell if empty
	Name   safefs.Name `json:"name"`
	// Text is a chosen part. Without it everything is saved.
	Text *string `json:"text,omitempty"`
}

type SaveOut struct {
	Path safefs.Name `json:"path"`
	Size int64       `json:"size"`
}

// Mount says that Inside of a container is Outside on the server.
type Mount struct {
	Inside  string `json:"inside"`
	Outside string `json:"outside"`
}

type PathsIn struct {
	Folder safefs.Name `json:"folder"`
	Paths  []string    `json:"paths"`
	// Commits are numbers that could belong to the repository of the folder.
	Commits []string `json:"commits,omitempty"`
	// Mounts translate the paths of a container. Nil: this is none.
	Mounts []Mount `json:"mounts,omitempty"`
}

type Target struct {
	Text string      `json:"text"`
	Path safefs.Name `json:"path"`
	Kind string      `json:"kind"` // file, folder
}

type PathsOut struct {
	Found   []Target `json:"found"`
	Commits []string `json:"commits"`
}

type BellIn struct {
	ID   string     `json:"id"`
	Bell *keep.Bell `json:"bell"`
}

type TypeIn struct {
	ID   string `json:"id"`
	Text string `json:"text"`
	Tag  string `json:"tag,omitempty"`
}

type ExtendIn struct {
	ID      string `json:"id"`
	Minutes int    `json:"minutes"`
}

type HistoryIn struct {
	Key     []byte `json:"key"`
	Search  string `json:"search,omitempty"`
	Folder  string `json:"folder,omitempty"`
	Project string `json:"project,omitempty"`
	Good    bool   `json:"good,omitempty"` // only successful ones
	Limit   int    `json:"limit,omitempty"`
}

type HistoryOut struct {
	Entries []PastEntry `json:"entries"`
	More    bool        `json:"more"`
}

// PastEntry is a command with the last time it was used.
type PastEntry struct {
	IDs     []string `json:"ids"`
	Command string   `json:"command"`
	Folder  string   `json:"folder"`
	Project string   `json:"project,omitempty"`
	Shell   string   `json:"shell,omitempty"`
	At      int64    `json:"at"`
	Ms      int64    `json:"ms"`
	Code    int      `json:"code"`
	Root    bool     `json:"root,omitempty"`
	Times   int      `json:"times"`
}

type ForgetIn struct {
	Key []byte   `json:"key"`
	IDs []string `json:"ids,omitempty"`
	All bool     `json:"all,omitempty"`
}

type ForgetOut struct {
	Count int `json:"count"`
}

func (s *shells) more(r *ops.Registry) {
	ops.Handle(r, "term.tail", func(c *ops.Call, in TailIn) (TailOut, error) {
		dir, _, err := s.find(c.Claims.Person, in.ID)
		if err != nil {
			return TailOut{}, err
		}
		return tail(dir, min(max(in.Lines, 1), 200)), nil
	})
	ops.Handle(r, "term.save", s.save)
	ops.Stream(r, "term.output", s.output)
	ops.Handle(r, "term.paths", func(c *ops.Call, in PathsIn) (PathsOut, error) { return findPaths(c, in) })
	ops.Handle(r, "term.bell", func(c *ops.Call, in BellIn) (keep.Info, error) {
		if b := in.Bell; b != nil && (len(b.Text) > 200 || b.SilentMs != 0 && (b.SilentMs < 5_000 || b.SilentMs > 24*time.Hour.Milliseconds())) {
			return keep.Info{}, fault.Invalid("bell", "Choose a silence from 5 seconds to a day, and a text of up to 200 characters.")
		}
		return s.running(c, in.ID, keep.Request{Op: "bell", Bell: in.Bell})
	})
	ops.Handle(r, "term.type", func(c *ops.Call, in TypeIn) (keep.Info, error) {
		return s.running(c, in.ID, keep.Request{Op: "type", Text: in.Text, Tag: in.Tag})
	})
	ops.Handle(r, "term.extend", func(c *ops.Call, in ExtendIn) (keep.Info, error) {
		t := time.Now().Add(time.Duration(in.Minutes) * time.Minute).UTC()
		return s.running(c, in.ID, keep.Request{Op: "extend", Until: &t})
	})
	ops.Handle(r, "term.history", s.history)
	ops.Handle(r, "term.forget", s.forget)
	s.remoteOps(r)
}

// answer is what a keeper says when it refuses.
type answer string

func (a answer) Error() string { return "keeper: " + string(a) }

func refused(err error) error {
	var a answer
	if !errors.As(err, &a) {
		return nil
	}
	switch string(a) {
	case keep.NoMarks:
		return fault.Spec("TRM-14-E1").WithStatus(409)
	case keep.IsBusy:
		return fault.New(409, "TRM-BUSY", "A program is running in this shell.", "Wait for its end, or use a new shell.")
	case keep.NotFit:
		return fault.New(409, "TRM-NOT-NOW", "This shell cannot do that now.", "Look at the shell and try again.")
	case "unknown request":
		return fault.New(409, "TRM-OLD-SHELL", "This shell was opened before the last update and does not know this yet.", "Use a new shell.")
	}
	return nil
}

// running asks a shell that has to be there.
func (s *shells) running(c *ops.Call, id string, r keep.Request) (keep.Info, error) {
	i, err := s.ask(c, c.Claims.Person, id, r)
	if err == nil && i.State != keep.Running {
		return i, fault.Spec("TRM-04-E1").WithStatus(409)
	}
	return i, err
}

func (s *shells) finish(c *ops.Call, in EndIn) (keep.Info, error) {
	r, wait := keep.Request{Op: "end", Reason: keep.ByPerson}, time.Second
	switch in.How {
	case "":
	case "politely":
		r.Polite, wait = true, polite
	case "now":
		r.Now, wait = true, 3*time.Second
	default:
		return keep.Info{}, fault.Invalid("how", "Choose politely or at once.")
	}
	if in.Reason == keep.ByRights || in.Reason == keep.ByTime {
		r.Reason = in.Reason
	}
	i, err := s.ask(c, c.Claims.Person, in.ID, r)
	for end := time.Now().Add(wait); err == nil && i.State == keep.Running && time.Now().Before(end) && c.Err() == nil; {
		time.Sleep(50 * time.Millisecond)
		i, err = s.ask(c, c.Claims.Person, in.ID, keep.Request{Op: "info"})
	}
	if err == nil && i.State == keep.Running && in.How == "politely" {
		return i, fault.Spec("TRM-16-E1").WithStatus(409).With("program", i.Program)
	}
	return i, err
}

// ---- saved output ----------------------------------------------------------

var (
	screenOn  = regexp.MustCompile(`\x1b\[\?(?:1049|1047|47)h`)
	screenOff = regexp.MustCompile(`\x1b\[\?(?:1049|1047|47)l`)
)

func lastOf(r *regexp.Regexp, b []byte) int {
	if l := r.FindAllIndex(b, -1); l != nil {
		return l[len(l)-1][0]
	}
	return -1
}

// tail returns the last lines without opening more than it needs.
func tail(dir string, lines int) (out TailOut) {
	out.Lines = []string{}
	b := keep.Newest(dir, 64<<10)
	if on := lastOf(screenOn, b); on > lastOf(screenOff, b) {
		b, out.Screen = b[:on], true
	}
	var f marks.Plain
	for l := range strings.SplitSeq(strings.ToValidUTF8(string(marks.Lines(f.Add(nil, b))), "�"), "\n") {
		if len(l) > 1000 {
			l = strings.ToValidUTF8(l[:1000], "") + "…"
		}
		out.Lines = append(out.Lines, l)
	}
	for n := len(out.Lines); n > 0 && strings.TrimSpace(out.Lines[n-1]) == ""; n-- {
		out.Lines = out.Lines[:n-1]
	}
	if n := len(out.Lines); n > lines {
		out.Lines = out.Lines[n-lines:]
	}
	return out
}

// reader gives the saved output as text. Sequences that do anything but colour
// are never in it.
type outputReader struct {
	l       *keep.Log
	at      uint64
	f       marks.Plain
	rest    []byte // a line that has not ended
	ready   []byte
	piece   []byte
	colours bool
}

func readOutput(dir string, colours bool) (*outputReader, error) {
	l, err := keep.OpenLog(dir)
	if err != nil {
		return nil, err
	}
	return &outputReader{l: l, at: l.Start(), f: marks.Plain{Colours: colours}, piece: make([]byte, 32<<10), colours: colours}, nil
}

func (r *outputReader) Read(p []byte) (int, error) {
	for len(r.ready) == 0 {
		if r.at >= r.l.End() {
			if len(r.rest) == 0 {
				return 0, io.EOF
			}
			r.ready, r.rest = r.form(r.rest), nil
			break
		}
		n, err := r.l.ReadAt(r.piece, r.at)
		if err != nil || n == 0 {
			r.at = r.l.End()
			continue
		}
		r.at += uint64(n)
		r.rest = r.f.Add(r.rest, r.piece[:n])
		if i := bytes.LastIndexByte(r.rest, '\n'); i >= 0 {
			r.ready = r.form(r.rest[:i+1])
			r.rest = slices.Clone(r.rest[i+1:])
		} else if len(r.rest) > 1<<20 {
			r.ready, r.rest = r.form(r.rest), nil
		}
	}
	n := copy(p, r.ready)
	r.ready = r.ready[n:]
	return n, nil
}

func (r *outputReader) form(b []byte) []byte {
	if r.colours {
		return bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
	}
	return marks.Lines(b)
}

func (s *shells) output(c *ops.Call, in OutputIn, st *rpc.Stream) error {
	dir, i, err := s.find(c.Claims.Person, in.ID)
	if err != nil {
		return err
	}
	r, err := readOutput(dir, in.Colours)
	if err != nil {
		return err
	}
	if err := st.Send(map[string]any{"name": "output-" + i.StartedAt.Local().Format("20060102-150405") + ".txt", "type": "text/plain"}); err != nil {
		return err
	}
	_, err = io.Copy(st, r)
	return err
}

func (s *shells) save(c *ops.Call, in SaveIn) (SaveOut, error) {
	_, i, err := s.find(c.Claims.Person, in.ID)
	if err != nil {
		return SaveOut{}, err
	}
	folder := in.Folder
	if folder == "" {
		if now, err := s.ask(c, c.Claims.Person, in.ID, keep.Request{Op: "info"}); err == nil {
			i = now
		}
		folder = safefs.Name(i.Folder)
	}
	if err := folder.CheckPath(); err != nil {
		return SaveOut{}, fault.Invalid("folder", "This is not a complete path.")
	}
	if err := in.Name.Check(); err != nil {
		return SaveOut{}, fault.Invalid("name", "This is not a name for a file.")
	}
	var r io.Reader
	if in.Text != nil {
		if len(*in.Text) > textMax {
			return SaveOut{}, fault.Invalid("text", "This part is too long. Save everything instead.")
		}
		r = strings.NewReader(*in.Text)
	} else if r, err = readOutput(s.dir(in.ID), in.Colours); err != nil {
		return SaveOut{}, err
	}
	d, err := safefs.Open(folder)
	if err != nil {
		return SaveOut{}, safefs.Fault(err, folder)
	}
	defer d.Close()
	w, err := d.WriteFile(in.Name, r, safefs.WriteOptions{New: true})
	if err != nil {
		return SaveOut{}, safefs.Fault(err, in.Name)
	}
	return SaveOut{folder.Join(in.Name), w.Size}, nil
}

// ---- links -----------------------------------------------------------------

var commitRule = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

// findPaths tells which of the candidates exist. A candidate is only looked
// at, never opened.
func findPaths(ctx context.Context, in PathsIn) (PathsOut, error) {
	out := PathsOut{Found: []Target{}, Commits: []string{}}
	if len(in.Paths) > pathsMax || len(in.Commits) > pathsMax {
		return out, fault.Invalid("paths", "These are too many at once.")
	}
	if err := in.Folder.CheckPath(); err != nil {
		return out, fault.Invalid("folder", "This is not a complete path.")
	}
	h := home()
	slices.SortFunc(in.Mounts, func(a, b Mount) int { return len(b.Inside) - len(a.Inside) })
	for _, t := range in.Paths {
		if t == "" || len(t) > 4096 || strings.ContainsRune(t, 0) {
			continue
		}
		p := t
		if in.Mounts == nil && (p == "~" || strings.HasPrefix(p, "~/")) {
			p = h + p[1:]
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(string(in.Folder), p)
		}
		p = filepath.Clean(p)
		if in.Mounts != nil {
			if p = outside(p, in.Mounts); p == "" {
				continue
			}
		}
		st, err := os.Stat(p)
		if err != nil || !st.IsDir() && !st.Mode().IsRegular() {
			continue
		}
		k := "file"
		if st.IsDir() {
			k = "folder"
		}
		out.Found = append(out.Found, Target{t, safefs.Name(p), k})
	}
	if c := slices.DeleteFunc(in.Commits, func(s string) bool { return !commitRule.MatchString(s) }); len(c) > 0 && in.Mounts == nil {
		out.Commits = append(out.Commits, commits(ctx, string(in.Folder), c)...)
	}
	return out, nil
}

func outside(p string, mounts []Mount) string {
	for _, m := range mounts {
		if m.Inside == "/" {
			return filepath.Join(m.Outside, p)
		}
		if p == m.Inside || strings.HasPrefix(p, m.Inside+"/") {
			return filepath.Join(m.Outside, p[len(m.Inside):])
		}
	}
	return ""
}

func commits(ctx context.Context, folder string, c []string) (out []string) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	// Asking for the kind of an object runs no hook and no program that the
	// settings of a foreign repository could name, and fetches nothing.
	cmd := exec.CommandContext(ctx, "/usr/bin/git", "-C", folder, "--no-pager", "-c", "core.fsmonitor=false", "cat-file", "--batch-check=%(objecttype)")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + home(), "LC_ALL=C", "GIT_NO_LAZY_FETCH=1", "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0"}
	cmd.Stdin = strings.NewReader(strings.Join(c, "\n") + "\n")
	cmd.WaitDelay = time.Second
	b, err := cmd.Output()
	if err != nil {
		return nil
	}
	l := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	for n := range min(len(l), len(c)) {
		if l[n] == "commit" {
			out = append(out, c[n])
		}
	}
	return out
}

// ---- history ---------------------------------------------------------------

func (s *shells) past() string { return filepath.Join(filepath.Dir(s.root), "history") }

var trims sync.Map // folder of a history -> time.Time

func (s *shells) book(c *ops.Call, key []byte) (*past.Book, error) {
	return past.Open(s.past(), key, c.Claims.Person)
}

func (s *shells) history(c *ops.Call, in HistoryIn) (HistoryOut, error) {
	out := HistoryOut{Entries: []PastEntry{}}
	if len(in.Search) > 500 || !utf8.ValidString(in.Search) {
		return out, fault.Invalid("search", "Search for up to 500 characters.")
	}
	b, err := s.book(c, in.Key)
	if err != nil {
		return out, err
	}
	words := strings.Fields(strings.ToLower(in.Search))
	limit := min(max(in.Limit, 1), 500)
	at := map[string]int{}
	n := 0
	err = b.Each(func(e past.Entry) bool {
		if n++; n%1000 == 0 && c.Err() != nil {
			return false
		}
		if in.Good && e.Code != 0 || in.Folder != "" && e.Folder != in.Folder || in.Project != "" && e.Project != in.Project {
			return true
		}
		if len(words) > 0 {
			low := strings.ToLower(e.Command)
			for _, w := range words {
				if !strings.Contains(low, w) {
					return true
				}
			}
		}
		if i, ok := at[e.Command]; ok {
			o := &out.Entries[i]
			if o.Times++; len(o.IDs) < 1000 {
				o.IDs = append(o.IDs, e.ID)
			}
			return true
		}
		if len(out.Entries) == limit {
			out.More = true
			return false
		}
		at[e.Command] = len(out.Entries)
		out.Entries = append(out.Entries, PastEntry{[]string{e.ID}, e.Command, e.Folder, e.Project, e.Shell, e.At, e.Ms, e.Code, e.Root, 1})
		return true
	})
	if last, ok := trims.Load(c.Claims.Person); !ok || time.Since(last.(time.Time)) > time.Hour {
		trims.Store(c.Claims.Person, time.Now())
		go func() { _, _ = b.Trim(past.Most) }()
	}
	return out, err
}

func (s *shells) forget(c *ops.Call, in ForgetIn) (out ForgetOut, err error) {
	b, err := s.book(c, in.Key)
	if err != nil {
		return out, err
	}
	if in.All {
		return out, b.Clear()
	}
	if len(in.IDs) == 0 || len(in.IDs) > 1000 {
		return out, fault.Invalid("ids", "Choose what to delete.")
	}
	out.Count, err = b.Remove(in.IDs)
	return out, err
}

// ---- memory ----------------------------------------------------------------

// weigh adds the memory of everything that runs in each shell.
func weigh(l []keep.Info) []keep.Info {
	if !slices.ContainsFunc(l, func(i keep.Info) bool { return i.State == keep.Running }) {
		return l
	}
	kids, size := processes()
	for n := range l {
		i := &l[n]
		if i.State != keep.Running {
			continue
		}
		if i.Raised != nil {
			b, _ := os.ReadFile("/sys/fs/cgroup/system.slice/" + unitOf(i.ID) + "/memory.current")
			i.Memory, _ = strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
			continue
		}
		for next := []int{i.Pid}; len(next) > 0; next = next[1:] {
			i.Memory += size[next[0]]
			next = append(next, kids[next[0]]...)
		}
	}
	return l
}
