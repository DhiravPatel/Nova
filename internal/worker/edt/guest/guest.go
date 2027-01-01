// Package guest runs programs that belong to a project or help with it:
// language servers, formatters and checkers. Each one is a guest with a budget:
// it runs as the person, in a group of its own with a hard limit of memory that
// the kernel holds, and it can be ended at any time without harm.
//
// The unit of internal/worker/run/unit gives the group and ends everything that
// the program started. Input and output go through two pipes that only this
// account can reach; what the program writes to its error output goes to the
// log of the unit, where secrets are hidden.
package guest

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/worker/edt/guest/enter"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
)

// House is where guests live.
type House struct {
	Units *unit.Units
	// Program is the command for the first step, for tests.
	Program []string
	// Free lets a guest in without a limit of the kernel, for computers of
	// developers and tests. Otherwise such a guest is refused.
	Free bool
}

// Default is the house of this account.
func Default() *House {
	return &House{Units: &unit.Units{Root: unit.Root()}, Free: runtime.GOOS != "linux" || os.Getenv("NOVA_DEV_ROOT") != ""}
}

// Spec says what to run.
type Spec struct {
	ID      string // as unit.Spec.ID
	Title   string
	Dir     string
	Command []string
	Env     map[string]string
	Memory  int64
	Sandbox *unit.Sandbox
	Limit   time.Duration
}

// Guest is a program that runs.
type Guest struct {
	In  *os.File // what the program reads
	Out *os.File // what it writes
	ID  string
	// Limited: the kernel holds the limit of memory.
	Limited bool
	group   string
	h       *House
}

// NewID makes a name for a guest. prefix has small letters and digits only.
func NewID(prefix string) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return prefix + "-" + hex.EncodeToString(b)
}

// place is a folder for pipes that programs of this account can see, also
// those that its own systemd starts.
func place() string {
	d := filepath.Join("/run/user", strconv.Itoa(os.Getuid()))
	if st, err := os.Stat(d); err == nil && st.IsDir() {
		return d
	}
	return os.TempDir()
}

// ErrNoLimit: this server cannot hold a limit of memory for a program.
var ErrNoLimit = fault.New(409, "EDT-NO-LIMIT", "This server cannot limit the memory of a helper, so none was started.", "The editor works without it. Helpers need systemd with control groups for each account.")

func noStart(why string) error {
	return fault.New(500, "EDT-NO-START", "The program could not be started.", "Open the details; they name the reason.").WithDetail(strings.TrimSpace(why))
}

// Start lets a guest in.
func (h *House) Start(ctx context.Context, s Spec) (*Guest, error) {
	if len(s.Command) == 0 || unix.Access(s.Command[0], unix.X_OK) != nil {
		return nil, noStart("This program is missing or may not be started: " + strings.Join(s.Command[:min(1, len(s.Command))], ""))
	}
	dir, err := os.MkdirTemp(place(), "nova-guest-") // 0700
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	for _, n := range []string{enter.In, enter.Out} {
		if err := unix.Mkfifo(filepath.Join(dir, n), 0o600); err != nil {
			return nil, err
		}
	}
	// Opening to read succeeds at once and is what the guest waits for.
	out, err := pipe(filepath.Join(dir, enter.Out), unix.O_RDONLY)
	if err != nil {
		return nil, err
	}
	program := h.Program
	if len(program) == 0 {
		program = paths.Small(enter.Role)
	}
	u := unit.Spec{ID: s.ID, Title: s.Title, Dir: s.Dir, Command: append(append(append([]string{}, program...), dir), s.Command...), Env: s.Env,
		Once: true, Memory: s.Memory, Tasks: 256, Low: true, Sandbox: s.Sandbox, Limit: s.Limit}
	if u.Sandbox != nil {
		b := *u.Sandbox
		b.Read = append(append([]string{}, b.Read...), filepath.Dir(program[0]))
		b.Write = append(append([]string{}, b.Write...), dir)
		u.Sandbox = &b
	}
	st, err := h.Units.Start(ctx, u)
	if err != nil {
		out.Close()
		return nil, err
	}
	g := &Guest{ID: s.ID, Out: out, h: h}
	g.group, g.Limited = limited(st, s.Memory)
	if !g.Limited && !h.Free {
		g.Stop()
		return nil, ErrNoLimit
	}
	end := time.Now().Add(15 * time.Second)
	for wait := time.Millisecond; ; wait = min(2*wait, 50*time.Millisecond) {
		if g.In, err = pipe(filepath.Join(dir, enter.In), unix.O_WRONLY); err == nil {
			return g, nil
		}
		st := h.Units.State(s.ID)
		if !errors.Is(err, unix.ENXIO) || !st.Running() || time.Now().After(end) {
			said := g.Said(5)
			g.Stop()
			return nil, noStart(st.Detail + "\n" + said)
		}
		select {
		case <-ctx.Done():
			g.Stop()
			return nil, ctx.Err()
		case <-time.After(wait):
		}
	}
}

// pipe opens one end without waiting for the other one.
func pipe(at string, how int) (*os.File, error) {
	fd, err := unix.Open(at, how|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	// Only Linux can wait for many pipes at once; elsewhere a thread waits.
	if runtime.GOOS != "linux" {
		if err := unix.SetNonblock(fd, false); err != nil {
			unix.Close(fd)
			return nil, err
		}
	}
	return os.NewFile(uintptr(fd), at), nil
}

// State is how the unit of the guest is.
func (g *Guest) State() unit.State { return g.h.Units.State(g.ID) }

// Memory is what the guest uses now, and the most that it has used.
func (g *Guest) Memory() (now, most int64) { return used(g.group, g.State()) }

// Said returns the last lines of the error output.
func (g *Guest) Said(n int) string {
	d, err := g.h.Units.Dir(g.ID)
	if err != nil {
		return ""
	}
	l, _ := unit.Tail(d, 400)
	out := []string{}
	for _, x := range l {
		if x.S == "e" {
			out = append(out, x.T)
		}
	}
	return strings.Join(out[max(0, len(out)-n):], "\n")
}

// Over waits until the guest is gone and tells how it ended.
func (g *Guest) Over(ctx context.Context) unit.State {
	for {
		s := g.State()
		if !s.Running() {
			return s
		}
		select {
		case <-ctx.Done():
			return s
		case <-time.After(15 * time.Millisecond):
		}
	}
}

// Stop ends the guest with everything that it started and forgets it.
func (g *Guest) Stop() unit.State {
	if g.In != nil {
		_ = g.In.Close()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s, err := g.h.Units.Stop(ctx, g.ID)
	if err == nil {
		_ = g.h.Units.Forget(g.ID)
	}
	_ = g.Out.Close()
	return s
}

// Result is what a short program has done.
type Result struct {
	Out   []byte
	Said  string // the error output
	Code  int
	Cut   bool // Out is longer than allowed
	State unit.State
}

// ErrSlow: the program did not finish in time and was ended.
var ErrSlow = errors.New("guest: too slow")

// Run gives a text to a program and returns its answer.
func (h *House) Run(ctx context.Context, s Spec, in []byte, most int64) (Result, error) {
	out := Result{}
	ctx, cancel := context.WithTimeoutCause(ctx, s.Limit, ErrSlow)
	defer cancel()
	s.Limit += 5 * time.Second // of the keeper, if this process is gone
	g, err := h.Start(ctx, s)
	if err != nil {
		if errors.Is(context.Cause(ctx), ErrSlow) {
			err = ErrSlow
		}
		return out, err
	}
	// Ending the program closes its output, and the reading below returns.
	stop := context.AfterFunc(ctx, func() {
		_ = g.In.SetDeadline(time.Unix(1, 0))
		_ = g.Out.SetDeadline(time.Unix(1, 0))
		g.Stop()
	})
	defer stop()
	go func() {
		_, _ = io.Copy(g.In, bytes.NewReader(in))
		_ = g.In.Close()
	}()
	out.Out, _ = io.ReadAll(io.LimitReader(g.Out, most+1))
	if int64(len(out.Out)) > most {
		out.Out, out.Cut = out.Out[:most], true
		_ = g.Out.Close()
	}
	out.State = g.Over(ctx)
	out.Code, out.Said = out.State.Code, g.Said(200)
	if ctx.Err() != nil {
		if errors.Is(context.Cause(ctx), ErrSlow) {
			return out, ErrSlow
		}
		return out, ctx.Err()
	}
	g.Stop()
	return out, nil
}
