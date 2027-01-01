package trm

import (
	"context"
	"strings"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/trm"
	"github.com/nova-desktop/nova/internal/worker/trm/keep"
)

// Module is what other modules can use: core.Use[*trm.Module](k, "trm").
type Module struct{ m *module }

// Type runs one finished line at the prompt of a shell of this person. It is
// refused while a program runs there. tag comes back with the result.
func (x *Module) Type(c *core.Ctx, shell, line, tag string) (keep.Info, error) {
	if !c.Can("terminal.use") {
		return keep.Info{}, fault.New(403, "TRM-NO-RIGHT", "You may not use terminals.", "Run it as a button, or ask an administrator.")
	}
	if err := x.m.mayTouch(c, shell); err != nil {
		return keep.Info{}, err
	}
	return core.Call[keep.Info](c, c.Worker(), "term.type", trm.TypeIn{ID: shell, Text: line, Tag: tag})
}

// Info asks for the present state of a shell.
func (x *Module) Info(c *core.Ctx, shell string) (keep.Info, error) {
	return core.Call[keep.Info](c, c.Worker(), "term.info", trm.IDIn{ID: shell})
}

// Run opens a new shell that begins with a finished line. env reaches only
// this shell, and tag comes back with the result.
func (x *Module) Run(c *core.Ctx, name, folder, project, line, tag string, env map[string]string, cols, rows int) (keep.Info, error) {
	if !c.Can("terminal.use") {
		return keep.Info{}, fault.New(403, "TRM-NO-RIGHT", "You may not use terminals.", "Run it as a button, or ask an administrator.")
	}
	w := trm.OpenIn{Folder: safefs.Name(folder), Project: project, Name: name, Start: line, Tag: tag, Env: env, Cols: cols, Rows: rows}
	if project != "" {
		if p, ok := core.Use[ProjectShell](x.m.k, "prj.shell"); ok {
			f, vars, err := p.ShellOf(c, project)
			if err != nil {
				return keep.Info{}, err
			}
			if w.Folder == "" {
				w.Folder = safefs.Name(f)
			}
			w.Env = map[string]string{}
			for k, v := range vars {
				w.Env[k] = v
			}
			for k, v := range env {
				w.Env[k] = v
			}
		}
	}
	i, err := x.m.start(c, w)
	if err != nil {
		return keep.Info{}, err
	}
	x.m.k.EmitTo(c.Person.ID, "terminal.opened", object(i.Info), core.Data{"account": i.Account, "folder": i.Folder, "by": c.Person.Name})
	return i.Info, nil
}

// Result is how a line ended that Type or Run has started.
type Result struct {
	Person, Shell, Tag string
	Code               int
	Ms                 int64
	// Lost: the shell ended before the line did.
	Lost bool
}

// OnResult calls fn for each result, at least once and maybe twice. It counts
// for shells with marks only. Call it while the modules are registered.
func (x *Module) OnResult(fn func(context.Context, Result)) { x.m.results = append(x.m.results, fn) }

// told hands a result on. The keeper names the last one in every message.
func (m *module) told(ctx context.Context, person string, i keep.Info) {
	l := i.Last
	if l == nil || l.Tag == "" {
		return
	}
	m.mu.Lock()
	known := m.last[i.ID] == l.Tag
	if m.last[i.ID] = l.Tag; i.State == keep.Ended {
		delete(m.last, i.ID)
	}
	m.mu.Unlock()
	if !known {
		for _, fn := range m.results {
			fn(ctx, Result{Person: person, Shell: i.ID, Tag: l.Tag, Code: l.Code, Ms: l.Ms})
		}
	}
}

// Past are commands of this person that begin with the same word, the newest
// first, or none if nothing is remembered.
func (x *Module) Past(c *core.Ctx, word string) []string {
	if !c.Can("terminal.use") || !x.m.remembers(c.Person.ID) {
		return nil
	}
	l, err := x.m.history(c, HistoryIn{Search: word, Scope: "server", Limit: 200})
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range l.Entries {
		if strings.HasPrefix(e.Command, word) {
			out = append(out, e.Command)
		}
	}
	return out
}
