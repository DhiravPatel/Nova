package edt

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/run/follow"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/edt/helpers"
	"github.com/nova-desktop/nova/internal/worker/edt/tools"
	"github.com/nova-desktop/nova/internal/worker/edt/trouble"
)

const (
	setHelpers = "edt.language-helpers"
	setMemory  = "edt.helper-memory"
	setIdle    = "edt.stop-idle-helpers-after"
	setTrust   = "edt.trust-new-projects"
)

// HelpersOut is what the editor needs to offer help.
type HelpersOut struct {
	Place
	helpers.LookOut
	// Ask: start, ask or never, for this person, folder and server.
	Ask string `json:"ask"`
	// Why: low-memory mode or the setting, if it is never.
	Why string `json:"why,omitempty"`
}

// smallServer: below this much memory a helper is only started after a question.
const smallServer = 2048

// asks decides whether helpers start by themselves here.
func (m *module) asks(x Place, totalMB int) (ask, why string) {
	if low, ok := core.Use[func() bool](m.k, "set.low-memory"); ok && low() && x.Start != "always" {
		return "never", "low-memory"
	}
	if x.Start != "" {
		return map[string]string{"always": "start", "never": "never"}[x.Start], "choice"
	}
	switch m.k.Settings.String(setHelpers) {
	case "always":
		return "start", ""
	case "ask":
		return "ask", ""
	case "never":
		return "never", "setting"
	}
	// 2 GB servers show a little less than that.
	if totalMB > 0 && totalMB <= smallServer {
		return "ask", ""
	}
	return "start", ""
}

func (m *module) helpers(c *core.Ctx, in PathIn) (HelpersOut, error) {
	x, err := m.place(c, in.Path)
	out := HelpersOut{Place: x, LookOut: helpers.LookOut{Helpers: []helpers.Offer{}}}
	if err != nil {
		return out, err
	}
	out.LookOut, err = core.Call[helpers.LookOut](c, c.Worker(), "help.look", map[string]any{"dir": in.Path, "bins": m.bins(c, x), "person": c.Person.ID})
	out.Ask, out.Why = m.asks(x, out.TotalMB)
	return out, err
}

type InstallIn struct {
	Kind string `json:"kind"`
}

func (in InstallIn) Object() core.Object {
	return core.Object{Kind: "helper", ID: in.Kind, Name: in.Kind}
}

type HelpIn struct {
	Path Name `json:"path"`
	// Part limits the helper to a folder of the project.
	Part     string `json:"part,omitempty"`
	Kind     string `json:"kind"`
	MemoryMB int    `json:"memoryMB,omitempty"`
}

func (in HelpIn) Object() core.Object { return file(in.Path) }

// help connects the browser with a helper. It starts when the browser shows
// the first text, and only in trusted folders.
func (m *module) help(c *core.Ctx, in HelpIn, s *rpc.Stream) error {
	x, err := m.trusted(c, in.Path)
	if err != nil {
		return err
	}
	if ask, _ := m.asks(x, 0); ask == "never" && in.MemoryMB == 0 {
		return fault.New(403, "EDT-HELPERS-OFF", "Helpers are switched off here.", "Allow them in the settings of the editor.")
	}
	mb := in.MemoryMB
	if mb == 0 {
		mb = m.k.Settings.Int(setMemory)
	}
	m.mu.Lock()
	m.accounts[c.Person.Account] = time.Now()
	m.mu.Unlock()
	call, err := core.Open(c, c.Worker(), "help.open", helpers.OpenIn{Person: c.Person.ID, Dir: in.Path, Part: in.Part, Kind: in.Kind, MemoryMB: mb, IdleMinutes: m.k.Settings.Int(setIdle), Bins: m.bins(c, x)})
	if err != nil {
		return err
	}
	defer call.Close()
	go func() {
		defer call.Close() // the browser has left
		for {
			f, err := s.Recv()
			if err != nil {
				return
			}
			if f.Message != nil && call.Send(f.Message) != nil {
				return
			}
		}
	}()
	phase := ""
	for {
		f, err := call.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			if c.Err() != nil {
				return nil
			}
			return err
		}
		if f.Message == nil {
			continue
		}
		var n struct {
			State *helpers.State `json:"state"`
		}
		if json.Unmarshal(f.Message, &n) == nil && n.State != nil {
			if phase == helpers.Ready && n.State.Phase == helpers.Off {
				m.stopped(c, x, in, *n.State)
			}
			phase = n.State.Phase
		}
		if err := s.Send(f.Message); err != nil {
			return nil
		}
	}
}

// stopped announces the end of a helper, once for all windows.
func (m *module) stopped(c *core.Ctx, x Place, in HelpIn, s helpers.State) {
	id := c.Person.ID + "\x00" + string(in.Path) + "\x00" + in.Kind
	m.mu.Lock()
	again := time.Since(m.told[id]) < 2*time.Second
	m.told[id] = time.Now()
	for k, t := range m.told {
		if time.Since(t) > time.Minute {
			delete(m.told, k)
		}
	}
	m.mu.Unlock()
	if again {
		return
	}
	o := file(in.Path)
	if x.Project != "" {
		o = core.Object{Kind: "project", ID: x.Project, Name: x.Name, Project: x.Project}
	}
	follow.Tell(c, "editor.helper-stopped", o, core.Data{"language": s.Title, "kind": s.Kind, "memory": s.MemoryMB, "limit": s.LimitMB, "reason": s.Reason})
}

// makeRoom lets helpers rest while a release is being built.
func (m *module) makeRoom(ctx context.Context, d time.Duration) {
	m.mu.Lock()
	l := []string{}
	for a, t := range m.accounts {
		if time.Since(t) > day {
			delete(m.accounts, a)
			continue
		}
		l = append(l, a)
	}
	m.mu.Unlock()
	slices.Sort(l)
	for _, a := range l {
		go func() {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			c := m.k.System(ctx, "editor.helpers", "EDT-06")
			if _, err := core.Call[struct{}](c, c.WorkerOf(a), "help.pause", map[string]any{"seconds": int(d.Seconds())}); err != nil {
				m.k.Log.Debug("helpers did not make room", "err", err)
			}
		}()
	}
}

// ---- formatting and checking -----------------------------------------------

type FormatIn struct {
	// Path is the folder that is open, File lies below it.
	Path  Name   `json:"path"`
	File  string `json:"file"`
	Text  string `json:"text"`
	Tool  string `json:"tool,omitempty"`
	Range string `json:"range,omitempty"`
}

func (in FormatIn) Object() core.Object { return file(in.Path.Join(Name(in.File))) }

type CheckIn struct {
	Path Name   `json:"path"`
	File string `json:"file,omitempty"`
}

func (in CheckIn) Object() core.Object { return file(in.Path) }

func (m *module) registerHelp() {
	k := m.k
	m.accounts, m.told = map[string]time.Time{}, map[string]time.Time{}
	core.Handle(k, core.Action{Name: "editor.helpers", Feature: "EDT-06", Permission: "files.read", Risk: core.View}, m.helpers)
	core.Handle(k, core.Action{Name: "editor.helper.install", Feature: "EDT-06", Permission: "editor.helpers", Risk: core.Change}, func(c *core.Ctx, in InstallIn) (core.JobInfo, error) {
		i := slices.IndexFunc(helpers.Kinds, func(x helpers.Kind) bool { return x.ID == in.Kind })
		if i < 0 {
			return core.JobInfo{}, fault.Invalid("kind", "This helper is not known.")
		}
		x := helpers.Kinds[i]
		if x.Package == nil {
			return core.JobInfo{}, fault.New(409, "EDT-HELPER-BY-HAND", "NOVA does not install the "+x.Title+" helper.", "Install it together with the language. Then it appears here.")
		}
		c.Note("helper", x.Title)
		return k.Jobs.Start(c, core.JobSpec{Kind: "editor.helper.install", Title: "Install the " + x.Title + " helper", Object: core.Object{Kind: "helper", ID: x.ID, Name: x.Title}, CanStop: true, StopEffect: "Nothing is left behind."}, func(j *core.Job) (any, error) {
			j.Step("Downloading")
			err := follow.Each(j.Ctx, j.Worker(), "help.install", helpers.InstallIn{Kind: x.ID}, func(s helpers.Step) { j.Progress(s.Done, s.Total, "bytes") })
			return map[string]any{"kind": x.ID}, err
		})
	})
	// Seeing what a helper says is reading; what it proposes is saved by the
	// editor with the right to write.
	core.Stream(k, core.Action{Name: "editor.help", Feature: "EDT-06", Permission: "editor.helpers", Risk: core.View}, m.help)
	k.On("deployment.started", func(ctx context.Context, _ core.Event) { m.makeRoom(ctx, 20*time.Minute) })
	k.On("build.finished", func(ctx context.Context, _ core.Event) { m.makeRoom(ctx, 0) })

	core.Handle(k, core.Action{Name: "editor.format", Feature: "EDT-08", Permission: "files.write", Risk: core.Change, Quiet: true, Timeout: time.Minute}, func(c *core.Ctx, in FormatIn) (tools.FormatOut, error) {
		x, err := m.trusted(c, in.Path)
		if err != nil {
			return tools.FormatOut{}, err
		}
		return core.Call[tools.FormatOut](c, c.Worker(), "tool.format", tools.FormatIn{Dir: in.Path, Path: in.File, Text: in.Text, Tool: in.Tool, Range: in.Range, Bins: m.bins(c, x)})
	})
	core.Handle(k, core.Action{Name: "editor.output.read", Feature: "EDT-07", Permission: "files.read", Risk: core.View}, m.read)
	core.Handle(k, core.Action{Name: "editor.check", Feature: "EDT-07", Permission: "files.read", Risk: core.View, Timeout: 5 * time.Minute}, func(c *core.Ctx, in CheckIn) (tools.CheckOut, error) {
		x, err := m.trusted(c, in.Path)
		if err != nil {
			return tools.CheckOut{}, err
		}
		return core.Call[tools.CheckOut](c, c.Worker(), "tool.check", tools.CheckIn{Dir: in.Path, Path: in.File, Bins: m.bins(c, x)})
	})
}

// ReadIn is the output of some tool, such as the log of a failed release.
type ReadIn struct {
	Path  Name     `json:"path"`
	Lines []string `json:"lines"`
}

// read finds the places of mistakes in the output of a tool. The text comes
// from the browser, which may see it; nothing else is looked at.
func (m *module) read(_ *core.Ctx, in ReadIn) (tools.CheckOut, error) {
	out := tools.CheckOut{Problems: []tools.Problem{}, Ran: []string{}, Missing: []string{}, Failed: []tools.Failed{}}
	if in.Path.CheckPath() != nil {
		return out, fault.Invalid("path", "This path is not valid.")
	}
	if len(in.Lines) > 5000 {
		return out, fault.Invalid("lines", "These are too many lines.")
	}
	r := trouble.Reader{Root: string(in.Path), Dir: string(in.Path)}
	for _, l := range in.Lines {
		if len(l) > 4000 {
			continue
		}
		for _, p := range r.Line(trouble.Strip(l)) {
			if len(out.Problems) == 500 {
				out.Partial = true
				return out, nil
			}
			out.Problems = append(out.Problems, tools.Problem{Problem: p})
		}
	}
	return out, nil
}
