package fil

import (
	"fmt"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
)

type createIn struct{ filapi.CreateIn }

func (i createIn) Object() core.Object { return ref(i.Folder.Join(i.Name)) }

type created struct {
	filapi.Created
	undone
}

type renameIn struct {
	Folder  Name            `json:"folder"`
	Items   []filapi.Rename `json:"items"`
	Pattern string          `json:"pattern,omitempty"` // for the record: replace, text, counter, date
}

func (i renameIn) Object() core.Object {
	if len(i.Items) == 1 {
		return ref(i.Folder.Join(i.Items[0].From))
	}
	return ref(i.Folder)
}

type renamed struct {
	Count int `json:"count"`
	undone
}

func renamedData(in filapi.RenameIn) core.Data {
	items := []core.Data{}
	for i, it := range in.Items {
		if i == eventNames {
			break
		}
		items = append(items, core.Data{"from": in.Folder.Join(it.From), "to": in.Folder.Join(it.To)})
	}
	return core.Data{"items": items, "count": len(in.Items)}
}

// change registers FIL-03, FIL-06 and the way back.
func (m *module) change() {
	k := m.k
	core.Handle(k, core.Action{Name: "files.create", Feature: "FIL-03"}, func(c *core.Ctx, in createIn) (*created, error) {
		c.Note("path", in.Folder.Join(in.Name))
		c.Note("kind", in.Kind)
		out, err := core.Call[filapi.Created](c, c.Worker(), "fil.create", in.CreateIn)
		if err != nil {
			return nil, err
		}
		emit(c, "file.created", ref(out.Path), core.Data{"path": out.Path, "kind": out.Kind})
		return &created{out, m.remember(c, "create", out.Path.Base().Display(), 1, []filapi.Step{{Do: "trash", Item: out.First}})}, nil
	})
	core.Handle(k, core.Action{Name: "files.rename.plan", Feature: "FIL-06", Risk: core.View}, pass[filapi.PlanIn, []filapi.Planned]("fil.rename-plan"))
	core.Handle(k, core.Action{Name: "files.rename", Feature: "FIL-06", Timeout: long}, func(c *core.Ctx, in renameIn) (*renamed, error) {
		switch in.Pattern {
		case "", "replace", "text", "counter", "date":
		default:
			return nil, fault.Invalid("pattern", "Choose text, counter, date, or find and replace.")
		}
		c.Note("count", len(in.Items))
		if in.Pattern != "" {
			c.Note("pattern", in.Pattern)
		}
		w := filapi.RenameIn{Folder: in.Folder, Items: in.Items}
		out, err := core.Call[filapi.Renamed](c, c.Worker(), "fil.rename", w)
		if err != nil {
			return nil, err
		}
		back := filapi.RenameIn{Folder: in.Folder, Idents: out.Idents}
		for _, it := range in.Items {
			back.Items = append(back.Items, filapi.Rename{From: it.To, To: it.From})
		}
		title := in.Items[0].From.Display()
		if n := len(in.Items); n > 1 {
			title = fmt.Sprintf("%s (+%d)", title, n-1)
		}
		emit(c, "file.renamed", ref(in.Folder.Join(in.Items[0].To)), renamedData(w))
		return &renamed{out.Count, m.remember(c, "rename", title, out.Count, []filapi.Step{{Do: "rename", Rename: &back}})}, nil
	})
	core.Handle(k, core.Action{Name: "files.undo", Feature: "FIL-08", Timeout: long}, m.undo)
	core.Handle(k, core.Action{Name: "files.undo.list", Feature: "FIL-08", Permission: "files.read", Risk: core.View}, func(c *core.Ctx, _ struct{}) ([]undoEntry, error) {
		rows, err := k.DB().QueryContext(c, `SELECT id,kind,title,count,at,steps FROM fil_undo WHERE person=? AND done_at='' ORDER BY at DESC LIMIT 100`, c.Person.ID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := []undoEntry{}
		for rows.Next() {
			var e undoEntry
			var steps string
			if err := rows.Scan(&e.ID, &e.Kind, &e.Title, &e.Count, &e.At, &steps); err != nil {
				return nil, err
			}
			if m.mayUndo(c, "files.read", steps) != nil {
				continue
			}
			out = append(out, e)
		}
		return out, rows.Err()
	})
}
