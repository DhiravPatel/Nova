package ctr

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/pkg/pkgapi"
)

// Installing an engine, and removing one that NOVA installed (CTR-02). The
// Privileged Helper decides what belongs to an engine; Core only asks for it.

// smallServer is the memory below which Podman is the better advice.
const smallServer = 1200 << 20

func (m *Module) registerInstall() {
	k := m.k
	core.Handle(k, core.Action{Name: "containers.engine.look", Feature: "CTR-02", Risk: core.View, Fresh: core.No}, m.engineLook)
	core.Handle(k, core.Action{Name: "containers.engine.install", Feature: "CTR-02"}, m.engineInstall)
	core.Handle(k, core.Action{Name: "containers.engine.remove", Feature: "CTR-02"}, m.engineRemove)
}

// EngineLookOut is everything that somebody should know before choosing.
type EngineLookOut struct {
	pkgapi.EngineLook
	// Advice is the engine that fits this server.
	Advice string `json:"advice"`
	// Containers run on the engine that would be exchanged or removed.
	Containers []Short `json:"containers"`
}

// Short is a container in a list of names.
type Short struct {
	Engine string `json:"engine"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

func (m *Module) engineLook(c *core.Ctx, in pkgapi.EngineAvoid) (out EngineLookOut, err error) {
	out.Containers = []Short{}
	if out.EngineLook, err = core.Call[pkgapi.EngineLook](c, c.Helper(), pkgapi.OpEngineLook, in); err != nil {
		return out, err
	}
	out.Advice = advice(out.EngineLook)
	kinds := []string{}
	if len(out.Older) > 0 {
		kinds = append(kinds, api.Docker)
	}
	if out.Made != nil && !slices.Contains(kinds, out.Made.Kind) {
		kinds = append(kinds, out.Made.Kind)
	}
	for _, kind := range kinds {
		// Also if it is not connected: these containers would stop.
		l, err := core.Call[api.ListOut](c, c.Broker(), api.OpList, api.ListIn{Engine: kind, Rules: m.facts(c)})
		if err != nil {
			continue // it does not run, so nothing runs on it
		}
		for _, x := range l.Containers {
			out.Containers = append(out.Containers, Short{kind, x.Name, x.Status})
		}
	}
	slices.SortFunc(out.Containers, func(a, b Short) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func advice(l pkgapi.EngineLook) string {
	can := func(kind string) bool {
		return slices.ContainsFunc(l.Choices, func(x pkgapi.EngineChoice) bool { return x.Kind == kind && x.Why == "" })
	}
	if can(pkgapi.Podman) && (l.Memory > 0 && l.Memory < smallServer || !can(pkgapi.Docker)) {
		return pkgapi.Podman
	}
	return pkgapi.Docker
}

type EngineInstallIn struct{ pkgapi.EngineIn }

func (i EngineInstallIn) Object() core.Object {
	return core.Object{Kind: "engine", ID: i.Kind, Name: engineName(i.Kind)}
}

func (m *Module) engineInstall(c *core.Ctx, in EngineInstallIn) (job core.JobInfo, err error) {
	l, err := core.Call[pkgapi.EngineLook](c, c.Helper(), pkgapi.OpEngineLook, in.EngineAvoid)
	if err != nil {
		return job, err
	}
	// Refused before the job begins, with what can be done about it.
	if in.Kind == pkgapi.Docker && len(l.Older) > 0 && len(in.Replace) == 0 {
		f := fault.Spec("CTR-02-E1").With("packages", l.Older)
		f.Message = `An older package called "` + l.Older[0].Name + `" is installed.`
		return job, f
	}
	if l.Range == "" {
		return job, fault.Spec("CTR-02-E2").With("field", "avoid")
	}
	c.Note("engine", in.Kind)
	c.Note("range", l.Range)
	c.Note("replaced", in.Replace)
	by := c.Person.Name
	return m.job(c, core.JobSpec{Kind: "containers.engine.install", Title: "Install " + in.Object().Name, Object: in.Object(), CanStop: true, StopEffect: "What was begun is taken back.", Heavy: true, Locks: []string{"engine", "packages"}}, func(j *core.Job, note core.Data) (any, error) {
		done, err := m.engineRun(j, pkgapi.OpEngineInstall, in.EngineIn)
		if err != nil {
			return nil, err
		}
		note["version"] = done.Version
		note["packages"] = done.Packages
		j.Step("Connecting NOVA to the engine")
		v, err := m.connectNew(j.Ctx, in.Kind, by)
		if err != nil {
			return nil, err
		}
		j.Ctx.EmitFor("engine.installed", in.Object(), core.Data{"engine": v.Name, "version": done.Version, "range": done.Range})
		return done, nil
	})
}

var engineSteps = map[string]string{
	pkgapi.StepSource: "Adding the source of the publisher", pkgapi.StepFetch: "Fetching the packages", pkgapi.StepOlder: "Removing the older packages",
	pkgapi.StepPackages: "Changing the packages", pkgapi.StepSettings: "Writing the settings", pkgapi.StepStart: "Starting the engine",
	pkgapi.StepTest: "Starting a small test container", pkgapi.StepStop: "Stopping its containers", pkgapi.StepBack: "Putting everything back",
}

// engineRun follows the helper through its steps.
func (m *Module) engineRun(j *core.Job, op string, in any) (done pkgapi.EngineDone, err error) {
	call, err := core.Open(j.Ctx, j.Ctx.Helper(), op, in)
	if err != nil {
		return done, err
	}
	defer call.Close()
	ready := false
	for {
		f, err := call.Recv()
		if err != nil {
			if _, end := call.Result(); end != nil {
				return done, end
			}
			if !ready && !errors.Is(err, io.EOF) {
				return done, err
			}
			break
		}
		var s pkgapi.EngineStep
		if err := json.Unmarshal(f.Message, &s); err != nil {
			return done, err
		}
		if s.Done != nil {
			done, ready = *s.Done, true
			continue
		}
		j.Step(engineSteps[s.Step])
	}
	if !ready {
		return done, errors.New("the helper did not say how it ended")
	}
	return done, nil
}

// connectNew follows the engine as soon as the broker may use it. The broker
// starts anew, because its account joins the group of the engine.
func (m *Module) connectNew(c *core.Ctx, kind, by string) (out EngineView, err error) {
	for end := time.Now().Add(connectTime); ; {
		var l []api.Engine
		if l, err = core.Call[[]api.Engine](c, c.Broker(), api.OpLook, struct{}{}); err == nil {
			if i := slices.IndexFunc(l, func(e api.Engine) bool { return e.Kind == kind }); i >= 0 && (l[i].State == api.Works || l[i].State == api.Old) {
				out = EngineView{Engine: l[i], Use: useFull}
				break
			}
			err = fault.New(503, "CTR-ENGINE-LATER", engineName(kind)+" is installed, but NOVA cannot use it yet.", "Wait a moment, then connect it on the page of the engine.")
		}
		if c.Err() != nil || time.Now().After(end) {
			return out, err
		}
		select {
		case <-time.After(askEvery):
		case <-c.Done():
		}
	}
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO ctr_engine VALUES (?,?,?,?) ON CONFLICT(kind) DO UPDATE SET use=excluded.use, at=excluded.at, person=excluded.person`, kind, useFull, core.Now(), by)
		return err
	})
	if err == nil {
		m.follow(kind, useFull)
	}
	return out, err
}

var connectTime = 30 * time.Second

type EngineRemoveIn struct{ pkgapi.EngineRef }

func (i EngineRemoveIn) Object() core.Object {
	return core.Object{Kind: "engine", ID: i.Kind, Name: engineName(i.Kind)}
}

func (m *Module) engineRemove(c *core.Ctx, in EngineRemoveIn) (job core.JobInfo, err error) {
	l, err := core.Call[pkgapi.EngineLook](c, c.Helper(), pkgapi.OpEngineLook, pkgapi.EngineAvoid{})
	if err != nil {
		return job, err
	}
	if l.Made == nil || l.Made.Kind != in.Kind {
		return job, fault.New(409, "CTR-ENGINE-FOREIGN", "NOVA did not install this engine, so it does not remove it.", "Remove its packages in Packages, if nothing needs it any more.")
	}
	c.Note("engine", in.Kind)
	c.Note("packages", l.Made.Packages)
	return m.job(c, core.JobSpec{Kind: "containers.engine.remove", Title: "Remove " + in.Object().Name, Object: in.Object(), Heavy: true, Locks: []string{"engine", "packages"}}, func(j *core.Job, note core.Data) (any, error) {
		done, err := m.engineRun(j, pkgapi.OpEngineRemove, in.EngineRef)
		if err != nil {
			return nil, err
		}
		err = m.k.Tx(context.WithoutCancel(j.Ctx), func(tx *sql.Tx) error {
			_, err := tx.Exec(`DELETE FROM ctr_engine WHERE kind=?`, in.Kind)
			return err
		})
		if err != nil {
			return nil, err
		}
		note["left"] = done.Left
		m.forget(in.Kind)
		return done, nil
	})
}
