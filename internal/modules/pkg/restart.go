package pkg

import (
	"context"
	"errors"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/pkg/pkgapi"
	helper "github.com/nova-desktop/nova/internal/helper/svc"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
)

// Stale is something that still uses replaced files.
type Stale struct {
	Use
	Programs []string `json:"programs"`
	Files    []string `json:"files"`
	Count    int      `json:"count"`
	Account  string   `json:"account,omitempty"`
	// Alone: restarting only this renews it. Otherwise Problem is PKG-06-E1.
	Alone   bool         `json:"alone"`
	Problem *fault.Fault `json:"problem,omitempty"`
	// Vital services are restarted in the services window, with the timer that
	// takes the change back.
	Vital string `json:"vital,omitempty"`
	// Seen: visitors notice it.
	Seen bool `json:"seen"`
}

// Restarts is the answer to PKG-06.
type Restarts struct {
	List []Stale `json:"list"` // in the order that interrupts least
	// Server: the machine itself has to start again, and why.
	Server    bool     `json:"server"`
	Kernel    string   `json:"kernel"`
	Installed string   `json:"installed"`
	Patched   string   `json:"patched,omitempty"`
	For       []string `json:"for"`
	Since     string   `json:"since,omitempty"`
}

type showIn struct {
	Show string `json:"show,omitempty"` // all, services, containers or server
}

// weight orders services from those that nobody notices to those of visitors.
var weights = []struct {
	n     int
	parts []string
}{
	{3, []string{"nginx", "apache2", "httpd", "caddy", "haproxy", "traefik", "varnish", "docker", "containerd", "podman"}},
	{2, []string{"mysql", "mariadb", "postgresql", "redis", "valkey", "mongod", "php", "memcached", "rabbitmq", "elasticsearch", "postfix", "dovecot", "named", "gunicorn", "uwsgi", "tomcat"}},
}

func weight(s Stale) int {
	switch s.Kind {
	case "service":
		for _, w := range weights {
			if slices.ContainsFunc(w.parts, func(p string) bool { return strings.HasPrefix(s.Name, p) }) {
				return w.n
			}
		}
		return 0
	case "personal", "container":
		return 4
	case "session":
		return 5
	}
	return 6
}

func (m *Module) sorted(c *core.Ctx, r *pkgapi.Running) []Stale {
	out := []Stale{}
	for _, s := range r.Stale {
		x := Stale{Use: m.named(c, []pkgapi.User{s.User})[0], Programs: s.Programs, Files: s.Files, Count: s.Count, Account: s.Account}
		lists(&x.Programs, &x.Files)
		switch s.Kind {
		case "service":
			u := &units.Unit{Name: s.Name, Names: []string{s.Name}}
			switch x.Vital = units.Vital(u, nil, ""); {
			case units.Never(x.Vital):
				x.Problem = fault.Spec("PKG-06-E1")
			case x.Vital == "":
				x.Alone = true
			}
		case "nova", "system":
			if s.Kind == "system" {
				x.Problem = fault.Spec("PKG-06-E1")
			}
		}
		x.Seen = weight(x) >= 2 && weight(x) <= 4
		out = append(out, x)
	}
	slices.SortStableFunc(out, func(a, b Stale) int {
		if d := weight(a) - weight(b); d != 0 {
			return d
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

func (m *Module) restarts(c *core.Ctx, in showIn) (Restarts, error) {
	if !slices.Contains([]string{"", "all", "services", "containers", "server"}, in.Show) {
		return Restarts{}, fault.Invalid("show", "Choose all, services, containers or the server.")
	}
	l, err := look(c, pkgapi.LookIn{What: pkgapi.LookRunning})
	if err != nil {
		return Restarts{}, err
	}
	r := l.Running
	m.seen(c, r)
	out := Restarts{List: m.sorted(c, r), Server: r.Restart() || r.Marked, Kernel: r.Kernel, Installed: r.Installed, Patched: r.Patched, For: r.For, Since: m.fact(c, factDue)}
	lists(&out.For)
	out.List = slices.DeleteFunc(out.List, func(s Stale) bool {
		switch in.Show {
		case "services":
			return s.Kind != "service" && s.Kind != "personal"
		case "containers":
			return s.Kind != "container"
		case "server":
			return s.Problem == nil
		}
		return false
	})
	return out, nil
}

type againIn struct {
	Units []string `json:"units"`
}

func (in againIn) Object() core.Object {
	l := []string{}
	for _, u := range in.Units {
		l = append(l, strings.TrimSuffix(u, ".service"))
	}
	return core.Object{Kind: "service", ID: strings.Join(in.Units, " "), Name: orNobody(strings.Join(l, ", "))}
}

// Renewed is the result of restarting chosen services.
type Renewed struct {
	Restarted []string `json:"restarted"`
	Failed    []string `json:"failed"`
	Left      []string `json:"left"` // not touched, because one before failed
}

func (m *Module) restarting() {
	core.Handle(m.k, core.Action{Name: "packages.restarts", Feature: "PKG-06"}, m.restarts)
	core.Handle(m.k, core.Action{Name: "packages.renew", Feature: "SVC-02", Timeout: time.Minute}, func(c *core.Ctx, in againIn) (core.JobInfo, error) {
		if len(in.Units) == 0 || len(in.Units) > 100 {
			return core.JobInfo{}, fault.Invalid("units", "Choose at least one service.")
		}
		r, err := look(c, pkgapi.LookIn{What: pkgapi.LookRunning})
		if err != nil {
			return core.JobInfo{}, err
		}
		todo := []string{}
		for _, s := range m.sorted(c, r.Running) { // in the order that interrupts least
			if slices.Contains(in.Units, s.Name) && s.Kind == "service" {
				if !s.Alone {
					if s.Problem != nil {
						return core.JobInfo{}, s.Problem
					}
					return core.JobInfo{}, helper.Refused(s.Vital, s.Name)
				}
				todo = append(todo, s.Name)
			}
		}
		if len(todo) != len(in.Units) {
			return core.JobInfo{}, fault.Invalid("units", "One of these services does not need a restart any more. Look at the list again.")
		}
		c.Note("units", todo)
		return m.k.Jobs.Start(c, core.JobSpec{Kind: "packages.renew", Title: "Restarting " + in.Object().Name, Object: in.Object(), CanStop: true, StopEffect: "Services that were restarted stay so. The others keep running with the old files.", Locks: []string{lock}}, func(j *core.Job) (any, error) {
			out := Renewed{Restarted: []string{}, Failed: []string{}, Left: []string{}}
			var bad error
			for i, u := range todo {
				if j.Err() != nil {
					return out, j.Err()
				}
				j.Progress(int64(i), int64(len(todo)), "steps")
				j.Step("Restarting " + strings.TrimSuffix(u, ".service"))
				if bad = m.again(j, u); bad != nil {
					out.Failed = append(out.Failed, u)
					out.Left = append(out.Left, todo[i+1:]...)
					break
				}
				out.Restarted = append(out.Restarted, u)
			}
			d, phase := core.Data{"restarted": out.Restarted, "failed": out.Failed}, "done"
			if bad != nil {
				phase, d["error"] = "failed", fault.From(bad).Code
			}
			if err := j.Record(phase, d); err != nil {
				m.k.Log.Error("the restart of services is not in the audit log", "err", err)
			}
			if l, err := look(j.With(j), pkgapi.LookIn{What: pkgapi.LookRunning}); err == nil && l.Running != nil {
				m.seen(j, l.Running)
			}
			return out, bad
		})
	})
}

// again restarts one service and watches it for a moment.
func (m *Module) again(j *core.Job, name string) error {
	done, err := core.Call[helper.Done](j.With(j), j.Helper(), "svc.control", helper.Control{Unit: name, Action: "restart"})
	if err != nil {
		return err
	}
	short := strings.TrimSuffix(name, path.Ext(name))
	broken := fault.New(409, "PKG-NOT-BACK", "“"+short+"” did not start again.", "Look at its log. The other services were not touched any more.").With("unit", name)
	if done.Result != "done" {
		return broken.WithDetail(done.Result)
	}
	first := -1
	for end := time.Now().Add(m.watch); ; {
		ctx, cancel := context.WithTimeout(j, 5*time.Second)
		u, err := m.unit(ctx, name)
		cancel()
		if errors.Is(err, units.ErrNoUnit) {
			return nil // it was there only as long as it ran
		}
		if err != nil {
			return err
		}
		if first < 0 {
			first = int(u.Restarts)
		}
		if u.Active == "failed" || u.Sub == "auto-restart" || int(u.Restarts) > first {
			return broken.WithDetail(u.Result)
		}
		if time.Now().After(end) {
			return nil
		}
		select {
		case <-j.Done():
			return j.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}
