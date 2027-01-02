package prj

import (
	"context"
	"maps"
	"slices"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/scr"
	"github.com/nova-desktop/nova/internal/worker/prj"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// ForReleases is offered as "prj.releases" to the Deployment Center: where a
// project lies and what its programs receive.
type ForReleases struct{ m *Module }

// ReleasePlace is a project as the Deployment Center needs it.
type ReleasePlace struct {
	ID, Name, Account, Person string
	Dir                       safefs.Name
	Trusted, ReadOnly         bool
	Parts                     []Part
}

// Settings are what a release was started with. The values of secrets are not
// among them, only which version it was.
type Settings struct {
	Values  map[string]string `json:"values"`
	Secrets map[string]int    `json:"secrets"`
}

// applications is offered by the Deployment Center as "dep.programs": released
// applications receive secrets like the parts of a project.
type applications interface {
	Programs(project string) []scr.Program
	// Restart gives a released application today's values without an interruption.
	Restart(c *core.Ctx, project, app string) error
}

// A project at rest is offered like one that can only be read: nothing is
// released from it, and its schedules wait (PRJ-11).
func placeOf(p *Project) ReleasePlace {
	return ReleasePlace{p.ID, p.Name, p.Account, p.Person, p.Dir, p.Trusted, p.ReadOnly || p.State == archived, p.Parts}
}

// Get returns a project without a question for rights.
func (s ForReleases) Get(id string) (ReleasePlace, bool) {
	p := s.m.get(id)
	if p == nil {
		return ReleasePlace{}, false
	}
	return placeOf(p), true
}

// Find returns a project that the person may see, or "not found".
func (s ForReleases) Find(c *core.Ctx, id string) (ReleasePlace, error) {
	p, err := s.m.find(c, id)
	if err != nil {
		return ReleasePlace{}, err
	}
	return placeOf(p), nil
}

func (s ForReleases) Sees(person *core.Person, id string) bool {
	p := s.m.get(id)
	return p != nil && s.m.sees(person, p)
}

// Now are the settings of today.
func (s ForReleases) Now(ctx context.Context, project, env string, programs []string) (Settings, error) {
	plain, _, err := s.m.plain(ctx, project, env)
	if err != nil {
		return Settings{}, err
	}
	out := Settings{Values: plain, Secrets: map[string]int{}}
	if x, ok := core.Use[*scr.Module](s.m.k, "scr"); ok {
		out.Secrets, err = x.VersionsOf(ctx, project, env, programs)
	}
	return out, err
}

// Hand collects what a release receives. then are the settings of an earlier
// start, nil means today's. gone are secrets of that time without a value.
func (s ForReleases) Hand(ctx context.Context, project, env string, programs []string, then *Settings) (h *unit.Hand, now Settings, gone []string, err error) {
	if then == nil {
		now.Values, _, err = s.m.plain(ctx, project, env)
	} else {
		now.Values = maps.Clone(then.Values)
	}
	if err != nil {
		return nil, now, nil, err
	}
	now.Secrets = map[string]int{}
	h = &unit.Hand{Env: map[string]string{}}
	if x, ok := core.Use[*scr.Module](s.m.k, "scr"); ok {
		var at map[string]int
		if then != nil {
			at = map[string]int{}
			maps.Copy(at, then.Secrets)
		}
		g, used, gone, err := x.HandAt(ctx, project, env, programs, at)
		if err != nil || len(gone) > 0 {
			return nil, now, gone, err
		}
		if now.Secrets = used; g != nil {
			h = g
		}
	}
	values, hide, err := resolve(now.Values, h.Env)
	if err != nil {
		return nil, now, nil, err
	}
	for n, v := range values {
		if _, taken := h.Env[n]; !taken {
			h.Env[n] = v
		}
	}
	h.Hide = append(h.Hide, hide...)
	return h, now, nil, nil
}

// Asked are the names that the files of a project ask for, needed ones first.
func (s ForReleases) Asked(c *core.Ctx, project string) (needed, asked []string, err error) {
	p := s.m.get(project)
	if p == nil {
		return nil, nil, fault.NotFound()
	}
	l, err := core.Call[[]prj.Variable](c, c.WorkerOf(p.Account), "prj.variables", prj.DirIn{Dir: p.Dir})
	if err != nil {
		return nil, nil, err
	}
	for _, v := range l {
		if v.Needed {
			needed = append(needed, v.Name)
		} else {
			asked = append(asked, v.Name)
		}
	}
	slices.Sort(needed)
	slices.Sort(asked)
	return needed, asked, nil
}
