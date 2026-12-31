package scr

import (
	"context"
	"time"

	"github.com/nova-desktop/nova/internal/core"
)

// At runs the daily work as if it were this time.
func At(k *core.Kernel, t time.Time) {
	m, _ := core.Use[*Module](k, "scr")
	m.now = func() time.Time { return t }
	m.daily(context.Background())
	m.now = time.Now
}

var DaysLeft = daysLeft

// Again forgets the opened keys, like a restart.
func Again(k *core.Kernel) {
	m, _ := core.Use[*Module](k, "scr")
	m.kmu.Lock()
	m.keys = nil
	m.kmu.Unlock()
}
