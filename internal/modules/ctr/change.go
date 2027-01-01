package ctr

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

// Changing what the engine cannot change means a new container (CTR-10). The
// old one waits under another name for the way back. Its row in ctr_kept is
// written before anybody waits for the new one, so that a restart of NOVA in
// the middle ends with one working container and not with two halves.

// What happens if the new one does not become healthy.
const (
	goBack    = "back"
	goNowhere = "leave"
)

type planOut struct {
	api.PlanOut
	// Stack is the Compose file that describes the container. Changes belong
	// there (CTR-20).
	Stack *stackOf `json:"stack,omitempty"`
	Tool  string   `json:"tool,omitempty"`
	// Pending is a check that waits for the next change (CTR-25).
	Pending *api.PlanCheck `json:"pending,omitempty"`
	KeepFor int            `json:"keepFor"` // hours
}

type stackOf struct {
	Project string `json:"project"`
	Service string `json:"service"`
	Folder  string `json:"folder"`
}

func stackOfRow(r *Row) *stackOf {
	if r.Service == "" {
		return nil
	}
	return &stackOf{r.Project, r.Service, r.Folder}
}

func (m *Module) planOf(c *core.Ctx, in api.Ref) (out planOut, err error) {
	r, err := m.rowFor(c, in)
	if err != nil {
		return out, err
	}
	out.PlanOut, err = core.Call[api.PlanOut](c, c.Broker(), api.OpPlan, api.PlanIn{Ref: in, Rules: m.facts(c)})
	if err != nil {
		return out, err
	}
	out.Project = m.place(&r).Project
	out.Stack, out.Tool, out.KeepFor = stackOfRow(&r), r.Tool, m.k.Settings.Int(setKeep)
	m.mu.Lock()
	defer m.mu.Unlock()
	if x, ok := m.health[ruleKey(r.Engine, r.Name)]; ok {
		out.Pending = x.Pending
	}
	return out, nil
}

// ChangeIn is the form of a container that exists.
type ChangeIn struct {
	api.Ref
	Plan   api.Plan `json:"plan"`
	Env    string   `json:"env,omitempty"`
	Reason string   `json:"reason,omitempty"`
	// IfFails: back (the default) or leave.
	IfFails string `json:"ifFails,omitempty"`
	// Lose: files that exist only inside may be lost.
	Lose bool `json:"lose,omitempty"`
}

func (i ChangeIn) Object() core.Object {
	return core.Object{Kind: "container", ID: i.ID, Name: i.Name}
}

// ours refuses containers whose settings are decided elsewhere.
func (m *Module) ours(r *Row) error {
	switch {
	case r.Tool != "":
		return fault.New(409, "CTR-OTHER-TOOL", "The container "+r.Name+" is managed by "+r.Tool+".", "Change it there, so that two programs do not work against each other.").With("tool", r.Tool)
	case r.Release != nil:
		return fault.From(api.OfRelease(r.Release)).With("name", r.Name).With("application", r.Application)
	case r.Kept:
		return fault.New(409, "CTR-KEPT", "This container only waits for the way back.", "Change the one that took its place.")
	}
	return nil
}

func (m *Module) change(c *core.Ctx, in ChangeIn) (job core.JobInfo, err error) {
	r, err := m.rowFor(c, in.Ref)
	if err != nil {
		return job, err
	}
	return m.changeRow(c, r, in)
}

func (m *Module) changeRow(c *core.Ctx, r Row, in ChangeIn) (job core.JobInfo, err error) {
	if err := m.ours(&r); err != nil {
		return job, err
	}
	if s := stackOfRow(&r); s != nil {
		return job, fault.New(409, "CTR-IN-STACK", "This container belongs to the stack "+s.Project+".", "Change its Compose file instead. Otherwise the next start of the stack undoes this change.").With("stack", s)
	}
	if in.IfFails == "" {
		in.IfFails = goBack
	}
	if in.IfFails != goBack && in.IfFails != goNowhere {
		return job, fault.Invalid("ifFails", "Choose putting the old one back, or leaving the new one.")
	}
	if in.Reason != "" {
		if in.Reason, err = reasonOf(in.Reason); err != nil {
			return job, err
		}
		c.Note("reason", in.Reason)
	}
	project := m.place(&r).Project
	p := in.Plan
	hidden, err := m.fill(c, &p, project, in.Env)
	if err != nil {
		return job, err
	}
	// Full control of the server is Critical. Changing settings is not, so it
	// cannot give it: the guard asks, and nobody can answer here. What an
	// administrator has allowed for this container stays allowed.
	w := m.who(c, in.Reason, false)
	w.Except = m.excepted(r.ID)
	wish := api.ReplaceIn{Ref: r.ref(), Plan: p, Project: project, Rules: m.facts(c), Who: w, Hidden: hidden, Watched: true, Dry: true}
	dry, err := core.Call[api.ReplaceOut](c, c.Broker(), api.OpReplace, wish)
	absent := err != nil && fault.From(err).Code == "CTR-IMAGE-ABSENT"
	if err != nil && !absent {
		return job, err
	}
	if !absent {
		if len(dry.Diffs) == 0 {
			return job, fault.New(409, "CTR-NOTHING-NEW", "Nothing is different.", "Change a setting first.")
		}
		c.Note("differences", dry.Diffs)
		if err := m.verdict(c, dry.MakeOut, r.Name); err != nil {
			if f := fault.From(err); f.Code == "CTR-GUARD-ASKS" && dry.Critical {
				return job, fault.New(403, "CTR-GUARD-CRITICAL", "These settings give the container full control of the server.", "Create a new container with them: that asks for your identity first.").With("findings", f.Data["findings"])
			}
			return job, err
		}
	}
	if !in.Lose {
		if err := m.wouldLose(c, &r, p); err != nil {
			return job, err
		}
	}
	wish.Dry = false
	by := c.Person.Name
	return m.job(c, core.JobSpec{Kind: "containers.change", Title: "Change " + r.Name, Object: m.object(&r), Locks: []string{"container:" + r.ID, "container-name:" + r.Name}}, func(j *core.Job, note core.Data) (any, error) {
		if _, err := m.fetchFor(j, &r, p.Image); err != nil {
			return nil, err
		}
		j.Step("Exchanging the containers")
		m.planned(r.ID, by)
		out, err := core.Call[api.ReplaceOut](j.Ctx, j.Ctx.Broker(), api.OpReplace, wish)
		if err != nil {
			return nil, err
		}
		note["old"], note["new"], note["differences"] = r.ID, out.ID, out.Diffs
		reason := in.Reason
		if reason == "" && len(w.Except) > 0 && out.Mark == w.Except[0] { // what was allowed goes on for the same rights
			m.mu.Lock()
			reason = m.rules.exceptions[r.ID].Reason
			m.mu.Unlock()
		}
		if err := m.made(j.Ctx, out.Ref, project, reason, out.MakeOut); err != nil {
			return nil, err
		}
		if err := m.guardRestarts(j.Ctx, out.Ref, p); err != nil {
			return nil, err
		}
		m.applied(j.Ctx, r.Engine, r.Name)
		t := trial{id: core.NewID(), engine: r.Engine, name: r.Name, now: out.ID, old: out.Old, policy: out.Policy, mark: out.OldMark, runs: out.Running, diffs: out.Diffs, person: by}
		if in.IfFails == goNowhere {
			t.state = "kept"
		}
		if err := m.putTrial(j.Ctx, &t); err != nil {
			return nil, err
		}
		j.Step("Waiting until it works")
		return m.finish(j.Ctx, t)
	})
}

// fetchFor brings an image that the plan names, if it is another one.
func (m *Module) fetchFor(j *core.Job, r *Row, image string) (api.ImageFacts, error) {
	if image == r.Image {
		return api.ImageFacts{}, nil
	}
	return m.fetch(j, r.Engine, image)
}

// wouldLose looks for files that exist only inside (CTR-10-E2).
func (m *Module) wouldLose(c *core.Ctx, r *Row, p api.Plan) error {
	h, err := core.Call[api.HoldsOut](c, c.Broker(), api.OpHolds, r.ref())
	if err != nil {
		return err
	}
	some := []string{}
	for _, f := range h.Some { // those in a new volume that takes them over are safe
		safe := false
		for _, x := range p.Mounts {
			safe = safe || x.Fill && (f == x.Target || strings.HasPrefix(f, x.Target+"/"))
		}
		if safe {
			h.Files--
		} else {
			some = append(some, f)
		}
	}
	if h.Files <= 0 || len(some) == 0 {
		return nil
	}
	f := fault.Spec("CTR-10-E2").With("files", some).With("total", h.Files)
	f.Message = count(h.Files, "file") + " changed inside would be lost."
	return f
}

// ---- The trial of the new one --------------------------------------------------------

type trial struct {
	id, state, engine, name, now string
	old                          api.Ref
	policy                       api.Restart
	mark                         string
	runs                         bool
	diffs                        []api.Diff
	until, at, person            string
}

func (m *Module) putTrial(c context.Context, t *trial) error {
	if t.state == "" {
		t.state = "trying"
	}
	t.at = core.Now()
	t.until = core.FormatTime(time.Now().Add(time.Duration(m.k.Settings.Int(setKeep)) * time.Hour))
	policy, _ := json.Marshal(t.policy)
	diffs, _ := json.Marshal(t.diffs)
	return m.k.Tx(c, func(tx *sql.Tx) error {
		// An older way back would lead past this one.
		_, err := tx.Exec(`INSERT INTO ctr_kept VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, t.id, t.state, t.engine, t.name, t.now, t.old.ID, t.old.Name, string(policy), t.mark, t.runs, string(diffs), t.until, t.at, t.person)
		return err
	})
}

func (m *Module) trials(ctx context.Context, where string, args ...any) ([]trial, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id,state,engine,name,now_id,old_id,old_name,policy,mark,runs,diffs,until,at,person FROM ctr_kept `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []trial{}
	for rows.Next() {
		var t trial
		var policy, diffs string
		if err := rows.Scan(&t.id, &t.state, &t.engine, &t.name, &t.now, &t.old.ID, &t.old.Name, &policy, &t.mark, &t.runs, &diffs, &t.until, &t.at, &t.person); err != nil {
			return nil, err
		}
		if err := errors.Join(json.Unmarshal([]byte(policy), &t.policy), json.Unmarshal([]byte(diffs), &t.diffs)); err != nil {
			return nil, err
		}
		t.old.Engine = t.engine
		out = append(out, t)
	}
	return out, rows.Err()
}

func (m *Module) forgetTrial(ctx context.Context, id string) error {
	return m.k.Tx(ctx, func(tx *sql.Tx) error { _, err := tx.Exec(`DELETE FROM ctr_kept WHERE id=?`, id); return err })
}

// Changed is the end of a change.
type Changed struct {
	api.Ref
	State string `json:"state"`
	// Until the old one is kept.
	Until string `json:"until,omitempty"`
}

// finish waits for the new container and decides.
func (m *Module) finish(c *core.Ctx, t trial) (out Changed, err error) {
	out.Ref = api.Ref{Engine: t.engine, ID: t.now, Name: t.name}
	o := core.Object{Kind: "container", ID: t.now, Name: t.name}
	if t.runs {
		x, err := m.settle(c, &Row{Container: api.Container{Engine: t.engine, ID: t.now, Name: t.name}}, "start")
		if err != nil {
			if c.Err() != nil { // NOVA ends: the next start goes on here
				return out, err
			}
			if t.state == "kept" { // it was wished to leave it
				return out, fault.From(err).With("until", t.until)
			}
			return out, m.takeBack(c, t, err)
		}
		out.State, o.Project = x.State, m.place(&x).Project
	}
	c.EmitFor("container.recreated", o, core.Data{"old": t.old.ID, "new": t.now, "differences": t.diffs})
	if m.k.Settings.Int(setKeep) == 0 {
		return out, m.dropOld(c, t)
	}
	out.Until = t.until
	return out, m.k.Tx(c, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE ctr_kept SET state='kept' WHERE id=?`, t.id)
		return err
	})
}

// takeBack puts the old container into its place again (CTR-10-E1).
func (m *Module) takeBack(c *core.Ctx, t trial, why error) error {
	m.planned(t.now, "")
	back, err := core.Call[api.SwapOut](c, c.Broker(), api.OpSwap, api.SwapIn{Now: api.Ref{Engine: t.engine, ID: t.now, Name: t.name}, Old: t.old, Name: t.name, Policy: t.policy, Start: t.runs, Drop: true,
		Rules: m.facts(c), Who: api.Who{Admin: true, Reason: true, Except: []string{t.mark}}})
	if err != nil {
		f := fault.New(500, "CTR-NOT-BACK", "The new version did not become healthy, and the old one could not be started again.", "Start the old one by hand: "+t.old.Name+".")
		return f.With("cause", fault.From(why).Message).WithDetail(fault.From(err).Message + " " + fault.From(err).Detail)
	}
	if err := m.forgetTrial(c, t.id); err != nil {
		return err
	}
	m.refresh()
	w := fault.From(why)
	f := fault.Spec("CTR-10-E1").With("cause", w.Message).With("log", back.Log).With("container", back.ID)
	if l := m.linesOf(c, back.Ref); l != nil {
		f = f.With("oldLog", l)
	}
	return f
}

// dropOld removes the old container. Its volumes belong to the new one now.
func (m *Module) dropOld(c *core.Ctx, t trial) error {
	_, err := core.Call[api.RemoveOut](c, c.Broker(), api.OpRemove, api.RemoveIn{Ref: t.old, Stop: false})
	if f := fault.From(err); err != nil && f.Code != "CTR-06-E1" {
		return err
	}
	return m.forgetTrial(c, t.id)
}

// resumeTrials goes on after a restart of NOVA.
func (m *Module) resumeTrials(ctx context.Context) {
	l, err := m.trials(ctx, `WHERE state='trying'`)
	if err != nil {
		m.k.Log.Warn("interrupted changes of containers could not be read", "err", err)
		return
	}
	for _, t := range l {
		c := m.k.System(ctx, "containers.change", "CTR-10")
		if _, err := m.finish(c, t); err != nil && ctx.Err() == nil {
			m.k.Log.Warn("a change of a container was taken back after a restart", "container", t.name, "err", err)
		}
	}
}

// sweep removes old containers whose time is over, and old settings.
func (m *Module) sweep(ctx context.Context) {
	l, err := m.trials(ctx, `WHERE state='kept' AND until < ?`, core.Now())
	if err != nil {
		m.k.Log.Warn("replaced containers could not be read", "err", err)
	}
	for _, t := range l {
		if err := m.dropOld(m.k.System(ctx, "containers.change", "CTR-10"), t); err != nil {
			m.k.Log.Warn("a replaced container could not be removed", "container", t.old.Name, "err", err)
		}
	}
	err = m.k.Tx(ctx, func(tx *sql.Tx) error {
		_, a := tx.Exec(`DELETE FROM ctr_removed WHERE at < ?`, core.FormatTime(time.Now().Add(-removedLife)))
		_, b := tx.Exec(`DELETE FROM ctr_limit WHERE at < ?`, core.FormatTime(time.Now().Add(-7*24*time.Hour)))
		return errors.Join(a, b)
	})
	if err != nil {
		m.k.Log.Warn("old settings of containers could not be removed", "err", err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, d := range m.doors {
		if time.Since(d.at) > doorLife {
			delete(m.doors, id)
		}
	}
}

// KeptView is a way back.
type KeptView struct {
	ID        string     `json:"id"`
	Container api.Ref    `json:"container"`
	Old       api.Ref    `json:"old"`
	Diffs     []api.Diff `json:"diffs"`
	Until     string     `json:"until"`
	At        string     `json:"at"`
	By        string     `json:"by"`
	Trying    bool       `json:"trying,omitempty"`
}

type keptIn struct {
	Container string `json:"container,omitempty"`
}

func (m *Module) keptList(c *core.Ctx, in keptIn) ([]KeptView, error) {
	l, err := m.trials(c, `WHERE ?1='' OR now_id=?1 ORDER BY at DESC`, in.Container)
	if err != nil {
		return nil, err
	}
	out := []KeptView{}
	for _, t := range l {
		r, _, ok := m.row(t.engine, t.now)
		if c.Person != nil && (!ok && !c.MayAll("containers.read") || ok && !m.may(c, "containers.read", &r)) {
			continue
		}
		out = append(out, KeptView{ID: t.id, Container: api.Ref{Engine: t.engine, ID: t.now, Name: t.name}, Old: t.old, Diffs: t.diffs, Until: t.until, At: t.at, By: t.person, Trying: t.state == "trying"})
	}
	return out, nil
}

// changeBack exchanges both again. The newer one is kept in turn.
func (m *Module) changeBack(c *core.Ctx, in backIn) (job core.JobInfo, err error) {
	r, err := m.rowFor(c, in.Ref)
	if err != nil {
		return job, err
	}
	l, err := m.trials(c, `WHERE now_id=? AND state='kept' ORDER BY at DESC LIMIT 1`, r.ID)
	if err != nil {
		return job, err
	}
	if len(l) == 0 {
		return job, fault.New(404, "CTR-NO-WAY-BACK", "The earlier container is no longer kept.", "Change the settings by hand.")
	}
	t, by := l[0], c.Person.Name
	c.Note("old", t.old.ID)
	return m.job(c, core.JobSpec{Kind: "containers.change.back", Title: "Put " + r.Name + " back", Object: m.object(&r), Locks: []string{"container:" + r.ID, "container-name:" + r.Name}}, func(j *core.Job, note core.Data) (any, error) {
		j.Step("Exchanging the containers")
		m.planned(r.ID, by)
		w := m.who(j.Ctx, "", false)
		w.Except = []string{t.mark} // it ran with exactly these rights before
		out, err := core.Call[api.SwapOut](j.Ctx, j.Ctx.Broker(), api.OpSwap, api.SwapIn{Now: r.ref(), Old: t.old, Name: t.name, Policy: t.policy, Start: t.runs, Rules: m.facts(j.Ctx), Who: w})
		if err != nil {
			return nil, err
		}
		note["old"], note["new"] = r.ID, out.ID
		diffs := make([]api.Diff, len(t.diffs))
		for i, d := range t.diffs {
			diffs[i] = api.Diff{Field: d.Field, Before: d.After, After: d.Before}
		}
		if err := m.forgetTrial(j.Ctx, t.id); err != nil {
			return nil, err
		}
		n := trial{id: core.NewID(), state: "kept", engine: t.engine, name: t.name, now: out.ID, policy: out.Policy, mark: r.Mark, runs: t.runs, diffs: diffs, person: by}
		if out.Kept != nil {
			n.old = *out.Kept
			if err := m.putTrial(j.Ctx, &n); err != nil {
				return nil, err
			}
		}
		// Older ways back belong to the container that works again.
		m.refresh()
		j.Step("Waiting until it works")
		return m.finish(j.Ctx, n)
	})
}
