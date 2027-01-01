package fil

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/fil/protapi"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
)

type rightsIn struct{ filapi.RightsIn }

func (i rightsIn) Object() core.Object { return pathsIn{i.Paths}.Object() }

type rightsPlanIn struct{ filapi.RightsPlanIn }

func (i rightsPlanIn) Object() core.Object { return pathsIn{i.Paths}.Object() }

type rightsDone struct {
	filapi.RightsOut
	// Back is for files.rights.back, or files.rights.raised.back if Raised.
	Back   string `json:"back,omitempty"`
	Raised bool   `json:"raised,omitempty"`
}

type rightsEntry struct {
	ID     string `json:"id"`
	At     string `json:"at"`
	Paths  []Name `json:"paths"` // the first ones
	Count  int64  `json:"count"`
	Raised bool   `json:"raised,omitempty"`
}

// rights registers FIL-11. What belongs to the account of the person is
// changed by the worker, and the kernel decides. Everything else needs raised
// rights and goes through the helper.
func (m *module) rights() {
	k := m.k
	core.Handle(k, core.Action{Name: "files.owners", Feature: "FIL-11", Risk: core.View}, pass[struct{}, json.RawMessage]("fil.owners"))
	core.Handle(k, core.Action{Name: "files.rights.plan", Feature: "FIL-11", Risk: core.View}, func(c *core.Ctx, in rightsPlanIn) (json.RawMessage, error) {
		return core.Call[json.RawMessage](c, c.Worker(), "fil.rights-plan", in.RightsPlanIn)
	})
	core.Handle(k, core.Action{Name: "files.rights", Feature: "FIL-11"}, func(c *core.Ctx, in rightsIn) (core.JobInfo, error) {
		return m.setRights(c, in.RightsIn, false)
	})
	core.Handle(k, core.Action{Name: "files.rights.raised", Feature: "FIL-11", Permission: "files.elevated", Risk: core.Disrupt, Fresh: core.Yes}, func(c *core.Ctx, in rightsIn) (core.JobInfo, error) {
		return m.setRights(c, in.RightsIn, true)
	})
	core.Handle(k, core.Action{Name: "files.rights.history", Feature: "FIL-11", Risk: core.View}, m.rightsHistory)
	core.Handle(k, core.Action{Name: "files.rights.back", Feature: "FIL-11"}, func(c *core.Ctx, in undoIn) (core.JobInfo, error) {
		return m.rightsBack(c, in.ID, false)
	})
	core.Handle(k, core.Action{Name: "files.rights.raised.back", Feature: "FIL-11", Permission: "files.elevated", Fresh: core.Yes}, func(c *core.Ctx, in undoIn) (core.JobInfo, error) {
		return m.rightsBack(c, in.ID, true)
	})
}

func titleOf(verb string, paths []Name) string {
	if n := len(paths); n > 1 {
		return fmt.Sprintf("%s %d items", verb, n)
	}
	return fmt.Sprintf("%s “%s”", verb, paths[0].Base().Display())
}

func wish(in filapi.RightsIn) core.Data {
	d := core.Data{"inside": in.Inside}
	if in.Owner != "" {
		d["owner"] = in.Owner
	}
	if in.Group != "" {
		d["group"] = in.Group
	}
	if in.File != nil {
		d["files"] = in.File.Mode + "/" + in.File.Mask
	}
	if in.Folder != nil {
		d["folders"] = in.Folder.Mode + "/" + in.Folder.Mask
	}
	return d
}

func (m *module) setRights(c *core.Ctx, in filapi.RightsIn, raised bool) (core.JobInfo, error) {
	if len(in.Paths) == 0 {
		return core.JobInfo{}, fault.Invalid("paths", "Choose at least one item.")
	}
	c.Note("paths", some(in.Paths))
	c.Note("wanted", wish(in))
	c.Note("raised", raised)
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "files.rights", Title: titleOf("Change permissions of", in.Paths), Object: c.Target, CanStop: true,
		StopEffect: "What is already changed stays changed. You can take it back."}, func(j *core.Job) (any, error) {
		part, op := j.Worker(), "fil.rights"
		if raised {
			part, op = j.Helper(), protapi.OpRights
		}
		var old pack
		var out *filapi.RightsOut
		err := run(j, part, op, in, nil, func(msg filapi.RightsMessage) *filapi.Progress {
			old.add(msg.Old)
			if msg.Out != nil {
				out = msg.Out
			}
			return msg.Progress
		})
		// The former values are kept also if the work broke off.
		back := m.keepRights(j.Ctx, in.Paths, &old, raised)
		if err := ending(j, out != nil, err); err != nil {
			return nil, err
		}
		return m.rightsOver(j, in.Paths, out, back, raised)
	})
}

func (m *module) rightsOver(j *core.Job, paths []Name, out *filapi.RightsOut, back string, raised bool) (any, error) {
	_ = j.Record("done", core.Data{"count": out.Changed, "left": out.LeftCount, "before": out.Before, "after": out.After, "stopped": out.Stopped})
	if out.Changed > 0 {
		emit(j.Ctx, "file.permissions-changed", ref(paths[0]), core.Data{"path": paths[0], "paths": some(paths), "before": out.Before, "after": out.After, "count": out.Changed})
	}
	res := &rightsDone{RightsOut: *out, Back: back, Raised: raised}
	switch {
	case out.Stopped:
		return res, context.Canceled
	case out.Changed == 0 && out.Same == 0 && len(out.Left) > 0:
		// Nothing was possible: this is an error and not a result.
		return res, fault.New(409, out.Left[0].Code, out.Left[0].Reason, "").With("left", out.Left)
	}
	return res, nil
}

// pack keeps former values compactly.
type pack struct {
	buf bytes.Buffer
	z   *gzip.Writer
	n   int64
}

func (p *pack) add(l []filapi.OldRights) {
	if len(l) == 0 {
		return
	}
	if p.z == nil {
		p.z = gzip.NewWriter(&p.buf)
	}
	e := json.NewEncoder(p.z)
	for _, x := range l {
		_ = e.Encode(x) // into memory
		p.n++
	}
}

func (m *module) keepRights(c *core.Ctx, paths []Name, p *pack, raised bool) string {
	if p.n == 0 {
		return ""
	}
	id := core.NewID()
	tops, _ := json.Marshal(paths)
	err := p.z.Close()
	if err == nil {
		_, err = m.k.Records.Exec(context.WithoutCancel(c), `INSERT INTO fil_rights (id,person,at,paths,count,raised,items) VALUES (?,?,?,?,?,?,?)`,
			id, c.Person.ID, core.FormatTime(m.now()), string(tops), p.n, raised, p.buf.Bytes())
	}
	if err != nil {
		m.k.Log.Error("earlier permissions could not be stored", "err", err)
		return ""
	}
	return id
}

func (m *module) rightsHistory(c *core.Ctx, _ struct{}) ([]rightsEntry, error) {
	rows, err := m.k.DB().QueryContext(c, `SELECT id, at, paths, count, raised FROM fil_rights WHERE person=? AND done_at='' ORDER BY at DESC LIMIT 200`, c.Person.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []rightsEntry{}
	for rows.Next() {
		var e rightsEntry
		var tops string
		if err := rows.Scan(&e.ID, &e.At, &tops, &e.Count, &e.Raised); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(tops), &e.Paths); err != nil {
			return nil, err
		}
		if !m.may(c, "files.permissions", e.Paths...) {
			continue
		}
		e.Paths = some(e.Paths)
		out = append(out, e)
	}
	return out, rows.Err()
}

func (m *module) rightsBack(c *core.Ctx, id string, raised bool) (core.JobInfo, error) {
	var tops string
	var items []byte
	var paths []Name
	gone := fault.New(404, "FIL-UNDONE", "This was already taken back, or its time is over.", "Set the permissions again if you need to.")
	err := m.k.DB().QueryRowContext(c, `SELECT paths, items FROM fil_rights WHERE id=? AND person=? AND raised=? AND done_at=''`, id, c.Person.ID, raised).Scan(&tops, &items)
	if errors.Is(err, sql.ErrNoRows) {
		return core.JobInfo{}, gone
	}
	if err == nil {
		err = json.Unmarshal([]byte(tops), &paths)
	}
	if err != nil {
		return core.JobInfo{}, err
	}
	if !m.may(c, c.Action.Permission, paths...) {
		return core.JobInfo{}, fault.NotFound()
	}
	// Taken before the work begins, so that two clicks do it once.
	taken := false
	mark := func(ctx context.Context, now, before string) error {
		return m.k.Tx(ctx, func(tx *sql.Tx) error {
			r, err := tx.Exec(`UPDATE fil_rights SET done_at=? WHERE id=? AND (done_at='')=?`, now, id, before == "")
			if err == nil {
				n, _ := r.RowsAffected()
				taken = n == 1
			}
			return err
		})
	}
	if err := mark(c, core.FormatTime(m.now()), ""); err != nil {
		return core.JobInfo{}, err
	}
	if !taken {
		return core.JobInfo{}, gone
	}
	c.Note("paths", some(paths))
	c.Note("raised", raised)
	release := func() { _ = mark(context.WithoutCancel(c), "", "done") }
	info, err := m.k.Jobs.Start(c, core.JobSpec{Kind: "files.rights", Title: titleOf("Restore permissions of", paths), Object: ref(paths[0])}, func(j *core.Job) (any, error) {
		part, op := j.Worker(), "fil.rights-back"
		if raised {
			part, op = j.Helper(), protapi.OpBack
		}
		var out *filapi.RightsOut
		err := run(j, part, op, struct{}{}, func(call *rpc.Call) error { return sendOld(call, items) }, func(msg filapi.RightsMessage) *filapi.Progress {
			if msg.Out != nil {
				out = msg.Out
			}
			return msg.Progress
		})
		if err := ending(j, out != nil, err); err != nil {
			release()
			return nil, err
		}
		res, err := m.rightsOver(j, paths, out, "", raised)
		if err != nil {
			release()
		}
		return res, err
	})
	if err != nil {
		release()
	}
	return info, err
}

// sendOld sends the former values in groups and an empty one at the end.
func sendOld(call *rpc.Call, items []byte) error {
	z, err := gzip.NewReader(bytes.NewReader(items))
	if err != nil {
		return err
	}
	d := json.NewDecoder(z)
	l := make([]filapi.OldRights, 0, 500)
	for {
		var x filapi.OldRights
		err := d.Decode(&x)
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		if err == nil {
			l = append(l, x)
		}
		if len(l) == cap(l) || err != nil && len(l) > 0 {
			if err := call.Send(l); err != nil {
				return err
			}
			l = l[:0]
		}
		if err != nil {
			return call.Send([]filapi.OldRights{})
		}
	}
}
