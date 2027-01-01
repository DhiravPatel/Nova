package ctr

import (
	"context"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/aud"
)

// forHistory is offered as "history.container" (AUD-03). A container has a new
// identity after each update, so its history goes by engine and name, and one
// action can concern several containers of a stack.
func (m *Module) forHistory(ctx context.Context, id string) (out aud.Known, ok bool) {
	at, ok := m.locate(ctx, nil, core.Object{Kind: "container", ID: id})
	if !ok {
		return out, false
	}
	m.every(func(r *Row) {
		if r.Kept || r.Engine+"/"+r.Name != at[0].ID {
			return
		}
		out.IDs, out.Names = append(out.IDs, r.ID, at[0].ID), []string{r.Name}
		if r.Project != "" {
			out.Within = append(out.Within, core.Object{Kind: "project", ID: r.Project})
		}
		// The present one may have taken the place of an older one. Only if
		// nobody in NOVA did that, its time is the time of the creation.
		out.Born = core.ParseTime(r.CreatedAt)
	})
	return out, true
}
