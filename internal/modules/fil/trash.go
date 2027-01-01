package fil

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
)

type pathsIn struct {
	Paths []Name `json:"paths"`
}

func (i pathsIn) Object() core.Object {
	if len(i.Paths) == 0 {
		return core.Object{Kind: "file"}
	}
	return ref(i.Paths[0])
}

// deleteIn names one item, or the folder that holds the chosen items. That
// name is typed before anything is lost.
type deleteIn struct {
	Paths []Name `json:"paths"`
}

func (i deleteIn) Object() core.Object {
	switch len(i.Paths) {
	case 0:
		return core.Object{Kind: "file", Name: "files"}
	case 1:
		return ref(i.Paths[0])
	}
	o := ref(i.Paths[0].Parent())
	o.Kind = "folder"
	return o
}

type emptyIn struct {
	Entries []filapi.TrashRef `json:"entries,omitempty"` // empty: everything
}

func (emptyIn) Object() core.Object { return core.Object{Kind: "trash", ID: "trash", Name: "trash"} }

type trashed struct {
	filapi.Trashed
	undone
}

type trashList struct {
	filapi.TrashList
	KeepDays int `json:"keepDays"`
	Percent  int `json:"percent"`
}

type restored struct {
	filapi.Restored
	undone
}

func pathsOf(l []filapi.TrashEntry) []Name {
	out := make([]Name, 0, len(l))
	for _, e := range l {
		out = append(out, e.Path)
	}
	return out
}

// trash registers FIL-08 and FIL-09.
func (m *module) trash() {
	k := m.k
	core.Handle(k, core.Action{Name: "files.trash", Feature: "FIL-08", Timeout: long}, func(c *core.Ctx, in pathsIn) (*trashed, error) {
		c.Note("paths", some(in.Paths))
		out, err := core.Call[filapi.Trashed](c, c.Worker(), "fil.trash", filapi.TrashIn{Paths: in.Paths})
		if err != nil {
			return nil, err
		}
		c.Note("count", len(out.Entries))
		m.roots(c, out.Roots)
		var back []filapi.Step
		refs := []filapi.TrashRef{}
		for _, e := range out.Entries {
			back = append(back, filapi.Step{Do: "restore", Trash: e.ID, Root: e.Root})
			if len(refs) < eventNames {
				refs = append(refs, filapi.TrashRef{ID: e.ID, Root: e.Root})
			}
		}
		paths := pathsOf(out.Entries)
		emit(c, "file.trashed", ref(paths[0]), core.Data{"paths": some(paths), "count": len(paths), "entries": refs})
		return &trashed{out, m.remember(c, "trash", paths[0].Base().Display(), len(paths), back)}, nil
	})
	core.Handle(k, core.Action{Name: "files.trash.list", Feature: "FIL-08", Permission: "files.read", Risk: core.View}, func(c *core.Ctx, _ struct{}) (*trashList, error) {
		roots, err := m.rootsOf(c, c.Person.ID)
		if err != nil {
			return nil, err
		}
		out, err := core.Call[filapi.TrashList](c, c.Worker(), "fil.trash-list", filapi.TrashListIn{Roots: roots})
		if err != nil {
			return nil, err
		}
		if !c.MayAll("files.read") {
			out.Entries = slices.DeleteFunc(out.Entries, func(e filapi.TrashEntry) bool { return !m.may(c, "files.read", e.Path) })
		}
		return &trashList{out, k.Settings.Int("fil.trash-keeping-time"), k.Settings.Int("fil.trash-size")}, nil
	})
	core.Handle(k, core.Action{Name: "files.trash.restore", Feature: "FIL-08", Timeout: long}, func(c *core.Ctx, in filapi.RestoreIn) (*restored, error) {
		if err := m.mayEntries(c, "files.write", in.Entries); err != nil {
			return nil, err
		}
		out, err := core.Call[filapi.Restored](c, c.Worker(), "fil.restore", in)
		if err != nil {
			return nil, err
		}
		m.roots(c, out.Roots)
		c.Note("paths", some(out.Paths))
		c.Note("count", len(out.Paths))
		if len(out.Paths) > 0 {
			emit(c, "file.created", ref(out.Paths[0]), core.Data{"path": out.Paths[0], "paths": some(out.Paths), "kind": "restored"})
			back := out.Undo
			out.Undo = nil
			return &restored{out, m.remember(c, "restore", out.Paths[0].Base().Display(), len(out.Paths), back)}, nil
		}
		return &restored{Restored: out}, nil
	})
	core.Handle(k, core.Action{Name: "files.delete", Feature: "FIL-09"}, func(c *core.Ctx, in deleteIn) (core.JobInfo, error) {
		if len(in.Paths) == 0 {
			return core.JobInfo{}, fault.Invalid("paths", "Choose at least one item.")
		}
		c.Note("paths", some(in.Paths))
		if _, err := core.Call[struct{}](c, c.Worker(), "fil.delete-check", filapi.PathsIn{Paths: in.Paths}); err != nil {
			return core.JobInfo{}, err
		}
		title := fmt.Sprintf("Delete “%s” permanently", in.Paths[0].Base().Display())
		if n := len(in.Paths); n > 1 {
			title = fmt.Sprintf("Delete %d items permanently", n)
		}
		return m.erase(c, title, filapi.DeleteIn{Paths: in.Paths})
	})
	core.Handle(k, core.Action{Name: "files.trash.empty", Feature: "FIL-09"}, func(c *core.Ctx, in emptyIn) (core.JobInfo, error) {
		title := fmt.Sprintf("Delete %d items from the trash", len(in.Entries))
		if len(in.Entries) == 0 {
			title = "Empty the trash"
			roots, err := m.rootsOf(c, c.Person.ID)
			if err != nil {
				return core.JobInfo{}, err
			}
			l, err := core.Call[filapi.TrashList](c, c.Worker(), "fil.trash-list", filapi.TrashListIn{Roots: roots})
			if err != nil {
				return core.JobInfo{}, err
			}
			for _, e := range l.Entries {
				if !m.may(c, "files.delete", e.Path) {
					continue
				}
				in.Entries = append(in.Entries, filapi.TrashRef{ID: e.ID, Root: e.Root})
			}
			if len(in.Entries) == 0 {
				return core.JobInfo{}, fault.New(409, "FIL-TRASH-EMPTY", "The trash is already empty.", "Nothing has to be done.")
			}
		}
		if err := m.mayEntries(c, "files.delete", in.Entries); err != nil {
			return core.JobInfo{}, err
		}
		c.Note("count", len(in.Entries))
		return m.erase(c, title, filapi.DeleteIn{Trash: in.Entries})
	})
}

// work runs an operation of the worker with progress inside a job.
func work(j *core.Job, op string, in any, each func(filapi.Message)) error {
	return run(j, j.Worker(), op, in, nil, func(msg filapi.Message) *filapi.Progress {
		each(msg)
		return msg.Progress
	})
}

// run is work with messages of another shape and another part of NOVA. When
// the job is stopped, the other side is told and still reports what it has
// done. feed sends what the operation reads beside its input.
func run[M any](j *core.Job, part core.Part, op string, in any, feed func(*rpc.Call) error, each func(M) *filapi.Progress) error {
	ctx, cancel := context.WithCancel(context.WithoutCancel(j.Ctx))
	defer cancel()
	call, err := core.Open(j.With(ctx), part, op, in)
	if err != nil {
		return err
	}
	defer call.Close()
	over := make(chan struct{})
	defer close(over)
	if feed != nil {
		if err := feed(call); err != nil {
			return err
		}
	} else {
		go func() {
			select {
			case <-over:
			case <-j.Done():
				_ = call.Send(struct{}{})
			}
		}()
	}
	for {
		f, err := call.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		var msg M
		if f.Message == nil || json.Unmarshal(f.Message, &msg) != nil {
			continue
		}
		if p := each(msg); p != nil {
			show(j, p)
		}
	}
}

func show(j *core.Job, p *filapi.Progress) {
	if p.Now != "" && p.Step != "counting" {
		j.Step(p.Now.Base().Display())
	} else {
		j.Step(stepText[p.Step])
	}
	if p.TotalBytes > 0 {
		j.Progress(min(p.Bytes, p.TotalBytes), p.TotalBytes, "bytes")
	} else {
		j.Progress(p.Files, p.TotalFiles, "files")
	}
}

var stepText = map[string]string{"counting": "Counting", "copying": "Copying", "deleting": "Deleting", "checking": "Checking", "reading": "Reading the archive", "packing": "Compressing", "extracting": "Extracting"}

func (m *module) erase(c *core.Ctx, title string, in filapi.DeleteIn) (core.JobInfo, error) {
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "files.delete", Title: title, Object: c.Target, CanStop: true,
		StopEffect: "What is already deleted stays deleted. The rest is not touched."}, func(j *core.Job) (any, error) {
		var out *filapi.DeletedOut
		err := work(j, "fil.delete", in, func(msg filapi.Message) {
			if msg.Deleted != nil {
				out = msg.Deleted
			}
		})
		if out == nil {
			if err == nil {
				err = errors.New("the worker gave no result")
			}
			_ = j.Record("failed", core.Data{"error": fault.From(err).Code})
			return nil, err
		}
		_ = j.Record("done", core.Data{"count": out.Files, "size": out.Freed, "left": out.LeftCount, "stopped": out.Stopped, "paths": some(out.Gone)})
		for _, g := range some(out.Gone) {
			j.Logf("Deleted: %s", g.Display())
		}
		if out.Files > 0 || len(out.Gone) > 0 {
			paths := out.Gone
			if len(paths) == 0 {
				paths = in.Paths // partly
			}
			emit(j.Ctx, "file.deleted", j.Target, core.Data{"paths": some(paths), "count": out.Files, "freed": out.Freed})
		}
		if out.Stopped {
			return out, context.Canceled
		}
		return out, nil
	})
}

// sweepOnce cleans the trashes of all people, once in a night.
func (m *module) sweepOnce(ctx context.Context, day string) {
	fresh := false
	err := m.k.Tx(ctx, func(tx *sql.Tx) error {
		r, err := tx.Exec(`INSERT OR IGNORE INTO fil_sweeps VALUES (?)`, day)
		if err != nil {
			return err
		}
		n, err := r.RowsAffected()
		fresh = n > 0
		return errors.Join(err, func() error { _, err := tx.Exec(`DELETE FROM fil_sweeps WHERE day < ?`, day); return err }())
	})
	if err != nil || !fresh {
		return
	}
	rows, err := m.k.DB().QueryContext(ctx, `SELECT DISTINCT person FROM fil_trash_roots`)
	if err != nil {
		m.k.Log.Warn("trash was not cleaned", "err", err)
		return
	}
	var people []string
	for rows.Next() {
		var p string
		if rows.Scan(&p) == nil {
			people = append(people, p)
		}
	}
	rows.Close()
	for _, p := range people {
		m.sweep(ctx, p)
	}
}

func (m *module) sweep(ctx context.Context, person string) {
	c, err := m.k.ForPerson(ctx, person, "files.trash.sweep", "FIL-08")
	if err != nil {
		return // locked or removed: nothing is deleted
	}
	roots, err := m.rootsOf(ctx, person)
	if err != nil {
		return
	}
	out, err := core.Call[filapi.DeletedOut](c, c.Worker(), "fil.sweep", filapi.SweepIn{Roots: roots,
		Days: m.k.Settings.Int("fil.trash-keeping-time"), Percent: m.k.Settings.Int("fil.trash-size")})
	if err != nil {
		m.k.Log.Warn("trash was not cleaned", "person", person, "err", err)
		return
	}
	if len(out.Gone) == 0 {
		return
	}
	o := emptyIn{}.Object()
	_ = m.k.Audit.System(ctx, "files.trash.sweep", "FIL-08", o, core.Data{"person": c.Person.Name, "count": len(out.Gone), "freed": out.Freed})
	emit(c, "file.deleted", o, core.Data{"paths": some(out.Gone), "count": out.Files, "freed": out.Freed, "reason": "trash"})
}
