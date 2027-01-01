package svc

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	helper "github.com/nova-desktop/nova/internal/helper/svc"
	"github.com/nova-desktop/nova/internal/modules/alr"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
)

const power = "server.power"

// States of a plan.
const (
	intended = "planned"  // waits for its time
	blocked  = "blocked"  // its time has come, and it waits for the end of some work
	going    = "going"    // announced, the machine goes down
	back     = "back"     // the machine is here again
	undone   = "canceled" // by a person
	broke    = "failed"   // it did not happen
)

// Plan is the one restart of the machine that is planned, or the last one.
type Plan struct {
	ID     string `json:"id"`
	Action string `json:"action"` // restart or off
	At     string `json:"at"`
	Person string `json:"-"`
	Name   string `json:"person"`
	Reason string `json:"reason"`
	State  string `json:"state"`
	// Waits names the work that it waits for.
	Waits string       `json:"waits,omitempty"`
	Error *fault.Fault `json:"error,omitempty"`
	// Took and Missing are known when the server is back.
	Took    int      `json:"took,omitempty"` // seconds
	Missing []string `json:"missing"`

	Now  bool     `json:"-"` // wanted at once, so its notice is short
	Left string   `json:"-"` // when it went
	Boot string   `json:"-"`
	Ran  []string `json:"-"`
}

// kept is the plan as it is stored, with what nobody needs to see.
type kept struct {
	Plan
	Person, Boot, Left string
	Now                bool
	Ran                []string
}

var (
	noticeNow   = 10 * time.Second // so that everybody reads the announcement
	noticeLater = time.Minute
	lookAgain   = 5 * time.Second // at work that is in the way
	patience    = 2 * time.Hour   // with it
	late        = 10 * time.Minute
	arrival     = 2 * time.Minute // until the services have to be there again
)

// fragile work damages the system or what somebody has if it is cut off.
// Everything else begins again or can be repeated.
var fragile = []struct{ prefix, says string }{
	{"backups.", "A backup is running."}, {"records.copy", "A backup is running."},
	{"packages.", "An update is running."}, {"runtimes.", "An installation is running."}, {"editor.helper.", "An installation is running."}, {"apps.install", "An installation is running."}, {"apps.remove", "An installation is running."},
	{"databases.", "A database is being changed."}, {"releases.", "A release is running."}, {"apps.release", "A release is running."},
	{"containers.", "Containers are being changed."}, {"stacks.", "Containers are being changed."}, {"volumes.", "Data are being copied."}, {"images.update", "Containers are being changed."},
	{"projects.create", "A project is being changed."}, {"projects.delete", "A project is being changed."}, {"projects.import", "A project is being changed."}, {"projects.environment", "A project is being changed."}, {"projects.dependencies", "A project is being changed."},
	{"domains.", "The entrance of the web is being changed."}, {"services.settings", "A service is being changed."}, {"services.create", "A service is being changed."}, {"files.rights", "Files are being changed."}, {"files.transfer", "Files are being copied."}, {"editor.config.", "Settings are being changed."}, {"secrets.", "A secret is being changed."},
}

func breaks(kind string) string {
	for _, f := range fragile {
		if strings.HasPrefix(kind, f.prefix) {
			return f.says
		}
	}
	return ""
}

// Work is a job that the restart touches.
type Work struct {
	Title  string `json:"title"`
	Person string `json:"person,omitempty"`
	// Blocks: it must end first. Otherwise it is cut off.
	Blocks bool `json:"blocks"`
}

// Here is somebody who is signed in or has shells open.
type Here struct {
	Name   string `json:"name"`
	Signed bool   `json:"signed"`
	Shells int    `json:"shells"`
}

type PowerLook struct {
	Server string `json:"server"` // to type it
	Work   []Work `json:"work"`
	// Hindrances come from the system itself.
	Hindrances []helper.Hindrance `json:"hindrances"`
	People     []Here             `json:"people"`
	// Missing run now and would not start again.
	Missing   []Service    `json:"missing"`
	Encrypted bool         `json:"encrypted"`
	Window    string       `json:"window"` // the next maintenance window
	Plan      *Plan        `json:"plan,omitempty"`
	Blocked   *fault.Fault `json:"blocked,omitempty"` // SVC-13-E1
}

func (m *Module) nameOfServer() string {
	if look, ok := core.Use[func() core.Data](m.k, "server.look"); ok {
		if n, ok := look()["name"].(string); ok && n != "" {
			return n
		}
	}
	n, _ := os.Hostname()
	return n
}

func (m *Module) nameFor(ctx context.Context, id string) string {
	if id == "" {
		return ""
	}
	if p, err := m.k.IDs.Person(ctx, id); err == nil {
		return p.Name
	}
	return ""
}

func (m *Module) work(ctx context.Context) ([]Work, *fault.Fault, error) {
	out := []Work{}
	l, err := m.k.Jobs.List(ctx, `WHERE state IN ('waiting','running','stopping') ORDER BY started_at`)
	if err != nil {
		return out, nil, err
	}
	var in *fault.Fault
	for _, j := range l {
		w := Work{Title: j.Title, Person: m.nameFor(ctx, j.Person)}
		if s := breaks(j.Kind); s != "" {
			w.Blocks = true
			if in == nil {
				in = inTheWay(s, j.Title)
			}
		}
		out = append(out, w)
	}
	slices.SortStableFunc(out, func(a, b Work) int {
		switch {
		case a.Blocks == b.Blocks:
			return 0
		case a.Blocks:
			return -1
		}
		return 1
	})
	return out, in, nil
}

func inTheWay(says, who string) *fault.Fault {
	f := fault.Spec("SVC-13-E1").With("who", who)
	f.Message = says + " Restarting now could damage the system."
	f.Next = "Let the restart wait for its end: " + who + "."
	return f
}

// people are signed in or have shells open. The tables belong to other
// modules; without them nobody is named.
func (m *Module) people(ctx context.Context) ([]Here, []string) {
	out, ids := []Here{}, []string{}
	at := map[string]*Here{}
	read := func(q string, fn func(*Here, int)) {
		rows, err := m.k.DB().QueryContext(ctx, q)
		if err != nil {
			return
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			var n int
			if rows.Scan(&id, &n) != nil {
				return
			}
			if at[id] == nil {
				at[id] = &Here{}
				ids = append(ids, id)
			}
			fn(at[id], n)
		}
		if err := rows.Err(); err != nil {
			m.k.Log.Debug("the people who are signed in are not known", "err", err)
		}
	}
	read(`SELECT person, count(*) FROM iam_session WHERE state='active' GROUP BY person`, func(h *Here, _ int) { h.Signed = true })
	read(`SELECT person, count(*) FROM trm_shells WHERE ended_at IS NULL GROUP BY person`, func(h *Here, n int) { h.Shells = n })
	for _, id := range ids {
		h := at[id]
		if h.Name = m.nameFor(ctx, id); h.Name != "" {
			out = append(out, *h)
		}
	}
	return out, ids
}

func encrypted() bool {
	l, _ := filepath.Glob("/sys/block/dm-*/dm/uuid")
	return slices.ContainsFunc(l, func(p string) bool {
		b, err := os.ReadFile(p)
		return err == nil && strings.HasPrefix(string(b), "CRYPT-") && !strings.HasPrefix(string(b), "CRYPT-PLAIN")
	})
}

// window is the next time of the maintenance window, by the server's clock.
func (m *Module) window(now time.Time) time.Time {
	h := 3
	if _, ok := m.k.Settings.Def("upd.window-hour"); ok {
		h = m.k.Settings.Int("upd.window-hour")
	}
	t := now.Local() //nolint:gosmopolitan // the window is meant by the server's clock
	for d := range 3 {
		if x := time.Date(t.Year(), t.Month(), t.Day()+d, h, 0, 0, 0, t.Location()); x.After(now) {
			return x
		}
	}
	return now.Add(24 * time.Hour)
}

func (m *Module) lookPower(c *core.Ctx, _ struct{}) (PowerLook, error) {
	out := PowerLook{Server: m.nameOfServer(), Hindrances: []helper.Hindrance{}, Missing: []Service{}, Encrypted: encrypted(), Window: core.FormatTime(m.window(time.Now()))}
	var err error
	if out.Work, out.Blocked, err = m.work(c); err != nil {
		return out, err
	}
	h, err := core.Call[helper.Powered](c, c.Helper(), "svc.power", helper.Power{Action: "restart", Look: true})
	if err != nil {
		return out, err
	}
	out.Hindrances = append(out.Hindrances, h.Hindrances...)
	if out.Blocked == nil && len(h.Hindrances) > 0 {
		out.Blocked = inTheWay("An update is running.", h.Hindrances[0].Who)
	}
	out.People, _ = m.people(c)
	if l, err := m.present(c); err == nil {
		for _, u := range l.units {
			if s := m.view(l, u); s.Missing {
				out.Missing = append(out.Missing, s)
			}
		}
		slices.SortFunc(out.Missing, func(a, b Service) int { return strings.Compare(a.Name, b.Name) })
	} else {
		return out, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.power != nil {
		p := *m.power
		out.Plan = &p
	}
	return out, nil
}

// PowerIn restarts the machine or switches it off.
type PowerIn struct {
	Server string `json:"server"` // its name, typed
	Action string `json:"action"`
	When   string `json:"when"` // now, at, window
	At     string `json:"at,omitempty"`
	Reason string `json:"reason"`
	// Wait for work that must not be cut off, instead of refusing.
	Wait bool `json:"wait,omitempty"`
}

func (in PowerIn) Object() core.Object {
	return core.Object{Kind: "server", ID: "server", Name: in.Server}
}

func (m *Module) setPower(c *core.Ctx, in PowerIn) (Plan, error) {
	var none Plan
	if in.Server != m.nameOfServer() {
		return none, fault.Invalid("server", "This is not the name of this server.")
	}
	if in.Action != "restart" && in.Action != "off" {
		return none, fault.Invalid("action", "Choose restart or switch off.")
	}
	in.Reason = strings.Join(strings.Fields(in.Reason), " ")
	if len(in.Reason) > 300 {
		return none, fault.Invalid("reason", "Write the reason in one short line.")
	}
	now := time.Now()
	p := &Plan{ID: core.NewID(), Action: in.Action, Person: c.Person.ID, Name: c.Person.Name, Reason: in.Reason, State: intended, Missing: []string{}}
	switch in.When {
	case "now":
		p.Now, p.At = true, core.FormatTime(now)
	case "window":
		p.At = core.FormatTime(m.window(now))
	case "at":
		t := core.ParseTime(in.At)
		if t.Before(now.Add(time.Minute)) || t.After(now.AddDate(0, 0, 30)) {
			return none, fault.Invalid("at", "Choose a time within the next 30 days.")
		}
		p.At = core.FormatTime(t)
	default:
		return none, fault.Invalid("when", "Choose now, a time, or the maintenance window.")
	}
	work, busy, err := m.work(c)
	if err != nil {
		return none, err
	}
	h, err := core.Call[helper.Powered](c, c.Helper(), "svc.power", helper.Power{Action: in.Action, Look: true})
	if err != nil {
		return none, err
	}
	if busy == nil && len(h.Hindrances) > 0 {
		busy = inTheWay("An update is running.", h.Hindrances[0].Who)
	}
	titles := []string{}
	for _, w := range work {
		titles = append(titles, w.Title)
	}
	here, ids := m.people(c)
	c.Note("action", p.Action)
	c.Note("at", p.At)
	c.Note("reason", p.Reason)
	c.Note("running", titles)
	c.Note("signedIn", len(here))
	if busy != nil && p.Now && !in.Wait {
		return none, busy
	}
	m.mu.Lock()
	if x := m.power; x != nil && (x.State == intended || x.State == blocked || x.State == going) {
		m.mu.Unlock()
		return none, fault.New(409, "SVC-POWER-PLANNED", "A restart is planned already.", "Cancel it first.").With("at", x.At)
	}
	before := m.power
	m.power = p
	m.mu.Unlock()
	if err := m.keepPower(c, *p); err != nil {
		m.mu.Lock()
		m.power = before
		m.mu.Unlock()
		return none, err
	}
	m.arm(p.ID)
	if a, ok := core.Use[*alr.Module](m.k, "alerts"); ok && !p.Now {
		title := map[string]string{"restart": "The server will be restarted", "off": "The server will be switched off"}[p.Action]
		for _, id := range ids {
			if id != p.Person {
				if _, err := a.Personal(c, id, title, p.Name+" has planned this for "+p.At+".", "notice"); err != nil {
					m.k.Log.Warn("a person was not told about the planned restart", "err", err)
				}
			}
		}
	}
	return *p, nil
}

func (m *Module) keepPower(ctx context.Context, p Plan) error {
	b, err := json.Marshal(kept{p, p.Person, p.Boot, p.Left, p.Now, p.Ran})
	if err != nil {
		return err
	}
	_, err = m.k.Records.Exec(ctx, `INSERT INTO svc_power (id,plan) VALUES (1,?) ON CONFLICT (id) DO UPDATE SET plan=excluded.plan`, string(b))
	return err
}

// alter changes the plan if it is still the same one and in one of the states.
func (m *Module) alter(id string, from []string, fn func(*Plan)) (Plan, bool) {
	m.mu.Lock()
	if m.power == nil || m.power.ID != id || !slices.Contains(from, m.power.State) {
		m.mu.Unlock()
		return Plan{}, false
	}
	p := *m.power
	fn(&p)
	m.power = &p
	m.mu.Unlock()
	if err := m.keepPower(context.Background(), p); err != nil {
		m.k.Log.Error("the plan for a restart was not stored", "err", err)
	}
	return p, true
}

func (m *Module) arm(id string) {
	m.k.Go(func(ctx context.Context) {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		m.mu.Lock()
		if m.waitsFor != nil {
			m.waitsFor()
		}
		m.waitsFor = cancel
		m.mu.Unlock()
		m.drive(ctx, id)
	})
}

// drive waits for the time of a plan and for the end of work, announces it and
// makes the last call.
func (m *Module) drive(ctx context.Context, id string) {
	m.mu.Lock()
	if m.power == nil || m.power.ID != id {
		m.mu.Unlock()
		return
	}
	p := *m.power
	m.mu.Unlock()
	notice := noticeLater
	if p.Now {
		notice = noticeNow
	}
	at := core.ParseTime(p.At)
	// The clock of the wall counts, also after a pause of the machine.
	for start := at.Add(-notice); !p.Now && time.Now().Before(start); {
		if !rest(ctx, min(time.Until(start), 30*time.Second)) {
			return
		}
	}
	open := []string{intended, blocked}
	fail := func(err error) {
		f := fault.From(err)
		if q, ok := m.alter(id, []string{intended, blocked, going}, func(p *Plan) { p.State, p.Error, p.Waits = broke, f, "" }); ok {
			s := m.k.System(context.WithoutCancel(ctx), "server.power.set", "SVC-13")
			s.Target = core.Object{Kind: "server", ID: "server", Name: m.nameOfServer()}
			if err := s.Record("failed", core.Data{"action": q.Action, "error": f.Code}); err != nil {
				m.k.Log.Error("a restart that did not happen is not in the audit log", "err", err)
			}
			if a, ok := core.Use[*alr.Module](m.k, "alerts"); ok {
				a.Resume(ctx, "restart")
			}
		}
	}
	var c *core.Ctx
	var err error
	for end := time.Now().Add(patience); ; {
		// The right may have gone since the plan was made.
		if c, err = m.k.ForPerson(ctx, p.Person, "server.power.set", "SVC-13"); err == nil && !m.k.Everywhere(c.Person, power) {
			err = fault.Forbidden(power)
		}
		if err != nil {
			fail(err)
			return
		}
		busy, err := m.busy(c)
		if err != nil {
			fail(err)
			return
		}
		if busy == nil {
			break
		}
		if time.Now().After(end) {
			fail(busy)
			return
		}
		if _, ok := m.alter(id, open, func(p *Plan) { p.State, p.Waits = blocked, busy.Message }); !ok || !rest(ctx, lookAgain) {
			return
		}
	}
	boot, _ := m.asIs()
	ran := m.expected(ctx)
	q, ok := m.alter(id, open, func(p *Plan) { p.State, p.Waits, p.Boot, p.Left, p.Ran = going, "", boot, core.Now(), ran })
	if !ok {
		return
	}
	o := core.Object{Kind: "server", ID: "server", Name: m.nameOfServer()}
	m.k.Emit("server.restarting", o, core.Data{"action": q.Action, "reason": q.Reason, "person": q.Name, "at": core.FormatTime(time.Now().Add(notice)), "seconds": int(notice / time.Second)})
	if !rest(ctx, notice) {
		return
	}
	// A person may have canceled it during the notice.
	if _, ok := m.alter(id, []string{going}, func(p *Plan) { p.Left = core.Now() }); !ok {
		return
	}
	c.Target = o
	if err := c.Record("started", core.Data{"action": q.Action, "reason": q.Reason, "running": m.titles(ctx)}); err != nil {
		fail(err) // without a record there is no restart
		return
	}
	if _, err := core.Call[helper.Powered](c, c.Helper(), "svc.power", helper.Power{Action: q.Action}); err != nil && ctx.Err() == nil {
		// The answer can get lost when the machine goes down.
		if f := fault.From(err); f.Code == "SVC-13-E1" || !rest(ctx, arrival) {
			if ctx.Err() == nil {
				fail(f)
			}
			return
		}
		fail(err)
	}
}

func rest(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func (m *Module) titles(ctx context.Context) []string {
	out := []string{}
	l, _, _ := m.work(ctx)
	for _, w := range l {
		out = append(out, w.Title)
	}
	return out
}

func (m *Module) busy(c *core.Ctx) (*fault.Fault, error) {
	_, f, err := m.work(c)
	if f != nil || err != nil {
		return f, err
	}
	h, err := core.Call[helper.Powered](c, c.Helper(), "svc.power", helper.Power{Action: "restart", Look: true})
	if err != nil {
		return nil, err
	}
	if len(h.Hindrances) > 0 {
		return inTheWay("An update is running.", h.Hindrances[0].Who), nil
	}
	return nil, nil
}

// expected are the services that run now and matter, so that somebody would
// miss them after the restart.
func (m *Module) expected(ctx context.Context) []string {
	out := []string{}
	l, err := m.present(ctx)
	if err != nil {
		return out
	}
	for n, u := range l.units {
		if l.state(u) == units.Running && u.GroupOf() != units.System {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

func (m *Module) cancelPower(c *core.Ctx, _ struct{}) (Plan, error) {
	m.mu.Lock()
	p := m.power
	m.mu.Unlock()
	if p != nil {
		if q, ok := m.alter(p.ID, []string{intended, blocked, going}, func(p *Plan) { p.State, p.Waits = undone, "" }); ok {
			m.mu.Lock()
			if m.waitsFor != nil {
				m.waitsFor()
			}
			m.mu.Unlock()
			if p.State == going {
				if a, ok := core.Use[*alr.Module](m.k, "alerts"); ok {
					a.Resume(c, "restart")
				}
			}
			c.Note("action", q.Action)
			c.Note("at", q.At)
			return q, nil
		}
	}
	return Plan{}, fault.New(409, "SVC-POWER-NONE", "No restart is planned.", "Look at the page again.")
}

// arrived goes on with the plan after a start of Core, which may be the one
// after the restart.
func (m *Module) arrived(ctx context.Context) {
	var s string
	err := m.k.DB().QueryRowContext(ctx, `SELECT plan FROM svc_power WHERE id=1`).Scan(&s)
	if errors.Is(err, sql.ErrNoRows) {
		return
	}
	var k kept
	if err == nil {
		err = json.Unmarshal([]byte(s), &k)
	}
	if err != nil {
		m.k.Log.Error("the plan for a restart could not be read", "err", err)
		return
	}
	p := k.Plan
	p.Person, p.Boot, p.Left, p.Now, p.Ran = k.Person, k.Boot, k.Left, k.Now, k.Ran
	m.mu.Lock()
	if m.power != nil { // somebody was faster
		m.mu.Unlock()
		return
	}
	m.power = &p
	m.mu.Unlock()
	boot, up := m.asIs()
	all := []string{intended, blocked, going}
	switch p.State {
	case intended, blocked:
		if time.Since(core.ParseTime(p.At)) > late && p.State == intended {
			m.alter(p.ID, all, func(p *Plan) {
				p.State, p.Error = broke, fault.New(409, "SVC-POWER-MISSED", "NOVA was not running at the planned time.", "Plan it again.")
			})
			return
		}
		m.arm(p.ID)
	case going:
		if boot == p.Boot {
			// Core ends before the machine does. If it is still the same run
			// after a while, nothing has happened.
			if rest(ctx, arrival) {
				m.alter(p.ID, all, func(p *Plan) {
					p.State, p.Error = broke, fault.New(409, "SVC-POWER-NOT-DONE", "The server did not restart.", "Try it again.")
				})
			}
			return
		}
		left, took := core.ParseTime(p.Left), 0
		if !left.IsZero() {
			took = max(0, int(time.Since(left).Seconds()))
			if b := time.Now().Add(-up); b.After(left) && up > arrival {
				took = int(b.Sub(left).Seconds()) // NOVA itself was late
			}
		}
		missing := m.stillMissing(ctx, p.Ran, up)
		q, ok := m.alter(p.ID, all, func(p *Plan) { p.State, p.Took, p.Missing = back, took, missing })
		if ok {
			m.k.Emit("server.started", core.Object{Kind: "server", ID: "server", Name: m.nameOfServer()}, core.Data{"seconds": took, "reason": q.Reason, "missing": missing, "person": q.Name})
		}
	}
}

// stillMissing gives the services time to start.
func (m *Module) stillMissing(ctx context.Context, ran []string, up time.Duration) []string {
	end := time.Now().Add(max(0, arrival-up))
	for {
		out := []string{}
		if l, err := m.present(ctx); err == nil {
			for _, n := range ran {
				if u := l.units[n]; u == nil || l.state(u) != units.Running && l.state(u) != units.Waits {
					out = append(out, n)
				}
			}
			if len(out) == 0 {
				return out
			}
		}
		if time.Now().After(end) || !rest(ctx, 3*time.Second) {
			return out
		}
	}
}

func (m *Module) registerPower() {
	core.Handle(m.k, core.Action{Name: "server.power.look", Feature: "SVC-13", Risk: core.View, Fresh: core.No, Timeout: 20 * time.Second}, m.lookPower)
	core.Handle(m.k, core.Action{Name: "server.power.set", Feature: "SVC-13", Timeout: time.Minute}, m.setPower)
	// Nothing is lost by not restarting.
	core.Handle(m.k, core.Action{Name: "server.power.cancel", Feature: "SVC-13", Risk: core.Change, Fresh: core.No}, m.cancelPower)
}
