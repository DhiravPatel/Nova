package dom

import (
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/core"
)

// What the App store needs (APP-02, APP-04). The rights are asked here, as for
// a person who connects the address in this module.

// AppAddress is an address that leads to an application.
type AppAddress struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	State string `json:"state"`
	// Last is the last hour in which somebody visited it, empty if unknown.
	Last string `json:"last,omitempty"`
}

// ForApp connects a name to a port of a container.
func (m *Module) ForApp(c *core.Ctx, name, container string, port int, project string) (AppAddress, error) {
	out, err := m.connect(c, connectIn{Name: name, WWW: "none", Target: Target{Kind: "container", Container: container, Port: port}, Project: project})
	if err != nil {
		return AppAddress{}, err
	}
	r := m.get(out.Address.ID)
	return AppAddress{ID: r.ID, Name: r.name(), State: r.State}, nil
}

// EndForApp disconnects it. One that is gone already is fine.
func (m *Module) EndForApp(c *core.Ctx, id string) error {
	if r := m.get(id); r == nil || r.State == off {
		return nil
	}
	_, err := m.disconnect(c, idIn{ID: id})
	return err
}

// LeadingTo lists the addresses whose routes lead to one of the containers.
func (m *Module) LeadingTo(c *core.Ctx, containers []string) ([]AppAddress, error) {
	out := []AppAddress{}
	for _, r := range m.list() {
		if r.State == off || !slices.ContainsFunc(r.Routes, func(x Route) bool {
			return x.Target.Kind == container && slices.Contains(containers, x.Target.Container)
		}) {
			continue
		}
		a := AppAddress{ID: r.ID, Name: r.name(), State: r.State}
		var at int64
		err := m.k.Volatile.Read().QueryRowContext(c, `SELECT at FROM dom_traffic WHERE step=? AND site=? AND people>0 ORDER BY at DESC LIMIT 1`, hourStep, r.ID).Scan(&at)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return out, err
		}
		if err == nil {
			a.Last = core.FormatTime(time.Unix(at, 0))
		}
		out = append(out, a)
	}
	return out, nil
}
