package trm

import (
	"context"
	"encoding/json"
	"io"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/trm"
	"github.com/nova-desktop/nova/internal/worker/trm/keep"
)

var errEOF = io.EOF

// resume continues to follow the shells that were open when Core ended.
func (m *module) resume(ctx context.Context) error {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT DISTINCT person FROM trm_shells WHERE ended_at IS NULL`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return err
		}
		m.watch(p)
	}
	if err := m.resumeTapes(ctx); err != nil {
		return err
	}
	m.k.Every(30*time.Second, m.checkRaised)
	m.k.Every(time.Hour, func(ctx context.Context) {
		_, _ = m.k.Records.Exec(ctx, `DELETE FROM trm_shells WHERE ended_at < ?`, core.FormatTime(time.Now().AddDate(0, 0, -30)))
		m.cleanTapes(ctx)
	})
	return rows.Err()
}

func (m *module) openShells(ctx context.Context, person string) (ids []string, err error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id FROM trm_shells WHERE person=? AND ended_at IS NULL`, person)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// watch follows the shells of a person until none is left, so that the end of
// a program is news also when nobody looks at it.
func (m *module) watch(person string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.watched[person] {
		return
	}
	m.watched[person] = true
	m.k.Go(func(ctx context.Context) {
		for wait := time.Second; ; wait = min(wait*2, time.Minute) {
			at := time.Now()
			gone := m.follow(ctx, person)
			if time.Since(at) > time.Minute {
				wait = time.Second
			}
			m.mu.Lock()
			ids, err := m.openShells(ctx, person)
			if ctx.Err() != nil || gone || err == nil && len(ids) == 0 {
				delete(m.watched, person)
				m.mu.Unlock()
				return
			}
			m.mu.Unlock()
			select {
			case <-ctx.Done():
			case <-time.After(wait):
			}
		}
	})
}

// follow returns true if the person no longer exists here.
func (m *module) follow(ctx context.Context, person string) (gone bool) {
	c, err := m.k.ForPerson(ctx, person, "terminal.watch", "TRM-03")
	if err != nil {
		f := fault.From(err)
		return f.Status == 403 || f.Status == 404
	}
	call, err := core.Open(c, c.Worker(), "term.watch", struct{}{})
	if err != nil {
		return false
	}
	defer call.Close()
	l, err := core.Call[trm.ListOut](c, c.Worker(), "term.list", struct{}{})
	if err != nil {
		return false
	}
	ids, _ := m.openShells(ctx, person)
	for _, id := range ids {
		if !slices.ContainsFunc(l.Shells, func(i keep.Info) bool { return i.ID == id }) {
			now := time.Now().UTC()
			m.ended(ctx, person, keep.Info{ID: id, State: keep.Ended, EndedAt: &now, Reason: keep.ByLoss})
		}
	}
	for {
		f, err := call.Recv()
		if err != nil {
			return false
		}
		var o trm.WatchOut
		if json.Unmarshal(f.Message, &o) != nil {
			continue
		}
		m.rang(c, o.Shell)
		m.told(ctx, person, o.Shell)
		if o.Shell.State != keep.Ended {
			continue
		}
		m.ended(ctx, person, o.Shell)
		if ids, err := m.openShells(ctx, person); err == nil && len(ids) == 0 {
			return false
		}
	}
}

// ended records the end of a shell once, whoever notices it first.
func (m *module) ended(ctx context.Context, person string, i keep.Info) {
	m.endedBy(ctx, person, i, "")
}

// endedBy also names who ended the shell, if it was somebody else.
func (m *module) endedBy(ctx context.Context, person string, i keep.Info, by string) {
	ctx = context.WithoutCancel(ctx)
	at := time.Now()
	if i.EndedAt != nil {
		at = *i.EndedAt
	}
	r, err := m.k.Records.Exec(ctx, `UPDATE trm_shells SET ended_at=?, reason=?, exit_code=? WHERE id=? AND person=? AND ended_at IS NULL`,
		core.FormatTime(at), i.Reason, i.ExitCode, i.ID, person)
	if err != nil {
		m.k.Log.Error("end of a shell was not recorded", "err", err)
		return
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return
	}
	d := core.Data{"reason": i.Reason, "program": i.Program, "person": person}
	if i.ExitCode != nil {
		d["exitCode"] = *i.ExitCode
	}
	if by != "" {
		d["by"] = by
	}
	m.raisedEnded(ctx, i, d)
	if i.Remote != "" {
		d["target"] = i.Remote
	}
	if err := m.k.Audit.System(ctx, "terminal.ended", "TRM-01", object(i), d); err != nil {
		m.k.Log.Error("end of a shell is not in the audit log", "err", err)
	}
	m.k.EmitTo(person, "terminal.closed", object(i), d)
}
