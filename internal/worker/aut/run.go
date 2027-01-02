package aut

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Output is what is kept of one run.
const Output = 5 << 20

const inputEnd = "NOVA_INPUT_END"

// Module runs the work of one account.
type Module struct {
	Units *unit.Units
	Home  string
	// Self is the program that makes requests.
	Self string
	// Crontab and Etc are replaced by tests.
	Crontab string
	Etc     string
	Copies  string // folder for copies of the table
}

// Default is the module for the account of this process.
func Default() *Module {
	home, _ := os.UserHomeDir()
	self, err := os.Executable()
	if err != nil {
		self = "/usr/bin/nova"
	}
	self = strings.TrimSuffix(self, " (deleted)")
	state := filepath.Dir(unit.Root())
	m := &Module{Units: &unit.Units{Root: filepath.Join(state, "runs")}, Home: home, Self: self, Crontab: "/usr/bin/crontab", Etc: "/etc", Copies: state}
	if os.Getenv("NOVA_DEV_ROOT") != "" {
		m.Units.Program = []string{self, "part"}
	}
	return m
}

// Request is a call of an address instead of a command.
type Request struct {
	Method  string            `json:"method"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    string            `json:"body,omitempty"`
}

// Work is one run. Values of secrets are only in Hand, which is never written
// to a disk.
type Work struct {
	Run     string            `json:"run"` // aut-<schedule>-<run>
	Title   string            `json:"title"`
	Command string            `json:"command,omitempty"`
	Input   string            `json:"input,omitempty"`
	Shell   string            `json:"shell,omitempty"`
	Request *Request          `json:"request,omitempty"`
	Dir     string            `json:"dir,omitempty"` // the home folder if empty
	Env     map[string]string `json:"env,omitempty"`
	LimitMs int64             `json:"limitMs"`
	// Priority: low, normal or high.
	Priority string     `json:"priority"`
	Watch    []string   `json:"watch,omitempty"`
	Hand     *unit.Hand `json:"hand,omitempty"`
}

type RunIn struct {
	Run string `json:"run"`
}

// State of a run, as Core needs it.
type State struct {
	Known   bool     `json:"known"`
	Running bool     `json:"running"`
	Reason  string   `json:"reason,omitempty"` // of unit
	Code    int      `json:"code"`
	Started string   `json:"started,omitempty"`
	Ended   string   `json:"ended,omitempty"`
	CPUMs   int64    `json:"cpuMs"`
	Peak    int64    `json:"peak"`
	Seen    []string `json:"seen,omitempty"`
	Left    int      `json:"left,omitempty"`
	Detail  string   `json:"detail,omitempty"`
	// Size of the output and whether its beginning is no longer there.
	Size int64 `json:"size"`
	Cut  bool  `json:"cut"`
	// Last are the last lines, only of a run that is over.
	Last []string `json:"last,omitempty"`
}

var (
	runRule = regexp.MustCompile(`^aut-[a-z0-9]{1,40}-[a-z0-9]{1,40}$`)
	shells  = []string{"/bin/sh", "/bin/bash", "/usr/bin/bash", "/bin/dash", "/usr/bin/sh", "/usr/bin/dash", "/bin/zsh", "/usr/bin/zsh"}
	methods = []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}
	header  = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]{1,100}$")
)

// Check refuses what does not fit, whoever sent it.
func (r *Request) Check() error {
	if !slices.Contains(methods, r.Method) {
		return fault.Invalid("method", "Choose GET, HEAD, POST, PUT, PATCH or DELETE.")
	}
	u, err := url.Parse(r.URL)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" || len(r.URL) > 4000 || strings.ContainsFunc(r.URL, func(c rune) bool { return c <= ' ' || c == 0x7f }) {
		return fault.Invalid("url", "Write a complete address, such as https://example.org/refresh.")
	}
	if u.User != nil {
		return fault.Invalid("url", "An address must not contain a password. Use a header with a secret.")
	}
	if len(r.Headers) > 50 || len(r.Body) > 64<<10 {
		return fault.Invalid("body", "This is too much for one request.")
	}
	for n, v := range r.Headers {
		if !header.MatchString(n) || len(v) > 8000 || strings.ContainsAny(v, "\r\n\x00") {
			return fault.Invalid("headers", "This header cannot be sent: "+n+".")
		}
	}
	return nil
}

// Check refuses work that could not run or that hides something.
func (w *Work) Check() error {
	switch {
	case (w.Command == "") == (w.Request == nil):
		return fault.Invalid("command", "Write a command, or choose a request.")
	case len(w.Command) > 16<<10 || strings.ContainsRune(w.Command, 0) || strings.TrimSpace(w.Command) == "" && w.Request == nil:
		return fault.Invalid("command", "Write a command.")
	case len(w.Input) > 64<<10 || strings.ContainsRune(w.Input, 0) || strings.Contains(w.Input, inputEnd):
		return fault.Invalid("input", "This input is too long.")
	case w.Shell != "" && !slices.Contains(shells, w.Shell):
		return fault.Invalid("shell", "NOVA does not use this shell.")
	case w.Dir != "" && !filepath.IsAbs(w.Dir):
		return fault.Invalid("dir", "Write the complete path of the folder.")
	case w.LimitMs < 1000 || w.LimitMs > (7*24*time.Hour).Milliseconds():
		return fault.Invalid("limit", "Choose a time limit from 1 second to 7 days.")
	case !slices.Contains([]string{"low", "normal", "high"}, w.Priority):
		return fault.Invalid("priority", "Choose low, normal or high.")
	case len(w.Watch) > 10 || slices.ContainsFunc(w.Watch, func(s string) bool { return s == "" || len(s) > 200 }):
		return fault.Invalid("words", "A word may have up to 200 characters.")
	case len(w.Env) > 200:
		return fault.Invalid("env", "There are too many variables.")
	}
	for n, v := range w.Env {
		if !unit.EnvName(n) || strings.ContainsRune(v, 0) || len(v) > 32<<10 {
			return fault.Invalid("env", "This variable cannot be set: "+n+".")
		}
	}
	if w.Request != nil {
		return w.Request.Check()
	}
	return nil
}

// spec is the same for a real run and for a trial, so that a trial proves
// something.
func (m *Module) spec(w Work) (unit.Spec, error) {
	dir := m.Home
	if w.Dir != "" {
		dir = filepath.Clean(w.Dir)
	}
	if err := (safefs.Name(dir)).CheckPath(); err != nil {
		return unit.Spec{}, fault.Invalid("dir", "This is not a path.")
	}
	d, err := safefs.Open(safefs.Name(dir))
	if err != nil {
		return unit.Spec{}, safefs.Fault(err, safefs.Name(dir))
	}
	d.Close()
	env := map[string]string{"HOME": m.Home, "PATH": "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "LANG": "C.UTF-8", "NO_COLOR": "1", "PYTHONUNBUFFERED": "1"}
	if u, err := user.Current(); err == nil {
		env["USER"], env["LOGNAME"] = u.Username, u.Username
	}
	if v := os.Getenv("XDG_RUNTIME_DIR"); v != "" {
		env["XDG_RUNTIME_DIR"] = v
	}
	shell := w.Shell
	if shell == "" {
		shell = "/bin/sh"
	}
	env["SHELL"] = shell
	for n, v := range w.Env {
		env[n] = v
	}
	s := unit.Spec{ID: w.Run, Title: w.Title, Dir: dir, Env: env, Once: true, Limit: time.Duration(w.LimitMs) * time.Millisecond, Tasks: 2048, Watch: w.Watch, Hand: w.Hand}
	switch {
	case w.Request != nil:
		b, err := json.Marshal(w.Request)
		if err != nil {
			return s, err
		}
		env["NOVA_REQUEST"] = string(b)
		s.Command = []string{m.Self, "scheduled-request"}
	case w.Input != "":
		// The group around the command gives the input to its first program.
		s.Command = []string{shell, "-c", "{ " + w.Command + "\n} <<'" + inputEnd + "'\n" + w.Input + "\n" + inputEnd + "\n"}
	default:
		s.Command = []string{shell, "-c", w.Command}
	}
	switch w.Priority {
	case "low":
		s.Nice, s.Weight = 10, 20
	case "high":
		s.Weight = 400
	}
	return s, nil
}

func (m *Module) Start(ctx context.Context, w Work) (State, error) {
	if !runRule.MatchString(w.Run) {
		return State{}, fault.NotFound()
	}
	if err := w.Check(); err != nil {
		return State{}, err
	}
	if s, _ := m.State(w.Run); s.Known {
		return s, nil // Core asks again after a restart of its own
	}
	s, err := m.spec(w)
	if err != nil {
		return State{}, err
	}
	if _, err = m.Units.Start(ctx, s); errors.Is(err, unit.ErrNoMemory) {
		return State{}, fault.New(409, "SCR-NO-MEMORY", "This account has no storage in memory, so a secret cannot be handed over as a file.", "Hand it over as a variable instead.")
	} else if err != nil && !errors.Is(err, unit.ErrRunning) {
		return State{}, err
	}
	return m.State(w.Run)
}

func (m *Module) dir(run string) (string, error) {
	if !runRule.MatchString(run) {
		return "", fault.NotFound()
	}
	return m.Units.Dir(run)
}

func stamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

func (m *Module) State(run string) (State, error) {
	dir, err := m.dir(run)
	if err != nil {
		return State{}, err
	}
	s := m.Units.State(run)
	out := State{Known: s.Phase != "", Running: s.Running(), Reason: s.Reason, Code: s.Code, CPUMs: s.CPU.Milliseconds(), Peak: s.Peak, Seen: s.Seen, Left: s.Left, Detail: s.Detail}
	if !out.Known {
		return out, nil
	}
	out.Started = stamp(s.StartedAt)
	if s.EndedAt != nil {
		out.Ended = stamp(*s.EndedAt)
	}
	if !out.Running {
		if out.Cut, err = trim(dir); err != nil {
			return out, err
		}
		l, err := unit.Tail(dir, 60)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return out, err
		}
		for _, x := range l {
			if x.S != "n" {
				out.Last = append(out.Last, x.T)
			}
		}
		out.Last = out.Last[max(0, len(out.Last)-30):]
	}
	for _, n := range []string{"log", "log.1"} {
		if st, err := os.Stat(filepath.Join(dir, n)); err == nil {
			out.Size += st.Size()
		}
	}
	return out, nil
}

// trim keeps the last part of the output of a run that is over, in one file.
// Whether the beginning is missing shows the number of its first line.
func trim(dir string) (cut bool, err error) {
	old, now := filepath.Join(dir, "log.1"), filepath.Join(dir, "log")
	if b, err := os.ReadFile(old); err == nil {
		c, err := os.ReadFile(now)
		if err != nil {
			return false, err
		}
		b = append(b, c...)
		if len(b) > Output {
			b = b[len(b)-Output:]
			if i := bytes.IndexByte(b, '\n'); i >= 0 {
				b = b[i+1:]
			}
		}
		if err := os.WriteFile(now+".new", b, 0o600); err != nil {
			return false, err
		}
		if err := errors.Join(os.Rename(now+".new", now), os.Remove(old)); err != nil {
			return false, err
		}
	}
	f, err := os.Open(now)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	b := make([]byte, 20)
	n, _ := f.Read(b)
	head, _, _ := strings.Cut(string(b[:n]), " ")
	first, err := strconv.ParseInt(head, 10, 64)
	return err == nil && first > 1, nil
}

// Wait returns when the run is over, or after half a minute with how it is.
func (m *Module) Wait(ctx context.Context, run string) (State, error) {
	if _, err := m.dir(run); err != nil {
		return State{}, err
	}
	w, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if _, err := m.Units.Wait(w, run, nil); err != nil && ctx.Err() != nil {
		return State{}, ctx.Err()
	}
	return m.State(run)
}

func (m *Module) Stop(ctx context.Context, run string) (State, error) {
	if _, err := m.dir(run); err != nil {
		return State{}, err
	}
	if _, err := m.Units.Stop(ctx, run); err != nil {
		return State{}, err
	}
	return m.State(run)
}

type LogIn struct {
	Run   string `json:"run"`
	After int64  `json:"after"`
	Limit int    `json:"limit"`
	// Begins: Core has ordered the run, so it may not be there yet.
	Begins bool `json:"begins,omitempty"`
}

type LogOut struct {
	Lines []unit.Line `json:"lines"`
	// Over: nothing will follow.
	Over bool `json:"over,omitempty"`
}

func (m *Module) Tail(in LogIn) (LogOut, error) {
	out := LogOut{Lines: []unit.Line{}}
	dir, err := m.dir(in.Run)
	if err != nil {
		return out, err
	}
	l, err := unit.Tail(dir, min(max(in.Limit, 1), 20_000))
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	if l != nil {
		out.Lines = l
	}
	out.Over = !m.Units.State(in.Run).Running()
	return out, err
}

// toBegin is longer than unit.Start waits for a keeper.
const toBegin = 20 * time.Second

// Follow sends the output until the run is over.
func (m *Module) Follow(ctx context.Context, in LogIn, send func(LogOut) error) error {
	dir, err := m.dir(in.Run)
	if err != nil {
		return err
	}
	outer := ctx
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	over := false
	// The note of the end tells it at once. This is for runs whose keeper was
	// killed, and for old ones.
	go func() {
		began := time.Now()
		for still := 0; still < 2; {
			// A busy server needs a while to begin: that is not the end.
			if s := m.Units.State(in.Run); s.Running() || in.Begins && s.Phase == "" && time.Since(began) < toBegin {
				still = 0
			} else {
				still++
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(400 * time.Millisecond):
			}
		}
		cancel()
	}()
	err = unit.Follow(ctx, dir, in.After, min(max(in.Limit, 1), 20_000), func(l []unit.Line) error {
		for _, x := range l {
			over = over || x.S == "n" && strings.HasPrefix(x.T, "ended ")
		}
		if l == nil {
			l = []unit.Line{}
		}
		if over {
			defer cancel()
		}
		return send(LogOut{l, over})
	})
	if over {
		return nil
	}
	if outer.Err() == nil && errors.Is(err, context.Canceled) {
		return send(LogOut{[]unit.Line{}, true})
	}
	return err
}

type KeepIn struct {
	Schedule string `json:"schedule"`
	// Days and Bytes limit the outputs; 0 days removes everything.
	Days  int   `json:"days"`
	Bytes int64 `json:"bytes"`
}

type KeepOut struct {
	Removed []string `json:"removed"`
	Size    int64    `json:"size"`
}

const mostRuns = 2000

// Keep removes the outputs of a schedule that are too old or too many, the
// oldest first.
func (m *Module) Keep(in KeepIn) (KeepOut, error) {
	out := KeepOut{Removed: []string{}}
	if !runRule.MatchString("aut-" + in.Schedule + "-x") {
		return out, fault.NotFound()
	}
	type old struct {
		id   string
		at   time.Time
		size int64
	}
	var l []old
	for _, id := range m.Units.List("aut-" + in.Schedule + "-") {
		s := m.Units.State(id)
		if s.Running() {
			continue
		}
		x := old{id: id, at: s.StartedAt}
		dir, _ := m.Units.Dir(id)
		files, _ := os.ReadDir(dir)
		for _, f := range files {
			if i, err := f.Info(); err == nil {
				x.size += i.Size()
			}
		}
		l = append(l, x)
	}
	slices.SortFunc(l, func(a, b old) int { return b.at.Compare(a.at) })
	var failed error
	for i, x := range l {
		if in.Days > 0 && i < mostRuns && (out.Size+x.size <= in.Bytes || i == 0) && time.Since(x.at) < time.Duration(in.Days)*24*time.Hour {
			out.Size += x.size
			continue
		}
		if err := m.Units.Forget(x.id); err != nil {
			failed = errors.Join(failed, err)
			continue
		}
		out.Removed = append(out.Removed, strings.TrimPrefix(x.id, "aut-"+in.Schedule+"-"))
	}
	return out, failed
}

// LookOut is what can be said about work without doing it.
type LookOut struct {
	Dir     string `json:"dir"`
	DirOK   bool   `json:"dirOk"`
	Syntax  string `json:"syntax,omitempty"` // a mistake in the command
	Program string `json:"program,omitempty"`
	Found   string `json:"found,omitempty"` // where the program lies
	// Shells can hide which program comes first; then Program is empty.
}

var plainWord = regexp.MustCompile(`^[A-Za-z0-9_./+-]+$`)

// builtin commands are in no folder.
var builtin = []string{"cd", "echo", "test", "[", "true", "false", "set", "export", "exec", "if", "for", "while", "case", "until", "umask", "ulimit", "wait", "exit", "eval", "trap", "read", "printf", "type", "command", "unset", "shift", "return", "time", "{", "!", "."}

func (m *Module) Look(ctx context.Context, w Work) (out LookOut, err error) {
	if err := w.Check(); err != nil {
		return out, err
	}
	out.Dir = m.Home
	if w.Dir != "" {
		out.Dir = filepath.Clean(w.Dir)
	}
	s, err := m.spec(w)
	if err != nil {
		return out, nil //nolint:nilerr // that the folder is missing is the answer
	}
	out.DirOK = true
	if w.Request != nil {
		return out, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, s.Command[0], "-n", "-c", s.Command[2]) // reads and runs nothing
	c.Dir, c.Env = "/", []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}
	if b, err := c.CombinedOutput(); err != nil && len(b) > 0 {
		out.Syntax = strings.ToValidUTF8(string(b[:min(len(b), 500)]), "")
		return out, nil
	}
	for _, f := range strings.Fields(w.Command) {
		if n, _, ok := strings.Cut(f, "="); ok && unit.EnvName(n) {
			continue
		}
		if !plainWord.MatchString(f) || slices.Contains(builtin, f) {
			return out, nil
		}
		out.Program = f
		break
	}
	places := filepath.SplitList(s.Env["PATH"])
	p := out.Program
	if strings.Contains(p, "/") {
		if !filepath.IsAbs(p) {
			p = filepath.Join(s.Dir, p)
		}
		places = []string{filepath.Dir(p)}
	}
	for _, d := range places {
		x := filepath.Join(d, filepath.Base(p))
		if st, err := os.Stat(x); err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0 {
			out.Found = x
			break
		}
	}
	return out, nil
}
