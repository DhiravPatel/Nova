package trm

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/worker/trm/keep"
	"github.com/nova-desktop/nova/internal/worker/trm/marks"
	"github.com/nova-desktop/nova/internal/worker/trm/remote"
)

// outputLife is how long the output of an ended shell stays.
const outputLife = 24 * time.Hour

// shells knows the shells of this account by their folders: each has info.json
// and the saved output. Nothing is remembered in memory, so a worker that was
// started again knows the same as the one before.
type shells struct {
	root string

	mu        sync.Mutex // starting, so that the limit holds
	fmu       sync.Mutex
	followers map[chan keep.Info]struct{}
	care      sync.Once
}

func newShells(root string) *shells {
	return &shells{root: root, followers: map[chan keep.Info]struct{}{}}
}

// stateFolder is the person's own; the output outlives a restart there.
func stateFolder() string {
	if d := os.Getenv("NOVA_DEV_ROOT"); d != "" {
		return filepath.Join(d, "state", "shells")
	}
	if d := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(d) {
		return filepath.Join(d, "nova", "shells")
	}
	return filepath.Join(home(), ".local", "state", "nova", "shells")
}

var idRule = regexp.MustCompile(`^[a-z2-7]{16}$`)

func newID() string {
	b := make([]byte, 10)
	_, _ = rand.Read(b)
	return strings.ToLower(base32.StdEncoding.EncodeToString(b))
}

func (s *shells) dir(id string) string { return filepath.Join(s.root, id) }

// find returns a shell of this person. A shell of somebody else with the same
// Linux account looks as if it did not exist.
func (s *shells) find(person, id string) (string, keep.Info, error) {
	if !idRule.MatchString(id) || person == "" {
		return "", keep.Info{}, fault.NotFound()
	}
	i, err := keep.ReadInfo(s.dir(id))
	if err != nil || i.Person != person || i.ID != id {
		return "", keep.Info{}, fault.NotFound()
	}
	return s.dir(id), i, nil
}

// alive looks for the keeper itself, because process numbers are used again.
func (s *shells) alive(i keep.Info) bool {
	return i.Boot == keep.BootID() && isKeeper(i.KeeperPid, i.ID)
}

func (s *shells) dial(ctx context.Context, dir string, i keep.Info, r keep.Request) (*keep.Conn, error) {
	c, err := keep.Dial(ctx, i.Sock, r)
	if err == nil || i.State != keep.Running || !s.alive(i) {
		return c, err
	}
	// The folder of the socket may have been tidied away. The keeper makes a
	// new one when it is told, perhaps in another place.
	_ = syscall.Kill(i.KeeperPid, syscall.SIGHUP)
	for n := 0; n < 20 && ctx.Err() == nil; n++ {
		time.Sleep(50 * time.Millisecond)
		if now, e := keep.ReadInfo(dir); e == nil {
			i = now
		}
		if c, err = keep.Dial(ctx, i.Sock, r); err == nil {
			return c, nil
		}
	}
	return nil, err
}

// settle writes down the end of a shell whose keeper is gone.
func (s *shells) settle(dir string, i keep.Info) keep.Info {
	restarted := i.Boot != "" && i.Boot != keep.BootID()
	if i.State == keep.Ended {
		if i.Reason != keep.ByStop || !restarted {
			return i
		}
	} else if s.alive(i) {
		return i
	} else if now, err := keep.ReadInfo(dir); err == nil && now.State == keep.Ended && now.Reason != keep.ByStop {
		return now // it ended just now, in the usual way
	}
	at := i.ActiveAt
	switch {
	case restarted:
		i.Reason, at = keep.ByRestart, keep.BootTime().UTC()
	case keep.MemoryKills() > i.Kills:
		i.Reason = keep.ByMemory
	default:
		i.Reason = keep.ByLoss
	}
	i.State, i.EndedAt, i.Viewers, i.Busy, i.EndsAt, i.Overdue = keep.Ended, &at, 0, false, nil, false
	_ = keep.WriteInfo(dir, i)
	return i
}

func (s *shells) ask(ctx context.Context, person, id string, r keep.Request) (keep.Info, error) {
	dir, i, err := s.find(person, id)
	if err != nil {
		return i, err
	}
	if i.State == keep.Running {
		now, err := s.request(ctx, dir, i, r)
		if err == nil {
			return public(now), nil
		}
		if f := refused(err); f != nil {
			return public(i), f
		}
		if i = s.settle(dir, i); i.State == keep.Running {
			return i, fault.Unavailable("This shell").WithDetail(err.Error())
		}
	} else {
		i = s.settle(dir, i)
	}
	return public(i), nil
}

func (s *shells) request(ctx context.Context, dir string, i keep.Info, r keep.Request) (keep.Info, error) {
	c, err := s.dial(ctx, dir, i, r)
	if err != nil {
		return i, err
	}
	defer c.Close()
	defer closeAfter(5*time.Second, c)()
	var m keep.Message
	if err := c.ReadJSON(&m); err != nil {
		return i, err
	}
	if m.Info == nil {
		return i, answer(m.Error)
	}
	return *m.Info, nil
}

func closeAfter(d time.Duration, c io.Closer) func() {
	t := time.AfterFunc(d, func() { c.Close() })
	return func() { t.Stop() }
}

func closeWith(ctx context.Context, c io.Closer) func() bool {
	return context.AfterFunc(ctx, func() { c.Close() })
}

// public leaves out what only the parts of NOVA need.
func public(i keep.Info) keep.Info {
	i.Sock, i.Boot, i.KeeperPid, i.Kills = "", "", 0, 0
	return i
}

// list returns the shells of a person, the oldest first.
func (s *shells) list(ctx context.Context, person string) []keep.Info {
	s.care.Do(func() { reserve(); go s.tidy() })
	names, _ := os.ReadDir(s.root)
	out := make([]keep.Info, 0, len(names))
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, 16)
	for _, n := range names {
		_, i, err := s.find(person, n.Name())
		if err != nil {
			continue
		}
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			if now, err := s.ask(ctx, person, i.ID, keep.Request{Op: "info"}); err == nil {
				i = now
			}
			mu.Lock()
			out = append(out, public(i))
			mu.Unlock()
		})
	}
	wg.Wait()
	slices.SortFunc(out, func(a, b keep.Info) int { return a.StartedAt.Compare(b.StartedAt) })
	return out
}

// tidy removes the output of shells that ended long ago.
func (s *shells) tidy() {
	for {
		s.clean(time.Now())
		time.Sleep(time.Hour)
	}
}

func (s *shells) clean(now time.Time) {
	names, _ := os.ReadDir(s.root)
	for _, n := range names {
		if !idRule.MatchString(n.Name()) {
			continue
		}
		dir := s.dir(n.Name())
		i, err := keep.ReadInfo(dir)
		if err != nil {
			// Begun and never finished.
			if st, e := n.Info(); e == nil && now.Sub(st.ModTime()) > outputLife {
				_ = os.RemoveAll(dir)
			}
			continue
		}
		if i.State == keep.Running {
			i = s.settle(dir, i)
		}
		if i.State == keep.Ended && i.EndedAt != nil {
			// After a restart the day begins with the restart.
			if now.Sub(*i.EndedAt) > outputLife {
				_ = os.RemoveAll(dir)
			}
		}
	}
}

func (s *shells) follow() (<-chan keep.Info, func()) {
	c := make(chan keep.Info, 64)
	s.fmu.Lock()
	s.followers[c] = struct{}{}
	s.fmu.Unlock()
	return c, func() { s.fmu.Lock(); delete(s.followers, c); s.fmu.Unlock() }
}

func (s *shells) open(ctx context.Context, person string, in OpenIn) (OpenOut, error) {
	none := OpenOut{}
	acc, err := account()
	if err != nil {
		return none, err
	}
	shell := acc.shell
	if in.Shell != "" {
		if !slices.Contains(acc.shells, in.Shell) {
			return none, fault.Invalid("shell", "This shell is not installed on the server.")
		}
		shell = in.Shell
	}
	if acc.shell == "" {
		// Whoever has no login shell gets none by choosing another one.
		return none, fault.Spec("TRM-01-E1").WithStatus(403)
	}
	if in.Raised != nil && in.Ssh != nil || len(in.Start) > startMax || strings.ContainsFunc(in.Start, unicode.IsControl) {
		return none, fault.Invalid("start", "This start action does not fit.")
	}
	folder, err := startFolder(string(in.Folder), acc.home)
	gone := err != nil && in.HomeIfGone
	if gone {
		folder, err = acc.home, nil
	}
	if err != nil {
		return none, err
	}
	var looked remote.Checked
	if in.Ssh != nil {
		if looked, err = s.reach(ctx, *in.Ssh); err != nil {
			return none, err
		}
	}
	if in.Raised != nil {
		if err := maySudo(ctx); err != nil {
			return none, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, i := range s.list(ctx, person) {
		if i.State == keep.Running {
			if n++; in.Raised != nil && i.Raised != nil {
				return none, fault.New(409, "TRM-09-ONE", "You already have an elevated shell.", "Go on in that one, or end it first.").With("id", i.ID)
			}
		}
	}
	if n >= in.Limit {
		f := fault.Spec("TRM-01-E2").With("limit", in.Limit)
		f.Message = fmt.Sprintf("You have %d shells open, which is the limit.", n)
		f.Next = "End a shell that you no longer need. The oldest is first in the list."
		return none, f
	}
	id := newID()
	dir := s.dir(id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		// Not even a folder fits on the disk, or the home cannot be written.
		// Output is then only kept in memory, and the folder is temporary.
		if dir, err = s.spare(id, err); err != nil {
			return none, err
		}
	}
	_ = os.Chmod(s.root, 0o700)
	i := keep.Info{ID: id, Person: person, Account: acc.name, Shell: shell, Folder: folder, Project: in.Project, Name: in.Name, Profile: in.Profile, Cols: in.Cols, Rows: in.Rows}
	i.Sock = socketPath(dir, id)
	c := keep.Config{Info: i, Dir: dir, Args: arguments(shell, in.Plain), Env: environment(acc, shell, id, in.Env), Lines: in.Lines, KeepMs: in.KeepMs, Start: in.Start, Tag: in.Tag}
	switch {
	case in.Ssh != nil:
		c.Remote, c.Shell, c.Folder, c.Start = in.Ssh.label(), sshExe, acc.home, ""
		if c.Args, err = s.ssh().Prepare(dir, filepath.Dir(i.Sock), in.Ssh.Target, in.Ssh.Kept, looked); err != nil {
			os.RemoveAll(dir)
			return none, err
		}
	case in.Raised != nil:
		raise(&c, *in.Raised)
	case !in.Plain:
		word := newID()
		var ok bool
		if c.Args, c.Env, ok = marks.Prepare(shell, word, dir, c.Args, c.Env); ok {
			c.Word = word
		}
	}
	if len(in.History) > 0 && in.Ssh == nil {
		c.Past = &keep.Past{Dir: s.past(), Key: in.History}
	}
	if err := start(c); err != nil {
		os.RemoveAll(dir)
		return none, fault.New(500, "TRM-START", "The shell could not be started.", "Try again. The details say what the system answered.").WithDetail(err.Error())
	}
	if now, err := keep.ReadInfo(dir); err == nil {
		i = now
	}
	s.fmu.Lock()
	for f := range s.followers {
		select {
		case f <- i:
		default:
		}
	}
	s.fmu.Unlock()
	return OpenOut{public(i), gone}, nil
}

// spare finds a place for the few files of a shell in memory and connects it
// with the usual place, if that is possible.
func (s *shells) spare(id string, why error) (string, error) {
	d := filepath.Join(runtimeFolder(), "nova-shells", id)
	if runtimeFolder() == "" || os.MkdirAll(d, 0o700) != nil || os.Symlink(d, s.dir(id)) != nil {
		return "", fault.New(507, "TRM-NO-PLACE", "There is no place for the files of a shell.", "Free some space on the disk of your home folder.").WithDetail(why.Error())
	}
	return s.dir(id), nil
}

// start runs a keeper and waits until its shell is there.
func start(c keep.Config) error {
	in, err := json.Marshal(c)
	if err != nil {
		return err
	}
	small := paths.Small("")
	exe, args := small[0], small[1:]
	// The keeper has no part in the life of this process: own session, own
	// folder, no open files. Its number of threads and its heap are kept small.
	cmd := exec.Command(exe, append(args, c.ID)...)
	cmd.Dir = "/"
	cmd.Env = []string{"GOMAXPROCS=1", "PATH=/usr/bin:/bin"}
	cmd.Stdin = bytes.NewReader(in)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	release()
	defer time.AfterFunc(5*time.Second, reserve)
	if err := cmd.Start(); err != nil {
		return err
	}
	stop := closeAfter(10*time.Second, out)
	b, err := io.ReadAll(io.LimitReader(out, 4<<10))
	stop()
	msg := strings.TrimSpace(string(b))
	if err != nil || msg != "" || len(b) == 0 {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if msg == "" {
			msg = fmt.Sprintf("the keeper did not answer: %v", err)
		}
		return errors.New(msg)
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// socketPath prefers the runtime folder of the account. The length of the
// path of a socket is limited to about 100 bytes.
func socketPath(dir, id string) string {
	if r := runtimeFolder(); r != "" {
		d := filepath.Join(r, "nova")
		if os.MkdirAll(d, 0o700) == nil && own(d) {
			return filepath.Join(d, id+".sock")
		}
	}
	if p := filepath.Join(dir, "sock"); len(p) < 100 {
		return p
	}
	d := filepath.Join("/tmp", "nova-"+strconv.Itoa(os.Getuid()))
	if err := os.Mkdir(d, 0o700); (err == nil || errors.Is(err, fs.ErrExist)) && own(d) {
		return filepath.Join(d, id+".sock")
	}
	return filepath.Join(dir, "sock")
}

// own says whether a folder is ours and closed to everybody else.
func own(d string) bool {
	st, err := os.Lstat(d)
	if err != nil || !st.IsDir() || st.Mode().Perm()&0o077 != 0 {
		return false
	}
	s, ok := st.Sys().(*syscall.Stat_t)
	return ok && int(s.Uid) == os.Getuid()
}
