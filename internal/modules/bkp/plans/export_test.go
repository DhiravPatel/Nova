package plans

import (
	"context"
	"time"

	"github.com/nova-desktop/nova/internal/carry"
	"github.com/nova-desktop/nova/internal/modules/alr"
	"github.com/nova-desktop/nova/internal/vault"
)

// Play exchanges the ways to the outside and the clock.
func (m *Module) Play(now func() time.Time, reach func(carry.Place) vault.Store, visit func(context.Context, carry.Place) (carry.Look, error)) {
	m.now = now
	m.reach = func(p carry.Place) vault.Store {
		if p.Kind == localID {
			return disk(p.Folder)
		}
		return reach(p)
	}
	m.visit = visit
}

func (m *Module) Tick()                                  { m.tick(context.Background()) }
func (m *Module) Conditions() ([]alr.Condition, error)   { return m.conditions(context.Background()) }
func (m *Module) Forget()                                { m.cleaned = map[string]time.Time{} }
func Fates(l []*Copy, k Keep, now time.Time) []Fate      { return fates(l, k, now) }
func (p *Plan) Next(t time.Time) time.Time               { return p.next(t) }
func Rate(p carry.Place, l *carry.Look, m string) Rating { return rate(p, l, m) }

// LoseIndex empties the index of all targets. With silent, it does not know that it is empty.
func (m *Module) LoseIndex(silent bool) error {
	q := `DELETE FROM pieces; DELETE FROM packs;`
	if !silent {
		q += ` DELETE FROM complete;`
	}
	_, err := m.idx.Exec(context.Background(), q)
	return err
}
