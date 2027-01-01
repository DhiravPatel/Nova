package rights

import (
	"context"
	"encoding/json"
	"time"

	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

type allow = func(d *safefs.Dir, n Name, st safefs.Info, owner bool) error

func work(ctx context.Context, st *rpc.Stream, a allow, root bool) *Work {
	last := time.Now()
	return &Work{Ctx: ctx, Root: root, Allow: a,
		Old: func(l []filapi.OldRights) error { return st.Send(filapi.RightsMessage{Old: l}) },
		Told: func(at Name, done int64) {
			if time.Since(last) > 250*time.Millisecond {
				last = time.Now()
				_ = st.Send(filapi.RightsMessage{Progress: &filapi.Progress{Files: done, Now: at}})
			}
		}}
}

// Serve does the work of one call and sends the result.
func Serve(ctx context.Context, st *rpc.Stream, a allow, root bool, fn func(*Work) error) error {
	w := work(ctx, st, a, root)
	if err := fn(w); err != nil {
		return err
	}
	return st.Send(filapi.RightsMessage{Out: &w.Out})
}

// ServeBack gets groups of former values until an empty one comes.
func ServeBack(ctx context.Context, st *rpc.Stream, a allow, root bool) error {
	return Serve(ctx, st, a, root, func(w *Work) error {
		w.Old = nil
		w.begin()
		for {
			f, err := st.Recv()
			if err != nil {
				return err
			}
			var l []filapi.OldRights
			if err := json.Unmarshal(f.Message, &l); err != nil {
				return err
			}
			if len(l) == 0 {
				return nil
			}
			if err := w.Back(l); err != nil {
				return err
			}
		}
	})
}
