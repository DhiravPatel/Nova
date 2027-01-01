//go:build !linux

package guest

import "github.com/nova-desktop/nova/internal/worker/run/unit"

func limited(unit.State, int64) (string, bool)  { return "", false }
func used(string, unit.State) (now, most int64) { return 0, 0 }

// Room is unknown here.
func Room() (free, total int64) { return 0, 0 }

// Waits is unknown here.
func Waits() float64 { return 0 }
