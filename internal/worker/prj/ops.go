// Package prj holds the operations of the Session Worker for projects: making
// and recognising their folders, and running their parts.
package prj

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Module runs the parts of projects.
type Module struct {
	Units *unit.Units
	Self  string // the program of the static server, for tests
	Home  string
}

// Default is the module for the account of this process.
func Default() *Module {
	m := &Module{Units: &unit.Units{Root: unit.Root()}}
	m.Home, _ = os.UserHomeDir()
	return m
}

type None struct{}

type DirIn struct {
	Dir safefs.Name `json:"dir"`
}

// Part is one program of a project.
type Part struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Kind     string `json:"kind,omitempty"` // static: NOVA's own small file server
	Command  string `json:"command"`
	Dir      string `json:"dir,omitempty"` // below the project's folder
	Port     bool   `json:"port"`          // listens on a port
	Health   string `json:"health,omitempty"`
	MemoryMB int    `json:"memoryMB,omitempty"`
}

var (
	projectRule = regexp.MustCompile(`^[a-z0-9]{8,40}$`)
	// PartRule is the form of a part's identity.
	PartRule   = regexp.MustCompile(`^[a-z0-9]{1,30}$`)
	healthRule = regexp.MustCompile(`^/[A-Za-z0-9._~/%?=&-]{0,200}$`)
)

// Check says whether a part can be run at all.
func (p Part) Check() error {
	switch {
	case !PartRule.MatchString(p.ID) || p.ID == "task":
		return fault.Invalid("parts", "A part needs a name of small letters and digits.")
	case p.Kind != "" && p.Kind != "static":
		return fault.Invalid("parts", "This kind of part does not exist.")
	case p.Kind == "" && strings.TrimSpace(p.Command) == "" || len(p.Command) > 4000 || strings.ContainsAny(p.Command, "\x00\r\n"):
		return fault.Invalid("command", "Write one line with the command.")
	case p.Health != "" && !healthRule.MatchString(p.Health):
		return fault.Invalid("health", "Write a path such as /health.")
	case p.Dir != "" && safefs.Name(p.Dir).CheckRelative() != nil:
		return fault.Invalid("dir", "The folder of a part lies inside of the project.")
	case p.MemoryMB < 0 || p.MemoryMB > 1<<20 || p.MemoryMB > 0 && p.MemoryMB < 32:
		return fault.Invalid("memoryMB", "Give at least 32 MB.")
	}
	return nil
}

type StartIn struct {
	Project string      `json:"project"`
	Dir     safefs.Name `json:"dir"`
	Part    Part        `json:"part"`
	Port    int         `json:"port,omitempty"`
	Path    []string    `json:"path,omitempty"` // folders of runtimes, first
	Hand    *unit.Hand  `json:"hand,omitempty"` // values that never reach a disk
}

type PartIn struct {
	Project string `json:"project"`
	Part    string `json:"part"`
}

// State is a part as people see it.
type State struct {
	Project   string        `json:"project"`
	Part      string        `json:"part"`
	Phase     string        `json:"phase"`
	Reason    string        `json:"reason,omitempty"`
	Code      int           `json:"code"`
	Restarts  int           `json:"restarts"`
	Port      int           `json:"port,omitempty"`
	Listen    []unit.Listen `json:"listen,omitempty"`
	StartedAt time.Time     `json:"startedAt"`
	ReadyAt   *time.Time    `json:"readyAt,omitempty"`
	EndedAt   *time.Time    `json:"endedAt,omitempty"`
	Detail    string        `json:"detail,omitempty"`
	Unit      string        `json:"unit,omitempty"`
	Pid       int           `json:"pid,omitempty"`
}

func (s State) Running() bool {
	return s.Phase == unit.Starting || s.Phase == unit.Ready || s.Phase == unit.Waiting
}

func (m *Module) state(project, part string) State {
	s := m.Units.State(project + "-" + part)
	return State{project, part, s.Phase, s.Reason, s.Code, s.Restarts, s.Port, s.Listen, s.StartedAt, s.ReadyAt, s.EndedAt, s.Detail, s.Unit, s.Pid}
}

// States lists the parts of a project, or of all projects of this account.
func (m *Module) States(project string) []State {
	out := []State{}
	prefix := ""
	if project != "" {
		prefix = project + "-"
	}
	for _, id := range m.Units.List(prefix) {
		p, part, ok := strings.Cut(id, "-")
		if !ok || !PartRule.MatchString(part) {
			continue // tasks have a longer name
		}
		out = append(out, m.state(p, part))
	}
	return out
}

func (in PartIn) check() error {
	if !projectRule.MatchString(in.Project) || !PartRule.MatchString(in.Part) {
		return fault.NotFound()
	}
	return nil
}

// Taken tells who holds a port, or nil if it is free at this moment.
type Taken struct {
	Port    int         `json:"port"`
	Program string      `json:"program,omitempty"`
	Pid     int         `json:"pid,omitempty"`
	Dir     safefs.Name `json:"dir,omitempty"`
	Project string      `json:"project,omitempty"` // whose part it is
}

// Look tries to open a port, which is the only honest question.
func Look(port int) *Taken {
	free := true
	for _, a := range []string{"0.0.0.0", "127.0.0.1", "::1"} {
		l, err := net.Listen("tcp", net.JoinHostPort(a, strconv.Itoa(port)))
		if err == nil {
			l.Close()
			continue
		}
		if a == "::1" && !strings.Contains(err.Error(), "in use") {
			continue // no IPv6 here
		}
		free = false
		break
	}
	if free {
		return nil
	}
	t := &Taken{Port: port}
	for _, h := range unit.Holders() {
		if h.Port == port {
			t.Program, t.Pid, t.Dir = h.Name, h.Pid, safefs.Name(h.Dir)
			break
		}
	}
	return t
}

func (m *Module) look(port int) *Taken {
	t := Look(port)
	if t != nil {
		for _, s := range m.States("") {
			if s.Running() && (s.Port == port || slices.ContainsFunc(s.Listen, func(l unit.Listen) bool { return l.Port == port })) {
				t.Project = s.Project
			}
		}
	}
	return t
}

// Start begins one part.
func (m *Module) Start(ctx context.Context, in StartIn) (State, error) {
	if err := errors.Join((PartIn{in.Project, in.Part.ID}).check(), in.Part.Check()); err != nil {
		return State{}, fault.From(unwrap(err))
	}
	d, err := safefs.Open(in.Dir)
	if err != nil {
		return State{}, safefs.Fault(err, in.Dir)
	}
	defer d.Close()
	dir := string(in.Dir)
	if in.Part.Dir != "" {
		s, err := d.Walk(safefs.Name(in.Part.Dir), nil)
		if err != nil {
			return State{}, safefs.Fault(err, safefs.Name(in.Part.Dir))
		}
		s.Close()
		dir = filepath.Join(dir, in.Part.Dir)
	}
	if in.Part.Port {
		if in.Port < 1024 || in.Port > 65535 {
			return State{}, fault.Invalid("port", "A port between 1024 and 65535 is needed.")
		}
		if t := m.look(in.Port); t != nil {
			f := fault.Spec("PRJ-04-E1").With("port", in.Port).With("program", t.Program).With("project", t.Project).With("dir", t.Dir)
			who := "another program"
			if t.Program != "" {
				who = "“" + t.Program + "”"
			}
			f.Message = "Port " + strconv.Itoa(in.Port) + " is used by " + who + "."
			return State{}, f
		}
	}
	env := map[string]string{"HOME": m.Home, "PATH": strings.Join(append(slices.Clone(in.Path), "/usr/local/bin", "/usr/bin", "/bin"), ":"),
		"LANG": "C.UTF-8", "NEXT_TELEMETRY_DISABLED": "1", "NO_COLOR": "1", "PYTHONUNBUFFERED": "1"}
	if u, err := user.Current(); err == nil {
		env["USER"], env["LOGNAME"] = u.Username, u.Username
	}
	for _, k := range []string{"XDG_RUNTIME_DIR", "TZ"} {
		if v := os.Getenv(k); v != "" {
			env[k] = v
		}
	}
	if in.Part.Port {
		env["PORT"], env["HOST"] = strconv.Itoa(in.Port), "127.0.0.1"
	}
	cmd := []string{"/bin/sh", "-c", in.Part.Command}
	if in.Part.Kind == "static" {
		cmd = append(paths.Small("static"), dir)
		if m.Self != "" {
			cmd = []string{m.Self, "static", dir}
		}
	}
	limit := int64(in.Part.MemoryMB) << 20
	if limit == 0 {
		limit = max(512<<20, total()/2)
	}
	s := unit.Spec{ID: in.Project + "-" + in.Part.ID, Title: in.Part.Name, Dir: dir, Command: cmd, Env: env, Health: in.Part.Health, Memory: limit, Tasks: 1024}
	if in.Part.Port {
		s.Port = in.Port
	}
	if in.Part.Kind == "" {
		s.EnvFile = filepath.Join(string(in.Dir), ".env")
		s.Hand = in.Hand
	}
	if _, err := m.Units.Start(ctx, s); errors.Is(err, unit.ErrNoMemory) {
		return State{}, fault.New(409, "SCR-NO-MEMORY", "This account has no storage in memory, so a secret cannot be handed over as a file.", "Hand it over as a variable instead.")
	} else if err != nil && !errors.Is(err, unit.ErrRunning) {
		return State{}, err
	}
	return m.state(in.Project, in.Part.ID), nil
}

func unwrap(err error) error {
	var f *fault.Fault
	if errors.As(err, &f) {
		return f
	}
	return err
}

type WaitIn struct {
	PartIn
	Seconds int `json:"seconds"`
}

// Wait returns when a part is ready, over, or when the time has passed.
func (m *Module) Wait(ctx context.Context, in WaitIn) (State, error) {
	if err := in.check(); err != nil {
		return State{}, err
	}
	end := time.Now().Add(time.Duration(min(max(in.Seconds, 1), 600)) * time.Second)
	for {
		s := m.state(in.Project, in.Part)
		if !s.Running() || s.Phase == unit.Ready || time.Now().After(end) {
			return s, nil
		}
		select {
		case <-ctx.Done():
			return s, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func (m *Module) Stop(ctx context.Context, in PartIn) (State, error) {
	if err := in.check(); err != nil {
		return State{}, err
	}
	if !m.state(in.Project, in.Part).Running() {
		return m.state(in.Project, in.Part), nil
	}
	if _, err := m.Units.Stop(ctx, in.Project+"-"+in.Part); err != nil {
		return State{}, err
	}
	return m.state(in.Project, in.Part), nil
}

type WatchIn struct {
	// Ends the stream when nothing runs any more.
	UntilIdle bool `json:"untilIdle"`
}

type WatchMsg struct {
	States []State `json:"states"`
}

// Watch sends the state of all parts now and after every change.
func (m *Module) Watch(ctx context.Context, in WatchIn, send func(WatchMsg) error) error {
	last := ""
	for {
		all := m.States("")
		b, _ := json.Marshal(all)
		if string(b) != last {
			last = string(b)
			if err := send(WatchMsg{all}); err != nil {
				return err
			}
		}
		if in.UntilIdle && !slices.ContainsFunc(all, State.Running) {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(400 * time.Millisecond):
		}
	}
}

type LogIn struct {
	PartIn
	After int64 `json:"after"` // -1: the last lines
	Limit int   `json:"limit,omitempty"`
}

type LogMsg struct {
	Lines []unit.Line `json:"lines"`
}

type LogOut struct {
	Lines []unit.Line `json:"lines"`
}

func (m *Module) dirOf(in PartIn) (string, error) {
	if err := in.check(); err != nil {
		return "", err
	}
	return m.Units.Dir(in.Project + "-" + in.Part)
}

// Register adds the operations.
func Register(r *ops.Registry) { Default().Register(r) }

func (m *Module) Register(r *ops.Registry) {
	ops.Handle(r, "prj.start", func(c *ops.Call, in StartIn) (State, error) { return m.Start(c, in) })
	ops.Handle(r, "prj.wait", func(c *ops.Call, in WaitIn) (State, error) { return m.Wait(c, in) })
	ops.Handle(r, "prj.stop", func(c *ops.Call, in PartIn) (State, error) { return m.Stop(c, in) })
	ops.Handle(r, "prj.forget", func(c *ops.Call, in PartIn) (None, error) {
		if !projectRule.MatchString(in.Project) {
			return None{}, fault.NotFound()
		}
		var err error
		for _, id := range m.Units.List(in.Project + "-") {
			if in.Part == "" || id == in.Project+"-"+in.Part {
				err = errors.Join(err, m.Units.Forget(id))
			}
		}
		return None{}, err
	})
	ops.Handle(r, "prj.states", func(c *ops.Call, in PartIn) ([]State, error) {
		if in.Project != "" && !projectRule.MatchString(in.Project) {
			return nil, fault.NotFound()
		}
		return m.States(in.Project), nil
	})
	ops.Stream(r, "prj.watch", func(c *ops.Call, in WatchIn, s *rpc.Stream) error {
		return m.Watch(c, in, func(x WatchMsg) error { return s.Send(x) })
	})
	ops.Stream(r, "prj.log", func(c *ops.Call, in LogIn, s *rpc.Stream) error {
		d, err := m.dirOf(in.PartIn)
		if err != nil {
			return err
		}
		return unit.Follow(c, d, in.After, min(max(in.Limit, 1), 5000), func(l []unit.Line) error { return s.Send(LogMsg{l}) })
	})
	ops.Handle(r, "prj.log-tail", func(c *ops.Call, in LogIn) (LogOut, error) {
		d, err := m.dirOf(in.PartIn)
		if err != nil {
			return LogOut{}, err
		}
		l, err := unit.Tail(d, min(max(in.Limit, 1), 5000))
		if errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
		if l == nil {
			l = []unit.Line{}
		}
		return LogOut{l}, err
	})
	ops.Handle(r, "prj.ports", func(c *ops.Call, in PortsIn) ([]Taken, error) {
		if len(in.Ports) > 2000 {
			return nil, fault.Invalid("ports", "Too many ports.")
		}
		out := []Taken{}
		for _, p := range in.Ports {
			if t := m.look(p); t != nil {
				out = append(out, *t)
			}
		}
		return out, nil
	})
	ops.Handle(r, "prj.free-port", func(c *ops.Call, in PortsIn) (FreeOut, error) {
		for _, p := range in.Ports {
			if Look(p) == nil {
				return FreeOut{p}, nil
			}
		}
		return FreeOut{}, nil
	})
	ops.Handle(r, "prj.look", func(c *ops.Call, in DirIn) (Folder, error) { return m.Folder(in.Dir) })
	ops.Handle(r, "prj.room", func(c *ops.Call, in PlaceIn) (Room, error) { return m.Room(in.Parent) })
	ops.Handle(r, "prj.create", func(c *ops.Call, in CreateIn) (Folder, error) { return m.Create(in) })
	ops.Handle(r, "prj.unpack", func(c *ops.Call, in UnpackIn) (Folder, error) { return m.Unpack(in) })
	ops.Handle(r, "prj.detect", func(c *ops.Call, in DirIn) (Detection, error) { return m.Detect(c, in.Dir) })
	ops.Handle(r, "prj.variables", func(c *ops.Call, in DirIn) ([]Variable, error) {
		d, err := safefs.Open(in.Dir)
		if err != nil {
			return nil, safefs.Fault(err, in.Dir)
		}
		defer d.Close()
		return variables(c, d), nil
	})
	ops.Handle(r, "prj.weigh", func(c *ops.Call, in DirIn) (Weight, error) { return m.Weigh(c, in.Dir) })
}

type PortsIn struct {
	Ports []int `json:"ports"`
}

// FreeOut names the first free port of a list, or 0.
type FreeOut struct {
	Port int `json:"port"`
}
