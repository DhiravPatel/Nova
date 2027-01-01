package builder

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Reasons for the end of a step, as in release.StepEnd.
const (
	byExit    = "exit"
	byMemory  = "memory"
	byTime    = "time"
	byDisk    = "disk"
	byStopped = "stopped"
	byStart   = "start"
)

const (
	look       = 200 * time.Millisecond // between two looks at a step
	pauseLimit = time.Minute
	// Below the first a build is paused, above the second it goes on.
	tightMB = 160
	easyMB  = 320
	// The disk of the server is never filled up by a build.
	reserve = 512 << 20
)

// box is the place of one build.
type box struct {
	root   string // workRoot, or another folder in development
	border bool   // behind the border of the unit
	groups *groups
	memory int64
	disk   int64
	env    []string
	port   int // of the way to the packages; 0: the whole internet
	// spare tells how much memory the server has left.
	spare func() int64

	peak   int64
	number int
}

func (b *box) dir(names ...string) string {
	return filepath.Join(append([]string{b.root}, names...)...)
}

// order is what the beginning of a step is told, see Step.
type order struct {
	Group   string   `json:"group,omitempty"`
	Read    []string `json:"read"`
	Write   []string `json:"write"`
	File    uint64   `json:"file"`           // largest file
	Port    int      `json:"port,omitempty"` // the only one that may be reached
	Probe   int      `json:"probe,omitempty"`
	Command string   `json:"command"`
}

type outcome struct {
	code   int
	reason string
	detail string // why it did not start
}

// run carries out one line for the shell. When it returns, no process of it
// is left. take reads each output until its end.
func (b *box) run(ctx context.Context, command, dir string, take func(bad bool, r io.Reader)) (outcome, error) {
	b.number++
	g, err := b.groups.add(b.number, b.memory)
	if err != nil {
		return outcome{}, err
	}
	cmd := exec.Command("/bin/sh", "-c", command)
	if b.border {
		exe, err := self()
		if err != nil {
			return outcome{}, err
		}
		o, err := json.Marshal(order{Group: g.path(), Read: readable, Write: writable, File: uint64(b.disk), Port: b.port, Command: command})
		if err != nil {
			return outcome{}, err
		}
		cmd = exec.Command(exe, StepRole, string(o))
	}
	cmd.Dir, cmd.Env = dir, b.env
	cmd.SysProcAttr = attributes()
	var pipes [6]*os.File
	defer func() {
		for _, f := range pipes {
			if f != nil {
				f.Close()
			}
		}
	}()
	for i := 0; i+1 < len(pipes); i += 2 {
		if pipes[i], pipes[i+1], err = os.Pipe(); err != nil {
			return outcome{}, err
		}
	}
	cmd.Stdout, cmd.Stderr = pipes[1], pipes[3]
	if b.border {
		cmd.ExtraFiles = []*os.File{pipes[5]}
	}
	if err := cmd.Start(); err != nil {
		_ = b.groups.end(g, 0)
		return outcome{code: -1, reason: byStart, detail: err.Error()}, nil
	}
	pid := cmd.Process.Pid
	for _, i := range []int{1, 3, 5} {
		pipes[i].Close()
	}
	var reading sync.WaitGroup
	reading.Go(func() { take(false, pipes[0]) })
	reading.Go(func() { take(true, pipes[2]) })
	// Empty when the shell has begun, otherwise why it did not.
	trouble := make(chan string, 1)
	go func() {
		s, _ := io.ReadAll(io.LimitReader(pipes[4], 4096))
		trouble <- string(s)
	}()
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()

	reason, werr, over := b.watch(ctx, g, waited)
	eerr := b.groups.end(g, pid)
	if !over {
		werr = <-waited
	}
	// All who could write are gone, so the reading ends by itself. In
	// development a process may have escaped and still hold the output.
	done := make(chan struct{})
	go func() { reading.Wait(); close(done) }()
	if !b.border {
		select {
		case <-done:
		case <-time.After(time.Second):
			pipes[0].Close()
			pipes[2].Close()
		}
	}
	<-done
	if eerr != nil {
		return outcome{}, eerr
	}
	b.peak = max(b.peak, g.peak(cmd.ProcessState))
	o := outcome{reason: reason}
	if s := <-trouble; s != "" {
		return outcome{code: -1, reason: byStart, detail: s}, nil
	}
	if werr != nil {
		o.code = -1
		var x *exec.ExitError
		if errors.As(werr, &x) {
			o.code = x.ExitCode()
		}
	}
	if o.reason == "" && o.code != 0 {
		o.reason = byExit
		if used, _ := b.used(); used >= b.disk-b.disk/50 || free(b.root) < 32<<20 {
			o.reason = byDisk
		}
	}
	return o, nil
}

// watch waits for the end of a step or finds a reason to end it.
func (b *box) watch(ctx context.Context, g *group, waited <-chan error) (reason string, werr error, over bool) {
	t := time.NewTicker(look)
	defer t.Stop()
	var paused, measured time.Time
	pace := time.Second
	for {
		select {
		case werr = <-waited:
			if g.killed() {
				return byMemory, werr, true
			}
			return "", werr, true
		case <-ctx.Done():
			if errors.Is(context.Cause(ctx), errTime) {
				return byTime, nil, false
			}
			return byStopped, nil, false
		case <-t.C:
		}
		g.measure()
		if g.killed() {
			return byMemory, nil, false
		}
		if b.border {
			// Running applications go first (DEP-05-T04).
			switch left := b.spare(); {
			case left < tightMB<<20 && paused.IsZero():
				paused = time.Now()
				g.freeze(true)
			case !paused.IsZero() && left > easyMB<<20:
				paused = time.Time{}
				g.freeze(false)
			case !paused.IsZero() && time.Since(paused) > pauseLimit:
				return byMemory, nil, false
			}
		}
		if time.Since(measured) > pace {
			used, took := b.used()
			if used > b.disk || b.border && free(b.root) < reserve {
				return byDisk, nil, false
			}
			measured, pace = time.Now(), max(time.Second, 20*took)
		}
	}
}

var errTime = errors.New("the time for the build is over")

// used measures the disk space of the sandbox.
func (b *box) used() (sum int64, took time.Duration) {
	began := time.Now()
	places := []string{b.root}
	if b.border {
		places = writableDisk
	}
	seen := map[uint64]bool{}
	for _, p := range places {
		_ = filepath.WalkDir(p, func(_ string, e fs.DirEntry, err error) error {
			if err != nil {
				return nil //nolint:nilerr // it was removed meanwhile, or is closed
			}
			i, err := e.Info()
			if err != nil {
				return nil //nolint:nilerr // removed meanwhile
			}
			size, node, names := space(i)
			if names > 1 && !i.IsDir() {
				if seen[node] {
					return nil
				}
				seen[node] = true
			}
			sum += size
			return nil
		})
	}
	return sum, time.Since(began)
}

// ask runs a program of NOVA's own choice and returns its first line.
func (b *box) ask(ctx context.Context, command string) string {
	c, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var out string
	o, err := b.run(c, command, b.dir("home"), func(bad bool, r io.Reader) {
		s, _ := io.ReadAll(io.LimitReader(r, 4096))
		_, _ = io.Copy(io.Discard, r)
		if !bad {
			out = string(s)
		}
	})
	if err != nil || o.reason != "" {
		return ""
	}
	out, _, _ = strings.Cut(strings.TrimSpace(out), "\n")
	return out
}

// probe lets a step with all its limits try the ports of this server.
func (b *box) probe(ctx context.Context, port int) error {
	exe, err := self()
	if err != nil {
		return err
	}
	o, err := json.Marshal(order{Read: readable, Write: writable, File: 1 << 20, Port: b.port, Probe: port})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, exe, StepRole, string(o))
	c.Env = []string{}
	if out, err := c.CombinedOutput(); err != nil {
		return errors.New("the limits of a step do not hold: " + strings.TrimSpace(string(out)) + ": " + err.Error())
	}
	return nil
}
