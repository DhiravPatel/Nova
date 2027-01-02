package ctr

import (
	"cmp"
	"slices"

	"github.com/nova-desktop/nova/internal/broker/api"
)

// Places are the running containers, for tests of a connection from there
// (NET-02). The caller asks for the right to each of them.
func (m *Module) Places() []api.Place {
	out := []api.Place{}
	m.every(func(r *Row) {
		if r.State == "running" {
			out = append(out, api.Place{Ref: api.Ref{Engine: r.Engine, ID: r.ID, Name: r.Name}, Project: m.place(r).Project})
		}
	})
	slices.SortFunc(out, func(a, b api.Place) int { return cmp.Compare(a.Name, b.Name) })
	return out
}
