package dep

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/logline"
	"github.com/nova-desktop/nova/internal/modules/dom"
	"github.com/nova-desktop/nova/internal/modules/mon/meter"
	"github.com/nova-desktop/nova/internal/modules/prj"
	"github.com/nova-desktop/nova/internal/redact"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/rpc"
	wprj "github.com/nova-desktop/nova/internal/worker/prj"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
)

// ---- programs and containers look the same from here ------------------------------------

// launch starts a release. It returns when the program has begun, not when it
// answers.
func (m *Module) launch(c *core.Ctx, a *App, at prj.ReleasePlace, env string, r *Release, port int, h *unit.Hand) (release.State, error) {
	u := release.UnitIn{App: a.ID, Release: r.ID, Env: env}
	if r.Plan.Style == release.Container {
		return core.Call[release.State](c, c.Broker(), release.OpImageStart, release.RunIn{UnitIn: u, Project: a.Project, Image: r.Image, Plan: r.Plan, Port: port, Hand: h, Rules: m.imageRules(c)})
	}
	return core.Call[release.State](c, c.WorkerOf(at.Account), release.OpStart, release.StartIn{UnitIn: u, Plan: r.Plan, Digest: r.Digest, Port: port, Hand: h})
}

// imageRules are the limits for containers that people have set. Without them
// the broker is strict.
func (m *Module) imageRules(ctx context.Context) api.Rules {
	if x, ok := core.Use[interface {
		Facts(ctx context.Context) api.Rules
	}](m.k, "ctr"); ok {
		return x.Facts(ctx)
	}
	return api.Rules{}
}

// AppName is the name of an application for lists of containers.
func (m *Module) AppName(app string) string {
	if a := m.get(app); a != nil {
		return a.Name
	}
	return ""
}

// ProjectOf is the project of an application, for the rights on its containers.
func (m *Module) ProjectOf(app string) string {
	if a := m.get(app); a != nil {
		return a.Project
	}
	return ""
}

// stopUnit ends a release. One that does not run is no mistake.
func (m *Module) stopUnit(c *core.Ctx, a *App, account, env, rel string, finish time.Duration) (release.State, error) {
	if a.Plan.Style == release.Static {
		return release.State{}, nil
	}
	var s release.State
	r, err := m.release(c, rel)
	if err != nil {
		return s, err
	}
	u := release.UnitIn{App: a.ID, Release: rel, Env: env, Finish: finish}
	switch {
	case r.Plan.Style == release.Static:
		return s, nil
	case r.Plan.Style == release.Container:
		s, err = core.Call[release.State](c, c.Broker(), release.OpImageStop, u)
	default:
		s, err = core.Call[release.State](c, c.WorkerOf(account), release.OpStop, u)
	}
	if err != nil {
		m.k.Log.Warn("a release was not stopped", "app", a.Name, "release", rel, "err", err)
		return s, err
	}
	m.mu.Lock()
	delete(m.states, stateKey(a.ID, env, rel))
	m.mu.Unlock()
	return s, nil
}

// halt stops a release that the records say must not run any more.
func (m *Module) halt(c *core.Ctx, a *App, account string, p Place, finish time.Duration) error {
	free, err := m.hold(c, p)
	if err != nil {
		return err
	}
	defer free()
	_, err = m.stopUnit(c, a, account, p.Env, p.Release, finish)
	return err
}

func (m *Module) askState(c *core.Ctx, a *App, account, env, rel string) (release.State, error) {
	l, err := m.statesOf(c, a.Plan.Style, account, a.ID)
	if err != nil {
		return release.State{}, err
	}
	for _, s := range l {
		if s.Env == env && s.Release == rel {
			m.setState(s)
			return s, nil
		}
	}
	return release.State{App: a.ID, Env: env, Release: rel, Phase: unit.Ended, Reason: "gone"}, nil
}

func (m *Module) statesOf(c *core.Ctx, style, account, app string) ([]release.State, error) {
	if style == release.Container {
		l, err := core.Call[[]release.State](c, c.Broker(), release.OpImageStates, struct{}{})
		return slices.DeleteFunc(l, func(s release.State) bool { return app != "" && s.App != app }), err
	}
	return core.Call[[]release.State](c, c.WorkerOf(account), release.OpStates, release.AppIn{App: app})
}

// check runs each check once. Commands run inside of the release; for a
// container that is the work of the engine.
func (m *Module) check(c *core.Ctx, a *App, at prj.ReleasePlace, env string, r *Release, port int, checks []release.Check, h *unit.Hand) ([]release.Checked, error) {
	u := release.UnitIn{App: a.ID, Release: r.ID, Env: env}
	host := ""
	if d, ok := m.entrance(); ok {
		if l := d.AddressesOf(a.ID, env); len(l) > 0 {
			host = l[0].Name
		}
	}
	in := release.CheckIn{UnitIn: u, Plan: r.Plan, Port: port, Host: host, Checks: checks, Hand: h}
	if r.Plan.Style != release.Container {
		return core.Call[[]release.Checked](c, c.WorkerOf(at.Account), release.OpCheck, in)
	}
	out := make([]release.Checked, len(checks))
	in.Checks = slices.DeleteFunc(slices.Clone(checks), func(k release.Check) bool { return k.Kind == "command" })
	var asked []release.Checked
	var err error
	if len(in.Checks) > 0 {
		in.Hand = nil // an address needs none
		if asked, err = core.Call[[]release.Checked](c, c.WorkerOf(at.Account), release.OpCheck, in); err != nil {
			return nil, err
		}
	}
	if len(asked) != len(in.Checks) {
		return nil, errors.New("not every check was answered")
	}
	for i, k := range checks {
		if k.Kind != "command" {
			out[i], asked = asked[0], asked[1:]
			continue
		}
		if out[i], err = m.commandIn(c, a, r, u, k, h); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (m *Module) commandIn(c *core.Ctx, a *App, r *Release, u release.UnitIn, k release.Check, h *unit.Hand) (out release.Checked, err error) {
	start := time.Now()
	call, err := core.Open(c, c.Broker(), release.OpImageOnce, release.RunOnceIn{RunIn: release.RunIn{UnitIn: u, Project: a.Project, Image: r.Image, Plan: r.Plan, Hand: h, Rules: m.imageRules(c)},
		Step: release.Step{ID: "check", Title: "Check", Command: k.Command}, Limit: time.Duration(k.Seconds) * time.Second})
	if err != nil {
		return out, err
	}
	defer call.Close()
	out.OK = true
	for {
		f, err := call.Recv()
		if errors.Is(err, io.EOF) {
			out.Ms = time.Since(start).Milliseconds()
			return out, nil
		}
		if err != nil {
			return out, err
		}
		var n release.News
		if f.Message == nil || json.Unmarshal(f.Message, &n) != nil {
			continue
		}
		for _, l := range n.Lines {
			if len(out.Text) < 400 {
				out.Text += l.Text + "\n"
			}
		}
		if n.End != nil && (n.End.Code != 0 || n.End.Reason != "") {
			if out.OK, out.Why = false, "exit"; n.End.Reason == "time" {
				out.Why = "time"
			}
		}
	}
}

// tail copies the last lines of the program into the log of the run.
func (x *course) tail() {
	ctx, stop := context.WithTimeout(context.WithoutCancel(x), 5*time.Second)
	defer stop()
	quiet := time.AfterFunc(700*time.Millisecond, stop) // it is a lasting stream
	defer quiet.Stop()
	_ = x.m.output(x.With(ctx), x.a, x.at.Account, x.env(), x.rel, -1, 100, func(l []unit.Line) error {
		quiet.Reset(700 * time.Millisecond)
		out := []release.Line{}
		for _, q := range l {
			out = append(out, release.Line{At: time.UnixMilli(q.At), Bad: q.S == "e", Text: q.T})
		}
		return x.book.write(out)
	})
}

// output follows what a running release writes, whatever its style. Secrets
// are hidden by the keeper, and for a container by its broker's rules here.
func (m *Module) output(c *core.Ctx, a *App, account, env string, r *Release, after int64, limit int, each func([]unit.Line) error) error {
	u := release.UnitIn{App: a.ID, Release: r.ID, Env: env}
	if r.Plan.Style != release.Container {
		call, err := core.Open(c, c.WorkerOf(account), release.OpLog, release.LogIn{UnitIn: u, After: after, Limit: limit})
		if err != nil {
			return err
		}
		defer call.Close()
		return messages(call, func(b struct {
			Lines []unit.Line `json:"lines"`
		}) error {
			return each(b.Lines)
		})
	}
	s, err := m.askState(c, a, account, env, r.ID)
	if err != nil {
		return err
	}
	if s.Ref == "" {
		return nil
	}
	// The engine numbers no lines. Their times in microseconds do it instead,
	// so that a browser goes on after a break without gaps and repetitions.
	ask := api.LogsIn{Ref: api.Ref{ID: s.Ref}, Lines: limit, Follow: true}
	if after > 0 {
		ask.Lines, ask.Since = 0, after*1000
	}
	call, err := core.Open(c, c.Broker(), api.OpLogs, ask)
	if err != nil {
		return err
	}
	defer call.Close()
	hide, err := m.hider(c)
	if err != nil {
		return err
	}
	n, begun := after, false
	return messages(call, func(b struct {
		logline.Batch
		Secrets *redact.Prints `json:"secrets"` // of the container, in the first message
	}) error {
		if b.Secrets != nil {
			hide = hide.With(*b.Secrets)
		}
		out := []unit.Line{}
		for _, l := range b.Lines {
			if l.At/1000 <= after {
				continue
			}
			n = max(n+1, l.At/1000)
			out = append(out, unit.Line{N: n, At: l.At / 1e6, S: map[bool]string{true: "e", false: "o"}[l.Err], T: hide.Text(l.Text)})
		}
		if len(out) == 0 && begun {
			return nil
		}
		begun = true
		return each(out)
	})
}

// hider removes the values of all known secrets from a text.
func (m *Module) hider(ctx context.Context) (*redact.Redactor, error) {
	s, err := m.secrets()
	if err != nil {
		return nil, err
	}
	p, err := s.Prints(ctx)
	if err != nil {
		return nil, err
	}
	return redact.New(nil, p), nil
}

func messages[T any](call *rpc.Call, each func(T) error) error {
	for {
		f, err := call.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		var v T
		if f.Message == nil || json.Unmarshal(f.Message, &v) != nil {
			continue
		}
		if err := each(v); err != nil {
			return err
		}
	}
}

// ---- where visitors go -------------------------------------------------------------------------

// servedAs is what visitors get if a release is live.
func (m *Module) servedAs(a *App, e Env, r *Release, port int) dom.Served {
	if r.Plan.Style == release.Static {
		return dom.Served{Folder: r.Folder, Single: r.Single, Assets: r.Plan.Assets}
	}
	return dom.Served{Ways: []dom.ServedWay{{Port: port, Weight: 1}}, Assets: r.Plan.Assets}
}

// ServedBy tells DOM where visitors of an environment go now.
func (m *Module) ServedBy(app, env string) (dom.Served, bool) {
	a := m.get(app)
	if a == nil || a.env(env) == nil {
		return dom.Served{}, false
	}
	e := *a.env(env)
	m.mu.RLock()
	o, switching := m.over[placeKey(app, env)]
	m.mu.RUnlock()
	if switching && e.Notice == nil && o.Notice != nil {
		return o, true
	}
	switch stopped := e.Stopped; {
	case switching:
	case stopped == "redirect":
		return dom.Served{To: e.To}, true
	case stopped == "nothing":
		return dom.Served{Closed: true}, true
	case stopped == "notice":
		return dom.Served{Notice: &dom.ServedNotice{Title: a.Name, Text: "This application is not available at the moment."}}, true
	}
	s := dom.Served{}
	if switching {
		s = o
	} else if p := m.place(app, env, live); p != nil {
		if r, err := m.release(context.Background(), p.Release); err == nil {
			s = m.servedAs(a, e, r, p.Port)
		}
	}
	m.mu.RLock()
	short := m.pauses[placeKey(app, env)] > 0
	m.mu.RUnlock()
	if short && e.Notice == nil {
		s.Notice = &dom.ServedNotice{Title: a.Name, Text: "The data is being exchanged. This takes a few seconds.", Until: m.now().Add(time.Minute)}
	}
	if n := e.Notice; n != nil {
		s.Notice = &dom.ServedNotice{Title: a.Name, Text: n.Text, Until: core.ParseTime(n.Until), People: n.People}
	}
	return s, true
}

// Pause shows visitors a notice for the seconds in which the data of a project
// is exchanged (BKP-08), until end is called. values says which environments
// use that data; empty: all of them. What visitors see is no reason to stop an
// exchange, so a web server that does not follow is only written down.
func (m *Module) Pause(c *core.Ctx, project, values string) (end func()) {
	type at struct{ app, env string }
	l := []at{}
	d, ok := m.entrance()
	if !ok || project == "" {
		return func() {}
	}
	for _, a := range m.list(func(a *App) bool { return a.Project == project }) {
		for _, e := range a.Envs {
			if e.Gone == "" && e.Stopped == "" && (values == "" || e.Values == values || e.Data == "shared") && m.place(a.ID, e.Name, live) != nil && len(d.AddressesOf(a.ID, e.Name)) > 0 {
				l = append(l, at{a.ID, e.Name})
			}
		}
	}
	turn := func(by int) {
		for _, x := range l {
			k := placeKey(x.app, x.env)
			m.mu.Lock()
			if m.pauses[k] += by; m.pauses[k] <= 0 {
				delete(m.pauses, k)
			}
			m.mu.Unlock()
			if err := m.relead(c, x.app, x.env); err != nil {
				m.k.Log.Error("the notice during an exchange of data was not changed", "app", x.app, "env", x.env, "on", by > 0, "err", err)
			}
		}
	}
	turn(1)
	return func() { turn(-1) }
}

// Environments lists what an address can lead to.
func (m *Module) Environments(project string) []dom.Environment {
	out := []dom.Environment{}
	for _, a := range m.list(func(a *App) bool { return project == "" || a.Project == project }) {
		for _, e := range a.Envs {
			if e.Gone == "" {
				out = append(out, dom.Environment{App: a.ID, Env: e.Name, Name: a.Name, Label: e.Label, Style: a.Plan.Style, Live: m.place(a.ID, e.Name, live) != nil})
			}
		}
	}
	return out
}

// PortOf names the application that uses a port, for lists of ports.
func (m *Module) PortOf(port int) (app, project string, ok bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, l := range m.places {
		for _, p := range l {
			if a := m.apps[p.App]; p.Port == port && port != 0 && a != nil {
				return a.Name, a.Project, true
			}
		}
	}
	return "", "", false
}

// ---- ports -------------------------------------------------------------------------------------------

const lastPort = 29999

// freePort gives out a port that nobody else has. portDone returns it once it
// stands in the records or is not needed. The worker tries the ports: Core has
// no network when it is installed, and there no port would look free.
func (m *Module) freePort(c *core.Ctx, account string) (int, error) {
	others, _ := core.Use[interface {
		PortOf(port int) (project, name string, ok bool)
	}](m.k, "prj.ports")
	for from := m.firstPort; ; {
		l := []int{}
		m.portMu.Lock()
		for ; from <= lastPort && len(l) < 500; from++ {
			_, _, used := m.PortOf(from)
			if !used && others != nil {
				_, _, used = others.PortOf(from)
			}
			if !used && !m.ports[from] {
				l = append(l, from)
			}
		}
		m.portMu.Unlock()
		if len(l) == 0 {
			return 0, fault.New(507, "DEP-NO-PORT", "There is no free port for another release.", "Stop releases that nobody needs.")
		}
		for len(l) > 0 {
			out, err := core.Call[wprj.FreeOut](c, c.WorkerOf(account), "prj.free-port", wprj.PortsIn{Ports: l})
			if err != nil {
				return 0, err
			}
			i := slices.Index(l, out.Port)
			if i < 0 {
				break
			}
			if m.reserve(out.Port) {
				return out.Port, nil
			}
			l = l[i+1:] // another release was faster
		}
	}
}

func (m *Module) reserve(p int) bool {
	m.portMu.Lock()
	defer m.portMu.Unlock()
	if _, _, used := m.PortOf(p); used || m.ports[p] {
		return false
	}
	m.ports[p] = true
	return true
}

func (m *Module) portDone(p int) {
	m.portMu.Lock()
	delete(m.ports, p)
	m.portMu.Unlock()
}

// ---- memory, disk and builds at the same time ------------------------------------------------------------

// memory returns the size of the machine and what is free, in MB.
func (m *Module) memory() (total, free int, known bool) {
	if m.measure != nil {
		return m.measure()
	}
	r, ok := m.reading()
	i := slices.Index(meter.Fixed, meter.MemUsed)
	if !ok || r.Machine.Memory == 0 || i < 0 || i >= len(r.Sample.Values) {
		return 0, 0, false
	}
	used := r.Sample.Values[i]
	if used != used || used < 0 { // not measured yet
		return 0, 0, false
	}
	total = int(r.Machine.Memory >> 20)
	return total, max(0, total-int(uint64(used)>>20)), true
}

// needed is the memory of a second version. The present one shows it best.
func (m *Module) needed(a *App, env string) (need, free int, known bool) {
	if a.Plan.Style == release.Static {
		return 0, 0, false
	}
	need = 128
	if p := m.place(a.ID, env, live); p != nil {
		if s, ok := m.stateOf(a.ID, env, p.Release); ok && s.MemoryMB > 0 {
			need = s.MemoryMB + s.MemoryMB/10
		}
	}
	if a.Plan.MemoryMB > 0 {
		need = min(need, a.Plan.MemoryMB)
	}
	_, free, known = m.memory()
	return need, free, known
}

func (m *Module) buildLimits(a *App) (memoryMB int, limit time.Duration) {
	total, free, known := m.memory()
	memoryMB = a.Build.MemoryMB
	if memoryMB == 0 {
		memoryMB = m.k.Settings.Int(setMemory)
	}
	if memoryMB == 0 {
		if memoryMB = 1024; known {
			memoryMB = max(256, free/2)
		}
	}
	if known {
		memoryMB = min(memoryMB, total*9/10)
	}
	minutes := a.Build.Minutes
	if minutes == 0 {
		minutes = m.k.Settings.Int(setLimit)
	}
	return max(128, memoryMB), time.Duration(minutes) * time.Minute
}

// disk returns the free space where releases lie, in MB.
func (m *Module) disk(c *core.Ctx, a *App) (free int64, err error) {
	p, err := m.placeFor(a.Project)
	if err != nil {
		return 0, err
	}
	u, err := core.Call[release.Usage](c, c.WorkerOf(p.Account), release.OpUsage, release.AppIn{App: a.ID})
	return u.Free >> 20, err
}

// usual is the room that one more release needs, from those before it.
func (m *Module) usual(ctx context.Context, a *App) int64 {
	need := int64(200)
	if l, err := m.releases(ctx, `WHERE app=? AND state='stored' ORDER BY created_at DESC LIMIT 5`, a.ID); err == nil {
		for _, r := range l {
			need = max(need, r.Size>>20)
		}
	}
	return need
}

func (m *Module) buildDisk(a *App) int { return int(max(4096, 6*m.usual(context.Background(), a))) }

// room refuses a build that would fill the disk (DEP-22-E1).
func (m *Module) room(c *core.Ctx, a *App, anyway bool) error {
	free, err := m.disk(c, a)
	if err != nil {
		return err
	}
	need := m.usual(c, a)
	if n := free / max(1, need); n < 2 && !anyway || free < 100 {
		f := fault.Spec("DEP-22-E1").With("room", n)
		if n == 0 {
			f.Message = "There is no room for another release."
		}
		return f
	}
	return nil
}

// turn waits until fewer than the allowed number of builds run.
func (m *Module) turn(ctx context.Context, waits func(n int)) (done func(), err error) {
	most := m.k.Settings.Int(setBuilds)
	if most == 0 {
		most = 1
		if total, _, known := m.memory(); known && total >= 4000 {
			most = 2
		}
	}
	told := false
	for {
		m.buildMu.Lock()
		if m.builds < most {
			m.builds++
			m.buildMu.Unlock()
			return func() {
				m.buildMu.Lock()
				m.builds--
				close(m.freed)
				m.freed = make(chan struct{})
				m.buildMu.Unlock()
			}, nil
		}
		n, freed := m.builds, m.freed
		m.buildMu.Unlock()
		if !told {
			told = true
			waits(n)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-freed:
		}
	}
}

// ---- comparing settings and database steps ------------------------------------------------------------------

// miss is a variable that another environment has and this one lacks.
type miss struct {
	Name string   `json:"name"`
	In   []string `json:"in"`
}

func (m *Module) namesIn(ctx context.Context, a *App, values string) (map[string]bool, error) {
	ps, err := m.projects()
	if err != nil {
		return nil, err
	}
	s, err := ps.Now(ctx, a.Project, values, a.programs())
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for n := range s.Values {
		out[n] = true
	}
	for n := range s.Secrets {
		out[n] = true
	}
	return out, nil
}

func (m *Module) missing(ctx context.Context, a *App, e Env) ([]miss, error) {
	have, err := m.namesIn(ctx, a, e.Values)
	if err != nil {
		return nil, err
	}
	in := map[string][]string{}
	for _, o := range a.Envs {
		// Only environments in which this application really runs tell
		// something about what it needs.
		if o.Name == e.Name || o.Gone != "" || o.Values == e.Values || m.place(a.ID, o.Name, live) == nil {
			continue
		}
		there, err := m.namesIn(ctx, a, o.Values)
		if err != nil {
			return nil, err
		}
		for n := range there {
			if !have[n] {
				in[n] = append(in[n], o.Label)
			}
		}
	}
	out := []miss{}
	for n, l := range in {
		out = append(out, miss{n, l})
	}
	slices.SortFunc(out, func(x, y miss) int { return compareText(x.Name, y.Name) })
	return out, nil
}

func compareText(a, b string) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func missingFault(l []miss, e Env) error {
	names := []string{}
	for _, x := range l {
		names = append(names, x.Name)
	}
	from := ""
	if len(l[0].In) > 0 {
		from = l[0].In[0]
	}
	f := fault.Spec("DEP-12-E1").With("names", names).With("from", from).With("to", e.Label)
	f.Message = fmt.Sprintf("“%s” exists in %s but not in %s.", names[0], from, e.Label)
	return f
}

// changesOf lists the database steps that a release has and the former one
// has not.
func (m *Module) changesOf(c *core.Ctx, a *App, account string, r *Release, former string) (release.Changes, error) {
	none := release.Changes{New: []release.Change{}, Gone: []release.Change{}}
	if r.Plan.Style != release.Folder { // an image keeps its files for itself
		return none, nil
	}
	ch, err := core.Call[release.Changes](c, c.WorkerOf(account), release.OpSteps, release.StepsIn{App: a.ID, Release: r.ID, Former: former, Plan: r.Plan})
	if err != nil {
		return none, err
	}
	if ch.New == nil {
		ch.New = none.New
	}
	if ch.Gone == nil {
		ch.Gone = none.Gone
	}
	return ch, nil
}

// toolKnown tells whether "no new steps" can be believed.
func (m *Module) toolKnown(c *core.Ctx, a *App, account string, r *Release) bool {
	ch, err := m.changesOf(c, a, account, r, "")
	return err == nil && ch.Tool != ""
}
