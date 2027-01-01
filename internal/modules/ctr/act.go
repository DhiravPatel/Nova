package ctr

import (
	"bufio"
	"context"
	"encoding/hex"
	"fmt"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/guard"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/log/logapi"
)

var (
	healthTime = 60 * time.Second // CTR-04-E1
	stayAlive  = 3 * time.Second  // without a health check
	askEvery   = 400 * time.Millisecond
)

const maxTargets = 50

// ActIn names one container, or several of one project.
type ActIn struct {
	Targets []api.Ref `json:"targets"`
	// Project is confirmed by its name if there are several targets.
	Project string `json:"project,omitempty"`
	// TimeoutSec is the time to finish; the container's own if empty.
	TimeoutSec *int `json:"timeoutSec,omitempty"`
	// Include adds the containers that depend on the targets.
	Include bool `json:"include,omitempty"`
	// Reason lets an administrator start something that the guard asks about.
	Reason string `json:"reason,omitempty"`
}

func (i ActIn) Object() core.Object {
	if i.Project != "" {
		return core.Object{Kind: "project", ID: i.Project, Name: i.Project, Project: i.Project}
	}
	if len(i.Targets) != 1 {
		return core.Object{Kind: "container"}
	}
	return core.Object{Kind: "container", ID: i.Targets[0].ID, Name: i.Targets[0].Name}
}

// Done is what happened with one container.
type Done struct {
	Name  string `json:"name"`
	State string `json:"state"`
	// TookMs is the time until it was healthy, or stopped. For a restart it is
	// the time without service.
	TookMs int64 `json:"tookMs"`
	// Forced: it did not finish in time and was ended hard.
	Forced bool `json:"forced,omitempty"`
}

type actOut struct {
	Done []Done `json:"done"`
}

var titles = map[string]string{"start": "Start %s", "stop": "Stop %s", "restart": "Restart %s", "pause": "Pause %s", "unpause": "Continue %s"}

func (m *Module) usable(kind string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch e := m.engines[kind]; {
	case e == nil:
		return fault.New(409, "CTR-NOT-CONNECTED", "This container engine is not connected to NOVA.", "An administrator can connect it in the settings of Containers.")
	case e.use != useFull:
		return fault.New(403, "CTR-VIEW-ONLY", "This engine is connected for viewing only.", "An administrator can change this in the settings of Containers.")
	}
	return nil
}

func (m *Module) targets(c *core.Ctx, in *ActIn, verb string) ([]Row, error) {
	if n := len(in.Targets); n == 0 || n > maxTargets || n > 1 && in.Project == "" {
		return nil, fault.Invalid("targets", "Choose one container, or a project with up to 50.")
	}
	if t := in.TimeoutSec; t != nil && (*t < 0 || *t > 600) {
		return nil, fault.Invalid("timeoutSec", "Choose a time from 0 to 600 seconds.")
	}
	var rows []Row
	for _, t := range in.Targets {
		if err := m.usable(t.Engine); err != nil {
			return nil, err
		}
		r, e, ok := m.row(t.Engine, t.ID)
		if !ok { // perhaps it is newer than the last look
			if err := m.read(c, e, []string{t.ID}); err != nil {
				return nil, err
			}
			if r, _, ok = m.row(t.Engine, t.ID); !ok {
				return nil, m.vanished(c, t)
			}
		}
		if r.Name != t.Name {
			return nil, fault.New(409, "CTR-RENAMED", "This container has another name now.", "Look at the list again and repeat the action.").With("name", r.Name)
		}
		if in.Project != "" && r.Project != in.Project {
			return nil, fault.Invalid("targets", "All containers have to belong to the project that you confirm.")
		}
		if !slices.ContainsFunc(rows, func(x Row) bool { return x.ID == r.ID }) {
			rows = append(rows, r)
		}
	}
	if in.Include {
		rows = append(rows, m.dependents(rows)...)
	}
	return inOrder(rows, verb == "stop" || verb == "pause"), nil
}

// dependents are all running containers that need one of the others.
func (m *Module) dependents(of []Row) (out []Row) {
	all := []Row{}
	m.every(func(r *Row) { all = append(all, *r) })
	in := slices.Clone(of)
	for i := 0; i < len(in); i++ {
		for _, r := range all {
			if r.Project != "" && r.Engine == in[i].Engine && r.Project == in[i].Project && in[i].Service != "" && slices.Contains(r.DependsOn, in[i].Service) &&
				(r.Status == "running" || r.Status == "paused") && !slices.ContainsFunc(in, func(x Row) bool { return x.ID == r.ID }) {
				in, out = append(in, r), append(out, r)
			}
		}
	}
	return out
}

// inOrder puts what others need first, or last if things are stopped.
func inOrder(rows []Row, reverse bool) []Row {
	slices.SortFunc(rows, func(a, b Row) int { return strings.Compare(a.Name, b.Name) })
	out, seen := make([]Row, 0, len(rows)), map[string]bool{}
	var put func(r Row)
	put = func(r Row) {
		if seen[r.ID] {
			return
		}
		seen[r.ID] = true
		for _, x := range rows {
			if x.Project == r.Project && slices.Contains(r.DependsOn, x.Service) {
				put(x)
			}
		}
		out = append(out, r)
	}
	for _, r := range rows {
		put(r)
	}
	if reverse {
		slices.Reverse(out)
	}
	return out
}

func (m *Module) act(c *core.Ctx, verb string, in ActIn) (core.JobInfo, error) {
	rows, err := m.targets(c, &in, verb)
	if err != nil {
		return core.JobInfo{}, err
	}
	for i := range rows { // also those that came along because they need another one
		if c.Person != nil && !m.may(c, c.Action.Permission, &rows[i]) {
			return core.JobInfo{}, fault.NotFound()
		}
	}
	admin := c.MayAll("engine.manage")
	if in.Reason != "" {
		if in.Reason, err = reasonOf(in.Reason); err != nil {
			return core.JobInfo{}, err
		}
		c.Note("reason", in.Reason)
	}
	var names, locks, ids []string
	for _, r := range rows {
		names, ids, locks = append(names, r.Name), append(ids, r.ID), append(locks, "container:"+r.ID)
		if r.Tool != "" {
			return core.JobInfo{}, fault.New(409, "CTR-OTHER-TOOL", "The container "+r.Name+" is managed by "+r.Tool+".", "Change it there, so that two programs do not work against each other.").With("tool", r.Tool)
		}
		if r.Kept {
			return core.JobInfo{}, m.ours(&r)
		}
		if r.Release != nil {
			return core.JobInfo{}, fault.From(api.OfRelease(r.Release)).With("name", r.Name).With("application", r.Application)
		}
		if verb == "stop" || verb == "pause" {
			continue
		}
		// The question comes before the job. The broker asks again.
		if _, err := api.Ask(r.Findings, r.Mark, m.wish(&r, verb, &in, admin)); err != nil {
			return core.JobInfo{}, m.refusedByGuard(c, &r, err)
		}
	}
	c.Note("containers", names)
	title := names[0]
	if in.Project != "" {
		title = in.Project
	}

	// Several people click at the same time: the second joins the first.
	key := verb + " " + strings.Join(ids, " ")
	m.mu.Lock()
	running := m.acts[key]
	m.mu.Unlock()
	if running != "" {
		if j, err := m.k.Jobs.Get(c, running); err == nil && j.EndedAt == "" {
			c.Note("joined", j.ID)
			return j, nil
		}
	}
	job, err := m.k.Jobs.Start(c, core.JobSpec{Kind: "containers." + verb, Title: fmt.Sprintf(titles[verb], title), Object: c.Target, Locks: locks}, func(j *core.Job) (any, error) {
		out := actOut{Done: []Done{}}
		for i, r := range rows {
			j.Step(r.Name)
			j.Progress(int64(i), int64(len(rows)), "steps")
			d, err := m.one(j.Ctx, &r, verb, &in, admin)
			if err != nil {
				return out, err
			}
			out.Done = append(out.Done, d)
		}
		j.Progress(int64(len(rows)), int64(len(rows)), "steps")
		return out, nil
	})
	if err != nil {
		return job, err
	}
	m.mu.Lock()
	if len(m.acts) > 200 {
		clear(m.acts)
	}
	m.acts[key] = job.ID
	m.mu.Unlock()
	return job, nil
}

func (m *Module) wish(r *Row, verb string, in *ActIn, admin bool) api.ActIn {
	a := api.ActIn{Ref: r.ref(), Verb: verb, TimeoutSec: in.TimeoutSec, Admin: admin, Reason: admin && in.Reason != ""}
	m.mu.Lock()
	defer m.mu.Unlock()
	if x, ok := m.rules.exceptions[r.ID]; ok {
		a.Except = []string{x.mark}
	}
	return a
}

// refusedByGuard adds what the page needs for an exception and tells the others.
func (m *Module) refusedByGuard(c *core.Ctx, r *Row, err error) error {
	f := fault.From(err)
	if f.Code != "CTR-GUARD-REFUSED" && f.Code != "CTR-GUARD-ASKS" {
		return err
	}
	f = f.With("name", r.Name).With("mark", r.Mark)
	if f.Code == "CTR-GUARD-ASKS" {
		return f
	}
	l, _ := f.Data["findings"].([]guard.Finding)
	for _, x := range l {
		c.EmitFor("engine.guard-refused", m.object(r), core.Data{"rule": x.Rule, "setting": x.Setting})
	}
	return f
}

func (m *Module) one(c *core.Ctx, r *Row, verb string, in *ActIn, admin bool) (Done, error) {
	begin := time.Now()
	by := ""
	if c.Person != nil {
		by = c.Person.Name
	}
	m.planned(r.ID, by)
	w := m.wish(r, verb, in, admin)
	w.Rules = m.facts(c)
	if verb == "start" || verb == "unpause" || verb == "pause" {
		w.TimeoutSec = nil
	}
	out, err := core.Call[api.ActOut](c, c.Broker(), api.OpAct, w)
	if err != nil {
		err = m.refusedByGuard(c, r, err)
		if f := fault.From(err); f.Code == "CTR-ENGINE-REFUSED" && verb != "stop" && verb != "pause" {
			if p := m.portTaken(r); p != nil {
				return Done{}, p.WithDetail(f.Detail)
			}
		}
		return Done{}, err
	}
	if len(out.Findings) > 0 {
		c.Note("allowed", brief(out.Findings))
	}
	x, err := m.settle(c, r, verb)
	if err != nil {
		return Done{}, err
	}
	return Done{Name: r.Name, State: x.State, TookMs: time.Since(begin).Milliseconds(), Forced: x.Reason == "forced"}, nil
}

// settle waits until the wish is really fulfilled. "Running" is not enough: a
// health check has to pass, or without one the program has to stay alive.
func (m *Module) settle(c *core.Ctx, before *Row, verb string) (Row, error) {
	begin := time.Now()
	for {
		_, e, _ := m.row(before.Engine, before.ID)
		if e == nil {
			return Row{}, fault.New(409, "CTR-NOT-CONNECTED", "The container engine was disconnected meanwhile.", "Connect it again to see what happened.")
		}
		if err := m.read(c, e, []string{before.ID}); err != nil {
			return Row{}, err
		}
		x, _, ok := m.row(before.Engine, before.ID)
		if !ok {
			return Row{}, m.vanished(c, before.ref())
		}
		after := time.Since(begin)
		if verb == "stop" || verb == "pause" {
			return x, nil // the engine answers when it is done
		}
		switch {
		case x.Status == "restarting", x.Status == "exited", x.Status == "dead", x.Status == "running" && x.StartedAt != "" && x.Restarts > 0 && verb != "unpause":
			return x, m.endedAtOnce(c, &x)
		case x.State == Healthy, x.State == Running && after >= stayAlive, verb == "unpause" && x.State == Running:
			return x, nil
		case after >= healthTime && x.State == Unhealthy:
			f := fault.Spec("CTR-04-E1").With("container", x.ID).With("since", x.StartedAt)
			f.Message = fmt.Sprintf("The container runs, but its health check still fails after %d seconds.", int(healthTime.Seconds()))
			f.Next = "Read its log from the time of the start."
			return x, f
		case after >= healthTime:
			return x, nil // its health check needs longer; the state says so
		}
		select {
		case <-c.Done():
			return x, c.Err()
		case <-time.After(askEvery):
		}
	}
}

func (m *Module) endedAtOnce(c *core.Ctx, x *Row) error {
	if x.ExitCode == 0 && x.Status == "exited" && x.Restarts == 0 {
		return nil // a task that is finished
	}
	secs := 0.0
	if a, b := core.ParseTime(x.StartedAt), core.ParseTime(x.FinishedAt); b.After(a) {
		secs = math.Ceil(b.Sub(a).Seconds())
	}
	n := strconv.Itoa(int(secs)) + " seconds"
	if secs <= 1 {
		n = "1 second"
	}
	f := fault.Spec("CTR-04-E2").With("container", x.ID).With("exitCode", x.ExitCode).With("cause", cause(x))
	f.Message = fmt.Sprintf("It stopped after %s with code %d.", n, x.ExitCode)
	f.Next = "Read its last lines."
	if l := m.linesOf(c, x.ref()); l != nil {
		f = f.With("lines", l)
	}
	return f
}

// linesOf reads the end of a log, if the person may see it.
func (m *Module) linesOf(c *core.Ctx, r api.Ref) []string {
	x, _, ok := m.row(r.Engine, r.ID)
	if !ok {
		x = Row{Container: api.Container{Engine: r.Engine, ID: r.ID, Name: r.Name}}
	}
	l, err := m.logCenter()
	if err != nil || !m.may(c, "containers.logs", &x) {
		return nil
	}
	e, err := l.Tail(c, m.source(c, r, ""), logapi.Place{Lines: 50, Limit: 50})
	if err != nil {
		return nil
	}
	lines := make([]string, len(e))
	for i := range e {
		if lines[i] = e[i].Text; len(lines[i]) > 500 {
			lines[i] = strings.ToValidUTF8(lines[i][:500], "") + "…"
		}
	}
	return lines
}

// cause is a likely one, which the interface puts into words.
func cause(x *Row) string {
	switch {
	case x.OOM:
		return "memory"
	case x.ExitCode == 125, x.ExitCode == 126:
		return "not-executable"
	case x.ExitCode == 127:
		return "not-found"
	case x.ExitCode == 132, x.ExitCode == 134, x.ExitCode == 135, x.ExitCode == 136, x.ExitCode == 139:
		return "broken-program"
	case x.ExitCode == 137, x.ExitCode == 143:
		return "ended-from-outside"
	case x.ExitCode == 0:
		return "finished"
	}
	return "program-error"
}

// portTaken looks for the owner of a port after a start has failed.
func (m *Module) portTaken(r *Row) *fault.Fault {
	for _, p := range r.Ports {
		if p.Port == 0 {
			continue
		}
		owner := ""
		m.every(func(x *Row) {
			if x.ID != r.ID && (x.Status == "running" || x.Status == "paused") && slices.ContainsFunc(x.Ports, func(q api.Port) bool { return q.Port == p.Port && q.Protocol == p.Protocol }) {
				owner = x.Name
			}
		})
		if owner == "" && !listens(p.Port, p.Protocol) {
			continue
		}
		f := fault.Spec("CTR-04-E3").With("port", p.Port).With("owner", owner)
		f.Message = fmt.Sprintf("Port %d is used by a service on the server.", p.Port)
		f.Next = "Stop that service, or give this container another port."
		if owner != "" {
			f.Message = fmt.Sprintf("Port %d is used by the container %s.", p.Port, owner)
			f.Next = "Stop that container, or give this one another port."
		}
		return f
	}
	return nil
}

// listens reads the kernel's table of open ports.
func listens(port int, proto string) bool {
	state := "0A"
	if proto == "udp" {
		state = "07"
	}
	for _, f := range []string{"/proc/net/" + proto, "/proc/net/" + proto + "6"} {
		h, err := os.Open(f)
		if err != nil {
			continue
		}
		defer h.Close()
		for s := bufio.NewScanner(h); s.Scan(); {
			w := strings.Fields(s.Text())
			if len(w) < 4 || w[3] != state {
				continue
			}
			_, hexPort, _ := strings.Cut(w[1], ":")
			if b, err := hex.DecodeString(hexPort); err == nil && len(b) == 2 && int(b[0])<<8|int(b[1]) == port {
				return true
			}
		}
	}
	return false
}

// vanished explains a container that is no longer there (CTR-06-E1).
func (m *Module) vanished(ctx context.Context, r api.Ref) error {
	f := fault.Spec("CTR-06-E1").WithStatus(404)
	f.Message, f.Next = "This container does not exist any more.", "Look at the list for its successor."
	var name, project, service, at string
	_ = m.k.Volatile.Read().QueryRowContext(ctx, `SELECT name,project,service,CASE state WHEN 'removed' THEN at ELSE '' END FROM ctr_history WHERE container=? ORDER BY n DESC LIMIT 1`, r.ID).Scan(&name, &project, &service, &at)
	if name == "" {
		name = r.Name
	}
	if at != "" {
		f.Message = "This container was removed " + ago(time.Since(core.ParseTime(at))) + " ago."
		f = f.With("removedAt", at)
	}
	m.every(func(x *Row) {
		if x.ID != r.ID && x.Engine == r.Engine && (x.Name == name || project != "" && service != "" && x.Project == project && x.Service == service) {
			f = f.With("successor", x.ref())
		}
	})
	if f.Data["successor"] != nil {
		f.Next = "Open its successor."
	}
	return f
}

func ago(d time.Duration) string {
	n, unit := int(d.Seconds()), "second"
	switch {
	case d >= 48*time.Hour:
		n, unit = int(d.Hours()/24), "day"
	case d >= 2*time.Hour:
		n, unit = int(d.Hours()), "hour"
	case d >= 2*time.Minute:
		n, unit = int(d.Minutes()), "minute"
	}
	if n = max(n, 1); n > 1 {
		unit += "s"
	}
	return strconv.Itoa(n) + " " + unit
}
