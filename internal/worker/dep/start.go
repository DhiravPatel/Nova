package dep

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/worker/prj"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// job is one program in a release: the server itself, a step, or a check.
type job struct {
	in      release.UnitIn
	kind    string
	title   string
	plan    release.Plan
	command string
	port    int
	values  map[string]string
	hand    *unit.Hand
	limit   time.Duration
}

func (j job) check() error {
	if err := errors.Join(checkUnit(j.in), j.plan.Check()); err != nil {
		var f *fault.Fault
		errors.As(err, &f)
		return f
	}
	if j.plan.Style != release.Folder {
		return fault.Invalid("style", "Only a release with a program of its own runs here.")
	}
	size := 0
	for n, v := range j.values {
		if size += len(n) + len(v); !release.Variable(n) || strings.ContainsRune(v, 0) || size > 1<<20 {
			return fault.Invalid("values", "A variable has a name of letters, digits and underscores.")
		}
	}
	return nil
}

// spec says how the program runs. What NOVA decides wins over the values of
// the person; the values that were handed over are never part of it.
func (m *Module) spec(v view, j job) (unit.Spec, error) {
	env := map[string]string{"LANG": "C.UTF-8", "NO_COLOR": "1", "NEXT_TELEMETRY_DISABLED": "1", "PYTHONUNBUFFERED": "1", "PYTHONDONTWRITEBYTECODE": "1"}
	for _, r := range j.plan.Runtimes {
		if r.Lang == "node" && (j.hand == nil || j.hand.Env["NODE_ENV"] == "" && j.hand.Files["NODE_ENV"] == "") {
			env["NODE_ENV"] = "production"
		}
	}
	if tz := os.Getenv("TZ"); tz != "" {
		env["TZ"] = tz
	}
	if j.hand != nil {
		for n := range env { // a value of the person counts more than a default
			if j.hand.Env[n] != "" {
				delete(env, n)
			}
		}
	}
	maps.Copy(env, j.values)
	path := []string{}
	for _, r := range j.plan.Runtimes {
		d, ok := m.runtimeDir(r.Lang, r.Version)
		if !ok {
			return unit.Spec{}, noRuntime(r.Lang, r.Version)
		}
		path = append(path, filepath.Join(d, "bin"))
	}
	env["HOME"], env["PATH"] = m.Home, strings.Join(append(path, "/usr/local/bin", "/usr/bin", "/bin"), ":")
	if u, err := user.Current(); err == nil {
		env["USER"], env["LOGNAME"] = u.Username, u.Username
	}
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		env["XDG_RUNTIME_DIR"] = d
	}
	if j.port > 0 {
		env["PORT"], env["HOST"], env["HOSTNAME"] = strconv.Itoa(j.port), "127.0.0.1", "127.0.0.1"
	}
	listens := j.port
	if j.kind != running {
		listens = 0 // it asks the program there and does not listen itself
	}
	return unit.Spec{ID: unitID(j.kind, j.in), Title: j.title, Dir: v.dir, Command: []string{"/bin/sh", "-c", j.command}, Env: env, Port: listens,
		Once: j.kind != running, Limit: j.limit, Memory: int64(j.plan.MemoryMB) << 20, Tasks: 2048, Hand: covered(j.hand)}, nil
}

// covered hides everything that is handed over in the output, not only what
// Core has named.
func covered(h *unit.Hand) *unit.Hand {
	if h == nil {
		return nil
	}
	c := *h
	c.Hide = slices.Clone(h.Hide)
	for _, l := range []map[string]string{h.Env, h.Files} {
		for _, v := range l {
			if !slices.Contains(c.Hide, v) {
				c.Hide = append(c.Hide, v)
			}
		}
	}
	slices.Sort(c.Hide)
	return &c
}

// begin starts a program in a release whose files are the ones with this
// digest, "" for the one that was noted while storing. Until it runs nobody
// can remove the release or change its files. ready is the last question
// before the start.
func (m *Module) begin(ctx context.Context, j job, digest string, ready func() error) error {
	defer m.lock("release " + j.in.Release)()
	v, err := m.see(ctx, j.in)
	if err != nil {
		return err
	}
	if err := m.prove(ctx, v, cmp.Or(digest, v.note.Digest)); err != nil {
		return err
	}
	s, err := m.spec(v, j)
	if err != nil {
		return err
	}
	if ready != nil {
		if err := ready(); err != nil {
			return err
		}
	}
	return m.launch(ctx, s)
}

func (m *Module) launch(ctx context.Context, s unit.Spec) error {
	_, err := m.Units.Start(ctx, s)
	if errors.Is(err, unit.ErrNoMemory) {
		return fault.New(409, "SCR-NO-MEMORY", "This account has no storage in memory, so a secret cannot be handed over as a file.", "Hand it over as a variable instead.")
	}
	return err
}

// state is a unit as Core sees it.
func (m *Module) state(in release.UnitIn) release.State {
	id := unitID(running, in)
	u := m.Units.State(id)
	s := release.State{App: in.App, Env: in.Env, Release: in.Release, Phase: u.Phase, Reason: u.Reason, Code: u.Code, Restarts: u.Restarts, Since: u.StartedAt, EndedAt: u.EndedAt, Unit: u.Unit}
	if p, err := m.Units.Spec(id); err == nil {
		s.Port = p.Port
	}
	for _, l := range u.Listen {
		s.Listen = append(s.Listen, l.Port)
	}
	slices.Sort(s.Listen)
	s.Listen = slices.Compact(s.Listen)
	if u.Running() {
		s.MemoryMB = int((unit.Used(u) + 1<<20 - 1) >> 20)
	}
	return s
}

// Start begins a release. If it runs already with the same port, nothing
// happens: nothing ever runs twice.
func (m *Module) Start(ctx context.Context, in release.StartIn) (release.State, error) {
	j := job{in: in.UnitIn, kind: running, title: "release " + in.Release, plan: in.Plan, command: in.Plan.Start, port: in.Port, values: in.Values, hand: in.Hand}
	if err := j.check(); err != nil {
		return release.State{}, err
	}
	if in.Port < 1024 || in.Port > 65535 {
		return release.State{}, fault.Invalid("port", "A port between 1024 and 65535 is needed.")
	}
	defer m.lock(unitID(running, in.UnitIn))()
	if s := m.state(in.UnitIn); s.Running() {
		if s.Port != in.Port {
			return s, fault.New(409, "DEP-RUNS", "This release runs already, on port "+strconv.Itoa(s.Port)+".", "Stop it first.").With("port", s.Port)
		}
		return s, nil
	}
	if in.Digest == "" {
		return release.State{}, changed()
	}
	err := m.begin(ctx, j, in.Digest, func() error {
		if t := prj.Look(in.Port); t != nil {
			return fault.New(409, "DEP-PORT", "Port "+strconv.Itoa(in.Port)+" is in use by another program.", "Try again; NOVA chooses another port.").With("port", in.Port).With("program", t.Program)
		}
		return nil
	})
	if err != nil && !errors.Is(err, unit.ErrRunning) {
		return release.State{}, err
	}
	return m.state(in.UnitIn), nil
}

// Stop asks a release to end and waits as long as its open requests may take.
// A step or a check that still runs in it ends as well.
func (m *Module) Stop(ctx context.Context, in release.UnitIn) (release.State, error) {
	if err := checkUnit(in); err != nil {
		return release.State{}, err
	}
	// Once begun, it is carried out, whether somebody waits for it or not.
	c, cancel := context.WithTimeout(context.WithoutCancel(ctx), in.Finish+time.Minute)
	defer cancel()
	for _, k := range []string{once, proof} {
		if id := unitID(k, in); m.Units.State(id).Running() {
			if _, err := m.Units.Stop(c, id); err != nil {
				return m.state(in), err
			}
		}
	}
	defer m.lock(unitID(running, in))()
	if !m.state(in).Running() {
		return m.state(in), nil
	}
	_, err := m.Units.StopWithin(c, unitID(running, in), in.Finish)
	return m.state(in), err
}

// States lists the releases of an application, or of all, that run or ran.
func (m *Module) States(app string) ([]release.State, error) {
	out, prefix := []release.State{}, ""
	if app != "" {
		if err := id(app); err != nil {
			return out, err
		}
		prefix = app + "-"
	}
	for _, n := range m.Units.List(prefix) {
		if kind, in, ok := ParseUnit(n); ok && kind == running {
			if s := m.state(in); s.Phase != "" {
				out = append(out, s)
			}
		}
	}
	return out, nil
}

// Watch sends the state of all releases now and after every change. Meanwhile
// it takes borrowed files away whose time is over.
func (m *Module) Watch(ctx context.Context, send func([]release.State) error) error {
	last, tidy := "", time.Time{}
	for {
		if m.Now().Sub(tidy) > 10*time.Minute {
			tidy = m.Now()
			m.tidy(ctx)
		}
		all, err := m.States("")
		if err != nil {
			return err
		}
		// Memory moves all the time and is no change by itself.
		quiet := slices.Clone(all)
		for i := range quiet {
			quiet[i].MemoryMB = 0
		}
		b, _ := json.Marshal(quiet)
		if string(b) != last {
			last = string(b)
			if err := send(all); err != nil {
				return err
			}
		}
		if wait(ctx, 400*time.Millisecond) != nil {
			return nil //nolint:nilerr // the caller has left, which is the usual end
		}
	}
}

func (m *Module) apps() []string {
	out := []string{}
	d, err := safefs.Open(safefs.Name(m.Root))
	if err != nil {
		return out
	}
	defer d.Close()
	_ = d.Each(func(e safefs.Entry) error {
		if e.Kind == safefs.Folder && id(string(e.Name)) == nil {
			out = append(out, string(e.Name))
		}
		return nil
	})
	slices.Sort(out)
	return out
}

func (m *Module) tidy(ctx context.Context) {
	for _, a := range m.apps() {
		if d, err := m.app(a, false); err == nil {
			m.sweep(ctx, a, d)
			d.Close()
		}
	}
}

// Log sends the output of a release and goes on with every new line.
func (m *Module) Log(ctx context.Context, in release.LogIn, send func([]unit.Line) error) error {
	if err := checkUnit(in.UnitIn); err != nil {
		return err
	}
	d, err := m.Units.Dir(unitID(running, in.UnitIn))
	if err != nil {
		return err
	}
	return unit.Follow(ctx, d, in.After, min(max(in.Limit, 1), 5000), send)
}

// ---- Steps that run once --------------------------------------------------------

const told = "told" // beside the state of a unit: its result reached the caller

var fullDisk = regexp.MustCompile(`(?i)no space left on device|ENOSPC|disk quota exceeded`)

func begins(s release.Step) string { return s.ID + ": " + s.Command }

// Once runs one command in a finished release, a single time for one call.
//
// If the same step still runs because Core or the worker has begun anew, the
// call joins it. If it ended meanwhile and nobody has heard the result, that
// result is told and nothing runs again. A caller who goes away ends the step.
func (m *Module) Once(ctx context.Context, in release.OnceIn, send func(release.News) error) error {
	j := job{in: in.UnitIn, kind: once, title: begins(in.Step), plan: in.Plan, command: in.Step.Command, values: in.Values, hand: in.Hand, limit: in.Limit}
	if err := j.check(); err != nil {
		return err
	}
	if err := in.Step.Check(); err != nil {
		return err
	}
	if in.Limit < time.Second || in.Limit > 4*time.Hour {
		return fault.Invalid("limit", "Choose 1 to 240 minutes.")
	}
	id := unitID(once, in.UnitIn)
	busy := fault.New(409, "DEP-STEP-RUNS", "Another step runs in this release at the moment.", "Wait until it has ended.")
	if !m.try("once " + id) {
		return busy
	}
	defer m.leave("once " + id)

	dir, err := m.Units.Dir(id)
	if err != nil {
		return err
	}
	old := m.Units.State(id)
	_, terr := os.Lstat(filepath.Join(dir, told))
	open := old.Phase != "" && errors.Is(terr, fs.ErrNotExist)
	same := false
	if s, err := m.Units.Spec(id); err == nil {
		same = s.Title == j.title
	}
	after := int64(0)
	switch {
	case old.Running() && !same:
		return busy
	case open && same: // joined, or told late: from the first line of this run
		after = m.beginning(dir)
	default:
		if l, err := unit.Tail(dir, 1); err == nil && len(l) > 0 {
			after = l[0].N
		}
		if err := os.Remove(filepath.Join(dir, told)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := m.begin(ctx, j, "", nil); errors.Is(err, unit.ErrRunning) {
			return busy
		} else if err != nil {
			return err
		}
	}
	if err := send(release.News{Begin: in.Step.ID}); err != nil {
		m.abandon(ctx, id)
		return err
	}
	st, full, err := m.follow(ctx, id, dir, in.Step.ID, after, send)
	if err != nil {
		m.abandon(ctx, id)
		return err
	}
	e := ending(st, full)
	e.Step = in.Step.ID
	if err := send(release.News{End: &e}); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, told), nil, 0o600)
}

func (m *Module) try(key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.busy == nil {
		m.busy = map[string]*sync.Mutex{}
	}
	l := m.busy[key]
	if l == nil {
		l = &sync.Mutex{}
		m.busy[key] = l
	}
	return l.TryLock()
}

func (m *Module) leave(key string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.busy[key].Unlock()
}

// abandon ends a step whose caller has gone away. When the worker itself is
// being ended, the step goes on; its own time limit still holds.
func (m *Module) abandon(ctx context.Context, id string) {
	time.Sleep(200 * time.Millisecond) // the signal may come a moment later
	if m.leaving.Load() {
		return
	}
	c, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	if _, err := m.Units.Stop(c, id); err != nil {
		return
	}
	// The one who wanted the result has gone: the next call begins anew.
	if dir, err := m.Units.Dir(id); err == nil {
		_ = os.WriteFile(filepath.Join(dir, told), nil, 0o600)
	}
}

// beginning is the number of the line before the present run.
func (m *Module) beginning(dir string) int64 {
	l, _ := unit.Tail(dir, 200_000)
	for _, x := range slices.Backward(l) {
		if x.S == "n" && x.T == "started" {
			return x.N - 1
		}
	}
	return 0
}

// follow passes the output on until the unit is over and all of it was sent.
func (m *Module) follow(ctx context.Context, id, dir, step string, after int64, send func(release.News) error) (unit.State, bool, error) {
	over, full := false, false
	fctx, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		if _, err := m.Units.Wait(fctx, id, nil); err != nil {
			return
		}
		// The keeper writes its last line before its last state.
		_ = wait(fctx, 450*time.Millisecond)
		stop()
	}()
	err := unit.Follow(fctx, dir, after, 200_000, func(l []unit.Line) error {
		out := []release.Line{}
		for _, x := range l {
			if x.S == "n" {
				over = over || strings.HasPrefix(x.T, "ended ")
				continue
			}
			full = full || fullDisk.MatchString(x.T)
			out = append(out, release.Line{Step: step, At: time.UnixMilli(x.At).UTC(), Bad: x.S == "e", Text: x.T})
		}
		for len(out) > 0 {
			n := min(len(out), 500)
			if err := send(release.News{Lines: out[:n]}); err != nil {
				return err
			}
			out = out[n:]
		}
		if over {
			return errOver
		}
		return nil
	})
	if ctx.Err() != nil {
		return unit.State{}, full, ctx.Err()
	}
	if err != nil && !errors.Is(err, errOver) && !errors.Is(err, context.Canceled) {
		return unit.State{}, full, err
	}
	s, err := m.Units.Wait(ctx, id, nil)
	return s, full, err
}

var errOver = errors.New("over")

func ending(s unit.State, full bool) release.StepEnd {
	e := release.StepEnd{Code: s.Code}
	if s.EndedAt != nil {
		e.Ms = s.EndedAt.Sub(s.StartedAt).Milliseconds()
	}
	switch s.Reason {
	case unit.ByExit:
	case unit.ByMemory:
		e.Reason = "memory"
	case unit.ByTime:
		e.Reason = "time"
	case unit.ByStop:
		e.Reason, e.Code = "stopped", -1
	case unit.ByStart, "":
		e.Reason = "start"
	case unit.ByLoss: // the server was restarted, for example
		e.Reason, e.Code = "stopped", -1
	default:
		e.Reason = "exit"
		if full {
			e.Reason = "disk"
		}
	}
	return e
}
