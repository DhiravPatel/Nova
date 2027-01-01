package tasks

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/edt/trouble"
	"github.com/nova-desktop/nova/internal/worker/prj"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Module runs tasks. Each one has a unit of its own named
// <project>-task-<id>, so that it outlives the browser and the worker.
type Module struct {
	Units *unit.Units
	Home  string
}

func Default() *Module {
	h, _ := os.UserHomeDir()
	return &Module{Units: &unit.Units{Root: unit.Root()}, Home: h}
}

var (
	projectRule = regexp.MustCompile(`^[a-z0-9]{8,40}$`)
	idRule      = regexp.MustCompile(`^[0-9a-f]{12}$`)
)

// Ref names a task of a project.
type Ref struct {
	Project string `json:"project"`
	Task    string `json:"task"`
}

func (r Ref) check() error {
	if !projectRule.MatchString(r.Project) || !idRule.MatchString(r.Task) {
		return fault.NotFound()
	}
	return nil
}

func (r Ref) unit() string { return r.Project + "-task-" + r.Task }

type StartIn struct {
	Ref
	Dir  safefs.Name `json:"dir"` // of the project
	Sub  string      `json:"sub,omitempty"`
	Name string      `json:"name"`
	// Command is a line for the shell, as the project or the person wrote it.
	Command  string     `json:"command"`
	Path     []string   `json:"path,omitempty"`
	Hand     *unit.Hand `json:"hand,omitempty"`
	MemoryMB int        `json:"memoryMB,omitempty"`
}

// State is how a task is or how it ended.
type State struct {
	Ref
	Name   string `json:"name"`
	Phase  string `json:"phase"` // "", starting, ended
	Reason string `json:"reason,omitempty"`
	Code   int    `json:"code"`
	// Ports on which something of the task listens; then it is a server.
	Ports     []int      `json:"ports"`
	StartedAt time.Time  `json:"startedAt,omitzero"`
	EndedAt   *time.Time `json:"endedAt,omitempty"`
	Detail    string     `json:"detail,omitempty"`
}

func (s State) Running() bool { return s.Phase != "" && s.Phase != unit.Ended }

func (m *Module) state(r Ref) State {
	s := m.Units.State(r.unit())
	out := State{Ref: r, Phase: s.Phase, Reason: s.Reason, Code: s.Code, Ports: []int{}, StartedAt: s.StartedAt, EndedAt: s.EndedAt, Detail: s.Detail}
	if x, err := m.Units.Spec(r.unit()); err == nil {
		out.Name = x.Title
	}
	if s.Running() {
		out.Phase = "running"
		// A task is no server for its keeper, so the ports are looked up here.
		out.Ports = ports(r.unit(), s.Pid)
	}
	return out
}

// Start begins a task. One that runs already is not started twice.
func (m *Module) Start(ctx context.Context, in StartIn) (State, error) {
	if err := in.check(); err != nil {
		return State{}, err
	}
	if strings.TrimSpace(in.Command) == "" || len(in.Command) > 4000 || strings.ContainsAny(in.Command, "\x00\r\n") {
		return State{}, fault.Invalid("command", "Write one line with the command.")
	}
	if len(in.Name) > 300 {
		return State{}, fault.Invalid("name", "This name is too long.")
	}
	d, err := safefs.Open(in.Dir)
	if err != nil {
		return State{}, safefs.Fault(err, in.Dir)
	}
	defer d.Close()
	dir := string(in.Dir)
	if in.Sub != "" {
		if safefs.Name(in.Sub).CheckRelative() != nil {
			return State{}, fault.Invalid("dir", "The folder of a task lies inside of the project.")
		}
		s, err := d.Walk(safefs.Name(in.Sub), nil)
		if err != nil {
			return State{}, safefs.Fault(err, safefs.Name(in.Sub))
		}
		s.Close()
		dir = filepath.Join(dir, in.Sub)
	}
	s := unit.Spec{ID: in.unit(), Title: in.Name, Dir: dir, Command: []string{"/bin/sh", "-c", in.Command}, Env: Env(m.Home, append([]string{filepath.Join(dir, "node_modules", ".bin")}, in.Path...)),
		Once: true, Tasks: 2048, Memory: int64(in.MemoryMB) << 20, EnvFile: filepath.Join(string(in.Dir), ".env"), Hand: in.Hand}
	if s.Memory <= 0 {
		s.Memory = most()
	}
	if _, err := m.Units.Start(ctx, s); errors.Is(err, unit.ErrRunning) {
		return m.state(in.Ref), fault.New(409, "EDT-TASK-RUNS", "This task is already running.", "Wait until it is done, or stop it.")
	} else if err != nil {
		return State{}, err
	}
	return m.state(in.Ref), nil
}

// Env is the environment of programs of a project. bins come first in PATH.
func Env(home string, bins []string) map[string]string {
	env := map[string]string{"HOME": home, "PATH": strings.Join(append(slices.Clone(bins), "/usr/local/bin", "/usr/bin", "/bin"), ":"),
		"LANG": "C.UTF-8", "NEXT_TELEMETRY_DISABLED": "1", "PYTHONUNBUFFERED": "1", "TERM": "dumb"}
	if u, err := user.Current(); err == nil {
		env["USER"], env["LOGNAME"] = u.Username, u.Username
	}
	for _, k := range []string{"XDG_RUNTIME_DIR", "TZ"} {
		if v := os.Getenv(k); v != "" {
			env[k] = v
		}
	}
	return env
}

func (m *Module) Stop(ctx context.Context, r Ref) (State, error) {
	if err := r.check(); err != nil {
		return State{}, err
	}
	if _, err := m.Units.Stop(ctx, r.unit()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return State{}, err
	}
	return m.state(r), nil
}

// States lists all tasks of a project that run or have run.
func (m *Module) States(project string) ([]State, error) {
	out := []State{}
	if !projectRule.MatchString(project) {
		return out, fault.NotFound()
	}
	for _, id := range m.Units.List(project + "-task-") {
		r := Ref{project, strings.TrimPrefix(id, project+"-task-")}
		if r.check() == nil {
			out = append(out, m.state(r))
		}
	}
	return out, nil
}

type FollowIn struct {
	Ref
	// After is the last line that the browser has, 0 for none.
	After int64       `json:"after"`
	Dir   safefs.Name `json:"dir"`
	Sub   string      `json:"sub,omitempty"`
}

type News struct {
	Lines    []unit.Line       `json:"lines"`
	Problems []trouble.Problem `json:"problems"`
	State    *State            `json:"state,omitempty"`
	// Serves is a port that the output names as its own address.
	Serves int `json:"serves,omitempty"`
	// Taken: the task wanted a port that somebody else holds.
	Taken *prj.Taken `json:"taken,omitempty"`
}

const linesKept = 5000

var (
	address = regexp.MustCompile(`https?://(?:localhost|127\.0\.0\.1|0\.0\.0\.0|\[::1?\]):(\d{2,5})`)
	busy    = []*regexp.Regexp{
		regexp.MustCompile(`(?i):(\d{2,5})\b.*address already in use`),
		regexp.MustCompile(`(?i)address already in use.*?:(\d{2,5})\b`),
		regexp.MustCompile(`(?i)\bport (\d{2,5})\b.{0,20}\b(?:in use|used|taken)\b`),
	}
)

// wanted is the port of a message that it is in use, or 0.
func wanted(l string) int {
	for _, r := range busy {
		if m := r.FindStringSubmatch(l); m != nil {
			n, _ := strconv.Atoi(m[1])
			return n
		}
	}
	return 0
}

// Follow sends the output with the problems in it until the task is over. The
// last message has the final state.
func (m *Module) Follow(ctx context.Context, in FollowIn, send func(News) error) error {
	if err := in.check(); err != nil {
		return err
	}
	dir, err := m.Units.Dir(in.unit())
	if err != nil {
		return err
	}
	r := trouble.Reader{Root: string(in.Dir), Dir: filepath.Join(string(in.Dir), in.Sub)}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var mu sync.Mutex
	tell := func(n News) error {
		if n.Lines == nil {
			n.Lines = []unit.Line{}
		}
		if n.Problems == nil {
			n.Problems = []trouble.Problem{}
		}
		mu.Lock()
		defer mu.Unlock()
		if err := send(n); err != nil {
			cancel()
			return err
		}
		return nil
	}
	var last State
	over := make(chan struct{})
	go func() {
		defer close(over)
		known := ""
		for {
			s := m.state(in.Ref)
			last = s
			if !s.Running() {
				// What was written at the end is read first.
				select {
				case <-ctx.Done():
				case <-time.After(500 * time.Millisecond):
				}
				cancel()
				return
			}
			if now := fmt.Sprint(s.Phase, s.Ports); now != known {
				known = now
				if tell(News{State: &s}) != nil {
					return
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(300 * time.Millisecond):
			}
		}
	}()
	err = unit.Follow(ctx, dir, 0, linesKept, func(l []unit.Line) error {
		n := News{}
		for _, x := range l {
			if x.S != "n" {
				n.Problems = append(n.Problems, r.Line(x.T)...)
				t := trouble.Strip(x.T)
				if a := address.FindStringSubmatch(t); a != nil {
					n.Serves, _ = strconv.Atoi(a[1])
				}
				if p := wanted(t); p > 0 {
					n.Taken = prj.Look(p)
				}
			}
			if x.N > in.After {
				x.T = trouble.Strip(x.T)
				n.Lines = append(n.Lines, x)
			}
		}
		if len(n.Lines)+len(n.Problems) == 0 {
			return nil
		}
		return tell(n)
	})
	cancel()
	<-over
	if last.Running() || last.Phase == "" {
		if errors.Is(err, context.Canceled) {
			return nil // the browser has left
		}
		return err
	}
	return send(News{Lines: []unit.Line{}, Problems: []trouble.Problem{}, State: &last})
}

type DirIn struct {
	Dir safefs.Name `json:"dir"`
}

type ProjectIn struct {
	Project string `json:"project"`
}

// Register adds the operations.
func Register(r *ops.Registry) { Default().Register(r) }

func (m *Module) Register(r *ops.Registry) {
	ops.Handle(r, "task.find", func(c *ops.Call, in DirIn) (FindOut, error) { return Find(c, in.Dir) })
	ops.Handle(r, "task.start", func(c *ops.Call, in StartIn) (State, error) { return m.Start(c, in) })
	ops.Handle(r, "task.stop", func(c *ops.Call, in Ref) (State, error) { return m.Stop(c, in) })
	ops.Handle(r, "task.states", func(_ *ops.Call, in ProjectIn) ([]State, error) { return m.States(in.Project) })
	ops.Stream(r, "task.follow", func(c *ops.Call, in FollowIn, s *rpc.Stream) error {
		return m.Follow(c, in, func(n News) error { return s.Send(n) })
	})
	ops.Stream(r, "task.changes", func(c *ops.Call, in DirIn, s *rpc.Stream) error {
		return Changes(c, in.Dir, 1500*time.Millisecond, func(p safefs.Name) error { return s.Send(map[string]any{"path": p}) })
	})
}
