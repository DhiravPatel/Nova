package ctr

import (
	"context"
	"slices"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/core"
)

// For the entrance of visitors (DOM-02), which leads names to containers.

// Door is what can be reached of one container.
type Door struct {
	Engine, ID, Name, Image, Project string
	Running                          bool
	// Place is what rights decide about; Project is only the name of Compose.
	Place core.Object
	Ports []api.Port
}

// Doors lists all containers from memory. sure is false while an engine does
// not answer: a container that is missing then may still exist.
func (m *Module) Doors() (out []Door, sure bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sure = true
	for _, e := range m.engines {
		sure = sure && e.loaded && e.fault == nil
		for _, r := range e.rows {
			out = append(out, Door{r.Engine, r.ID, r.Name, r.Image, r.Project, r.Status == "running", m.place(r), slices.Clone(r.Ports)})
		}
	}
	return out, sure
}

// Inner is the address of a container in its own network, and its labels.
func (m *Module) Inner(ctx context.Context, d Door) (address string, labels map[string]string, err error) {
	c := m.k.System(ctx, "containers.look", "CTR-06")
	x, err := core.Call[api.Details](c, c.Broker(), api.OpInspect, api.InspectIn{Ref: api.Ref{Engine: d.Engine, ID: d.ID, Name: d.Name}, Rules: m.facts(ctx)})
	if err != nil {
		return "", nil, err
	}
	for _, n := range x.Networks {
		if n.Address != "" {
			return n.Address, x.Labels, nil
		}
	}
	return "", x.Labels, nil
}

// applications is what the Deployment Center tells about its applications.
type applications interface {
	// AppName is the name that people gave, "" if there is no such application.
	AppName(app string) string
}

func (m *Module) application(r *api.Release) string {
	if r == nil {
		return ""
	}
	if d, ok := core.Use[applications](m.k, "dep"); ok {
		return d.AppName(r.App)
	}
	return ""
}
