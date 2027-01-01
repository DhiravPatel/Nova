//go:build !linux

package fil

import (
	"context"
	"time"

	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

func watch(ctx context.Context, d *safefs.Dir, out chan<- change) (why, setting string) {
	pollCopy(ctx, d, time.Second, out)
	return "", ""
}

func watchBelow(_ context.Context, _ *safefs.Dir, out chan<- change) {
	out <- change{deep: &filapi.Deep{Partial: true}}
}

func openBy([]Name) []filapi.Program { return []filapi.Program{} }
