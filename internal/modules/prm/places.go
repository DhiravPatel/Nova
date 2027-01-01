package prm

import (
	"context"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// where is a part of the projects module.
type where interface {
	Of(path string) (core.Object, bool)
	Below(path string) map[string]core.Object
}

// locate teaches the kernel two kinds: "file" is one path, "tree" is a folder
// with the projects inside of it.
func (m *Module) locate() {
	m.k.Locate("file", func(ctx context.Context, p *core.Person, o core.Object) ([]core.Object, bool) {
		at, _, ok := m.file(ctx, p, o.ID)
		return []core.Object{at}, ok
	})
	m.k.Locate("tree", func(ctx context.Context, p *core.Person, o core.Object) ([]core.Object, bool) {
		at, path, ok := m.file(ctx, p, o.ID)
		if !ok {
			return nil, false
		}
		out := []core.Object{at}
		if w, ok := core.Use[where](m.k, "prj.where"); ok {
			for dir, x := range w.Below(path) {
				out = append(out, core.Object{Kind: "file", ID: dir, Name: x.Name, Project: x.ID})
			}
		}
		return out, true
	})
}

// file finds the project of a path. The worker of the person follows the links
// first, so a link cannot make a file look as if it were somewhere else. If
// the worker does not answer, the file is unknown and nothing is allowed.
func (m *Module) file(ctx context.Context, p *core.Person, wire string) (core.Object, string, bool) {
	path, err := safefs.FromWire(wire)
	if err != nil || path.CheckPath() != nil || p == nil || p.Account == "" {
		return core.Object{}, "", false
	}
	s := m.k.System(ctx, "prm.place", "PRM-05")
	s.Person = p
	real, err := core.Call[filapi.Real](s, s.Worker(), "fil.real", filapi.PathIn{Path: path})
	if err != nil {
		return core.Object{}, "", false
	}
	at := core.Object{Kind: "file", ID: string(real.Path), Name: path.Base().Display()}
	if w, ok := core.Use[where](m.k, "prj.where"); ok {
		if x, ok := w.Of(at.ID); ok {
			at.Project = x.ID
			return at, at.ID, true
		}
	}
	if real.Home != "" && real.Home != "/" && real.Path.Within(real.Home) {
		// A folder scope inside of the home folder is still a folder scope,
		// but the own home needs none.
		at.Kind = core.OwnThing
	}
	return at, at.ID, true
}
