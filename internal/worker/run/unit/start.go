package unit

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/paths"
)

// ErrRunning: a unit of this name is there already.
var ErrRunning = errors.New("unit: runs already")

func (u *Units) program() []string {
	if len(u.Program) > 0 {
		return u.Program
	}
	return paths.Small("part")
}

// Start begins a unit and returns when its keeper has taken over.
func (u *Units) Start(ctx context.Context, s Spec) (State, error) {
	dir, err := u.dir(s.ID)
	if err != nil {
		return State{}, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return State{}, err
	}
	if held(dir) {
		return u.State(s.ID), ErrRunning
	}
	// The person's own systemd comes first: with it comes the place in memory
	// through which the values are handed over.
	alone := u.Plain
	if !alone {
		x, cancel := context.WithTimeout(ctx, 8*time.Second)
		err := linger(x)
		cancel()
		if alone = err != nil; alone && !errors.Is(err, errors.ErrUnsupported) {
			slog.Warn("the systemd of this account does not answer, so its programs run without it", "err", err)
		}
	}
	memory := u.memory()
	if err := s.Hand.check(memory); err != nil {
		return State{}, err
	}
	s.Handed, s.Hidden = !s.Hand.empty(), memory
	_ = os.Remove(filepath.Join(dir, "state.json"))
	_ = os.Remove(filepath.Join(dir, patienceFile))
	if err := writeJSON(filepath.Join(dir, "spec.json"), s); err != nil {
		return State{}, err
	}
	name := ""
	if !alone {
		from := ""
		if s.Handed {
			from, err = s.Hand.put(memory, s.ID)
		}
		if err == nil {
			name, err = u.systemd(s, dir, from)
		}
		if err != nil {
			slog.Warn("the systemd of this account has not taken a program, so it runs without it", "unit", s.ID, "err", err)
		}
		if from != "" {
			// The keeper has taken it before Start returns. If it could not,
			// nothing stays behind.
			defer os.Remove(from)
		}
	}
	if alone || err != nil {
		// Without the person's own systemd: a session of its own.
		p := append(u.program(), dir)
		c := exec.Command(p[0], p[1:]...)
		c.Dir = "/"
		c.Env = append(keepEnv(), "NOVA_UNIT=")
		if s.Handed {
			c.Env, c.Stdin = append(c.Env, handVar+"="+fromInput), s.Hand.reader()
		}
		c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := c.Start(); err != nil {
			return State{}, err
		}
		go func() { _ = c.Wait() }()
	}
	// The keeper writes its state as soon as it has the lock.
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for wait := 5 * time.Millisecond; ; wait = min(2*wait, 100*time.Millisecond) {
		if st := u.read(dir); st.Phase != "" {
			return st, nil
		}
		select {
		case <-ctx.Done():
			return State{}, fmt.Errorf("the keeper of %s did not start %s", s.ID, name)
		case <-time.After(wait):
		}
	}
}

func keepEnv() []string {
	var out []string
	for _, k := range []string{"HOME", "NOVA_DEV_ROOT", "XDG_STATE_HOME", "XDG_RUNTIME_DIR"} {
		if v := os.Getenv(k); v != "" {
			out = append(out, k+"="+v)
		}
	}
	return append(out, "PATH=/usr/local/bin:/usr/bin:/bin", "LANG=C.UTF-8")
}

func (u *Units) read(dir string) (s State) {
	_ = readJSON(filepath.Join(dir, "state.json"), &s)
	return s
}

// State tells how a unit is. The zero value means that it never ran.
func (u *Units) State(id string) State {
	dir, err := u.dir(id)
	if err != nil {
		return State{}
	}
	s := u.read(dir)
	if s.Running() && !held(dir) {
		if s = u.read(dir); s.Running() {
			s.Phase, s.Reason, s.Pid, s.Listen = Ended, ByLoss, 0, nil
		}
	}
	return s
}

// Stop ends a unit with everything that it started and returns when nothing
// of it is left.
func (u *Units) Stop(ctx context.Context, id string) (State, error) {
	return u.StopWithin(ctx, id, polite)
}

const patienceFile = "patience.json"

// asked is the time that the one who stops a unit has given to its program.
func asked(dir string) time.Duration {
	var d time.Duration
	if readJSON(filepath.Join(dir, patienceFile), &d) != nil || d < polite || d > time.Hour {
		return polite
	}
	return d
}

// StopWithin gives the program more time to finish its work than usual. Less
// than usual is not possible.
func (u *Units) StopWithin(ctx context.Context, id string, patience time.Duration) (State, error) {
	patience = max(patience, polite)
	dir, err := u.dir(id)
	if err != nil {
		return State{}, err
	}
	if !held(dir) {
		return u.State(id), nil
	}
	s := u.read(dir)
	if err := writeJSON(filepath.Join(dir, patienceFile), patience); err != nil {
		patience = polite // a full disk: the keeper does not learn of more
	}
	if s.Keeper > 1 {
		// The lock is held, so the number still belongs to the keeper.
		_ = syscall.Kill(s.Keeper, syscall.SIGTERM)
	}
	hard := time.After(patience + 4*time.Second)
	for held(dir) {
		select {
		case <-ctx.Done():
			return s, ctx.Err()
		case <-hard:
			if s.Unit != "" {
				_ = stopUnit(s.Unit)
			}
			if s = u.read(dir); s.Pid > 1 && s.Running() {
				_ = syscall.Kill(-s.Pid, syscall.SIGKILL)
			}
			_ = syscall.Kill(s.Keeper, syscall.SIGKILL)
		case <-time.After(20 * time.Millisecond):
		}
	}
	return u.State(id), nil
}

// Wait returns when a unit is over. on is called with every change.
func (u *Units) Wait(ctx context.Context, id string, on func(State)) (State, error) {
	last := ""
	for {
		s := u.State(id)
		if on != nil && s.Phase != last {
			last = s.Phase
			on(s)
		}
		if !s.Running() {
			return s, nil
		}
		select {
		case <-ctx.Done():
			return s, ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}

// Spec is what a unit was last started with; values that were handed over are
// not in it.
func (u *Units) Spec(id string) (s Spec, err error) {
	dir, err := u.dir(id)
	if err == nil {
		err = readJSON(filepath.Join(dir, "spec.json"), &s)
	}
	return s, err
}

// Dir is the folder with the log of a unit.
func (u *Units) Dir(id string) (string, error) { return u.dir(id) }

// Forget removes what is known about a unit that is over.
func (u *Units) Forget(id string) error {
	dir, err := u.dir(id)
	if err != nil {
		return err
	}
	if held(dir) {
		return ErrRunning
	}
	return os.RemoveAll(dir)
}

// List names all units with a beginning.
func (u *Units) List(prefix string) []string {
	l, _ := os.ReadDir(u.Root)
	var out []string
	for _, e := range l {
		if e.IsDir() && idRule.MatchString(e.Name()) && strings.HasPrefix(e.Name(), prefix) {
			out = append(out, e.Name())
		}
	}
	return out
}
