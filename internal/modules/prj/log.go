package prj

import (
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/run/follow"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/prj"
)

// log sends the lines of one part. The keeper has hidden secrets before it
// wrote them, so a search cannot be used to guess one.
func (m *Module) log(c *core.Ctx, p *Project, in LogIn, s *rpc.Stream) error {
	if err := in.Check(); err != nil {
		return err
	}
	after, first := int64(-1), true
	if c.After != nil {
		after = *c.After
	}
	resumed := after >= 0
	return follow.Each(c, c.Worker(), "prj.log", prj.LogIn{PartIn: prj.PartIn{Project: p.ID, Part: in.Part}, After: after, Limit: 2000}, func(x prj.LogMsg) {
		out := in.Message(after, x.Lines)
		out.Live, out.Resumed = first, first && resumed
		if len(x.Lines) > 0 {
			after = out.Seq
		}
		first = false
		_ = s.Send(out) // a browser that has left ends the context
	})
}
