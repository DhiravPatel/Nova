package fil

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
)

type archiveIn struct{ filapi.LookIn }

func (i archiveIn) Object() core.Object { return ref(i.Path) }

type extractIn struct{ filapi.ExtractIn }

func (i extractIn) Object() core.Object { return ref(i.Path) }

type compressIn struct{ filapi.CompressIn }

func (i compressIn) Object() core.Object { return pathsIn{i.Paths}.Object() }

type extracted struct {
	filapi.ExtractOut
	undone
}

type compressed struct {
	filapi.CompressOut
	undone
}

// archives registers FIL-12.
func (m *module) archives() {
	k := m.k
	core.Handle(k, core.Action{Name: "files.archive.look", Feature: "FIL-12", Permission: "files.read", Risk: core.View}, func(c *core.Ctx, in archiveIn) (json.RawMessage, error) {
		return core.Call[json.RawMessage](c, c.Worker(), "fil.archive-look", in.LookIn)
	})
	core.Handle(k, core.Action{Name: "files.extract", Feature: "FIL-12"}, m.extract)
	core.Handle(k, core.Action{Name: "files.compress", Feature: "FIL-12"}, m.compress)
}

// ending is the last word of a job whose worker has reported, or not.
func ending(j *core.Job, reported bool, err error) error {
	if reported {
		return nil
	}
	if j.Err() != nil {
		err = context.Canceled
	} else if err == nil {
		err = errors.New("no result")
	}
	_ = j.Record("failed", core.Data{"error": fault.From(err).Code})
	return err
}

func (m *module) extract(c *core.Ctx, in extractIn) (core.JobInfo, error) {
	c.Note("archive", in.Path)
	c.Note("target", in.To)
	if in.Limit > 0 {
		c.Note("limit", in.Limit)
	}
	w := in.ExtractIn
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "files.extract", Title: fmt.Sprintf("Extract “%s”", in.Path.Base().Display()), Object: c.Target, CanStop: true,
		StopEffect: "What was already extracted is removed again."}, func(j *core.Job) (any, error) {
		var out *filapi.ExtractOut
		err := run(j, j.Worker(), "fil.extract", w, nil, func(msg filapi.ArchiveMessage) *filapi.Progress {
			if msg.Extract != nil {
				out = msg.Extract
			}
			return msg.Progress
		})
		if err := ending(j, out != nil, err); err != nil {
			return nil, err
		}
		_ = j.Record("done", core.Data{"archive": in.Path, "target": out.Target, "count": out.Files, "size": out.Bytes, "skipped": out.OutsideCount, "left": out.LeftCount, "stopped": out.Stopped})
		res := &extracted{ExtractOut: *out}
		if len(out.New) > 0 {
			res.undone = m.remember(j.Ctx, "extract", in.Path.Base().Display(), len(out.New), out.Undo)
			emit(j.Ctx, "archive.extracted", ref(in.Path), core.Data{"archive": in.Path, "target": out.Target, "new": some(out.New), "count": out.Files})
			emit(j.Ctx, "file.created", ref(out.Target), core.Data{"path": out.Target, "kind": "folder"})
		}
		res.ExtractOut.Undo, res.New = nil, some(out.New)
		if out.Stopped {
			return res, context.Canceled
		}
		return res, nil
	})
}

func (m *module) compress(c *core.Ctx, in compressIn) (core.JobInfo, error) {
	if len(in.Paths) == 0 {
		return core.JobInfo{}, fault.Invalid("paths", "Choose at least one item.")
	}
	c.Note("source", some(in.Paths))
	c.Note("target", in.To)
	c.Note("count", len(in.Paths))
	title := fmt.Sprintf("Compress “%s”", in.Paths[0].Base().Display())
	if n := len(in.Paths); n > 1 {
		title = fmt.Sprintf("Compress %d items", n)
	}
	w := in.CompressIn
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "files.compress", Title: title, Object: c.Target, CanStop: true,
		StopEffect: "The unfinished archive is removed. The files stay as they are."}, func(j *core.Job) (any, error) {
		var out *filapi.CompressOut
		err := run(j, j.Worker(), "fil.compress", w, nil, func(msg filapi.ArchiveMessage) *filapi.Progress {
			if msg.Compress != nil {
				out = msg.Compress
			}
			return msg.Progress
		})
		if err := ending(j, out != nil, err); err != nil {
			return nil, err
		}
		_ = j.Record("done", core.Data{"archive": out.Path, "count": out.Files, "size": out.Size, "left": out.Left})
		res := &compressed{CompressOut: *out}
		res.undone = m.remember(j.Ctx, "compress", out.Path.Base().Display(), 1, out.Undo)
		emit(j.Ctx, "file.created", ref(out.Path), core.Data{"path": out.Path, "kind": "file"})
		res.CompressOut.Undo = nil
		return res, nil
	})
}
