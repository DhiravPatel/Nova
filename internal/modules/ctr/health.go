package ctr

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Health checks and what follows when they fail (CTR-25). The engine runs the
// check; it only marks a container as unhealthy. Starting it again, and giving
// up in time, is done here.

const (
	doTell    = "tell"
	doRestart = "restart"
	doLimited = "limited"
)

// Rule says what happens if a container is unhealthy or crashes in a loop. It
// belongs to the name, because every change makes a new container.
type Rule struct {
	Do string `json:"do"`
	// Times within Minutes, for limited.
	Times   int `json:"times,omitempty"`
	Minutes int `json:"minutes,omitempty"`
	// Pending is a check that the next change of the container brings.
	Pending *api.PlanCheck `json:"pending,omitempty"`
}

func ruleKey(engine, name string) string { return engine + "/" + name }

func (m *Module) readRules(ctx context.Context) (map[string]Rule, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT engine,name,action,times,minutes,pending FROM ctr_rule`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Rule{}
	for rows.Next() {
		var engine, name, pending string
		var x Rule
		if err := rows.Scan(&engine, &name, &x.Do, &x.Times, &x.Minutes, &pending); err != nil {
			return nil, err
		}
		if pending != "" {
			if err := json.Unmarshal([]byte(pending), &x.Pending); err != nil {
				return nil, err
			}
		}
		out[ruleKey(engine, name)] = x
	}
	return out, rows.Err()
}

func (m *Module) putRule(c *core.Ctx, r api.Ref, x Rule) error {
	pending, by := "", "NOVA"
	if x.Pending != nil {
		b, _ := json.Marshal(x.Pending)
		pending = string(b)
	}
	if c.Person != nil {
		by = c.Person.Name
	}
	err := m.k.Tx(c, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO ctr_rule VALUES (?,?,?,?,?,?,?,?) ON CONFLICT(engine,name) DO UPDATE SET action=excluded.action, times=excluded.times, minutes=excluded.minutes, pending=excluded.pending, at=excluded.at, person=excluded.person`,
			r.Engine, r.Name, x.Do, x.Times, x.Minutes, pending, core.Now(), by)
		return err
	})
	if err == nil {
		m.mu.Lock()
		m.health[ruleKey(r.Engine, r.Name)] = x
		m.mu.Unlock()
	}
	return err
}

func (m *Module) dropRule(ctx context.Context, engine, name string) error {
	m.mu.Lock()
	delete(m.health, ruleKey(engine, name))
	delete(m.again, ruleKey(engine, name))
	m.mu.Unlock()
	return m.k.Tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM ctr_rule WHERE engine=? AND name=?`, engine, name)
		return err
	})
}

// applied forgets a check that waited for this change.
func (m *Module) applied(c *core.Ctx, engine, name string) {
	m.mu.Lock()
	x, ok := m.health[ruleKey(engine, name)]
	m.mu.Unlock()
	if ok && x.Pending != nil {
		x.Pending = nil
		if err := m.putRule(c, api.Ref{Engine: engine, Name: name}, x); err != nil {
			m.k.Log.Warn("a check still waits although it was set", "container", name, "err", err)
		}
	}
}

type HealthOut struct {
	Check api.PlanCheck `json:"check"`
	Rule  Rule          `json:"rule"`
	// Forced: people without administrator rights cannot take the limit away.
	Forced bool `json:"forced"`
	// Restarts because of the check within the time of the rule.
	Restarts int      `json:"restarts"`
	Stack    *stackOf `json:"stack,omitempty"`
}

func (m *Module) healthOf(c *core.Ctx, in api.Ref) (out HealthOut, err error) {
	r, err := m.rowFor(c, in)
	if err != nil {
		return out, err
	}
	p, err := core.Call[api.PlanOut](c, c.Broker(), api.OpPlan, api.PlanIn{Ref: in, Rules: m.facts(c)})
	if err != nil {
		return out, err
	}
	out = HealthOut{Check: p.Plan.Check, Rule: Rule{Do: doTell}, Forced: !c.MayAll("engine.manage"), Stack: stackOfRow(&r)}
	m.mu.Lock()
	defer m.mu.Unlock()
	key := ruleKey(r.Engine, r.Name)
	if x, ok := m.health[key]; ok {
		out.Rule = x
	}
	out.Restarts = len(m.again[key])
	return out, nil
}

// HealthIn sets the rule at once, and the check now or with the next change.
type HealthIn struct {
	api.Ref
	Check *api.PlanCheck `json:"check,omitempty"`
	Rule  Rule           `json:"rule"`
	// Now makes the container anew for the check.
	Now  bool `json:"now,omitempty"`
	Lose bool `json:"lose,omitempty"`
}

func (i HealthIn) Object() core.Object {
	return core.Object{Kind: "container", ID: i.ID, Name: i.Name}
}

type healthSet struct {
	Rule Rule          `json:"rule"`
	Job  *core.JobInfo `json:"job,omitempty"`
}

func (m *Module) setHealth(c *core.Ctx, in HealthIn) (out healthSet, err error) {
	r, err := m.rowFor(c, in.Ref)
	if err != nil {
		return out, err
	}
	if err := m.ours(&r); err != nil {
		return out, err
	}
	x := in.Rule
	x.Pending = nil
	if !slices.Contains([]string{doTell, doRestart, doLimited}, x.Do) {
		return out, fault.Invalid("do", "Choose telling people, restarting, or restarting with a limit.")
	}
	if x.Do != doLimited {
		x.Times, x.Minutes = 0, 0
	} else if x.Times < 1 || x.Times > 50 || x.Minutes < 1 || x.Minutes > 1440 {
		return out, fault.Invalid("times", "Choose 1 to 50 restarts within 1 minute to 24 hours.")
	}
	if x.Do == doRestart && !c.MayAll("engine.manage") {
		return out, fault.Invalid("do", "Restarts need a limit. Only administrators may set none.")
	}
	if in.Check != nil && in.Check.Kind == api.CheckCommand && !m.may(c, "containers.exec", &r) {
		return out, fault.Forbidden("containers.exec") // it runs inside, again and again
	}
	m.mu.Lock()
	before := m.health[ruleKey(r.Engine, r.Name)]
	m.mu.Unlock()
	c.Note("before", before)
	if in.Check != nil {
		c.Note("check", in.Check)
		p, err := core.Call[api.PlanOut](c, c.Broker(), api.OpPlan, api.PlanIn{Ref: in.Ref, Rules: m.facts(c)})
		if err != nil {
			return out, err
		}
		p.Plan.Check = *in.Check
		if in.Now {
			job, err := m.changeRow(c, r, ChangeIn{Ref: in.Ref, Plan: p.Plan, Lose: in.Lose})
			if err != nil {
				return out, err
			}
			out.Job = &job
		} else {
			// Judged like the change itself, so that nothing waits that the
			// broker would refuse.
			if _, err := core.Call[api.ReplaceOut](c, c.Broker(), api.OpReplace, api.ReplaceIn{Ref: in.Ref, Plan: p.Plan, Project: m.place(&r).Project, Rules: m.facts(c), Who: m.who(c, "", false), Watched: true, Dry: true}); err != nil {
				return out, err
			}
			x.Pending = in.Check
		}
	}
	c.Note("after", x)
	out.Rule = x
	return out, m.putRule(c, r.ref(), x)
}

// ---- Trying a check -------------------------------------------------------------------

type TryIn struct {
	api.Ref
	Check api.PlanCheck `json:"check"`
}

func (i TryIn) Object() core.Object {
	return core.Object{Kind: "container", ID: i.ID, Name: i.Name}
}

func (m *Module) tryCheck(c *core.Ctx, in TryIn, s *rpc.Stream) error {
	r, err := m.rowFor(c, in.Ref)
	if err != nil {
		return err
	}
	if in.Check.Kind == api.CheckCommand && !m.may(c, "containers.exec", &r) {
		return fault.Forbidden("containers.exec")
	}
	c.Note("check", in.Check)
	if err := c.Record("done", core.Data{"check": in.Check}); err != nil {
		return err
	}
	call, err := core.Open(c, c.Broker(), api.OpTry, api.TryIn{Ref: in.Ref, Check: in.Check, Times: 10})
	if err != nil {
		return err
	}
	defer call.Close()
	for {
		f, err := call.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
		if err := s.Send(f.Message); err != nil {
			return err
		}
	}
}

// ---- Acting on it --------------------------------------------------------------------------

// reacts to a change of one container.
func (m *Module) reacts(c change) {
	r := c.row
	if r.Reason == "memory" && (r.State == Crashed || r.State == Looping) {
		m.k.Go(func(context.Context) { m.limitTrouble(&r) })
	}
	if r.State == Unhealthy || r.State == Looping {
		m.k.Go(func(ctx context.Context) { m.cure(ctx, r) })
	}
}

// care looks again at those that are still unhealthy: the last restart may
// have failed, or the time of the limit has passed.
func (m *Module) care(e *engine) {
	m.mu.Lock()
	var l []Row
	for _, r := range e.rows {
		if x, ok := m.health[ruleKey(r.Engine, r.Name)]; ok && x.Do != doTell && r.State == Unhealthy {
			l = append(l, *r)
		}
	}
	m.mu.Unlock()
	for _, r := range l {
		m.k.Go(func(ctx context.Context) { m.cure(ctx, r) })
	}
}

func (m *Module) cure(ctx context.Context, r Row) {
	if r.Kept || r.Tool != "" || r.Release != nil {
		return
	}
	key := ruleKey(r.Engine, r.Name)
	m.mu.Lock()
	x, ok := m.health[key]
	if !ok || x.Do == doTell || m.curing[key] {
		m.mu.Unlock()
		return
	}
	now := time.Now()
	span := time.Duration(x.Minutes) * time.Minute
	if x.Do == doRestart {
		span = time.Hour
	}
	m.again[key] = slices.DeleteFunc(m.again[key], func(t time.Time) bool { return now.Sub(t) > span })
	used := len(m.again[key])
	if r.State == Looping { // the engine starts it again by itself
		used = max(used, r.Crashes)
	}
	over := x.Do == doLimited && used >= x.Times
	restart := r.State == Unhealthy && !over
	// Without a limit it still waits a little longer each time.
	if n := len(m.again[key]); restart && n > 0 && now.Sub(m.again[key][n-1]) < min(time.Duration(n)*30*time.Second, 5*time.Minute) {
		restart = false
	}
	if restart {
		m.again[key] = append(m.again[key], now)
	}
	if !restart && !over {
		m.mu.Unlock()
		return
	}
	m.curing[key] = true
	m.mu.Unlock()
	defer func() { m.mu.Lock(); delete(m.curing, key); m.mu.Unlock() }()

	c := m.k.System(ctx, "containers.health", "CTR-25")
	verb := "restart"
	if over {
		verb = "stop"
	}
	m.planned(r.ID, "")
	_, err := core.Call[api.ActOut](c, c.Broker(), api.OpAct, api.ActIn{Ref: r.ref(), Verb: verb, Rules: m.facts(c), Admin: true, Except: m.excepted(r.ID)})
	if err != nil {
		if ctx.Err() == nil {
			m.k.Log.Warn("an unhealthy container could not be handled", "container", r.Name, "verb", verb, "err", err)
		}
		return
	}
	if !over {
		return
	}
	m.mu.Lock()
	delete(m.again, key)
	m.mu.Unlock()
	if d, ok := core.Use[*dsk.Desk](m.k, "desk"); ok {
		err := d.TellAll(ctx, dsk.Note{Cause: "ctr.given-up " + r.ID, Need: "containers.read", Severity: dsk.Warning, Kind: dsk.KindNews, Module: "CTR",
			Title: "“" + r.Name + "” was stopped", Body: count(used, "restart") + " did not help. Read its log, and start it again when the cause is gone.", Object: m.object(&r)})
		if err != nil {
			m.k.Log.Warn("nobody was told about a container that was given up", "err", err)
		}
	}
}
