package fil

import (
	"context"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
)

// where is what the projects tell about folders.
type where interface {
	All() []core.Object
	Folder(project string) string
	Of(path string) (core.Object, bool)
}

func (m *module) where() (where, bool) { return core.Use[where](m.k, "prj.where") }

// search registers FIL-10 and the names of files in the global search.
func (m *module) search() {
	k := m.k
	core.Stream(k, core.Action{Name: "files.search", Feature: "FIL-10"}, func(c *core.Ctx, in filapi.SearchIn, s *rpc.Stream) error {
		// Another disk below a folder can show places that are not below it.
		in.Mounts = c.MayAll("files.read")
		call, err := core.Open(c, c.Worker(), "fil.search", in)
		if err != nil {
			return err
		}
		return core.Pipe(call, s)
	})
	k.OnStart(func(context.Context) error {
		if s, ok := core.Use[*dsk.Search](k, "search"); ok {
			s.Add(dsk.Finder{Name: "FIL", Kinds: []string{"file", "folder"}, Permission: "files.read", Find: m.find})
		}
		return nil
	})
}

// find asks the index of names that the worker keeps for the home folder and
// for projects.
func (m *module) find(c *core.Ctx, q dsk.Query) ([]dsk.Found, error) {
	in := filapi.FindIn{Text: q.Text, Roots: []Name{}, Limit: max(1, min(q.Limit, 100))}
	of := func(string) (core.Object, bool) { return core.Object{}, false }
	if w, ok := m.where(); ok {
		of = w.Of
		for _, p := range w.All() {
			if d := w.Folder(p.ID); d != "" && (q.Project == "" || q.Project == p.ID) && c.MayIn("files.read", p.ID) {
				in.Roots = append(in.Roots, Name(d))
			}
		}
	}
	out, err := core.Call[filapi.FindOut](c, c.Worker(), "fil.find", in)
	if err != nil {
		return nil, err
	}
	l := []dsk.Found{}
	for _, f := range out.Found {
		if !c.May("files.read", ref(f.Path)) {
			continue
		}
		p, in := of(string(f.Path))
		if q.Project != "" && (!in || p.ID != q.Project) {
			continue
		}
		x := dsk.Found{Kind: "file", ID: f.Path.Wire(), Name: f.Path.Base().Display(), Place: f.Path.Parent().Display(), Project: p.ID}
		if f.Folder {
			x.Kind = "folder"
		}
		l = append(l, x)
	}
	return l, nil
}
