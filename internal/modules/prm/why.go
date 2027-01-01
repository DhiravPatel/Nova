package prm

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/catalog"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/iam"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// The explanation comes from the function that decides, so the two cannot
// differ (PRM-10). Only names are looked up beside it.

type WhyIn struct {
	Person     string `json:"person,omitempty"`
	Permission string `json:"permission"`
	Object     *Asked `json:"object,omitempty"`
	Path       string `json:"path,omitempty"`
}

type Linux struct {
	Path  string `json:"path"`
	Owner string `json:"owner"`
	Group string `json:"group"`
	Mode  string `json:"mode"`
	Needs string `json:"needs"`
	OK    bool   `json:"ok"`
}

type Decision struct {
	Allowed     bool     `json:"allowed"`
	Rule        string   `json:"rule"`
	Permission  string   `json:"permission"`
	Allows      string   `json:"allows"`
	Access      *Access  `json:"access,omitempty"`
	Place       *Wanted  `json:"place,omitempty"`
	Person      Who      `json:"person"`
	FullControl bool     `json:"fullControl"`
	Terminal    bool     `json:"terminal"`
	Givers      []string `json:"givers"`
	Linux       *Linux   `json:"linux,omitempty"`
}

func (m *Module) why(c *core.Ctx, in WhyIn) (out Decision, err error) {
	x, ok := catalog.Permissions[in.Permission]
	if !ok {
		return out, fault.Invalid("permission", "This right is not known.")
	}
	p := c.Person
	if in.Person != "" && in.Person != p.ID {
		if !c.MayAll(manage) {
			return out, fault.NotFound()
		}
		if p, err = m.iam.Person(c, in.Person); err != nil {
			return out, err
		}
		if p.State == "removed" {
			return out, fault.NotFound()
		}
	}
	out = Decision{Permission: in.Permission, Allows: x.Allows, Person: Who{p.ID, p.Name}, FullControl: p.FullControl, Terminal: m.k.Allowed(p, "terminal.use"), Givers: []string{}}

	path, known := in.Path, true
	at := core.Object{}
	if in.Object != nil && in.Object.Kind != "" && in.Object.Kind != core.ScopeEverything {
		at = core.Object{Kind: in.Object.Kind, ID: in.Object.ID, Env: in.Object.Env}
		switch at.Kind {
		case core.ScopeEnvironment:
			at.Kind = "app"
		case core.ScopeFolder:
			at.Kind, at.ID = "file", safefs.Name(at.ID).Wire()
		}
		if at.Kind == "file" && path == "" {
			path = at.ID
		}
	} else if path != "" {
		at = core.Object{Kind: "file", ID: path}
	}
	var d core.Decision
	if at.Kind == "" {
		d = m.k.DecideWhole(p, in.Permission)
	} else {
		// The place as the asker knows it. What they cannot see is unknown.
		l, ok := m.k.Places(c, c.Person, at)
		if known = ok && len(l) > 0 && (l[0].Kind == core.OwnThing || c.Sees(l[0]) || c.MayAt(in.Permission, l[0])); !known {
			// The refusal may have come from exactly this object, so nothing
			// is said about it beyond what the refusal said.
			d = core.Decision{Rule: core.RuleUnknown}
		} else if d = m.k.Decide(p, in.Permission, at); d.Place.Kind != "" && d.Place.Kind != core.OwnThing {
			o := d.Place
			if o.Name == "" {
				o.Name = l[0].Name
			}
			out.Place = &Wanted{Object: o, ProjectName: m.projectName(o.Project)}
			if o.Project != "" && !c.Sees(core.Object{Kind: "project", ID: o.Project, Project: o.Project}) {
				out.Place.Project, out.Place.ProjectName = "", ""
			}
		}
	}
	out.Allowed, out.Rule = d.Allowed, d.Rule
	if d.Grant != nil && d.Grant.ID != "" {
		l, err := m.iam.Rights(c, m.k.DB(), `WHERE id = ?`, d.Grant.ID)
		if err != nil {
			return out, err
		}
		if len(l) == 1 {
			a := m.access(c, l[0])
			out.Access = &a
		}
	}
	if d.Rule == core.RuleNoGrant {
		if err := m.ended(c, p.ID, in.Permission, d.Place, &out); err != nil {
			return out, err
		}
	}
	if !out.Allowed {
		if out.Givers, err = m.givers(c, p.ID, in.Permission, d.Place); err != nil {
			return out, err
		}
	}
	if path != "" && known {
		out.Linux = m.linux(c, p, path, in.Permission)
	}
	return out, nil
}

// ended looks for a right that would have allowed it and that ended lately.
func (m *Module) ended(ctx context.Context, who, permission string, at core.Object, out *Decision) error {
	l, err := m.iam.Rights(ctx, m.k.DB(), `WHERE person = ? AND ended_at > ? AND session = '' ORDER BY ended_at DESC LIMIT 100`, who, core.FormatTime(m.now().Add(-30*24*time.Hour)))
	if err != nil {
		return err
	}
	i := slices.IndexFunc(l, func(g iam.Right) bool {
		return g.EndedWhy != "replaced" && g.Holds(permission) && (g.Scope.Kind == core.ScopeEverything && len(g.Except) == 0 || at.Kind != "" && g.Covers(permission, at))
	})
	if i >= 0 {
		a := m.access(ctx, l[i])
		a.EndedBy = ""
		out.Rule, out.Access = core.RuleEnded, &a
	}
	return nil
}

// givers names the people who could give what is missing.
func (m *Module) givers(ctx context.Context, except, permission string, at core.Object) ([]string, error) {
	out := []string{}
	l, err := m.managers(ctx, except)
	if err != nil {
		return nil, err
	}
	for _, p := range l {
		if m.k.Everywhere(p, permission) || at.Kind != "" && m.k.MayAt(p, permission, at) {
			out = append(out, p.Name)
		}
	}
	return out, nil
}

// linux asks the files themselves: once as the person who asks, because they
// must be allowed to see owner and mode, and once as the person in question.
func (m *Module) linux(c *core.Ctx, p *core.Person, path, permission string) *Linux {
	name, err := safefs.FromWire(path)
	if err != nil || name.CheckPath() != nil || !c.May("files.read", core.Object{Kind: "file", ID: path}) {
		return nil
	}
	ctx, cancel := context.WithTimeout(c, 5*time.Second)
	defer cancel()
	s := m.k.System(ctx, "prm.why", "PRM-10")
	s.Person = c.Person
	e, err := core.Call[filapi.Entry](s, s.Worker(), "fil.stat", filapi.PathIn{Path: name})
	if err != nil {
		return nil
	}
	out := &Linux{Path: path, Owner: e.Owner, Group: e.Group, Mode: e.Mode, Needs: "read"}
	if strings.HasSuffix(permission, ".read") || strings.HasPrefix(permission, "logs.") {
		if e.Kind == safefs.Folder {
			out.Needs = "enter"
		}
	} else {
		out.Needs = "write"
	}
	if p.ID != c.Person.ID {
		if p.Account == "" {
			return out
		}
		s.Person = p
		if e, err = core.Call[filapi.Entry](s, s.WorkerOf(p.Account), "fil.stat", filapi.PathIn{Path: name}); err != nil {
			return out // the account cannot even reach it
		}
	}
	out.OK = !e.Locked && (out.Needs != "write" || !e.ReadOnly)
	return out
}
