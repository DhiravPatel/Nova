//go:build !linux

package mon

import (
	"context"
	"time"

	"github.com/nova-desktop/nova/internal/modules/mon/meter"
)

type accounting struct{}

func (*accounting) fill(context.Context, []meter.Group, time.Duration) {}
func (*accounting) close()                                             {}
