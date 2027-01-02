package aut

import (
	"context"
	"database/sql"
	"fmt"
	"hash/fnv"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/aut/when"
	worker "github.com/nova-desktop/nova/internal/worker/aut"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
)

var (
	// grace is how late a time may be before it counts as missed. A restart of
	// Core is shorter.
	grace = 5 * time.Minute
	// patience is how long low work waits for a busy server.
	patience = 10 * time.Minute
	// silence is how long a worker may not answer before a run counts as
	// interrupted.
	silence = 5 * time.Minute
	again   = 2 * time.Second
	pause   = 30 * time.Second // before the second attempt
)

const (
	longest   = 30 * time.Minute // between two attempts
	catchUp   = 20               // missed times that are made up for one by one
	mostTimes = 1000             // that are counted after a long absence
	heavy     = 1.5              // programs that want to run, for each core
)

// item is a schedule in memory. m.mu guards all of it.
type item struct {
	s    Schedule
	rule *when.Expr
	zone *time.Location
	next time.Time // the next planned time, without the delay of chance
	live *live
	// queue waits for the end of live.
	queue []*Run
	last  *Run   // the last one that counts
	usual int64  // the median of the last good runs
	good  int    // how many of them there are, up to 20
	held  string // why it does not run although it is not paused
	since time.Time
	// skipped is the record that counts the times that fell into live.
	skipped *Run
}

// live is a run that is not over.
type live struct {
	run  Run // guarded by m.mu
	x    *item
	ctx  context.Context // ends when it shall stop
	quit context.CancelFunc
	halt string // who or what ends it: person, overlap, owner, schedule
	done chan struct{}
}

func (l *live) name(attempt int) string {
	return fmt.Sprintf("aut-%s-%st%d", l.run.Schedule, l.run.ID, attempt)
}

// delay is the part of chance: always the same for one time, so that what is
// shown is what happens.
func delay(s *Schedule, planned time.Time) time.Duration {
	if s.Spread == 0 || planned.IsZero() {
		return 0
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(s.ID + at(planned)))
	return time.Duration(h.Sum64()%uint64(s.Spread+1)) * time.Second //nolint:gosec // a few hours
}

func (x *item) active() bool { return !x.s.Paused && x.s.Removed == "" && x.rule != nil }

// plan sets the next time after t.
func (x *item) plan(t time.Time) {
	x.next = time.Time{}
	if x.active() && !x.rule.Start {
		x.next = x.rule.Next(t, x.zone)
	}
}

func (m *Module) poke() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func (m *Module) loop(ctx context.Context) {
	for {
		// The clock can be set, and a laptop can sleep: no long trust.
		t := time.NewTimer(min(m.tick(ctx), 20*time.Second))
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-m.wake:
			t.Stop()
		case <-t.C:
		}
	}
}

// tick starts everything whose time has come and tells how long nothing else
// is due.
func (m *Module) tick(ctx context.Context) time.Duration {
	now := m.now()
	soon := now.Add(time.Hour)
	var due []*item
	m.mu.Lock()
	for _, x := range m.all {
		if x.next.IsZero() || !x.active() {
			continue
		}
		if t := x.next.Add(delay(&x.s, x.next)); !t.After(now) {
			due = append(due, x)
		} else if t.Before(soon) {
			soon = t
		}
	}
	m.mu.Unlock()
	slices.SortFunc(due, func(a, b *item) int { return a.next.Compare(b.next) })
	for _, x := range due {
		if err := m.due(ctx, x, now); err != nil {
			m.k.Log.Error("a schedule could not be started", "schedule", x.s.ID, "err", err)
			return again
		}
	}
	if len(due) > 0 {
		return 0 // the next times of these are known only now
	}
	return max(0, soon.Sub(m.now()))
}

func newRun(s *Schedule, planned time.Time) *Run {
	d := s.Draft
	return &Run{ID: core.NewID(), Schedule: s.ID, State: Planned, Planned: at(planned), Owner: s.Owner, Counts: true, Attempts: []Attempt{}, Last: []string{}, draft: &d}
}

func closed(r *Run, state string, now time.Time, why *fault.Fault) *Run {
	r.State, r.Ended, r.Error, r.Waits, r.Until = state, at(now), why, "", ""
	return r
}

func missed(n int) *fault.Fault {
	return fault.New(409, "AUT-MISSED", "It did not run at "+count(n, "planned time")+", because NOVA or the server was off.", "Run it by hand if it matters.")
}

// due handles one schedule whose time has come. Its next time and its run are
// written in one step, so that no time is used twice or lost.
func (m *Module) due(ctx context.Context, x *item, now time.Time) error {
	held, _ := m.holds(ctx, m.copyOf(x))
	if held == heldUnknown {
		return unknownOwner()
	}
	m.mu.Lock()
	if x.next.IsZero() || !x.active() {
		m.mu.Unlock()
		return nil
	}
	s, t := x.s, x.next
	var times []time.Time
	for ; !t.IsZero() && !t.Add(delay(&s, t)).After(now) && len(times) < mostTimes; t = x.rule.Next(t, x.zone) {
		times = append(times, t)
	}
	if !t.IsZero() && !t.After(now) && len(times) == mostTimes {
		t = x.rule.Next(now, x.zone)
	}
	if len(times) == 0 {
		m.mu.Unlock()
		return nil
	}
	m.mu.Unlock()

	var records, runs []*Run
	end := len(times) - 1
	fresh := now.Sub(times[end].Add(delay(&s, times[end]))) <= grace
	old := times
	if fresh {
		old = times[:end]
	}
	switch {
	case held != "":
		if m.hold(x, held) {
			records = append(records, closed(newRun(&s, times[end]), Skipped, now, heldFault(held)))
		}
		fresh, old = false, nil
	case len(old) > 0:
		lost := old
		if s.Missed == missedAll {
			for _, t := range old[max(0, len(old)-catchUp):] {
				r := newRun(&s, t)
				r.Late, r.Times = true, 1
				runs = append(runs, r)
			}
			lost = old[:max(0, len(old)-catchUp)]
		} else if s.Missed == missedOnce && !fresh {
			r := newRun(&s, old[len(old)-1])
			r.Late, r.Times = true, len(old)
			runs, lost = append(runs, r), nil
		}
		if len(lost) > 0 {
			r := closed(newRun(&s, lost[len(lost)-1]), Missed, now, missed(len(lost)))
			r.Times = len(lost)
			records = append(records, r)
		}
	}
	if fresh {
		runs = append(runs, newRun(&s, times[end]))
	}
	return m.begin(ctx, x, t, records, runs)
}

// begin stores the next time and the runs, and starts or queues them. Several
// runs at once are those that are made up for; they follow each other.
func (m *Module) begin(ctx context.Context, x *item, next time.Time, records, runs []*Run) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	var start, queue []*Run
	var count *Run
	end := false
	for i, r := range runs {
		switch {
		case x.live == nil && len(start) == 0:
			start = append(start, r)
		case i > 0 || r.Late || x.s.Limits.Overlap != overlapSkip && len(x.queue) == 0:
			r.Waits = "overlap"
			queue = append(queue, r)
			end = end || i == 0 && x.s.Limits.Overlap == overlapEnd
		default:
			if x.skipped != nil {
				c := *x.skipped
				count = &c
				count.Times++
				count.Ended = at(now)
			} else {
				count = closed(r, Skipped, now, fault.New(409, "AUT-STILL-RUNS", "The run before was not finished.", "Give it less work, more time between two runs, or let the next one wait."))
				count.Times = 1
			}
			records = append(records, count)
		}
	}
	if err := m.k.Tx(ctx, func(tx *sql.Tx) error {
		if err := put(tx, &x.s, next); err != nil {
			return err
		}
		for _, r := range slices.Concat(records, start, queue) {
			if err := putRun(tx, r); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	x.next = next
	x.queue = append(x.queue, queue...)
	if count != nil {
		x.skipped = count
	}
	for _, r := range records {
		if r.State == Missed {
			x.last = r
		}
		m.tell(x, r)
	}
	for _, r := range start {
		m.launch(x, r)
	}
	if end && x.live != nil {
		m.halt(x.live, "overlap")
	}
	m.poke()
	m.change()
	return nil
}

// launch carries a run out. The caller holds the lock, and nothing else of the
// schedule runs.
func (m *Module) launch(x *item, r *Run) *live {
	l := &live{run: *r, x: x, done: make(chan struct{})}
	l.ctx, l.quit = context.WithCancel(context.Background())
	x.live, x.skipped = l, nil
	m.k.Go(func(ctx context.Context) {
		stop := context.AfterFunc(ctx, l.quit)
		defer stop()
		defer l.quit()
		m.carry(ctx, l)
	})
	return l
}

// halt ends a run. The caller holds the lock.
func (m *Module) halt(l *live, by string) {
	if l.halt == "" {
		l.halt = by
		l.quit()
	}
}

func (m *Module) edit(l *live, fn func(r *Run)) Run {
	m.mu.Lock()
	defer m.mu.Unlock()
	fn(&l.run)
	m.change()
	return l.run
}

func (m *Module) keepRun(ctx context.Context, r Run) {
	if err := m.saveRun(ctx, &r); err != nil {
		m.k.Log.Error("a run could not be recorded", "run", r.ID, "err", err)
	}
}

// carry does all attempts of a run. It returns without an end when Core ends;
// the next start goes on with it.
func (m *Module) carry(ctx context.Context, l *live) {
	m.mu.Lock()
	first := l.run
	m.mu.Unlock()
	n := len(first.Attempts)
	running := first.State == Running && n > 0 && first.Attempts[n-1].Ended == ""
	if running {
		m.mu.Lock()
		m.busy++
		m.mu.Unlock()
	}
	if first.State == Retrying {
		if until := core.ParseTime(first.Until); !m.sleep(l, until.Sub(m.now())) {
			m.finish(ctx, l, Stopped, nil)
			return
		}
	}
	for {
		if !running {
			if !m.room(l, first.By != "") {
				m.finish(ctx, l, Stopped, nil)
				return
			}
			n++
		}
		f := m.attempt(ctx, l, n, running)
		m.leave()
		running = false
		if ctx.Err() != nil {
			return
		}
		m.mu.Lock()
		halt := l.halt
		m.mu.Unlock()
		if halt != "" && f != nil { // it may have been faster than the stop
			m.finish(ctx, l, Stopped, nil)
			return
		}
		if f == nil {
			m.finish(ctx, l, Succeeded, nil)
			return
		}
		switch {
		case f.Code == "AUT-INTERRUPTED":
			m.finish(ctx, l, Interrupted, f)
			return
		case f.Code == "AUT-HELD":
			m.finish(ctx, l, Skipped, f)
			return
		}
		limits := first.draft.Limits
		if n > limits.Retries || !limits.Repeatable {
			m.finish(ctx, l, Failed, f)
			return
		}
		wait := backoff(n)
		r := m.edit(l, func(r *Run) {
			r.State, r.Waits, r.Until, r.Error = Retrying, "retry", at(m.now().Add(wait)), f
		})
		m.keepRun(ctx, r)
		if !m.sleep(l, wait) {
			if ctx.Err() == nil {
				m.finish(ctx, l, Stopped, nil)
			}
			return
		}
	}
}

// backoff grows and contains a little chance, so that many jobs do not knock
// over what has just recovered.
func backoff(attempt int) time.Duration {
	d := min(pause<<(min(attempt, 10)-1), longest)
	return time.Duration(float64(d) * (0.8 + 0.4*rand.Float64())) //nolint:gosec // no secret
}

func (m *Module) sleep(l *live, d time.Duration) bool {
	t := time.NewTimer(max(0, d))
	defer t.Stop()
	select {
	case <-l.ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// room waits until the server may do this too: not too many at the same time,
// and low work not while it is busy. Work that a person started begins at
// once. Every true needs a leave.
func (m *Module) room(l *live, hand bool) bool {
	began := time.Now()
	ticket := new(int)
	m.mu.Lock()
	m.line = append(m.line, ticket)
	m.mu.Unlock()
	out := func() { m.line = slices.DeleteFunc(m.line, func(t *int) bool { return t == ticket }) }
	for {
		why := ""
		m.mu.Lock()
		switch {
		case l.ctx.Err() != nil:
			out()
			m.mu.Unlock()
			return false
		case hand:
		case m.busy >= m.k.Settings.Int(setParallel) || m.line[0] != ticket:
			why = "room"
		case l.run.draft.Limits.Priority == "low" && m.loaded() && time.Since(began) < patience:
			why = "load"
		}
		if why == "" {
			out()
			m.busy++
			l.run.Waits = ""
			m.mu.Unlock()
			return true
		}
		if why == "load" { // others may be more important
			out()
			m.line = append(m.line, ticket)
		}
		if l.run.Waits != why {
			l.run.Waits = why
			m.change()
		}
		m.mu.Unlock()
		if !m.sleep(l, min(500*time.Millisecond, patience/4)) && l.ctx.Err() == nil {
			return false
		}
	}
}

func (m *Module) leave() { m.mu.Lock(); m.busy--; m.mu.Unlock() }

func interrupted() *fault.Fault {
	return fault.New(409, "AUT-INTERRUPTED", "The run was cut off, because the server or its session ended. It did not fail by itself.", "Look at what it has done already, then decide whether to run it again.")
}

func unknownOwner() *fault.Fault {
	return fault.New(503, "AUT-OWNER-UNKNOWN", "NOVA could not find out whether its owner may still do this.", "It is tried again in a moment.")
}

func heldFault(held string) *fault.Fault {
	f := fault.New(409, "AUT-HELD", "", "")
	switch held {
	case HeldOwner:
		f.Message, f.Next = "It did not run, because the person whom it belongs to has no access any more.", "Somebody else can take it over by saving it."
	case HeldRights:
		f.Message, f.Next = "It did not run, because the person whom it belongs to may not do this any more.", "Give them the right again, or let somebody else take it over."
	default:
		f.Message, f.Next = "It did not run, because its project rests or is gone.", "Wake the project up, or remove the schedule."
	}
	return f.With("held", held)
}

// attempt starts the work once, or finds the running one again, and returns
// when it is over. nil means success.
func (m *Module) attempt(ctx context.Context, l *live, n int, resumed bool) *fault.Fault {
	m.mu.Lock()
	run := l.run
	m.mu.Unlock()
	d := run.draft
	if d.What.Kind == Nova {
		return m.does(ctx, l, resumed)
	}
	// The system's own means end work that is too long. This one is only for
	// the case that a worker never answers again.
	bound, cancel := context.WithTimeout(ctx, time.Duration(d.Limits.Seconds)*time.Second+silence+time.Minute)
	defer cancel()
	name := l.name(n)
	var c *core.Ctx
	if resumed {
		// A run that has begun is followed to its end whoever owns it; sweep
		// stops those whose owner has lost the right.
		c = m.k.System(bound, "automation.run", "AUT-01")
	} else {
		x, w, held, err := m.ready(bound, &run)
		if held != "" {
			return heldFault(held)
		}
		if err != nil {
			m.edit(l, func(r *Run) {
				r.Attempts = append(slices.Clip(r.Attempts), Attempt{Began: at(m.now()), Ended: at(m.now()), Code: -1})
			})
			return fault.From(err)
		}
		c, w.Run, run.Account = x, name, x.Person.Account
		r := m.edit(l, func(r *Run) {
			now := at(m.now())
			if r.Began == "" {
				r.Began = now
			}
			r.State, r.Account, r.Waits, r.Until, r.Error = Running, run.Account, "", "", nil
			r.Attempts = append(slices.Clip(r.Attempts), Attempt{Began: now})
		})
		m.keepRun(ctx, r) // before it begins, so that something is left
		if _, err := core.Call[worker.State](c, c.WorkerOf(run.Account), "aut.start", w); err != nil && ctx.Err() == nil {
			if f := fault.From(err); f.Code != "UNAVAILABLE" {
				m.edit(l, func(r *Run) { a := &r.Attempts[len(r.Attempts)-1]; a.Ended, a.Code = at(m.now()), -1 })
				return f
			}
			// It may have begun: the questions below find out.
		}
	}
	part := c.WorkerOf(run.Account)
	heard, told := time.Now(), false
	for {
		if l.ctx.Err() != nil && ctx.Err() == nil && !told {
			if _, err := core.Call[worker.State](c, part, "aut.stop", worker.RunIn{Run: name}); err == nil {
				told = true
			}
		}
		wait, stop := context.WithCancel(bound)
		off := func() bool { return true }
		if !told {
			off = context.AfterFunc(l.ctx, stop) // a stop does not wait for the answer
		}
		s, err := core.Call[worker.State](c.With(wait), part, "aut.wait", worker.RunIn{Run: name})
		off()
		stop()
		switch {
		case ctx.Err() != nil:
			return nil
		case err == nil && s.Running:
			heard = time.Now()
			continue
		case err == nil && !s.Known:
			return m.ended(l, d, worker.State{Reason: unit.ByLoss})
		case err == nil:
			return m.ended(l, d, s)
		case bound.Err() != nil || time.Since(heard) > silence:
			return m.ended(l, d, worker.State{Reason: unit.ByLoss})
		}
		if l.ctx.Err() == nil || told {
			select {
			case <-ctx.Done():
			case <-time.After(again):
			}
		}
	}
}

// ended writes down what the worker says about an attempt and judges it.
func (m *Module) ended(l *live, d *Draft, s worker.State) *fault.Fault {
	f := judge(d, s)
	m.edit(l, func(r *Run) {
		a := &r.Attempts[len(r.Attempts)-1]
		if s.Started != "" {
			a.Began = s.Started
		}
		if a.Ended = s.Ended; a.Ended == "" {
			a.Ended = at(m.now())
		}
		a.Code = s.Code
		if f != nil {
			a.Error = f.Message
		}
		r.Ms = max(0, core.ParseTime(a.Ended).Sub(core.ParseTime(a.Began)).Milliseconds())
		r.Code, r.CPUMs, r.Peak, r.Size, r.Cut, r.Left = s.Code, s.CPUMs, s.Peak, s.Size, s.Cut, s.Left
		r.Last = []string{}
		for _, t := range s.Last {
			if len(t) > 500 {
				t = t[:500]
			}
			r.Last = append(r.Last, finder.Text(t))
		}
	})
	return f
}

// judge decides whether an attempt was good: by its end, and by the words that
// must or must not appear.
func judge(d *Draft, s worker.State) *fault.Fault {
	switch s.Reason {
	case unit.ByLoss, unit.ByStop: // somebody's stop is known to the caller
		return interrupted()
	case unit.ByTime:
		f := fault.Spec("AUT-07-E1")
		f.Message = "The job was ended after " + span(d.Limits.Seconds) + "."
		f.Next = "Look at its last output. Give it more time if it was only slow."
		return f
	case unit.ByMemory:
		return fault.New(409, "AUT-MEMORY", "The system stopped it, because memory was used up.", "Give it less work at once, or a time at which less is running.")
	case unit.ByStart:
		return fault.New(409, "AUT-START", "It could not be started.", "Look at its output.").WithDetail(s.Detail)
	}
	if s.Code != 0 || s.Reason == unit.ByCrash {
		f := fault.New(409, "AUT-FAILED", "It ended with code "+fmt.Sprint(s.Code)+".", cause(s))
		if s.Code < 0 {
			f.Message = "It was ended by a signal."
		}
		return f.With("code", s.Code)
	}
	if w := d.Limits.MustNot; w != "" && slices.Contains(s.Seen, w) {
		return fault.New(409, "AUT-WORD", "It reported success, but “"+w+"” is in its output.", "Look at its output.")
	}
	if w := d.Limits.Must; w != "" && !slices.Contains(s.Seen, w) {
		return fault.New(409, "AUT-WORD", "It reported success, but “"+w+"” is not in its output.", "Look at its output.")
	}
	return nil
}

func span(seconds int) string {
	switch {
	case seconds%60 != 0 || seconds < 60:
		return count(seconds, "second")
	case seconds < 2*3600 || seconds%3600 != 0:
		return count(seconds/60, "minute")
	}
	return count(seconds/3600, "hour")
}

// finish writes the end of a run, compares it, tells others and lets the next
// one begin.
func (m *Module) finish(ctx context.Context, l *live, state string, f *fault.Fault) {
	if ctx.Err() != nil {
		return
	}
	m.mu.Lock()
	run, halt, id := l.run, l.halt, l.x.s.ID
	m.mu.Unlock()
	if state == Stopped {
		f = map[string]*fault.Fault{
			"overlap":  fault.New(409, "AUT-REPLACED", "It was ended, because the next run began.", "Give it more time between two runs."),
			"owner":    heldFault(HeldOwner),
			"schedule": fault.New(409, "AUT-REMOVED", "It was ended, because the schedule was removed.", ""),
		}[halt]
	}
	if n := len(run.Attempts); n > 0 && run.Attempts[n-1].Ended == "" {
		run.Attempts = slices.Clone(run.Attempts)
		run.Attempts[n-1].Ended = at(m.now())
	}
	closed(&run, state, m.now(), f)
	med, good := int64(0), -1
	if state == Succeeded {
		if old, err := m.numbers(ctx, id, 20); err != nil {
			m.k.Log.Warn("a run could not be compared", "err", err)
		} else {
			u := usual(old)
			run.Slow = len(old) >= 5 && run.Ms > 2*u && run.Ms-u > 5000
			old = append([]int64{run.Ms}, old...)
			old = old[:min(len(old), 20)]
			med, good = usual(old), len(old)
		}
	}
	m.keepRun(ctx, run)
	m.mu.Lock()
	x := l.x
	l.run = run
	x.live = nil
	if good >= 0 {
		x.usual, x.good = med, good
	}
	if run.Counts && (state != Stopped || halt == "overlap") && state != Skipped {
		x.last = &run
	}
	if state == Skipped && f != nil {
		x.held, _ = f.Data["held"].(string)
		x.since = m.now()
	}
	m.dirty[id] = true
	if len(x.queue) > 0 && x.s.Removed == "" {
		next := x.queue[0]
		x.queue = x.queue[1:]
		next.Waits = ""
		m.launch(x, next)
	}
	m.tell(x, &run)
	m.change()
	m.mu.Unlock()
	close(l.done)
	if run.Slow {
		m.slow(ctx, x, &run)
	}
}

// usual is the median.
func usual(l []int64) int64 {
	if len(l) == 0 {
		return 0
	}
	l = slices.Sorted(slices.Values(l))
	return l[len(l)/2]
}

// tell announces the end of a run.
func (m *Module) tell(x *item, r *Run) {
	d := core.Data{"schedule": x.s.ID, "run": r.ID, "result": r.State, "ms": r.Ms, "slow": r.Slow, "late": r.Late}
	if r.ByName != "" {
		d["by"] = r.ByName
	}
	if r.Error != nil {
		d["code"] = r.Error.Code
	}
	m.k.Emit("run.finished", x.s.object(), d)
}

// resume goes on with the runs of the last start of Core.
func (m *Module) resume(ctx context.Context) error {
	l, err := m.runs(ctx, `WHERE ended='' ORDER BY planned, id`)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	// What has begun comes before what waits.
	slices.SortStableFunc(l, func(a, b Run) int { return rank(a) - rank(b) })
	for i := range l {
		r := &l[i]
		x := m.all[r.Schedule]
		if x == nil || r.draft == nil || x.s.Removed != "" {
			_ = m.saveRun(ctx, closed(r, Interrupted, m.now(), interrupted()))
			continue
		}
		if x.live == nil {
			m.launch(x, r)
		} else {
			x.queue = append(x.queue, r)
		}
	}
	return nil
}

func rank(r Run) int { return slices.Index([]string{Running, Retrying, Planned}, r.State) }
