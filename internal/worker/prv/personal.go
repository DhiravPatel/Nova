package prv

import (
	"github.com/nova-desktop/nova/internal/modules/svc/units"
	"github.com/nova-desktop/nova/internal/ops"
)

// registerPersonal adds the look at the person's own services (SVC-01), which
// belong to their account and are invisible for Core.
func registerPersonal(r *ops.Registry) {
	ops.Handle(r, "svc.personal", func(c *ops.Call, _ struct{}) ([]*units.Unit, error) {
		b, err := units.OpenUser(c)
		if b == nil || err != nil {
			return []*units.Unit{}, err
		}
		defer b.Close()
		return b.Services(c)
	})
}
