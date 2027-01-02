package git

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
)

// Module runs the installed git for one account.
type Module struct {
	Git   string // path of the program
	Self  string // this program, which answers questions of git
	Home  string
	State string // folder for scripts, sockets and lists of keys
	Allow string // protocols; only tests change it
	Env   []string

	mu    sync.Mutex
	known map[string]kept // access data by host, only in memory
}

// errStill ends a transfer that says nothing any more, for example because a
// helper waits for somebody at a screen that does not exist.
var errStill = errors.New("git is silent")

const (
	quick  = 25 * time.Second
	silent = 3 * time.Minute
	outMax = 32 << 20
)

func program(name string) string {
	for _, d := range []string{"/usr/bin/", "/usr/local/bin/", "/opt/homebrew/bin/"} {
		if st, err := os.Stat(d + name); err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0 {
			return d + name
		}
	}
	return ""
}

// call is one run of git.
type call struct {
	repo  *Repo // nil outside of a repository
	dir   string
	args  []string
	stdin io.Reader
	env   []string
	hooks bool // the project's own checks may run, if it is trusted
	path  []string
	limit time.Duration
	still time.Duration // ends the run when git says nothing for so long; 0: never
	conf  [][2]string   // further settings for this run
	own   bool          // NOVA gives the access data, so no other helper takes part
	line  func(string)  // each line of the messages, for progress
	max   int
	to    io.Writer // takes the output instead of answer.out
}

type answer struct {
	out  []byte
	msg  string // what git wrote for people
	code int
	cut  bool
}

// environment is written from nothing: no variable of the worker reaches git.
func (m *Module) environment() []string {
	env := []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=" + m.Home, "LC_ALL=C.UTF-8", "LANG=C.UTF-8", "LANGUAGE=en",
		"GIT_TERMINAL_PROMPT=0", "GIT_PAGER=cat", "PAGER=cat", "GIT_EDITOR=:", "GIT_SEQUENCE_EDITOR=:", "GIT_MERGE_AUTOEDIT=no",
		"GIT_ALLOW_PROTOCOL=" + m.Allow, "GIT_PROTOCOL_FROM_USER=0", "GIT_LITERAL_PATHSPECS=1", "GIT_LFS_SKIP_SMUDGE=1",
		"GIT_ASKPASS=/bin/false", "SSH_ASKPASS=/bin/false"}
	for _, k := range []string{"XDG_CONFIG_HOME", "XDG_RUNTIME_DIR", "SSH_AUTH_SOCK", "http_proxy", "https_proxy", "no_proxy", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY", "all_proxy"} {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return append(env, m.Env...)
}

// patterns allows patterns in place of plain paths, for the few steps of git
// that cannot do without.
const patterns = "GIT_LITERAL_PATHSPECS=0"

func (m *Module) run(ctx context.Context, c call) (answer, error) {
	if m.Git == "" {
		return answer{}, fault.New(409, "GIT-MISSING", "Git is not installed on this server.", "An administrator can install the package “git”.")
	}
	if c.limit == 0 {
		c.limit = quick
	}
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	ctx, cancel := context.WithTimeout(ctx, c.limit)
	defer cancel()
	if c.still > 0 {
		watch, tell := time.AfterFunc(c.still, func() { stop(errStill) }), c.line
		defer watch.Stop()
		c.line = func(s string) {
			watch.Reset(c.still)
			if tell != nil {
				tell(s)
			}
		}
	}
	// Settings that hold for every call and win over those of the repository.
	set := [][2]string{{"core.fsmonitor", "false"}, {"safe.bareRepository", "explicit"}, {"advice.detachedHead", "false"}, {"core.quotePath", "false"},
		{"color.ui", "false"}, {"core.pager", "cat"}, {"gc.auto", "0"}, {"maintenance.auto", "false"}, {"commit.gpgSign", "false"}, {"tag.gpgSign", "false"},
		{"http.lowSpeedLimit", "500"}, {"http.lowSpeedTime", "90"}, {"submodule.recurse", "false"}, {"transfer.fsckObjects", "true"}, {"fetch.fsckObjects", "true"},
		// Harmless flaws that old, well-known repositories have.
		{"fetch.fsck.zeroPaddedFilemode", "ignore"}, {"fetch.fsck.badTimezone", "ignore"}, {"fetch.fsck.missingSpaceBeforeDate", "ignore"}, {"fetch.fsck.badDateOverflow", "ignore"}, {"fetch.fsck.missingNameBeforeEmail", "ignore"}}
	trusted := c.repo != nil && c.repo.Trusted
	if !trusted || !c.hooks {
		set = append(set, [2]string{"core.hooksPath", "/dev/null"})
	}
	off := [][2]string(nil)
	if c.repo != nil {
		c.dir, off = c.repo.Dir, c.repo.off
	}
	if c.own {
		// GIT-R2: git offers accepted access data to every helper in the settings
		// of the server and the person, and those write them to a disk. An empty
		// value, read last, clears the whole list, also the entries for one host.
		set = append(set, [2]string{"credential.helper", ""})
	}
	set = append(set, c.conf...)
	env := m.environment()
	if c.repo != nil {
		env = append(env, "GIT_CEILING_DIRECTORIES="+filepath.Dir(c.repo.Dir))
	}
	env = append(env, "GIT_CONFIG_COUNT="+strconv.Itoa(len(off)))
	for i, s := range off {
		env = append(env, "GIT_CONFIG_KEY_"+strconv.Itoa(i)+"="+s[0], "GIT_CONFIG_VALUE_"+strconv.Itoa(i)+"="+s[1])
	}
	if len(c.path) > 0 && trusted {
		env = append(env, "PATH="+strings.Join(append(slices.Clone(c.path), "/usr/local/bin", "/usr/bin", "/bin"), ":"))
	}
	env = append(env, c.env...)

	// The fixed settings go as arguments: git takes those along into the
	// repositories inside, but not the ones from the environment.
	args := []string{"--no-pager", "--no-replace-objects"}
	for _, s := range set {
		args = append(args, "-c", s[0]+"="+s[1])
	}
	x := exec.CommandContext(ctx, m.Git, append(args, c.args...)...)
	x.Dir, x.Env, x.Stdin = c.dir, env, c.stdin
	x.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	x.Cancel = func() error { return syscall.Kill(-x.Process.Pid, syscall.SIGTERM) }
	x.WaitDelay = 3 * time.Second
	limit := c.max
	if limit == 0 {
		limit = outMax
	}
	out, msg := &capped{max: limit}, &lines{fn: c.line}
	x.Stdout, x.Stderr = out, msg
	if c.to != nil {
		x.Stdout = c.to
	}
	err := x.Run()
	if x.Process != nil && ctx.Err() != nil {
		_ = syscall.Kill(-x.Process.Pid, syscall.SIGKILL)
	}
	msg.flush()
	a := answer{out: out.b.Bytes(), msg: msg.text(), cut: out.cut}
	if ctx.Err() != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(context.Cause(ctx), errStill) {
			return a, fault.New(504, "GIT-SLOW", "Git needed too long and was stopped.", "Try again. If it stays, look at the repository in a terminal.").WithDetail(tail(a.msg))
		}
		return a, context.Canceled
	}
	var e *exec.ExitError
	if errors.As(err, &e) {
		a.code = e.ExitCode()
		return a, nil
	}
	return a, err
}

// must runs git and turns every failure into words.
func (m *Module) must(ctx context.Context, c call) ([]byte, error) {
	a, err := m.run(ctx, c)
	if err == nil && a.code != 0 {
		err = say(a.msg)
	}
	return a.out, err
}

// say translates the usual messages about a repository.
func say(msg string) error {
	has := func(l ...string) bool {
		return slices.ContainsFunc(l, func(s string) bool { return strings.Contains(msg, s) })
	}
	switch {
	case has("dubious ownership"):
		return fault.New(403, "GIT-OTHER-OWNER", "This repository belongs to another account of the server.", "Its owner can work with it.")
	case has("index.lock", ".lock': File exists"):
		return fault.New(409, "GIT-LOCKED", "Another Git program works in this repository, or one has ended without cleaning up.", "Try again in a moment.").WithDetail(tail(msg))
	case has("bad object", "object corrupt", "corrupt", "unable to read tree", "index file smaller", "bad signature", "bad index", "missing blob", "broken", "invalid sha1 pointer", "unable to read sha1", "not a git repository", "bad config", "invalid object", "Could not read"):
		return fault.Spec("GIT-03-E1").WithDetail(tail(msg))
	case has("No space left on device"):
		return fault.New(507, "GIT-NO-SPACE", "The disk is full.", "Free some space and try again.")
	}
	return fault.New(409, "GIT-FAILED", "Git reported a problem.", "Open the details to read it.").WithDetail(tail(msg))
}

func tail(s string) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	return clean(strings.Join(l[max(0, len(l)-20):], "\n"))
}

type capped struct {
	b   bytes.Buffer
	max int
	cut bool
}

func (c *capped) Write(p []byte) (int, error) {
	if n := c.max - c.b.Len(); n < len(p) {
		c.cut = true
		c.b.Write(p[:max(n, 0)])
	} else {
		c.b.Write(p)
	}
	return len(p), nil
}

// lines keeps the last messages; progress arrives with carriage returns.
type lines struct {
	fn   func(string)
	part []byte
	over string
	kept []string
}

func (l *lines) Write(p []byte) (int, error) {
	for _, b := range p {
		if b != '\n' && b != '\r' {
			if len(l.part) < 4096 {
				l.part = append(l.part, b)
			}
			continue
		}
		s := string(l.part)
		l.part = l.part[:0]
		if s != "" && l.fn != nil {
			l.fn(s)
		}
		if b == '\r' { // progress, unless a line break follows, as ssh writes it
			l.over = s
			continue
		}
		if s == "" {
			s = l.over
		}
		l.over = ""
		if s == "" {
			continue
		}
		if len(l.kept) > 400 {
			l.kept = l.kept[200:]
		}
		l.kept = append(l.kept, s)
	}
	return len(p), nil
}

func (l *lines) flush() {
	if len(l.part) > 0 {
		_, _ = l.Write([]byte{'\n'})
	}
}

func (l *lines) text() string { return strings.Join(l.kept, "\n") }
