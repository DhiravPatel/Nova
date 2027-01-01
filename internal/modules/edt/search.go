package edt

import (
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/run/follow"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/edt"
)

// The inputs are those of the worker; only the object of the record is added.

type replaceIn struct{ edt.ReplaceIn }

func (in replaceIn) Object() core.Object { return file(in.Path) }

type applyIn struct{ edt.ApplyIn }

func (in applyIn) Object() core.Object { return file(in.Path) }

type pointIn struct{ edt.PointIn }

func (in pointIn) Object() core.Object { return file(in.Path) }

const long = 3 * time.Minute

func (m *module) registerSearch() {
	k := m.k
	view := func(name, feature string) core.Action {
		return core.Action{Name: name, Feature: feature, Permission: "files.read", Risk: core.View}
	}
	core.Stream(k, view("editor.search", "EDT-04"), func(c *core.Ctx, in edt.SearchIn, s *rpc.Stream) error {
		return m.pipe(c, "edit.search", in, s)
	})
	core.Handle(k, view("editor.replacements", "EDT-04"), func(c *core.Ctx, in edt.PointsIn) (edt.PointsOut, error) {
		return core.Call[edt.PointsOut](c, c.Worker(), "edit.points", in)
	})
	write := func(name, feature string) core.Action {
		return core.Action{Name: name, Feature: feature, Permission: "files.write", Risk: core.Change, Timeout: long}
	}
	core.Handle(k, write("editor.replace", "EDT-04"), func(c *core.Ctx, in replaceIn) (edt.Replaced, error) {
		out, err := core.Call[edt.Replaced](c, c.Worker(), "edit.replace", in.ReplaceIn)
		return m.replaced(c, in.Path, out, err)
	})
	core.Handle(k, write("editor.apply", "EDT-06"), func(c *core.Ctx, in applyIn) (edt.Replaced, error) {
		out, err := core.Call[edt.Replaced](c, c.Worker(), "edit.apply", in.ApplyIn)
		return m.replaced(c, in.Path, out, err)
	})
	core.Handle(k, write("editor.replace.undo", "EDT-04"), func(c *core.Ctx, in pointIn) (edt.Replaced, error) {
		out, err := core.Call[edt.Replaced](c, c.Worker(), "edit.point-back", in.PointIn)
		return m.replaced(c, in.Path, out, err)
	})
	core.Handle(k, view("editor.symbols", "EDT-05"), func(c *core.Ctx, in edt.SymbolsIn) (edt.SymbolsOut, error) {
		return core.Call[edt.SymbolsOut](c, c.Worker(), "edit.symbols", in)
	})
	core.Handle(k, view("editor.outline", "EDT-05"), func(c *core.Ctx, in edt.OutlineIn) (edt.SymbolsOut, error) {
		return core.Call[edt.SymbolsOut](c, c.Worker(), "edit.outline", in)
	})
	core.Handle(k, view("editor.define", "EDT-05"), func(c *core.Ctx, in edt.DefineIn) (edt.DefineOut, error) {
		return core.Call[edt.DefineOut](c, c.Worker(), "edit.define", in)
	})
}

// replaced records what has changed. The texts are not in the record, because
// a secret may be among them.
func (m *module) replaced(c *core.Ctx, root Name, out edt.Replaced, err error) (edt.Replaced, error) {
	if err != nil {
		return out, err
	}
	c.Note("path", root.Display())
	c.Note("files", len(out.Files))
	c.Note("left", len(out.Kept))
	if len(out.Files) > 0 {
		o := file(root)
		if x := m.around(c, root); x != nil {
			o = core.Object{Kind: "project", ID: x.ID, Name: x.Name, Project: x.ID}
		}
		follow.Tell(c, "project.replaced", o, core.Data{"path": root.Wire(), "files": len(out.Files)})
	}
	return out, nil
}
