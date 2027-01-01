package aud

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/dsk"
)

// Check is the last look at the chain.
type Check struct {
	At string `json:"at"`
	OK bool   `json:"ok"`
	core.Chain
}

type StateOut struct {
	Entries  int64         `json:"entries"`
	FirstAt  string        `json:"firstAt"`
	KeepDays int           `json:"keepDays"`
	Looks    string        `json:"looks"`
	Check    *Check        `json:"check"`
	Removed  *core.Removal `json:"removed"`
}

const checkJob = "audit.check"

func (m *module) registerCheck() {
	k := m.k
	core.Handle(k, core.Action{Name: "audit.state", Feature: "AUD-01"}, func(c *core.Ctx, _ struct{}) (StateOut, error) {
		out := StateOut{KeepDays: k.Settings.Int(keyKeep), Looks: k.Settings.String(core.SettingLooks)}
		// The numbers have no gaps, so nothing has to be counted.
		err := errors.Join(
			k.DB().QueryRowContext(c, `SELECT coalesce(max(seq)-min(seq)+1,0) FROM audit`).Scan(&out.Entries),
			k.DB().QueryRowContext(c, `SELECT coalesce((SELECT at FROM audit ORDER BY seq LIMIT 1),'')`).Scan(&out.FirstAt),
			m.fact(c, "check", &out.Check), m.fact(c, "removed", &out.Removed))
		return out, err
	})
	core.Handle(k, core.Action{Name: checkJob, Feature: "AUD-01"}, func(c *core.Ctx, _ struct{}) (core.JobInfo, error) {
		return k.Jobs.Start(c, core.JobSpec{Kind: checkJob, Title: "Check the audit log", Object: core.Object{Kind: "server", ID: "server"}, CanStop: true, StopEffect: "Nothing is changed.", Locks: []string{checkJob}},
			func(j *core.Job) (any, error) {
				st := StateOut{}
				_ = k.DB().QueryRowContext(j, `SELECT coalesce(max(seq)-min(seq)+1,0) FROM audit`).Scan(&st.Entries)
				return m.check(j, func(n int) { j.Progress(int64(n), max(st.Entries, int64(n)), "entries") })
			})
	})
}

// check walks through the chain, keeps the result and announces damage once.
func (m *module) check(ctx context.Context, step func(int)) (Check, error) {
	m.care.Lock()
	defer m.care.Unlock()
	r, err := m.k.Audit.Examine(ctx, step)
	if err != nil {
		return Check{}, err
	}
	c := Check{At: core.FormatTime(m.now()), OK: len(r.Breaks) == 0, Chain: r}
	if err := m.setFact(ctx, "check", c); err != nil {
		return c, err
	}
	if c.OK {
		return c, nil
	}
	first, last := r.Breaks[0], r.Breaks[len(r.Breaks)-1]
	mark, told := fmt.Sprintf("%s:%d:%d:%d", first.Kind, first.Seq, last.Seq, r.Missing), ""
	if err := m.fact(ctx, "told", &told); err != nil || told == mark {
		return c, err
	}
	until := last.At
	if until == "" {
		until = c.At
	}
	o := core.Object{Kind: "server", ID: "server"}
	m.k.Emit("audit.chain-broken", o, core.Data{"kind": first.Kind, "from": first.After, "to": until, "missing": r.Missing, "places": len(r.Breaks)})
	if err := m.k.Audit.System(ctx, "audit.chain-broken", "AUD-01", o, core.Data{"kind": first.Kind, "from": first.After, "to": until, "missing": r.Missing}); err != nil {
		m.k.Log.Error("audit entry could not be written", "err", err)
	}
	if d, ok := core.Use[*dsk.Desk](m.k, "desk"); ok {
		n := dsk.Note{Cause: "audit.chain:" + mark, Kind: dsk.KindNews, Module: "AUD", Severity: dsk.Critical, Need: read, Object: o,
			Title: "The audit log was changed from outside of NOVA.", Body: "Open the audit log to see which period is concerned. Somebody with root rights on this server can do that."}
		if err := d.TellAll(ctx, n); err != nil {
			m.k.Log.Warn("the broken chain was not told", "err", err)
		}
	}
	return c, m.setFact(ctx, "told", mark)
}

// daily checks the chain and then removes what is older than the kept time.
// Nothing is removed from a chain that does not hold.
func (m *module) daily(ctx context.Context) {
	var last Check
	if err := m.fact(ctx, "check", &last); err == nil && m.now().Sub(core.ParseTime(last.At)) < day {
		return
	}
	c, err := m.check(ctx, nil)
	if err != nil {
		if ctx.Err() == nil {
			m.k.Log.Error("the audit log could not be checked", "err", err)
		}
		return
	}
	if c.OK {
		if err := m.remove(ctx); err != nil && ctx.Err() == nil {
			m.k.Log.Error("old audit entries could not be removed", "err", err)
		}
		if err := m.shorten(ctx); err != nil && ctx.Err() == nil {
			m.k.Log.Error("network addresses in old audit entries could not be shortened", "err", err)
		}
	}
}

func (m *module) remove(ctx context.Context) error {
	m.care.Lock()
	defer m.care.Unlock()
	before := core.FormatTime(m.now().Add(-time.Duration(m.k.Settings.Int(keyKeep)) * day))
	r, err := m.k.Audit.Remove(ctx, before)
	if r.Count > 0 {
		err = errors.Join(err, m.setFact(ctx, "removed", r),
			m.k.Audit.System(ctx, "audit.kept-time", "AUD-01", core.Object{Kind: "server", ID: "server"}, core.Data{"count": r.Count, "to": r.To, "days": m.k.Settings.Int(keyKeep)}))
	}
	return err
}
