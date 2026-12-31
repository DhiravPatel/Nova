package plans

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/alr"
)

const (
	alertMissing = "backup-missing"
	alertTest    = "restore-test-failed"
	alertUnusual = "backup-unusual"

	compared  = 10 // copies with which a run is compared
	massFiles = 50 // fewer known files say nothing about a mass change
	massPart  = 80 // percent of the known files
	attackWhy = "attack"
)

func (m *Module) alerts() (*alr.Module, bool) { return core.Use[*alr.Module](m.k, "alerts") }

// unusual compares a copy with the last ten of the same plan (BKP-12). The
// answer is a word and a number: small:90, large:300, changed:95, slow:5.
func (m *Module) unusual(ctx context.Context, p *Plan, c *Copy) string {
	if p == nil {
		return ""
	}
	if c.Known >= massFiles && c.Changed*100 >= c.Known*massPart {
		return "changed:" + strconv.Itoa(c.Changed*100/c.Known)
	}
	l, err := m.copies(ctx, `WHERE c.plan=? AND c.id<>? AND c.state IN ('complete','tested') ORDER BY c.at DESC LIMIT ?`, p.ID, c.ID, compared)
	if err != nil || len(l) < 3 {
		return ""
	}
	// Only parts that both have are compared, so that a change of the plan is no
	// surprise. A part that failed is reported by itself.
	now, was := []int64{}, []int64{}
	for _, o := range l {
		a, b := common(c, o)
		now, was = append(now, a), append(was, b)
	}
	i := len(l) / 2
	order := make([]int, len(l))
	for n := range order {
		order[n] = n
	}
	slices.SortFunc(order, func(a, b int) int { return int(min(1, max(-1, was[a]-was[b]))) })
	a, b := now[order[i]], was[order[i]]
	const floor = 1 << 20
	switch {
	case b > floor && a < b && (b-a)*100/b >= int64(p.Unusual):
		return "small:" + strconv.FormatInt((b-a)*100/b, 10)
	case a > 100*floor && b > 0 && (a-b)*100/b >= int64(max(p.Unusual, 100)):
		return "large:" + strconv.FormatInt(a*100/b, 10)
	}
	took := func(c *Copy) time.Duration { return core.ParseTime(c.Ended).Sub(core.ParseTime(c.At)) }
	d := []time.Duration{}
	for _, o := range l {
		d = append(d, took(o))
	}
	slices.Sort(d)
	if x, y := m.now().Sub(core.ParseTime(c.At)), max(d[len(d)/2], time.Minute); x > time.Hour && x > 5*y {
		return "slow:" + strconv.Itoa(int(x/y))
	}
	return ""
}

func common(a, b *Copy) (x, y int64) {
	for _, p := range a.Parts {
		for _, q := range b.Parts {
			if p.Kind == q.Kind && p.ID == q.ID && p.Error == nil && q.Error == nil {
				x, y = x+p.Bytes, y+q.Bytes
			}
		}
	}
	return x, y
}

// judge draws the conclusions from a run that has ended.
func (m *Module) judge(ctx context.Context, p *Plan, c *Copy) {
	defer m.watchAll(ctx)
	if p == nil {
		return
	}
	p, err := m.plan(ctx, p.ID) // it may have been changed meanwhile
	if err != nil {
		return
	}
	if strings.HasPrefix(c.Unusual, "changed:") {
		// Somebody may be encrypting the server. Before anybody has read the
		// message, the copies from before stay.
		if err := m.protectAll(ctx, p.ID, c.ID); err != nil {
			m.k.Log.Error("older copies could not be protected", "err", err)
		}
	}
	now := m.now()
	stopped := c.Error != nil && c.Error.Code == "BKP-STOPPED"
	switch {
	case c.good():
		err = m.exec(ctx, `UPDATE bkp_plans SET told_at='' WHERE id=?`, p.ID)
		if p.NextTest == "" && p.Test != "never" {
			p.NextTest = core.FormatTime(m.night(now))
			err = errors.Join(err, m.saveNextTest(ctx, p))
		}
	case !stopped:
		if again := now.Add(m.patience(ctx, p, c)); again.Before(core.ParseTime(p.NextAt)) {
			p.NextAt = core.FormatTime(again)
			err = m.saveNext(ctx, p)
		}
	}
	if err != nil {
		m.k.Log.Error("a plan was not recorded", "err", err)
	}
}

// night is the next hour outside of working hours.
func (m *Module) night(t time.Time) time.Time {
	t = t.Local()
	n := time.Date(t.Year(), t.Month(), t.Day(), 0, m.quiet()+90, 0, 0, t.Location())
	if !n.After(t) {
		n = n.AddDate(0, 0, 1)
	}
	return n
}

// patience grows with every failure in a row: 15 minutes up to four hours.
func (m *Module) patience(ctx context.Context, p *Plan, c *Copy) time.Duration {
	n := 0
	_ = m.k.DB().QueryRowContext(ctx, `SELECT count(*) FROM bkp_copies WHERE plan=?1 AND at<?2 AND state='damaged' AND at>coalesce((SELECT max(at) FROM bkp_copies WHERE plan=?1 AND state IN ('complete','tested')),'')`, p.ID, c.At).Scan(&n)
	return 15 * time.Minute << min(n, 4)
}

// soon makes the next run of a plan due now.
func (m *Module) soon(ctx context.Context, plan string) {
	p, err := m.plan(ctx, plan)
	if err == nil && !p.Paused {
		p.NextAt = core.FormatTime(m.now())
		err = m.saveNext(ctx, p)
	}
	if err != nil {
		m.k.Log.Warn("the next backup was not brought forward", "err", err)
	}
}

func (m *Module) protectAll(ctx context.Context, plan, but string) error {
	l, err := m.copies(ctx, `WHERE c.plan=? AND c.id<>? AND c.state IN ('complete','tested')`, plan, but)
	if err != nil {
		return err
	}
	for _, c := range l {
		if c.Protect == "" {
			c.Protect = attackWhy
			if err := m.saveCopy(ctx, c); err != nil {
				return err
			}
		}
	}
	return nil
}

// tick runs every minute: due copies, due tests, copies that wait here for
// their target, and the look for what is missing. A server that was off makes
// up for its runs, because what is due stays due.
func (m *Module) tick(ctx context.Context) {
	if !m.ticking.TryLock() {
		return
	}
	defer m.ticking.Unlock()
	l, err := m.plans(ctx, `ORDER BY next_at`)
	if err != nil {
		m.k.Log.Error("the plans cannot be read", "err", err)
		return
	}
	now := m.now()
	for _, p := range l {
		if p.Paused {
			continue
		}
		c := m.k.System(ctx, "backups.run", "BKP-03")
		due := core.ParseTime(p.NextAt)
		// After a change of the clock a plan must not wait for months.
		if far := p.next(now).Add(p.period()); due.After(far) {
			due = far
		}
		if !due.After(now) {
			// Written before the start: a quick run decides about the next one itself.
			was := p.NextAt
			p.NextAt = core.FormatTime(p.next(now))
			if err := m.saveNext(ctx, p); err != nil {
				m.k.Log.Error("a plan was not recorded", "err", err)
				break
			}
			if _, err := m.start(c, m.wishOf(ctx, p, "schedule")); err != nil {
				if x := fault.From(err).Code; x != "BUSY" && x != "BKP-05-E1" {
					m.k.Log.Error("a backup did not begin", "plan", p.ID, "err", err)
				}
				p.NextAt = was // it stays due
				if err := m.saveNext(ctx, p); err != nil {
					m.k.Log.Error("a plan was not recorded", "err", err)
				}
			}
			break // one at a time
		}
		if p.NextTest != "" && !core.ParseTime(p.NextTest).After(now) {
			c := m.k.System(ctx, "backups.test", "BKP-11")
			was := p.NextTest
			p.NextTest = core.FormatTime(now.Add(6 * time.Hour)) // set again by the test
			err := m.saveNextTest(ctx, p)
			if err == nil {
				if _, err = m.startTest(c, p); err != nil {
					p.NextTest = was
					err = m.saveNextTest(ctx, p)
				}
			}
			if err != nil {
				m.k.Log.Error("a plan was not recorded", "err", err)
			}
			break
		}
	}
	m.sendOn(ctx, now)
	m.watchAll(ctx)
}

// sendOn starts a job for copies that no target has taken yet.
func (m *Module) sendOn(ctx context.Context, now time.Time) {
	var n int
	if err := m.k.DB().QueryRowContext(ctx, `SELECT count(*) FROM bkp_held WHERE target=? AND state='there'`, localID).Scan(&n); err != nil || n == 0 {
		return
	}
	m.mu.Lock()
	wait := now.Sub(m.sent) < 15*time.Minute
	if !wait {
		m.sent = now
	}
	m.mu.Unlock()
	if wait {
		return
	}
	c := m.k.System(ctx, "backups.run", "BKP-05")
	_, err := m.k.Jobs.Start(c, core.JobSpec{Kind: "backups.send", Title: "Send waiting copies to their targets", Object: core.Object{Kind: "backup-plan"}, CanStop: true, StopEffect: "The copies stay on this server and are sent later.", Locks: []string{lockName}, Heavy: true},
		func(j *core.Job) (any, error) { return nil, m.forward(j) })
	if err != nil {
		m.mu.Lock()
		m.sent = time.Time{} // busy; the next minute tries again
		m.mu.Unlock()
	}
}

// watchAll finds out what has to be reported, for the alerts, which ask often
// and must be answered from memory.
func (m *Module) watchAll(ctx context.Context) {
	l, err := m.plans(ctx, ``)
	var out []alr.Condition
	now := m.now()
	m.mu.Lock()
	active := m.active != nil
	m.mu.Unlock()
	for _, p := range l {
		if err != nil || p.Paused {
			continue
		}
		v, e := m.view(ctx, p, nil, nil)
		if e != nil {
			err = e
			break
		}
		last := p.CreatedAt
		if v.LastGood != nil {
			last = v.LastGood.At
		}
		over := now.Sub(core.ParseTime(last)) - time.Duration(p.Missing)*time.Hour
		// The server was off: the run is made up for first, and only if that
		// fails something is missing.
		coming := active || !core.ParseTime(p.NextAt).After(now.Add(time.Minute))
		tried := v.Last != nil && !v.Last.good() && v.Last.At > last
		if over > 0 && (tried || !coming) || over > p.period() {
			d := "No backup has succeeded yet."
			if v.LastGood != nil {
				d = "The last good one is from " + core.ParseTime(last).Local().Format("2006-01-02 15:04") + "."
			}
			cause := "BKP-MISSING"
			if tried {
				cause = "BKP-PART"
				if v.Last.Error != nil {
					d, cause = d+" "+v.Last.Error.Message, v.Last.Error.Code
				} else if i := slices.IndexFunc(v.Last.Parts, func(q Part) bool { return q.Error != nil }); i >= 0 {
					d += fmt.Sprintf(" “%s” could not be copied: %s", v.Last.Parts[i].Name, v.Last.Parts[i].Error.Message)
				}
			}
			out = append(out, alr.Condition{Rule: alertMissing, Object: p.object(), Value: over.Hours(), Detail: d, Since: core.ParseTime(last).Add(time.Duration(p.Missing) * time.Hour)})
			if p.toldAt == "" {
				p.toldAt = core.FormatTime(now)
				if err = m.exec(ctx, `UPDATE bkp_plans SET told_at=? WHERE id=?`, p.toldAt, p.ID); err != nil {
					break
				}
				good := ""
				if v.LastGood != nil {
					good = last
				}
				m.k.Emit("backup.missed", p.object(), core.Data{"plan": p.Name, "last": good, "cause": cause})
			}
		}
		if t := v.LastTest; t != nil && !t.OK && t.Error != nil {
			out = append(out, alr.Condition{Rule: alertTest, Object: p.object(), Detail: t.Error.Message, Since: core.ParseTime(t.Ended)})
		}
		if c := v.Last; c != nil && c.Unusual != "" && !c.Seen {
			out = append(out, alr.Condition{Rule: alertUnusual, Object: p.object(), Detail: sentence(c.Unusual), Since: core.ParseTime(c.Ended)})
		}
	}
	m.mu.Lock()
	m.conds, m.condErr = out, err
	m.mu.Unlock()
}

// sentence explains what is unusual.
func sentence(s string) string {
	k, n, _ := strings.Cut(s, ":")
	switch k {
	case "small":
		return "This copy is " + n + " percent smaller than usual."
	case "large":
		return "This copy is much larger than usual: " + n + " percent of the usual size."
	case "changed":
		return n + " percent of all files have changed since the copy before. If you did not do this, somebody may be encrypting your files. Older copies are protected."
	case "slow":
		return "This backup took " + n + " times as long as usual."
	}
	return ""
}

func (m *Module) conditions(context.Context) ([]alr.Condition, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.conds, m.condErr
}
