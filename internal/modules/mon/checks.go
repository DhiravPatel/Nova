package mon

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"hash/fnv"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/alr/sender"
	"github.com/nova-desktop/nova/internal/modules/mon/ask"
	"github.com/nova-desktop/nova/internal/rpc"
)

// What is asked belongs to the records of NOVA, what came out may be lost.
var checkSteps = []string{`
CREATE TABLE mon_check (
  id TEXT PRIMARY KEY, name TEXT NOT NULL, kind TEXT NOT NULL, target TEXT NOT NULL, port INTEGER NOT NULL, expect TEXT NOT NULL,
  every INTEGER NOT NULL, project TEXT NOT NULL, inner_too INTEGER NOT NULL, paused INTEGER NOT NULL, by TEXT NOT NULL, at TEXT NOT NULL, removed TEXT NOT NULL
) STRICT, WITHOUT ROWID;
`, `
CREATE TABLE mon_assign (unit TEXT PRIMARY KEY, projects TEXT NOT NULL, by TEXT NOT NULL, at TEXT NOT NULL) STRICT, WITHOUT ROWID;
`}

var resultSteps = []string{`
CREATE TABLE mon_check_hour (
  id TEXT NOT NULL, at INTEGER NOT NULL, asked INTEGER NOT NULL, good INTEGER NOT NULL, covered REAL NOT NULL, down REAL NOT NULL,
  name REAL NOT NULL, connect REAL NOT NULL, encrypt REAL NOT NULL, wait REAL NOT NULL, read REAL NOT NULL, total REAL NOT NULL, slowest REAL NOT NULL,
  PRIMARY KEY (id, at)
) STRICT, WITHOUT ROWID;
CREATE TABLE mon_check_fail (id TEXT NOT NULL, began TEXT NOT NULL, ended TEXT NOT NULL, reason TEXT NOT NULL, status INTEGER NOT NULL, PRIMARY KEY (id, began)) STRICT, WITHOUT ROWID;
`}

const (
	mostChecks   = 100
	askedAtOnce  = 8
	again        = 5 * time.Second
	lastOnes     = 60
	resultsKept  = 400 * 24 * time.Hour
	removedKept  = 24 * time.Hour
	endsSoon     = 14 * 24 * time.Hour
	triesAMinute = 20
	// innerRight is needed to ask this machine and its private networks. A
	// check tells whether a door answers, and that is a way to look around
	// inside (docs/decisions/checks.md).
	innerRight = "server.settings"
	checkRight = "metrics.checks"

	endsReason = "ends" // the certificate ends within 14 days
)

// Check is a regular question to an address (MON-13).
type Check struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Kind    string `json:"kind"` // web, port, name or certificate
	Target  string `json:"target"`
	Port    int    `json:"port"`
	Expect  string `json:"expect"`
	Every   int    `json:"everySeconds"`
	Project string `json:"project"`
	Inner   bool   `json:"inner"`
	Paused  bool   `json:"paused"`
	From    string `json:"from"` // here; other places do not exist yet

	by, removed string
}

func (c *Check) object() core.Object {
	return core.Object{Kind: "check", ID: c.ID, Name: c.Name, Project: c.Project}
}

func (c *Check) question() ask.In {
	return ask.In{Kind: c.Kind, Target: c.Target, Port: c.Port, Expect: c.Expect, Inner: c.Inner}
}

// Result is one answer as people see it.
type Result struct {
	At string `json:"at"`
	ask.Out
}

// State of a check.
const (
	checkNew     = "new"
	checkUp      = "up"
	checkDown    = "down"
	checkUnknown = "unknown" // the asking part itself does not work
	checkPaused  = "paused"
)

type running struct {
	Check
	state  string
	since  time.Time // of the state
	next   time.Time
	busy   bool
	last   *Result
	recent []Result // without reasons only the times matter
	heard  time.Time
	why    *fault.Fault
	hour   map[int64]*checkHour
}

type checkHour struct {
	asked, good                                        int
	covered, down                                      float64
	name, connect, encrypt, wait, read, total, slowest float64
}

type checks struct {
	m     *Module
	dial  rpc.Dialer
	again time.Duration

	mu    sync.Mutex
	list  map[string]*running
	tries map[string][]time.Time
	slots chan struct{}
	wg    sync.WaitGroup
}

// checkID names a check; Days and Paused belong to single actions.
type checkID struct {
	ID     string `json:"id"`
	Days   int    `json:"days"`
	Paused bool   `json:"paused"`
}

func (c checkID) Object() core.Object { return core.Object{Kind: "check", ID: c.ID} }

func (m *Module) registerChecks() {
	k := m.k
	x := &m.checks
	x.m, x.list, x.tries, x.slots, x.again = m, map[string]*running{}, map[string][]time.Time{}, make(chan struct{}, askedAtOnce), again
	if x.dial == nil {
		x.dial = rpc.Unix(sender.Socket(k.Dirs))
	}
	k.Locate("check", func(_ context.Context, _ *core.Person, o core.Object) ([]core.Object, bool) {
		x.mu.Lock()
		defer x.mu.Unlock()
		if r := x.list[o.ID]; r != nil {
			return []core.Object{r.object()}, true
		}
		return nil, false
	})
	core.Handle(k, core.Action{Name: "mon.checks", Feature: "MON-13", Risk: core.View}, func(c *core.Ctx, _ struct{}) (checksOut, error) { return x.page(c), nil })
	core.Handle(k, core.Action{Name: "mon.check.get", Feature: "MON-13", Risk: core.View}, func(c *core.Ctx, in checkID) (checkOut, error) {
		return x.get(c, in.ID, in.Days)
	})
	core.Handle(k, core.Action{Name: "mon.check.save", Feature: "MON-13"}, x.save)
	core.Handle(k, core.Action{Name: "mon.check.try", Feature: "MON-13", Timeout: 40 * time.Second}, func(c *core.Ctx, in Check) (Result, error) {
		if err := x.examine(c, &in); err != nil {
			return Result{}, err
		}
		if err := x.calm(c); err != nil {
			return Result{}, err
		}
		return x.ask(c, &in)
	})
	core.Handle(k, core.Action{Name: "mon.check.run", Feature: "MON-13", Timeout: 40 * time.Second}, func(c *core.Ctx, in checkID) (Result, error) {
		x.mu.Lock()
		r := x.list[in.ID]
		if r == nil || r.removed != "" {
			x.mu.Unlock()
			return Result{}, fault.NotFound()
		}
		q := r.Check
		x.mu.Unlock()
		if err := x.calm(c); err != nil {
			return Result{}, err
		}
		if q.Inner && !x.stillMay(c, q.by) {
			return Result{}, lostRight()
		}
		out, err := x.ask(c, &q)
		if err == nil {
			x.mu.Lock()
			if !r.Paused {
				r.next = time.Time{} // the regular question follows now and decides
			}
			x.mu.Unlock()
		}
		return out, err
	})
	core.Handle(k, core.Action{Name: "mon.check.pause", Feature: "MON-13"}, func(c *core.Ctx, in checkID) (struct{}, error) {
		return struct{}{}, x.change(c, in.ID, func(r *running) { r.Paused = in.Paused })
	})
	core.Handle(k, core.Action{Name: "mon.check.remove", Feature: "MON-13"}, func(c *core.Ctx, in checkID) (struct{}, error) {
		return struct{}{}, x.change(c, in.ID, func(r *running) { r.removed = core.FormatTime(m.now()) })
	})
	core.Handle(k, core.Action{Name: "mon.check.restore", Feature: "MON-13"}, func(c *core.Ctx, in checkID) (struct{}, error) {
		if err := x.room(in.ID); err != nil {
			return struct{}{}, err
		}
		return struct{}{}, x.change(c, in.ID, func(r *running) { r.removed = "" })
	})
	k.On("project.deleted", func(ctx context.Context, e core.Event) {
		x.mu.Lock()
		ids := []string{}
		for id, r := range x.list {
			if r.Project != "" && r.Project == e.Object.ID {
				ids = append(ids, id)
			}
		}
		x.mu.Unlock()
		for _, id := range ids {
			if err := x.change(k.System(ctx, "mon.check.remove", "MON-13"), id, func(r *running) { r.removed = core.FormatTime(m.now()) }); err != nil {
				k.Log.Warn("a check of a deleted project stays", "err", err)
			}
		}
	})
}

func (x *checks) load(ctx context.Context) error {
	rows, err := x.m.k.DB().QueryContext(ctx, `SELECT id,name,kind,target,port,expect,every,project,inner_too,paused,by,removed FROM mon_check`)
	if err != nil {
		return err
	}
	defer rows.Close()
	x.mu.Lock()
	defer x.mu.Unlock()
	for rows.Next() {
		r := &running{state: checkNew, hour: map[int64]*checkHour{}}
		if err := rows.Scan(&r.ID, &r.Name, &r.Kind, &r.Target, &r.Port, &r.Expect, &r.Every, &r.Project, &r.Inner, &r.Paused, &r.by, &r.removed); err != nil {
			return err
		}
		r.From, r.next = "here", x.first(r)
		x.list[r.ID] = r
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// A failure that lasted while NOVA was restarted goes on.
	open, err := x.m.k.Volatile.Read().QueryContext(ctx, `SELECT id,began,reason,status FROM mon_check_fail WHERE ended=''`)
	if err != nil {
		return err
	}
	defer open.Close()
	for open.Next() {
		var id, began string
		var o ask.Out
		if err := open.Scan(&id, &began, &o.Reason, &o.Status); err != nil {
			return err
		}
		if r := x.list[id]; r != nil {
			r.state, r.since, r.last = checkDown, core.ParseTime(began), &Result{At: began, Out: o}
		}
	}
	return open.Err()
}

// first spreads the checks over their time, so that not all of them ask at
// once after a start.
func (x *checks) first(r *running) time.Time {
	h := fnv.New32a()
	_, _ = h.Write([]byte(r.ID))
	return x.m.now().Add(time.Duration(h.Sum32()%uint32(max(1, min(r.Every, 60)))) * time.Second)
}

func (x *checks) run(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			x.wg.Wait()
			if err := x.flush(context.WithoutCancel(ctx)); err != nil {
				x.m.k.Log.Error("the results of checks were not stored", "err", err)
			}
			return
		case <-t.C:
		}
		x.due(ctx)
	}
}

// due asks everything whose time has come.
func (x *checks) due(ctx context.Context) {
	now := x.m.now()
	x.mu.Lock()
	defer x.mu.Unlock()
	for _, r := range x.list {
		if r.busy || r.Paused || r.removed != "" || now.Before(r.next) {
			continue
		}
		select {
		case x.slots <- struct{}{}:
		default:
			return // the others follow a second later
		}
		r.busy, r.next = true, now.Add(time.Duration(r.Every)*time.Second)
		x.wg.Add(1)
		q := r.Check
		go func() {
			defer func() {
				x.mu.Lock()
				r.busy = false
				x.mu.Unlock()
				<-x.slots
				x.wg.Done()
			}()
			x.round(ctx, r, q)
		}()
	}
}

// round asks once, and a second time if it fails: networks hiccup.
func (x *checks) round(ctx context.Context, r *running, q Check) {
	c := x.m.k.System(ctx, "mon.check.run", "MON-13")
	if q.Inner && !x.stillMay(c, q.by) {
		x.unknown(r, lostRight())
		return
	}
	began := x.m.now()
	out, err := x.ask(c, &q)
	if err == nil && !out.OK {
		x.mu.Lock()
		known := r.state == checkDown
		x.mu.Unlock()
		if !known {
			select {
			case <-ctx.Done():
				return
			case <-time.After(x.again):
			}
			out, err = x.ask(c, &q)
		}
	}
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		x.unknown(r, fault.From(err))
		return
	}
	x.took(ctx, r, q, began, out)
}

func lostRight() *fault.Fault {
	return fault.New(403, "MON-CHECK-RIGHT", "The person who made this check may no longer ask inside the server.", "Somebody who may change the settings of the server can save it again.")
}

// stillMay: a right that was withdrawn also ends what was made with it.
func (x *checks) stillMay(c *core.Ctx, person string) bool {
	p, err := x.m.k.ForPerson(c, person, "mon.check.run", "MON-13")
	return err == nil && p.MayAll(innerRight)
}

// unknown is a gap and not a failure: NOVA could not ask.
func (x *checks) unknown(r *running, f *fault.Fault) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if r.state != checkDown {
		r.state, r.since = checkUnknown, x.m.now()
	}
	r.why, r.heard = f, time.Time{}
}

func (x *checks) ask(c *core.Ctx, q *Check) (Result, error) {
	var o ask.Out
	p, err := json.Marshal(q.question())
	if err != nil {
		return Result{}, err
	}
	raw, err := rpc.Do(c, x.dial, rpc.Request{Op: ask.Op, Params: p})
	if err == nil {
		err = json.Unmarshal(raw, &o)
	}
	if err != nil {
		var f *fault.Fault
		if errors.As(err, &f) && f.Code == "INVALID" {
			return Result{}, f
		}
		return Result{}, fault.Unavailable("The part of NOVA that asks addresses").WithDetail(err.Error())
	}
	now := x.m.now()
	if o.OK && q.Kind == ask.Certificate && o.Ends != "" && core.ParseTime(o.Ends).Sub(now) < endsSoon {
		o.OK, o.Reason = false, endsReason
	}
	return Result{At: core.FormatTime(now), Out: o}, nil
}

// took writes down an answer that counts.
func (x *checks) took(ctx context.Context, r *running, q Check, began time.Time, out Result) {
	now := x.m.now()
	x.mu.Lock()
	if r.Target != q.Target || r.Kind != q.Kind || r.removed != "" || r.Paused {
		x.mu.Unlock() // changed in the meantime
		return
	}
	r.why, r.last = nil, &out
	r.recent = append(r.recent, out)
	if n := len(r.recent) - lastOnes; n > 0 {
		r.recent = r.recent[n:]
	}
	// An answer speaks for the time since the one before, if that was not
	// too long ago. The rest stays a gap.
	every := time.Duration(r.Every) * time.Second
	covered := 0.0
	if !r.heard.IsZero() && now.Sub(r.heard) <= 2*every+time.Minute {
		covered = now.Sub(r.heard).Seconds()
	}
	h := r.hour[hourOf(now)]
	if h == nil {
		h = &checkHour{}
		r.hour[hourOf(now)] = h
	}
	h.asked++
	h.covered += covered
	was, from := r.state, r.since
	if out.OK {
		h.good++
		h.name, h.connect, h.encrypt, h.wait, h.read, h.total, h.slowest = h.name+out.Name, h.connect+out.Connect, h.encrypt+out.Encrypt, h.wait+out.Wait, h.read+out.Read, h.total+out.Total, max(h.slowest, out.Total)
		if was == checkDown {
			h.down += min(covered, every.Seconds()) // it was broken until now
		}
		if was != checkUp {
			r.state, r.since = checkUp, now
		}
	} else {
		if was == checkDown {
			h.down += covered
		} else {
			h.down += min(now.Sub(began).Seconds(), covered)
			r.state, r.since = checkDown, began
			from = began
		}
	}
	r.heard = now
	o := r.object()
	x.mu.Unlock()

	var err error
	switch {
	case !out.OK && was != checkDown:
		_, err = x.m.k.Volatile.Exec(ctx, `INSERT OR IGNORE INTO mon_check_fail VALUES (?,?,'',?,?)`, q.ID, core.FormatTime(began), out.Reason, out.Status)
		x.m.k.Emit("check.failed", o, core.Data{"address": open(q.Target), "reason": out.Reason, "to": out.Reason, "status": out.Status, "durationMs": now.Sub(began).Milliseconds()})
	case out.OK && was == checkDown:
		_, err = x.m.k.Volatile.Exec(ctx, `UPDATE mon_check_fail SET ended=? WHERE id=? AND began=?`, core.FormatTime(now), q.ID, core.FormatTime(from))
	}
	if err != nil && ctx.Err() == nil {
		x.m.k.Log.Error("the failure of an address was not stored", "err", err)
	}
}

func (x *checks) flush(ctx context.Context) error {
	x.mu.Lock()
	type row struct {
		id string
		at int64
		h  *checkHour
	}
	l := []row{}
	for id, r := range x.list {
		for at, h := range r.hour {
			l = append(l, row{id, at, h})
		}
		r.hour = map[int64]*checkHour{}
	}
	x.mu.Unlock()
	if len(l) == 0 {
		return nil
	}
	return x.m.k.Volatile.Tx(ctx, func(tx *sql.Tx) error {
		for _, r := range l {
			h := r.h
			if _, err := tx.Exec(`INSERT INTO mon_check_hour VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT DO UPDATE SET asked=asked+excluded.asked, good=good+excluded.good, covered=covered+excluded.covered, down=down+excluded.down,
				name=name+excluded.name, connect=connect+excluded.connect, encrypt=encrypt+excluded.encrypt, wait=wait+excluded.wait, read=read+excluded.read, total=total+excluded.total, slowest=max(slowest,excluded.slowest)`,
				r.id, r.at, h.asked, h.good, h.covered, h.down, h.name, h.connect, h.encrypt, h.wait, h.read, h.total, h.slowest); err != nil {
				return err
			}
		}
		return nil
	})
}

// tidy forgets removed checks and very old results.
func (x *checks) tidy(ctx context.Context) error {
	now := x.m.now()
	gone := []string{}
	x.mu.Lock()
	for id, r := range x.list {
		if r.removed != "" && now.Sub(core.ParseTime(r.removed)) > removedKept {
			gone = append(gone, id)
			delete(x.list, id)
		}
	}
	x.mu.Unlock()
	for _, id := range gone {
		if err := x.m.k.Tx(ctx, func(tx *sql.Tx) error { _, err := tx.Exec(`DELETE FROM mon_check WHERE id=?`, id); return err }); err != nil {
			return err
		}
		for _, q := range []string{`DELETE FROM mon_check_hour WHERE id=?`, `DELETE FROM mon_check_fail WHERE id=?`} {
			if _, err := x.m.k.Volatile.Exec(ctx, q, id); err != nil {
				return err
			}
		}
	}
	if _, err := x.m.k.Volatile.Exec(ctx, `DELETE FROM mon_check_hour WHERE at < ?`, now.Add(-resultsKept).Unix()); err != nil {
		return err
	}
	_, err := x.m.k.Volatile.Exec(ctx, `DELETE FROM mon_check_fail WHERE ended <> '' AND ended < ?`, core.FormatTime(now.Add(-resultsKept)))
	return err
}

// ---- actions -----------------------------------------------------------------------

// calm keeps the trial from becoming a tool that searches foreign networks.
func (x *checks) calm(c *core.Ctx) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	now := x.m.now()
	l := slices.DeleteFunc(x.tries[c.Person.ID], func(t time.Time) bool { return now.Sub(t) > time.Minute })
	if len(l) >= triesAMinute {
		return fault.New(429, "MON-CHECK-BUSY", "These are too many trials at once.", "Wait a minute.").With("afterMs", 60_000)
	}
	x.tries[c.Person.ID] = append(l, now)
	return nil
}

// examine checks a question of a person and completes it.
func (x *checks) examine(c *core.Ctx, in *Check) error {
	in.Target, in.Name, in.Expect = strings.TrimSpace(in.Target), strings.TrimSpace(in.Name), strings.TrimSpace(in.Expect)
	if in.Kind == "" {
		in.Kind = ask.Web
	}
	if in.Every == 0 {
		in.Every = 60
	}
	if in.Kind == ask.Certificate && in.Port == 0 {
		in.Port = 443
	}
	if in.Kind == ask.Web || in.Kind == ask.Name {
		in.Port = 0
	}
	if in.Kind == ask.Port || in.Kind == ask.Certificate {
		in.Expect = ""
	}
	if in.Every < 30 || in.Every > 3600 {
		return fault.Invalid("everySeconds", "Choose between 30 seconds and 1 hour.")
	}
	switch in.From {
	case "", "here":
		in.From = "here"
	case "server", "outside":
		return fault.Invalid("from", "Another place cannot ask yet. Use a service outside that watches the sign of life.")
	default:
		return fault.Invalid("from", "Choose this server.")
	}
	if len([]rune(in.Name)) > 80 || strings.ContainsFunc(in.Name, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		return fault.Invalid("name", "Use at most 80 characters.")
	}
	if err := ask.Check(in.question()); err != nil {
		return err
	}
	if in.Name == "" {
		in.Name = open(in.Target)
		if in.Kind == ask.Port {
			in.Name += ":" + strconv.Itoa(in.Port)
		}
		if r := []rune(in.Name); len(r) > 80 {
			in.Name = string(r[:79]) + "…"
		}
	}
	if in.Project != "" {
		if _, there := x.m.k.Places(c, c.Person, core.Object{Kind: "project", ID: in.Project}); !there || !c.MayIn(checkRight, in.Project) {
			return fault.Invalid("project", "Choose one of your projects.")
		}
	} else if !c.MayAll(checkRight) {
		return fault.Invalid("project", "Choose one of your projects.")
	}
	if in.Inner && !c.MayAll(innerRight) {
		return fault.Forbidden(innerRight)
	}
	return nil
}

// open is the part of an address that may stand in messages and lists. What
// follows a question mark is often a key.
func open(target string) string {
	if i := strings.IndexAny(target, "?#"); i >= 0 {
		return target[:i]
	}
	return target
}

func (x *checks) room(except string) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	n := 0
	for id, r := range x.list {
		if r.removed == "" && id != except {
			n++
		}
	}
	if n >= mostChecks {
		return fault.New(409, "MON-CHECKS-FULL", "There are already 100 checks.", "Delete one that nobody needs.")
	}
	return nil
}

func (x *checks) save(c *core.Ctx, in Check) (Check, error) {
	if in.ID != "" {
		x.mu.Lock()
		r := x.list[in.ID]
		if r == nil || r.removed != "" {
			x.mu.Unlock()
			return in, fault.NotFound()
		}
		o, inner := r.object(), r.Inner
		in.Paused = r.Paused
		x.mu.Unlock()
		if !c.MayAt(checkRight, o) {
			return in, fault.NotFound()
		}
		if inner && !c.MayAll(innerRight) {
			return in, fault.Forbidden(innerRight)
		}
	}
	if err := x.examine(c, &in); err != nil {
		return in, err
	}
	if err := x.room(in.ID); err != nil {
		return in, err
	}
	fresh := in.ID == ""
	if fresh {
		in.ID = core.NewID()
	}
	in.by = c.Person.ID
	c.Target = in.object()
	c.Note("kind", in.Kind)
	c.Note("everySeconds", in.Every)
	c.Note("inner", in.Inner)
	r := &running{Check: in, state: checkNew, hour: map[int64]*checkHour{}}
	if err := x.store(c, r); err != nil {
		return in, err
	}
	x.mu.Lock()
	old := x.list[in.ID]
	if old != nil && old.Target == in.Target && old.Kind == in.Kind && old.Port == in.Port {
		old.Check = in // the results still belong to it
		old.next = time.Time{}
		x.mu.Unlock()
		return in, nil
	}
	x.list[in.ID] = r
	x.mu.Unlock()
	if old != nil {
		// Results of another address would be a lie about this one.
		for _, q := range []string{`DELETE FROM mon_check_hour WHERE id=?`, `DELETE FROM mon_check_fail WHERE id=?`} {
			if _, err := x.m.k.Volatile.Exec(c, q, in.ID); err != nil {
				return in, err
			}
		}
	}
	return in, nil
}

func (x *checks) store(ctx context.Context, r *running) error {
	return x.m.k.Tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO mon_check VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT DO UPDATE SET name=excluded.name, kind=excluded.kind, target=excluded.target, port=excluded.port, expect=excluded.expect,
			every=excluded.every, project=excluded.project, inner_too=excluded.inner_too, paused=excluded.paused, by=excluded.by, at=excluded.at, removed=excluded.removed`,
			r.ID, r.Name, r.Kind, r.Target, r.Port, r.Expect, r.Every, r.Project, r.Inner, r.Paused, r.by, core.FormatTime(x.m.now()), r.removed)
		return err
	})
}

// change pauses, removes or brings back.
func (x *checks) change(c *core.Ctx, id string, fn func(*running)) error {
	x.mu.Lock()
	r := x.list[id]
	if r == nil {
		x.mu.Unlock()
		return fault.NotFound()
	}
	n := *r
	fn(&n)
	x.mu.Unlock()
	if err := x.store(c, &n); err != nil {
		return err
	}
	x.mu.Lock()
	r.Paused, r.removed = n.Paused, n.removed
	off := r.Paused || r.removed != ""
	wasDown, since := r.state == checkDown, r.since
	// Time without questions is a gap, and nothing is known afterwards.
	r.state, r.since, r.heard, r.next, r.why = checkNew, x.m.now(), time.Time{}, time.Time{}, nil
	x.mu.Unlock()
	if off && wasDown {
		_, err := x.m.k.Volatile.Exec(c, `UPDATE mon_check_fail SET ended=? WHERE id=? AND began=?`, core.FormatTime(x.m.now()), id, core.FormatTime(since))
		return err
	}
	return nil
}

// Availability of a period. Percent is cut and never rounded up.
type Availability struct {
	Month   string `json:"month,omitempty"`  // 2026-05
	Percent Maybe  `json:"percent,omitzero"` // left out if nothing is known
	DownMs  int64  `json:"downMs"`
	// GapMs is the time in which nobody asked, for example because the server
	// itself was down.
	GapMs int64 `json:"gapMs"`
}

func availability(covered, down, whole float64) Availability {
	a := Availability{Percent: unknownValue, DownMs: int64(down * 1000), GapMs: int64(max(0, whole-covered) * 1000)}
	if covered >= 60 {
		a.Percent = Maybe(math.Floor(10000*(1-min(down, covered)/covered)) / 100)
		if down > 0 && a.Percent == 100 {
			a.Percent = 99.99
		}
	}
	return a
}

type checkRow struct {
	Check
	State  string       `json:"state"`
	Since  string       `json:"since,omitempty"`
	Last   *Result      `json:"last,omitempty"`
	Recent []float64    `json:"recent"` // milliseconds, -1 for a failure
	Notice *fault.Fault `json:"notice,omitempty"`
	May    bool         `json:"may"` // change it
}

type checksOut struct {
	List    []checkRow `json:"list"`
	Suggest []Suggest  `json:"suggestions"`
	Most    int        `json:"most"`
	// Network: everything outside fails at the same time, so the connection of
	// this server is the more likely cause.
	Network bool `json:"network"`
	Inner   bool `json:"mayInner"`
}

type Suggest struct {
	Name    string `json:"name"`
	Target  string `json:"target"`
	Project string `json:"project"`
}

func (x *checks) row(c *core.Ctx, r *running) checkRow {
	o := checkRow{Check: r.Check, State: r.state, Last: r.last, Recent: []float64{}, May: !r.Inner || c.MayAll(innerRight)}
	if !r.since.IsZero() {
		o.Since = core.FormatTime(r.since)
	}
	if r.Paused {
		o.State = checkPaused
	}
	for _, p := range r.recent {
		v := math.Round(p.Total*10) / 10
		if !p.OK {
			v = -1
		}
		o.Recent = append(o.Recent, v)
	}
	o.Notice = r.why
	if r.state == checkDown && r.last != nil && r.last.Reason == ask.Robots {
		o.Notice = fault.Spec("MON-13-E1").WithStatus(200)
	}
	return o
}

// network tells whether all checks that lead outside fail.
func (x *checks) network() bool {
	n := 0
	for _, r := range x.list {
		if r.removed != "" || r.Paused || r.Inner || r.state != checkUp && r.state != checkDown {
			continue
		}
		if r.state == checkUp || r.last == nil || !slices.Contains([]string{ask.NoName, ask.Timeout, ask.Unreachable}, r.last.Reason) {
			return false
		}
		n++
	}
	return n >= 2
}

func (x *checks) page(c *core.Ctx) checksOut {
	out := checksOut{List: []checkRow{}, Suggest: []Suggest{}, Most: mostChecks, Inner: c.MayAll(innerRight)}
	x.mu.Lock()
	asked := map[string]bool{}
	for _, r := range x.list {
		if r.removed != "" {
			continue
		}
		asked[strings.ToLower(hostOf(r.Target))] = true
		if c.MayAt(checkRight, r.object()) {
			out.List = append(out.List, x.row(c, r))
		}
	}
	out.Network = x.network()
	x.mu.Unlock()
	rank := map[string]int{checkDown: 0, checkUnknown: 1, checkNew: 2, checkUp: 3, checkPaused: 4}
	slices.SortFunc(out.List, func(a, b checkRow) int {
		if d := rank[a.State] - rank[b.State]; d != 0 {
			return d
		}
		return strings.Compare(a.Name+a.ID, b.Name+b.ID)
	})
	for _, o := range x.m.k.Listed(c, "address") {
		if len(out.Suggest) >= 10 {
			break
		}
		t := "https://" + o.Name + "/"
		if !asked[strings.ToLower(o.Name)] && c.MayAt("domains.read", o) && (o.Project == "" && c.MayAll(checkRight) || o.Project != "" && c.MayIn(checkRight, o.Project)) && ask.Check(ask.In{Kind: ask.Web, Target: t}) == nil {
			out.Suggest = append(out.Suggest, Suggest{Name: o.Name, Target: t, Project: o.Project})
		}
	}
	return out
}

func hostOf(target string) string {
	if _, rest, ok := strings.Cut(target, "://"); ok {
		target, _, _ = strings.Cut(rest, "/")
	}
	return target
}

// Failure is a confirmed one.
type Failure struct {
	Began  string `json:"began"`
	Ended  string `json:"ended,omitempty"`
	Reason string `json:"reason"`
	Status int    `json:"status,omitempty"`
}

// HourOf is the average of an hour in milliseconds: [time, name, connect,
// encrypt, wait, read, slowest]. All are -1 if it never answered.
type HourOf [7]Maybe

type checkOut struct {
	checkRow
	Months   []Availability `json:"months"` // newest first
	Period   Availability   `json:"period"`
	Hours    []HourOf       `json:"hours"`
	Failures []Failure      `json:"failures"`
}

func (x *checks) get(c *core.Ctx, id string, days int) (checkOut, error) {
	out := checkOut{Months: []Availability{}, Hours: []HourOf{}, Failures: []Failure{}}
	if days == 0 {
		days = 7
	}
	if days < 1 || days > 90 {
		return out, fault.Invalid("days", "Choose between 1 and 90 days.")
	}
	x.mu.Lock()
	r := x.list[id]
	if r == nil || r.removed != "" {
		x.mu.Unlock()
		return out, fault.NotFound()
	}
	out.checkRow = x.row(c, r)
	x.mu.Unlock()
	if err := x.flush(c); err != nil {
		return out, err
	}
	now := x.m.now()
	rows, err := x.m.k.Volatile.Read().QueryContext(c, `SELECT at,asked,good,covered,down,name,connect,encrypt,wait,read,slowest FROM mon_check_hour WHERE id=? ORDER BY at`, id)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	type sum struct{ covered, down float64 }
	months := map[string]*sum{}
	var period sum
	first, from := int64(0), now.Add(-time.Duration(days)*24*time.Hour).Unix()
	for rows.Next() {
		var at int64
		var h checkHour
		if err := rows.Scan(&at, &h.asked, &h.good, &h.covered, &h.down, &h.name, &h.connect, &h.encrypt, &h.wait, &h.read, &h.slowest); err != nil {
			return out, err
		}
		if first == 0 {
			first = at
		}
		k := time.Unix(at, 0).UTC().Format("2006-01")
		if months[k] == nil {
			months[k] = &sum{}
		}
		months[k].covered, months[k].down = months[k].covered+h.covered, months[k].down+h.down
		if at < from {
			continue
		}
		period.covered, period.down = period.covered+h.covered, period.down+h.down
		n := float64(h.good)
		if n == 0 { // it never answered in this hour
			out.Hours = append(out.Hours, HourOf{Maybe(at * 1000), -1, -1, -1, -1, -1, -1})
			continue
		}
		out.Hours = append(out.Hours, HourOf{Maybe(at * 1000), Maybe(h.name / n), Maybe(h.connect / n), Maybe(h.encrypt / n), Maybe(h.wait / n), Maybe(h.read / n), Maybe(h.slowest)})
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	out.Period = availability(period.covered, period.down, now.Sub(time.Unix(max(first, from), 0)).Seconds())
	if first == 0 {
		out.Period.GapMs = 0
	}
	for k, s := range months {
		begin, _ := time.Parse("2006-01", k)
		end := begin.AddDate(0, 1, 0)
		if f := time.Unix(first, 0); f.After(begin) {
			begin = f
		}
		if now.Before(end) {
			end = now
		}
		a := availability(s.covered, s.down, end.Sub(begin).Seconds())
		a.Month = k
		out.Months = append(out.Months, a)
	}
	slices.SortFunc(out.Months, func(a, b Availability) int { return strings.Compare(b.Month, a.Month) })
	fails, err := x.m.k.Volatile.Read().QueryContext(c, `SELECT began,ended,reason,status FROM mon_check_fail WHERE id=? ORDER BY began DESC LIMIT 50`, id)
	if err != nil {
		return out, err
	}
	defer fails.Close()
	for fails.Next() {
		var f Failure
		if err := fails.Scan(&f.Began, &f.Ended, &f.Reason, &f.Status); err != nil {
			return out, err
		}
		out.Failures = append(out.Failures, f)
	}
	return out, fails.Err()
}

var reasonWords = map[string]string{
	ask.BadName: "The name does not exist.", ask.NoName: "The name could not be looked up.", ask.Refused: "Nobody listens there.", ask.Timeout: "There was no answer in time.", ask.Unreachable: "There is no way to it.",
	ask.BadCert: "The certificate is not valid.", ask.BadStatus: "The answer is an error.", ask.Robots: "The page refuses this check, probably as a protection against robots.", ask.SignIn: "A sign-in is needed.",
	ask.BadContent: "The expected content is missing.", ask.Inside: "It leads to a place that this check may not ask.", ask.Loop: "It passes on in a circle.", ask.Broken: "The answer was not complete.", endsReason: "The certificate ends within 14 days.",
}

// troubles are the addresses that do not answer, for the alerts.
func (x *checks) troubles() []Trouble {
	x.mu.Lock()
	defer x.mu.Unlock()
	out := []Trouble{}
	network := x.network()
	for _, r := range x.list {
		if r.state != checkDown || r.Paused || r.removed != "" || r.last == nil {
			continue
		}
		t := Trouble{Rule: "address-does-not-answer", Object: r.object(), Value: float64(r.last.Status), Detail: reasonWords[r.last.Reason], Since: r.since}
		if network {
			t.Detail = "All checks fail, so the connection of this server is the more likely cause."
		}
		out = append(out, t)
	}
	return out
}
