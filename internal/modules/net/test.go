package nets

import (
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/diag"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/net/chain"
	worker "github.com/nova-desktop/nova/internal/worker/net"
)

const (
	testsAMinute = 10 // NET-02-T07
	testsAnHour  = 120
	longFor      = 10 * time.Minute
	longEvery    = 10 * time.Second
	longMost     = 3 // on the whole server
)

// testIn is one test.
type testIn struct {
	Target string `json:"target"`         // a name or an address, also with a port or as a web address
	Port   int    `json:"port,omitempty"` // instead of the one in the target
	From   string `json:"from"`           // server (start), container or project
	// Container or Project is the place for the two other choices.
	Container string `json:"container,omitempty"`
	Project   string `json:"project,omitempty"`
}

func (in testIn) Object() core.Object {
	switch in.From {
	case "container":
		return core.Object{Kind: "container", ID: in.Container}
	case "project":
		return core.Object{Kind: "project", ID: in.Project, Project: in.Project}
	}
	return core.Object{}
}

// View is what one place has seen.
type View struct {
	chain.Out
	Works bool `json:"works"`
	// Step and Why are the first failure, and the sentence of the interface.
	Step string `json:"step"`
	Why  string `json:"why"`
}

func viewOf(o chain.Out) View {
	v := View{Out: o, Works: o.Works()}
	if l := o.Cause(); l != nil {
		v.Step, v.Why = l.Step, l.Why
	}
	return v
}

// Tested is the answer.
type Tested struct {
	From   string `json:"from"`
	Name   string `json:"name,omitempty"` // of the container
	Server View   `json:"server"`
	// Container is the same test from there.
	Container *View `json:"container,omitempty"`
	// Compare explains a difference: names (the container gets another answer or
	// none for the name), inner (its networks are closed to the outside), network
	// (it has none), way (the same address, but nothing comes back), or shared (it
	// uses the network of the server, so there is no difference).
	Compare  string   `json:"compare,omitempty"`
	Networks []string `json:"networks"`
	Names    []string `json:"names"`
	// Notice is NET-02-E1: no answer to the test of the delay, which is normal.
	Notice *fault.Fault `json:"notice,omitempty"`
	// Again: failures of this kind can come and go, so the test over ten minutes
	// is worth its time.
	Again bool `json:"again"`
	// Left are the tests that this person still has in this minute.
	Left int `json:"left"`
}

// Place is a container to test from.
type Place struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Project string `json:"project,omitempty"`
}

type placesOut struct {
	Containers []Place `json:"containers"`
}

func (m *Module) registerTests() {
	core.Handle(m.k, core.Action{Name: "network.places", Feature: "NET-02"}, func(c *core.Ctx, _ struct{}) (placesOut, error) {
		out := placesOut{[]Place{}}
		for _, p := range m.places(c) {
			out.Containers = append(out.Containers, Place{p.ID, p.Name, p.Project})
		}
		return out, nil
	})
	core.Handle(m.k, core.Action{Name: "network.test", Feature: "NET-02", Timeout: 50 * time.Second}, m.test)
	core.Handle(m.k, core.Action{Name: "network.test.long", Feature: "NET-02"}, m.testLong)
}

// places are the running containers that this person may see.
func (m *Module) places(c *core.Ctx) (out []api.Place) {
	w, ok := core.Use[interface{ Places() []api.Place }](m.k, "ctr")
	if !ok {
		return nil
	}
	for _, p := range w.Places() {
		if c.May("containers.read", core.Object{Kind: "container", ID: p.ID, Name: p.Name, Project: p.Project}) {
			out = append(out, p)
		}
	}
	return out
}

// take counts a test. The number is small on purpose, so that this server is no
// tool for looking around in other networks (NET-R2).
func (m *Module) take(person string) (left int, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	for p, l := range m.tests {
		if l = slices.DeleteFunc(l, func(t time.Time) bool { return now.Sub(t) >= time.Hour }); len(l) == 0 {
			delete(m.tests, p)
		} else {
			m.tests[p] = l
		}
	}
	l := m.tests[person]
	minute := 0
	for _, t := range l {
		if now.Sub(t) < time.Minute {
			minute++
		}
	}
	wait := time.Duration(0)
	switch {
	case minute >= testsAMinute:
		wait = time.Minute - now.Sub(l[len(l)-testsAMinute])
	case len(l) >= testsAnHour:
		wait = time.Hour - now.Sub(l[0])
	}
	if wait > 0 {
		return 0, fault.New(429, "NET-MANY", "These are many tests in a short time.", "Wait "+waiting(wait)+". The limit keeps this server from being used against others.").With("afterMs", wait.Milliseconds())
	}
	m.tests[person] = append(l, now)
	return testsAMinute - minute - 1, nil
}

func waiting(d time.Duration) string {
	if s := int(d.Seconds()) + 1; s <= 90 {
		return strconv.Itoa(s) + " seconds"
	}
	return strconv.Itoa(int(d.Minutes())+1) + " minutes"
}

// spare are the ports of NOVA itself and those that control a container engine.
func spare() []int {
	return []int{diag.Port(), diag.PreviewPort(), 2375, 2376, 2377, 4243}
}

func (in *testIn) read() (chain.In, error) {
	if in.From == "" {
		in.From = "server"
	}
	if in.From != "server" && in.From != "container" && in.From != "project" {
		return chain.In{}, fault.Invalid("from", "Choose the server, a container or a project.")
	}
	if in.From == "container" && in.Container == "" {
		return chain.In{}, fault.Invalid("container", "Choose a container.")
	}
	if in.From == "project" && in.Project == "" {
		return chain.In{}, fault.Invalid("project", "Choose a project.")
	}
	t, err := chain.Parse(in.Target, in.Port)
	t.Spare = spare()
	return t, err
}

func (m *Module) test(c *core.Ctx, in testIn) (out Tested, err error) {
	t, err := in.read()
	out = Tested{From: in.From, Networks: []string{}, Names: []string{}}
	if err != nil {
		return out, err
	}
	var from *api.Place
	if in.From != "server" {
		for _, p := range m.places(c) {
			if in.From == "container" && p.ID == in.Container || in.From == "project" && p.Project == in.Project {
				from = &p
				break
			}
		}
		if from == nil && in.From == "container" {
			return out, fault.New(404, "NET-NO-CONTAINER", "This container is not running, so nothing can be tested from there.", "Start it, or test from the server.")
		}
	}
	if out.Left, err = m.take(c.Person.ID); err != nil {
		return out, err
	}
	// Both at the same time, so that a difference is not one of the moment.
	var there api.NetWayOut
	var bad error
	done := make(chan struct{})
	go func() {
		defer close(done)
		if from != nil {
			there, bad = core.Call[api.NetWayOut](c, c.Broker(), api.OpNetworkWay, api.NetWayIn{From: from.Ref, Test: t})
		}
	}()
	here, err := core.Call[chain.Out](c, c.Worker(), worker.OpTest, t)
	<-done
	if err != nil {
		return out, err
	}
	if bad != nil {
		return out, bad
	}
	out.Server = viewOf(here)
	last := out.Server
	if from != nil {
		out.Name, out.Networks, out.Names = from.Name, append(out.Networks, there.Networks...), append(out.Names, there.Names...)
		if there.Shared {
			out.Compare = "shared"
		} else {
			v := viewOf(there.Result)
			out.Container, last = &v, v
			out.Compare = compare(out.Server, v, there)
		}
	}
	for _, l := range last.Links {
		if l.Step == chain.Way && l.Why == chain.NoEcho {
			f := fault.Spec("NET-02-E1")
			out.Notice = f
		}
	}
	out.Again = last.Works || last.Why == chain.Silent || last.Why == chain.NoAnswer || last.Why == chain.Quiet || last.Why == chain.Closed || last.Why == chain.Error
	return out, nil
}

// compare explains why a container sees something else (NET-02-T03).
func compare(server, inside View, w api.NetWayOut) string {
	switch {
	case inside.Works || !server.Works:
		return ""
	case len(w.Networks) == 0 || len(w.Networks) == 1 && w.Networks[0] == "none":
		return "network"
	case w.Inner:
		return "inner"
	case inside.Step == chain.Name:
		return "names"
	case inside.Step == chain.Way || inside.Step == chain.Door:
		if !shares(server.Addresses, inside.Addresses) {
			return "names" // the same name leads elsewhere
		}
		return "way"
	}
	return ""
}

func shares(a, b []chain.Tried) bool {
	return slices.ContainsFunc(a, func(x chain.Tried) bool {
		return slices.ContainsFunc(b, func(y chain.Tried) bool { return x.Address == y.Address })
	})
}

// ---- Ten minutes -------------------------------------------------------------------

// Missed is a moment in which it did not work.
type Missed struct {
	At   string `json:"at"`
	Step string `json:"step"`
	Why  string `json:"why"`
}

// Long is the result of the test over ten minutes.
type Long struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Tries    int    `json:"tries"`
	Failed   int    `json:"failed"`
	FastMs   int64  `json:"fastMs"`
	MiddleMs int64  `json:"middleMs"`
	SlowMs   int64  `json:"slowMs"`
	// Missed are the first fifty.
	Missed []Missed `json:"missed"`
}

func (m *Module) testLong(c *core.Ctx, in testIn) (job core.JobInfo, err error) {
	t, err := in.read()
	if err != nil {
		return job, err
	}
	if in.From != "server" {
		return job, fault.Invalid("from", "The test over ten minutes runs from the server.")
	}
	t.Short = true
	if _, err := m.take(c.Person.ID); err != nil {
		return job, err
	}
	m.mu.Lock()
	if m.long[c.Person.ID] || len(m.long) >= longMost {
		m.mu.Unlock()
		return job, fault.New(409, "NET-LONG-RUNS", "A test over ten minutes is already running.", "Wait for its end, or stop it under Jobs.")
	}
	m.long[c.Person.ID] = true
	m.mu.Unlock()
	person := c.Person.ID
	free := func() { m.mu.Lock(); delete(m.long, person); m.mu.Unlock() }
	job, err = m.k.Jobs.Start(c, core.JobSpec{Kind: "network.test", Title: "Test the connection to " + t.Host + " for ten minutes", CanStop: true, StopEffect: "What was measured until then stays in the job."},
		func(j *core.Job) (any, error) {
			defer free()
			return m.runLong(j, t, longFor, longEvery)
		})
	if err != nil {
		free()
	}
	return job, err
}

func (m *Module) runLong(j *core.Job, t chain.In, whole, every time.Duration) (Long, error) {
	out := Long{Host: t.Host, Port: t.Port, Missed: []Missed{}}
	var times []int64
	total := int64(whole / every)
	tick := time.NewTicker(every)
	defer tick.Stop()
	for i := range total {
		o, err := core.Call[chain.Out](j.Ctx, j.Worker(), worker.OpTest, t)
		if err != nil {
			if j.Err() != nil || fault.From(err).Code == "NET-TARGET" {
				return out, err
			}
			continue // the worker started again; this says nothing about the target
		}
		out.Tries++
		if l := o.Cause(); l != nil {
			if out.Failed++; len(out.Missed) < 50 {
				out.Missed = append(out.Missed, Missed{core.Now(), l.Step, l.Why})
			}
		} else {
			for _, l := range o.Links {
				if l.Step == chain.Door {
					times = append(times, l.TookMs)
				}
			}
		}
		if slices.Sort(times); len(times) > 0 {
			out.FastMs, out.MiddleMs, out.SlowMs = times[0], times[len(times)/2], times[len(times)-1]
		}
		j.Progress(i+1, total, "tests")
		j.Step(strconv.Itoa(out.Failed) + " of " + strconv.Itoa(out.Tries) + " did not work")
		if i+1 == total {
			break
		}
		select {
		case <-j.Done():
			return out, context.Cause(j)
		case <-tick.C:
		}
	}
	return out, nil
}
