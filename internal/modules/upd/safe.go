package upd

import (
	"context"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/safemode"
)

// SafeState is what people and the console read about safe mode (UPD-06).
type SafeState struct {
	Active bool           `json:"active"`
	Now    *safemode.Span `json:"now,omitempty"`
	On     []string       `json:"on"`     // switched on again
	Left   []string       `json:"left"`   // modules that are left out now
	Broken []core.Broken  `json:"broken"` // modules that do not start
	Off    []safemode.Off `json:"off"`    // the causes, which stay off
	Last   *safemode.Span `json:"last,omitempty"`
	Missed []string       `json:"missed"` // schedules of the last time in safe mode
}

// shown is how long the last time in safe mode is told.
const shown = 7 * 24 * time.Hour

func (m *module) safeState(ctx context.Context) SafeState {
	x := safemode.Load(m.k.Dirs)
	left, _ := core.Use[[]string](m.k, "modules.left-out")
	s := SafeState{Active: m.k.Doors != nil && x.Active, On: append([]string{}, x.On...), Left: append([]string{}, left...),
		Broken: m.k.BrokenModules(), Off: append([]safemode.Off{}, x.Off...), Missed: []string{}}
	if s.Active {
		s.Now = &x.Now
	}
	if x.Last != nil && m.now().Sub(x.Last.Until) < shown {
		s.Last = x.Last
		// The module for schedules tells what would have run.
		if missed, ok := core.Use[func(context.Context, time.Time, time.Time) ([]string, error)](m.k, "aut.missed"); ok && !s.Active {
			if l, err := missed(ctx, x.Last.Since, x.Last.Until); err == nil && l != nil {
				s.Missed = l
			}
		}
	}
	return s
}

func (m *module) safeActions() {
	m.k.Provide("upd.safe-mode", func() bool { return m.k.Doors != nil })
	core.Handle(m.k, core.Action{Name: "upd.safe-mode", Feature: "UPD-06", Permission: "server.settings", Risk: core.View, Fresh: core.No}, func(c *core.Ctx, _ struct{}) (SafeState, error) { return m.safeState(c), nil })
	core.Handle(m.k, core.Action{Name: "upd.console-safe-mode", Feature: "UPD-06", Permission: core.Local, Risk: core.View, Fresh: core.No}, func(c *core.Ctx, _ struct{}) (SafeState, error) { return m.safeState(c), nil })
}

// safeTold records start, reason and end of safe mode, each once.
func (m *module) safeTold(ctx context.Context) {
	x := safemode.Load(m.k.Dirs)
	tell := func(phase string, s safemode.Span, at time.Time) {
		if at.IsZero() || !m.once(ctx, "safe:"+phase+":"+core.FormatTime(at)) {
			return
		}
		by := s.By
		if by == "" {
			by = "NOVA"
		}
		if err := m.k.Audit.System(ctx, "upd.safe-mode-"+phase, "UPD-06", core.Object{Kind: "server", ID: "server"}, core.Data{"by": by, "reason": s.Reason, "off": x.Without()}); err != nil {
			m.k.Log.Error("safe mode was not recorded", "err", err)
		}
	}
	if x.Active {
		tell("start", x.Now, x.Now.Since)
	} else if x.Last != nil {
		tell("end", *x.Last, x.Last.Until)
	}
}
