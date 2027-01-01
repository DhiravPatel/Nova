package alr

import (
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/mon"
)

// lines puts alerts on the time line of the System Monitor (MON-14).
func (m *Module) lines(c *core.Ctx, from, until time.Time) []mon.Change {
	if !c.Can("alerts.read") {
		return nil
	}
	l, err := m.alerts(c, `WHERE opened_at >= ? AND opened_at < ? ORDER BY opened_at DESC LIMIT 300`, core.FormatTime(from), core.FormatTime(until))
	if err != nil {
		m.k.Log.Warn("alerts are missing on the time line", "err", err)
		return nil
	}
	out := []mon.Change{}
	for _, a := range l {
		if seen(c, a) {
			out = append(out, mon.Change{At: a.Opened, Count: 1, Kind: "alert", Name: "alert." + a.Rule, Title: a.Title, Object: core.Object{Kind: "alert", ID: a.ID, Name: a.Object.Name, Project: a.Object.Project}, Source: "nova"})
		}
	}
	return out
}
