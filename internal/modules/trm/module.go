// Package trm is the TRM module of Core: who may open which shell, what is
// recorded about it, and what the others hear about its end. The shells
// themselves belong to the Session Worker (internal/worker/trm).
package trm

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/trm"
	"github.com/nova-desktop/nova/internal/worker/trm/keep"
)

// ProjectShell is offered by the PRJ module as "prj.shell". It returns the
// folder of a project and the variables for its shells, or a fault if the
// person may not see the project.
type ProjectShell interface {
	ShellOf(c *core.Ctx, project string) (folder string, env map[string]string, err error)
}

const (
	setKeep  = "trm.keep-unattended-shells"
	setLines = "trm.saved-lines"
	setLimit = "trm.shells-per-person"
	setAsk   = "trm.ask-before-pasting"
	setSize  = "trm.font-and-size"
	setCopy  = "trm.copy-on-select"

	// wayBack is how long the shell of a closed part can be opened again.
	wayBack = 10 * time.Minute
)

var steps = []string{`
CREATE TABLE trm_shells (
  id TEXT PRIMARY KEY, person TEXT NOT NULL, account TEXT NOT NULL, folder TEXT NOT NULL, project TEXT NOT NULL,
  opened_at TEXT NOT NULL, ended_at TEXT, reason TEXT, exit_code INTEGER
) STRICT;
CREATE INDEX trm_shells_open ON trm_shells(person) WHERE ended_at IS NULL;
`, `
CREATE TABLE trm_arrangements (
  person TEXT NOT NULL, name TEXT NOT NULL, layout TEXT NOT NULL, updated_at TEXT NOT NULL,
  PRIMARY KEY (person, name)
) STRICT, WITHOUT ROWID;
`}

type module struct {
	k       *core.Kernel
	mu      sync.Mutex
	watched map[string]bool
}

// ---- inputs and answers ----------------------------------------------------

type OpenIn struct {
	Folder  safefs.Name `json:"folder,omitempty"`
	Project string      `json:"project,omitempty"`
	Shell   string      `json:"shell,omitempty"`
	Plain   bool        `json:"plain,omitempty"`
	Name    string      `json:"name,omitempty"`
	Cols    int         `json:"cols,omitempty"`
	Rows    int         `json:"rows,omitempty"`
}

func (in OpenIn) Object() core.Object {
	return core.Object{Kind: "folder", ID: in.Folder.Wire(), Name: in.Folder.Display(), Project: in.Project}
}

type IDIn struct {
	ID string `json:"id"`
}

func (in IDIn) Object() core.Object { return core.Object{Kind: "shell", ID: in.ID} }

type EndIn struct {
	ID string `json:"id"`
	// Name is what the person sees: the name of the shell or its program.
	Name string `json:"name"`
}

func (in EndIn) Object() core.Object { return core.Object{Kind: "shell", ID: in.ID, Name: in.Name} }

type NameIn struct {
	ID   string `json:"id"`
	Name string `json:"name"` // empty for the automatic name
}

func (in NameIn) Object() core.Object { return core.Object{Kind: "shell", ID: in.ID, Name: in.Name} }

type ListOut struct {
	Shells []keep.Info `json:"shells"`
	Limit  int         `json:"limit"`
}

type Prefs struct {
	AskBeforePasting *string `json:"askBeforePasting,omitempty"`
	CopyOnSelect     *bool   `json:"copyOnSelect,omitempty"`
	FontSize         *int    `json:"fontSize,omitempty"`
}

type ChoicesOut struct {
	trm.ChoicesOut
	SavedLines int   `json:"savedLines"`
	KeepMs     int64 `json:"keepMs"`
	Limit      int   `json:"limit"`
	Prefs      Prefs `json:"prefs"`
}

// ---- registration ----------------------------------------------------------

// Register adds the module to Core.
func Register(k *core.Kernel) error {
	err := errors.Join(
		k.Migrate("TRM", steps),
		k.Setting(core.SettingDef{Key: setKeep, Kind: core.Int, Default: 24, Min: 1, Max: 720, Unit: "hours"}),
		k.Setting(core.SettingDef{Key: setLines, Kind: core.Int, Default: 10_000, Min: 1000, Max: 100_000, Unit: "lines"}),
		k.Setting(core.SettingDef{Key: setLimit, Kind: core.Int, Default: 32, Min: 1, Max: 200}),
		k.Setting(core.SettingDef{Key: setAsk, Kind: core.Choice, Default: "several-lines", Options: []string{"several-lines", "always", "never"}, Personal: true}),
		k.Setting(core.SettingDef{Key: setSize, Kind: core.Int, Default: 14, Min: 8, Max: 32, Unit: "pixels", Personal: true}),
		k.Setting(core.SettingDef{Key: setCopy, Kind: core.Bool, Default: false, Personal: true, Module: "TRM",
			Name: "Copy on select", Meaning: "Selecting text in the terminal copies it"}),
	)
	if err != nil {
		return err
	}
	m := &module{k: k, watched: map[string]bool{}}
	k.OnStart(m.resume)

	core.Handle(k, core.Action{Name: "terminal.choices", Feature: "TRM-01", Risk: core.View}, m.choices)
	core.Handle(k, core.Action{Name: "terminal.setPrefs", Feature: "TRM-06", Quiet: true}, m.setPrefs)
	core.Handle(k, core.Action{Name: "terminal.open", Feature: "TRM-01"}, m.open)
	core.Handle(k, core.Action{Name: "terminal.list", Feature: "TRM-03"}, m.list)
	core.Handle(k, core.Action{Name: "terminal.rename", Feature: "TRM-02", Risk: core.Change, Quiet: true}, m.rename)
	core.Handle(k, core.Action{Name: "terminal.close", Feature: "TRM-02", Risk: core.Change, Quiet: true}, m.close)
	core.Handle(k, core.Action{Name: "terminal.end", Feature: "TRM-03", Risk: core.Disrupt, Fresh: core.No}, m.end)
	core.Handle(k, core.Action{Name: "terminal.arrangements", Feature: "TRM-02"}, m.arrangements)
	core.Handle(k, core.Action{Name: "terminal.arrangement.save", Feature: "TRM-02", Risk: core.Change, Quiet: true}, m.saveArrangement)
	core.Handle(k, core.Action{Name: "terminal.arrangement.remove", Feature: "TRM-02", Risk: core.Change, Quiet: true}, m.removeArrangement)
	core.Stream(k, core.Action{Name: "terminal.attach", Feature: "TRM-03"}, m.attach)
	core.Stream(k, core.Action{Name: "terminal.picture", Feature: "TRM-06"}, m.picture)
	return nil
}

func (m *module) choices(c *core.Ctx, _ struct{}) (ChoicesOut, error) {
	w, err := core.Call[trm.ChoicesOut](c, c.Worker(), "term.choices", trm.ChoicesIn{AskRoot: c.Person.FullControl})
	if err != nil {
		return ChoicesOut{}, err
	}
	return ChoicesOut{ChoicesOut: w, SavedLines: m.k.Settings.Int(setLines), Limit: m.k.Settings.Int(setLimit),
		KeepMs: int64(m.k.Settings.Int(setKeep)) * time.Hour.Milliseconds(), Prefs: m.prefs(c.Person.ID)}, nil
}

func (m *module) prefs(person string) Prefs {
	ask, _ := m.k.Settings.Get(person, setAsk)
	size, _ := m.k.Settings.Get(person, setSize)
	cp, _ := m.k.Settings.Get(person, setCopy)
	a, s, c := ask.(string), size.(int), cp.(bool)
	return Prefs{&a, &c, &s}
}

func (m *module) setPrefs(c *core.Ctx, in Prefs) (Prefs, error) {
	set := func(key string, v any) error {
		_, err := m.k.Settings.Set(c, c.Person.ID, c.Person.ID, key, v)
		return err
	}
	var errs []error
	if in.AskBeforePasting != nil {
		errs = append(errs, set(setAsk, *in.AskBeforePasting))
	}
	if in.CopyOnSelect != nil {
		errs = append(errs, set(setCopy, *in.CopyOnSelect))
	}
	if in.FontSize != nil {
		errs = append(errs, set(setSize, *in.FontSize))
	}
	return m.prefs(c.Person.ID), errors.Join(errs...)
}

func checkName(n string) error {
	if len([]rune(n)) > 60 || safefs.Name(n).Display() != n {
		return fault.Invalid("name", "Use up to 60 visible characters.")
	}
	return nil
}

func (m *module) open(c *core.Ctx, in OpenIn) (keep.Info, error) {
	none := keep.Info{}
	if err := checkName(in.Name); err != nil {
		return none, err
	}
	w := trm.OpenIn{Folder: in.Folder, Project: in.Project, Shell: in.Shell, Plain: in.Plain, Name: in.Name, Cols: in.Cols, Rows: in.Rows,
		Limit: m.k.Settings.Int(setLimit), Lines: m.k.Settings.Int(setLines), KeepMs: int64(m.k.Settings.Int(setKeep)) * time.Hour.Milliseconds()}
	if in.Project != "" {
		if p, ok := core.Use[ProjectShell](m.k, "prj.shell"); ok {
			folder, env, err := p.ShellOf(c, in.Project)
			if err != nil {
				return none, err
			}
			if w.Env = env; w.Folder == "" {
				w.Folder = safefs.Name(folder)
			}
		}
	}
	i, err := core.Call[keep.Info](c, c.Worker(), "term.open", w)
	if err != nil {
		return none, err
	}
	c.Note("shell", i.ID)
	c.Note("account", i.Account)
	c.Note("folder", safefs.Name(i.Folder).Display())
	c.Note("program", i.Shell)
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO trm_shells (id,person,account,folder,project,opened_at) VALUES (?,?,?,?,?,?)`,
			i.ID, c.Person.ID, i.Account, i.Folder, i.Project, core.Now())
		return err
	})
	if err != nil {
		// The shell is there and useful. Only the news of its end is missing.
		m.k.Log.Error("shell was not recorded", "err", err)
	}
	m.watch(c.Person.ID)
	m.k.EmitTo(c.Person.ID, "terminal.opened", object(i), core.Data{"account": i.Account, "folder": i.Folder, "by": c.Person.Name})
	return i, nil
}

func object(i keep.Info) core.Object {
	n := i.Name
	if n == "" {
		n = i.Program
	}
	return core.Object{Kind: "shell", ID: i.ID, Name: n, Project: i.Project}
}

func (m *module) list(c *core.Ctx, _ struct{}) (ListOut, error) {
	l, err := core.Call[trm.ListOut](c, c.Worker(), "term.list", struct{}{})
	return ListOut{l.Shells, m.k.Settings.Int(setLimit)}, err
}

func (m *module) rename(c *core.Ctx, in NameIn) (keep.Info, error) {
	if err := checkName(in.Name); err != nil {
		return keep.Info{}, err
	}
	return core.Call[keep.Info](c, c.Worker(), "term.set", trm.SetIn{ID: in.ID, Name: in.Name})
}

// close is for the part of a window. The shell stays for a while, and as long
// as it likes if a program runs in it. Attaching is the way back.
func (m *module) close(c *core.Ctx, in IDIn) (keep.Info, error) {
	return core.Call[keep.Info](c, c.Worker(), "term.release", trm.ReleaseIn{ID: in.ID, AfterMs: wayBack.Milliseconds()})
}

func (m *module) end(c *core.Ctx, in EndIn) (keep.Info, error) {
	i, err := core.Call[keep.Info](c, c.Worker(), "term.end", trm.IDIn{ID: in.ID})
	if err == nil && i.State == keep.Ended {
		m.ended(c, c.Person.ID, i)
	}
	return i, err
}

func (m *module) attach(c *core.Ctx, in trm.AttachIn, s *rpc.Stream) error {
	call, err := core.Open(c, c.Worker(), "term.attach", in)
	if err != nil {
		return err
	}
	err = core.Pipe(call, s)
	// The browser has gone or the shell has ended. Both is news.
	after := m.k.System(context.WithoutCancel(c), c.Action.Name, c.Action.Feature)
	after.Person = c.Person
	m.k.Go(func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		after.Context = ctx
		i, err := core.Call[keep.Info](after, after.Worker(), "term.info", trm.IDIn{ID: in.ID})
		if err == nil && i.State == keep.Running && i.Viewers == 0 {
			m.k.EmitTo(c.Person.ID, "terminal.detached", object(i), core.Data{"program": i.Program, "busy": i.Busy})
		}
	})
	return err
}

func (m *module) picture(c *core.Ctx, in trm.PictureIn, s *rpc.Stream) error {
	call, err := core.Open(c, c.Worker(), "term.picture", in)
	if err != nil {
		return err
	}
	defer call.Close()
	go func() {
		for {
			f, err := s.Recv()
			if errors.Is(err, errEOF) {
				_ = call.CloseSend()
				return
			}
			if err != nil {
				call.Close() // half a picture is not stored
				return
			}
			if _, err := call.Write(f.Data); err != nil {
				return
			}
		}
	}()
	f, err := call.Recv()
	if err != nil {
		return err
	}
	var out trm.PictureOut
	if err := json.Unmarshal(f.Message, &out); err != nil {
		return err
	}
	c.Note("path", out.Path.Display())
	c.Note("size", out.Size)
	m.k.EmitTo(c.Person.ID, "file.created", core.Object{Kind: "file", ID: out.Path.Wire(), Name: out.Path.Base().Display()},
		core.Data{"path": out.Path.Wire(), "kind": "file", "by": c.Person.Name})
	return s.Send(out)
}
