package main

import (
	"context"
	"time"

	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/safemode"
	"github.com/nova-desktop/nova/internal/updater"
)

// countStart notes that Core begins. Three starts in a row that fail lead to
// safe mode (UPD-06), except while an update is being watched: then the
// Updater brings back the version before.
func countStart(ctx context.Context, d paths.Dirs) (m safemode.Mark, end func(error)) {
	if d.Dev {
		return safemode.Load(d), func(error) {}
	}
	st, err := updater.LoadState(d)
	m = safemode.Begin(d, err != nil || st.Over(), time.Now())
	t := time.AfterFunc(safemode.Steady, func() { safemode.Good(d) })
	return m, func(err error) {
		t.Stop()
		if err == nil || ctx.Err() != nil {
			safemode.Good(d) // it was asked to stop
			return
		}
		safemode.Bad(d, err)
	}
}
