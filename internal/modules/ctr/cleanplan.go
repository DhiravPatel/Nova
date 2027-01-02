package ctr

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/aut"
)

// Cleaning up on a schedule (CTR-24, through AUT). Nobody looks at the list
// then, so only what can be made again goes: old images, empty networks and
// the store of the builder. Volumes and containers are never touched. What a
// person marked to stay, images of recent releases and everything young stay,
// as they do by hand.
const cleanWork = "containers.clean"

// CleanPlan is what goes each time.
type CleanPlan struct {
	Engine   string `json:"engine"`
	Days     int    `json:"days"`
	Images   bool   `json:"images,omitempty"`
	Networks bool   `json:"networks,omitempty"`
	Store    bool   `json:"store,omitempty"`
}

// CleanScheduleIn: When is a rule of AUT, such as "every Sunday at 03:00".
type CleanScheduleIn struct {
	CleanPlan
	When string `json:"when"`
	Zone string `json:"zone"`
}

func (i CleanScheduleIn) Object() core.Object { return CleanIn{Engine: i.Engine}.Object() }

func (p CleanPlan) check() error {
	if p.Days < 1 || p.Days > 365 {
		return fault.Invalid("days", "Choose 1 to 365 days.")
	}
	if !p.Images && !p.Networks && !p.Store {
		return fault.Invalid("images", "Choose what is to go.")
	}
	return nil
}

// says is the sentence that Automation shows as the work.
func (p CleanPlan) says() string {
	var l []string
	for _, x := range []struct {
		on   bool
		name string
	}{{p.Images, "images"}, {p.Networks, "networks"}, {p.Store, "the store of the builder"}} {
		if x.on {
			l = append(l, x.name)
		}
	}
	return "Clean up " + engineName(p.Engine) + ": " + strings.Join(l, ", ") + ", if unused and older than " + count(p.Days, "day")
}

func (m *Module) cleanSchedule(c *core.Ctx, in CleanScheduleIn) (v aut.View, err error) {
	if err := m.usable(in.Engine); err != nil {
		return v, err
	}
	if err := in.check(); err != nil {
		return v, err
	}
	a, ok := core.Use[*aut.Module](m.k, "aut")
	if !ok {
		return v, fault.Unavailable("Automation")
	}
	b, err := json.Marshal(in.CleanPlan)
	if err != nil {
		return v, err
	}
	c.Note("plan", in.CleanPlan)
	target := c.Target
	v, err = a.Keep(c, aut.Draft{
		Name: "Clean up " + engineName(in.Engine), When: in.When, Zone: in.Zone, Missed: "once",
		What:   aut.What{Kind: aut.Nova, Source: cleanWork, Command: in.says(), Input: string(b)},
		Limits: aut.Limits{Seconds: 3600, Repeatable: true, Overlap: "skip", Priority: "low", KeepDays: 90, KeepMB: 1},
	})
	c.Target = target
	c.Note("schedule", v.ID)
	return v, err
}

// cleaner is the work itself, as AUT calls it.
type cleaner struct{ m *Module }

func (x cleaner) May(p *core.Person, _ string) bool { return x.m.k.Everywhere(p, "containers.delete") }

func (x cleaner) Do(c *core.Ctx, input string) ([]string, error) {
	m := x.m
	var p CleanPlan
	if err := json.Unmarshal([]byte(input), &p); err != nil {
		return nil, err
	}
	if err := p.check(); err != nil {
		return nil, err
	}
	if err := m.usable(p.Engine); err != nil {
		return nil, err
	}
	c, err := m.k.ForPerson(c, c.Person.ID, "clean.run", "CTR-24") // as it is in the audit log
	if err != nil {
		return nil, err
	}
	l, err := m.cleanLook(c, CleanLookIn{p.Engine, p.Days})
	if err != nil {
		return nil, err
	}
	in := CleanIn{Engine: p.Engine, Days: p.Days, Items: []api.Choice{}, Store: p.Store && l.Store > 0}
	for _, s := range l.Items {
		if s.Keep == "" && (s.Kind == api.CleanImages && p.Images || s.Kind == api.CleanNetworks && p.Networks) {
			in.Items = append(in.Items, api.Choice{Kind: s.Kind, ID: s.ID, Name: s.Name})
		}
	}
	if len(in.Items) == 0 && !in.Store {
		return []string{"Nothing had to go."}, nil
	}
	type end struct {
		out api.CleanOut
		err error
	}
	over := make(chan end, 1)
	work := m.cleaning(in, c.Person.Name)
	job, err := m.job(c, cleanSpec(in), func(j *core.Job, note core.Data) (any, error) {
		note["scheduled"] = true
		out, err := work(j, note)
		o, _ := out.(api.CleanOut)
		over <- end{o, err}
		return out, err
	})
	if err != nil {
		return nil, err
	}
	select {
	case e := <-over:
		if e.err != nil {
			return nil, e.err
		}
		says := []string{fmt.Sprintf("%s removed, %s freed.", count(len(e.out.Removed), "object"), bytesOf(e.out.Freed))}
		if n := len(e.out.Stayed); n > 0 {
			says = append(says, count(n, "object")+" stayed.")
		}
		return says, nil
	case <-c.Done():
		_ = m.k.Jobs.Stop(job.ID)
		return nil, context.Cause(c)
	}
}
