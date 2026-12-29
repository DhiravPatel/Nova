package prj

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/logline"
	logs "github.com/nova-desktop/nova/internal/modules/log"
	"github.com/nova-desktop/nova/internal/modules/run/follow"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/prj"
)

// log sends the lines of one part. The keeper has hidden secrets before it
// wrote them, so a search cannot be used to guess one.
func (m *Module) log(c *core.Ctx, p *Project, in LogIn, s *rpc.Stream) error {
	if len(in.Text) > 200 || len(in.Levels) > 5 {
		return fault.Invalid("text", "Search for at most 200 characters.")
	}
	text := strings.ToLower(in.Text)
	after, first := int64(-1), true
	if c.After != nil {
		after = *c.After
	}
	resumed := after >= 0
	return follow.Each(c, c.Worker(), "prj.log", prj.LogIn{PartIn: prj.PartIn{Project: p.ID, Part: in.Part}, After: after, Limit: 2000}, func(x prj.LogMsg) {
		out := logs.Message{Seq: max(after, 0), Entries: []logs.Entry{}, Live: first, Resumed: first && resumed}
		for _, l := range x.Lines {
			after = l.N
			out.Seq = l.N
			t, cut := logline.Shorten(logline.Clean(l.T))
			e := logs.Entry{ID: strconv.FormatInt(l.At, 36) + "-" + strconv.FormatInt(l.N, 36), At: time.UnixMilli(l.At).UTC().Format(time.RFC3339Nano), Text: t, Level: logline.Level(t), Err: l.S == "e", Cut: cut}
			if text != "" && !strings.Contains(strings.ToLower(t), text) || len(in.Levels) > 0 && !slices.Contains(in.Levels, e.Level) {
				continue
			}
			out.Entries = append(out.Entries, e)
		}
		first = false
		_ = s.Send(out) // a browser that has left ends the context
	})
}
