package prm

import (
	"context"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/dsk"
)

func (m *Module) desk() (*dsk.Desk, bool) { return core.Use[*dsk.Desk](m.k, "desk") }

// tell gives a message to one person. A message that is lost changes nothing
// about what was decided, so it is only logged.
func (m *Module) tell(ctx context.Context, person string, n dsk.Note) {
	n.Module = "PRM"
	if d, ok := m.desk(); ok {
		if err := d.Tell(context.WithoutCancel(ctx), person, n); err != nil {
			m.k.Log.Warn("a message about access was not told", "err", err)
		}
	}
}

// tellManagers gives a message to everybody who manages people, except one.
func (m *Module) tellManagers(ctx context.Context, except string, n dsk.Note) {
	l, err := m.managers(ctx, except)
	if err != nil {
		m.k.Log.Warn("a message about access was not told", "err", err)
		return
	}
	n.Need = manage
	for _, p := range l {
		m.tell(ctx, p.ID, n)
	}
}

func (m *Module) settle(ctx context.Context, cause, by string) {
	if d, ok := m.desk(); ok {
		if err := d.Settle(ctx, cause, by); err != nil {
			m.k.Log.Warn("a message about access was not settled", "err", err)
		}
	}
}

// managers are the active people who manage people for the whole server, with
// rights that are not only raised.
func (m *Module) managers(ctx context.Context, except string) ([]*core.Person, error) {
	all, err := m.iam.People(ctx)
	if err != nil {
		return nil, err
	}
	var out []*core.Person
	for _, x := range all {
		if x.State != "active" || x.ID == except {
			continue
		}
		p, err := m.iam.Person(ctx, x.ID)
		if err != nil {
			return nil, err
		}
		if m.k.Everywhere(p, manage) {
			out = append(out, p)
		}
	}
	return out, nil
}
