package fil

import (
	"context"
	"encoding/json"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
)

// The kernel looks at the paths that a wish names. This file is for paths that
// a wish only refers to: in the trash, in an unfinished copy, in a way back
// (PRM-05). It matters to people whose rights do not cover the whole server.

// may tells whether a person holds a permission on everything below paths.
func (m *module) may(c *core.Ctx, permission string, paths ...Name) bool {
	if c.MayAll(permission) {
		return true
	}
	for _, p := range paths {
		if !c.MayWith(permission, core.Object{Kind: "tree", ID: p.Wire()}) {
			return false
		}
	}
	return true
}

func (m *module) trashOf(c *core.Ctx) (filapi.TrashList, error) {
	roots, err := m.rootsOf(c, c.Person.ID)
	if err != nil {
		return filapi.TrashList{}, err
	}
	return core.Call[filapi.TrashList](c, c.Worker(), "fil.trash-list", filapi.TrashListIn{Roots: roots})
}

// mayEntries tells whether things in the trash came from places that the
// person may change.
func (m *module) mayEntries(c *core.Ctx, permission string, l []filapi.TrashRef) error {
	if c.MayAll(permission) || len(l) == 0 {
		return nil
	}
	t, err := m.trashOf(c)
	if err != nil {
		return err
	}
	from := map[filapi.TrashRef]Name{}
	for _, e := range t.Entries {
		from[filapi.TrashRef{ID: e.ID, Root: e.Root}] = e.Path
	}
	for _, r := range l {
		if p, ok := from[r]; !ok || !m.may(c, permission, p) {
			return fault.NotFound()
		}
	}
	return nil
}

// maySteps is the same for a way back.
func (m *module) maySteps(c *core.Ctx, permission string, l []filapi.Step) error {
	if c.MayAll(permission) {
		return nil
	}
	var paths []Name
	var refs []filapi.TrashRef
	for _, s := range l {
		for _, p := range []Name{s.Item.Path, s.To} {
			if p != "" {
				paths = append(paths, p)
			}
		}
		if s.Rename != nil {
			for _, x := range s.Rename.Items {
				paths = append(paths, s.Rename.Folder.Join(x.From), s.Rename.Folder.Join(x.To))
			}
		}
		if s.Trash != "" {
			refs = append(refs, filapi.TrashRef{ID: s.Trash, Root: s.Root})
		}
	}
	if len(paths)+len(refs) == 0 || !m.may(c, permission, paths...) {
		return fault.NotFound()
	}
	return m.mayEntries(c, permission, refs)
}

// mayUndo decides about a stored way back.
func (m *module) mayUndo(c *core.Ctx, permission, steps string) error {
	if c.MayAll(permission) {
		return nil
	}
	var l []filapi.Step
	if err := json.Unmarshal([]byte(steps), &l); err != nil {
		return err
	}
	return m.maySteps(c, permission, l)
}

// places leaves out the starting points at which the person may not begin.
func (m *module) places(c *core.Ctx, _ struct{}) ([]filapi.Place, error) {
	l, err := core.Call[[]filapi.Place](c, c.Worker(), "fil.places", struct{}{})
	if err != nil || c.MayAll("files.read") {
		return l, err
	}
	out := []filapi.Place{}
	for _, p := range l {
		if c.May("files.read", ref(p.Path)) {
			out = append(out, p)
		}
	}
	if w, ok := core.Use[interface {
		All() []core.Object
		Folder(project string) string
	}](m.k, "prj.where"); ok {
		for _, p := range w.All() {
			if d := w.Folder(p.ID); d != "" && c.MayIn("files.read", p.ID) {
				out = append(out, filapi.Place{Path: Name(d), Kind: "project"})
			}
		}
	}
	return out, nil
}

// locateUpload: an upload belongs to where it goes.
func (m *module) locateUpload(ctx context.Context, p *core.Person, o core.Object) ([]core.Object, bool) {
	var folder, person string
	if m.k.DB().QueryRowContext(ctx, `SELECT folder, person FROM fil_uploads WHERE id=?`, o.ID).Scan(&folder, &person) != nil || p == nil || person != p.ID {
		return nil, false
	}
	return m.k.Places(ctx, p, core.Object{Kind: "file", ID: folder})
}
