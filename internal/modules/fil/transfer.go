package fil

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

type transferIn struct {
	Paths    []Name        `json:"paths"`
	To       Name          `json:"to"`
	Move     bool          `json:"move"`
	Conflict string        `json:"conflict,omitempty"`
	Inside   safefs.Policy `json:"inside,omitempty"`
	Verify   bool          `json:"verify,omitempty"`
}

func (i transferIn) Object() core.Object { return pathsIn{i.Paths}.Object() }

func (i transferIn) wire() filapi.TransferIn {
	return filapi.TransferIn{Paths: i.Paths, To: i.To, Move: i.Move, Conflict: i.Conflict, Inside: i.Inside, Verify: i.Verify}
}

type transferred struct {
	filapi.TransferOut
	undone
}

type unfinished struct {
	ID    string `json:"id"`
	At    string `json:"at"`
	Paths []Name `json:"paths"`
	To    Name   `json:"to"`
	Move  bool   `json:"move"`
}

// transfer registers FIL-07.
func (m *module) transfer() {
	k := m.k
	core.Handle(k, core.Action{Name: "files.transfer.plan", Feature: "FIL-07", Risk: core.View}, func(c *core.Ctx, in transferIn) (json.RawMessage, error) {
		return core.Call[json.RawMessage](c, c.Worker(), "fil.transfer-plan", in.wire())
	})
	core.Handle(k, core.Action{Name: "files.transfer", Feature: "FIL-07"}, func(c *core.Ctx, in transferIn) (core.JobInfo, error) {
		w := in.wire()
		// Questions come before the job begins, not out of it.
		p, err := core.Call[filapi.Plan](c, c.Worker(), "fil.transfer-plan", w)
		if err != nil {
			return core.JobInfo{}, err
		}
		if len(p.Conflicts) > 0 && (w.Conflict == "" || w.Conflict == filapi.Ask) {
			return core.JobInfo{}, fault.New(409, "FIL-NAMES-TAKEN", "Some of these names are already in use here.", "Choose what to do with them.").
				With("count", len(p.Conflicts)).With("conflicts", p.Conflicts[:min(200, len(p.Conflicts))])
		}
		if p.Bytes > p.Free {
			return core.JobInfo{}, filapi.TooSmall(p.Bytes, p.Free)
		}
		w.Part = newPart()
		return m.start(c, w)
	})
	core.Handle(k, core.Action{Name: "files.transfer.unfinished", Feature: "FIL-07", Permission: "files.read", Risk: core.View}, func(c *core.Ctx, _ struct{}) ([]unfinished, error) {
		rows, err := k.DB().QueryContext(c, `SELECT id, at, input FROM fil_transfers WHERE person=? AND state='unfinished' ORDER BY at DESC`, c.Person.ID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := []unfinished{}
		for rows.Next() {
			var u unfinished
			var raw string
			var in filapi.TransferIn
			if err := rows.Scan(&u.ID, &u.At, &raw); err != nil {
				return nil, err
			}
			if err := json.Unmarshal([]byte(raw), &in); err != nil {
				return nil, err
			}
			if !m.may(c, "files.read", append(slices.Clone(in.Paths), in.To)...) {
				continue
			}
			u.Paths, u.To, u.Move = some(in.Paths), in.To, in.Move
			out = append(out, u)
		}
		return out, rows.Err()
	})
	core.Handle(k, core.Action{Name: "files.transfer.continue", Feature: "FIL-07"}, func(c *core.Ctx, in undoIn) (core.JobInfo, error) {
		if err := m.mayContinue(c, in.ID); err != nil {
			return core.JobInfo{}, err
		}
		w, err := m.take(c, in.ID, c.Person.ID, "running")
		if err != nil {
			return core.JobInfo{}, err
		}
		w.Resume = true
		return m.start(c, w)
	})
	core.Handle(k, core.Action{Name: "files.transfer.discard", Feature: "FIL-07", Timeout: long}, func(c *core.Ctx, in undoIn) (json.RawMessage, error) {
		return m.discard(c, in.ID)
	})
	k.OnStart(func(ctx context.Context) error {
		_, err := k.Records.Exec(ctx, `UPDATE fil_transfers SET state='unfinished' WHERE state='running'`)
		return err
	})
}

// newPart fits the form that the worker accepts for names of attempts.
func newPart() string { return core.NewID() }

// take changes the state of an attempt, so that only one can work on it.
func (m *module) take(ctx context.Context, id, person, state string) (in filapi.TransferIn, err error) {
	var raw string
	err = m.k.Tx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRow(`SELECT input FROM fil_transfers WHERE id=? AND person=? AND state='unfinished'`, id, person).Scan(&raw); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE fil_transfers SET state=? WHERE id=?`, state, id)
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return in, fault.New(404, "FIL-NO-TRANSFER", "This copy is already finished or removed.", "Start it again if you need it.")
	}
	if err == nil {
		err = json.Unmarshal([]byte(raw), &in)
	}
	return in, err
}

// mayContinue asks for the rights of an unfinished copy as they are now.
func (m *module) mayContinue(c *core.Ctx, id string) error {
	if c.MayAll("files.write") {
		return nil
	}
	var raw string
	var in filapi.TransferIn
	if err := m.k.DB().QueryRowContext(c, `SELECT input FROM fil_transfers WHERE id=? AND person=?`, id, c.Person.ID).Scan(&raw); err != nil {
		return fault.NotFound()
	}
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return err
	}
	if !m.may(c, "files.write", append(slices.Clone(in.Paths), in.To)...) {
		return fault.NotFound()
	}
	return nil
}

func (m *module) discard(c *core.Ctx, id string) (json.RawMessage, error) {
	if err := m.mayContinue(c, id); err != nil {
		return nil, err
	}
	in, err := m.take(c, id, c.Person.ID, "running")
	if err != nil {
		return nil, err
	}
	out, err := core.Call[json.RawMessage](c, c.Worker(), "fil.transfer-drop", in)
	if err != nil {
		m.note(c, in, "unfinished")
		return nil, err
	}
	m.note(c, in, "")
	return out, nil
}

// note stores or removes the record of an attempt.
func (m *module) note(c *core.Ctx, in filapi.TransferIn, state string) {
	b, _ := json.Marshal(in)
	var err error
	if state == "" {
		_, err = m.k.Records.Exec(context.WithoutCancel(c), `DELETE FROM fil_transfers WHERE id=?`, in.Part)
	} else {
		_, err = m.k.Records.Exec(context.WithoutCancel(c), `INSERT INTO fil_transfers VALUES (?,?,?,?,?) ON CONFLICT DO UPDATE SET state=excluded.state, input=excluded.input, at=excluded.at`,
			in.Part, c.Person.ID, core.FormatTime(m.now()), state, string(b))
	}
	if err != nil {
		m.k.Log.Error("state of a copy could not be stored", "err", err)
	}
}

func (m *module) start(c *core.Ctx, in filapi.TransferIn) (core.JobInfo, error) {
	word := "Copy"
	if in.Move {
		word = "Move"
	}
	title := fmt.Sprintf("%s “%s” to “%s”", word, in.Paths[0].Base().Display(), in.To.Base().Display())
	if n := len(in.Paths); n > 1 {
		title = fmt.Sprintf("%s %d items to “%s”", word, n, in.To.Base().Display())
	}
	c.Note("source", some(in.Paths))
	c.Note("target", in.To)
	c.Note("count", len(in.Paths))
	c.Note("move", in.Move)
	m.note(c, in, "running")
	info, err := m.k.Jobs.Start(c, core.JobSpec{Kind: "files.transfer", Title: title, Object: core.Object{Kind: "folder", ID: in.To.Wire(), Name: in.To.Base().Display()}, CanStop: true,
		StopEffect: "Finished items stay in the target. The unfinished one is not visible there; you can continue or remove it."}, func(j *core.Job) (any, error) {
		var out *filapi.TransferOut
		err := work(j, "fil.transfer", in, func(msg filapi.Message) {
			if msg.Transfer != nil {
				out = msg.Transfer
			}
		})
		if out == nil {
			if err == nil {
				err = errors.New("the worker gave no result")
			}
			if j.K != nil && j.Err() != nil {
				err = context.Canceled
			}
			m.note(j.Ctx, in, "unfinished")
			_ = j.Record("failed", core.Data{"error": fault.From(err).Code})
			return nil, err
		}
		m.roots(j.Ctx, out.Roots)
		if len(out.Rest) > 0 {
			rest := in
			rest.Paths = out.Rest
			m.note(j.Ctx, rest, "unfinished")
		} else {
			m.note(j.Ctx, in, "")
		}
		_ = j.Record("done", core.Data{"count": out.Items, "files": out.Files, "size": out.Bytes, "left": out.LeftCount, "stopped": out.Stopped})
		kind := "copy"
		if in.Move {
			kind = "move"
		}
		res := &transferred{TransferOut: *out}
		if len(out.New) > 0 {
			res.undone = m.remember(j.Ctx, kind, out.New[0].Base().Display(), len(out.New), out.Undo)
			emit(j.Ctx, "file.moved", ref(out.New[0]), core.Data{"from": in.Paths[0], "sources": some(in.Paths), "to": in.To, "new": some(out.New), "count": out.Items, "copy": !in.Move})
		}
		res.TransferOut.Undo = nil
		if len(res.New) > eventNames {
			res.New = res.New[:eventNames]
		}
		if out.Stopped {
			return res, context.Canceled
		}
		if out.Error != nil {
			return res, stopped(j, out.Error)
		}
		return res, nil
	})
	if err != nil {
		m.note(c, in, "")
	}
	return info, err
}

// stopped is FIL-07-E2 with the real share and the cause.
func stopped(j *core.Job, cause *fault.Fault) error {
	i := j.Info()
	f := fault.Spec("FIL-07-E2").WithDetail(cause.Error()).With("cause", cause.Code)
	if i.Total > 0 {
		f.Message = fmt.Sprintf("Copying stopped after %d percent. %s", i.Done*100/i.Total, cause.Message)
	} else {
		f.Message = "Copying stopped. " + cause.Message
	}
	return f.WithWork("Finished items are in the target. The original is unchanged where the copy was not finished.")
}

func (m *module) abandonTransfers(ctx context.Context, before time.Time) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id, person FROM fil_transfers WHERE state='unfinished' AND at < ?`, core.FormatTime(before))
	if err != nil {
		return
	}
	var list [][2]string
	for rows.Next() {
		var x [2]string
		if rows.Scan(&x[0], &x[1]) == nil {
			list = append(list, x)
		}
	}
	rows.Close()
	for _, x := range list {
		if c, err := m.k.ForPerson(ctx, x[1], "files.transfer.discard", "FIL-07"); err == nil {
			if _, err := m.discard(c, x[0]); err != nil {
				m.k.Log.Warn("an unfinished copy was not removed", "err", err)
			}
		}
	}
}
