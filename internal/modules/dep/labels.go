package dep

import (
	"regexp"

	"github.com/nova-desktop/nova/internal/modules/mon/procs"
	wdep "github.com/nova-desktop/nova/internal/worker/dep"
)

// labels gives the units of releases the names that people know. Containers
// get theirs from CTR.
type labels struct{ m *Module }

var unitRule = regexp.MustCompile(`nova-part-([a-z0-9]+-[a-z]+-[a-z0-9]+-[a-z0-9]+)\.service$`)

func (s labels) Label(u procs.Unit) (name, project, projectName string, ok bool) {
	x := unitRule.FindStringSubmatch(u.Name)
	if u.Kind != "personal" || x == nil {
		return "", "", "", false
	}
	_, in, ok := wdep.ParseUnit(x[1])
	if !ok {
		return "", "", "", false
	}
	a := s.m.get(in.App)
	if a == nil {
		return "", "", "", false
	}
	label := in.Env
	for _, e := range a.Envs {
		if e.Name == in.Env {
			label = e.Label
		}
	}
	if ps, err := s.m.projects(); err == nil {
		if p, ok := ps.Get(a.Project); ok {
			projectName = p.Name
		}
	}
	return a.Name + " (" + label + ")", a.Project, projectName, true
}
