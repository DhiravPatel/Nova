package fil

import (
	"context"
	"time"

	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/fil/rights"
)

func (s *Service) owners(*ops.Call, struct{}) (filapi.Owners, error) { return rights.Owners(), nil }

func (s *Service) rightsPlan(c *ops.Call, in filapi.RightsPlanIn) (*filapi.RightsPlan, error) {
	ctx, cancel := context.WithTimeout(c, 8*time.Second)
	defer cancel()
	return rights.Plan(ctx, in)
}

// rights changes what belongs to this account. The kernel refuses the rest.
func (s *Service) rights(c *ops.Call, in filapi.RightsIn, st *rpc.Stream) error {
	ch, err := rights.Check(in)
	if err != nil {
		return err
	}
	ctx, cancel := stoppable(c, st)
	defer cancel()
	return rights.Serve(ctx, st, nil, false, func(w *rights.Work) error { return w.Do(ch) })
}

// rightsBack gets the former values in groups and an empty one at the end.
func (s *Service) rightsBack(c *ops.Call, _ struct{}, st *rpc.Stream) error {
	return rights.ServeBack(c, st, nil, false)
}
