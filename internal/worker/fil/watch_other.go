//go:build !linux

package fil

import (
	"context"
	"time"

	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

func watch(ctx context.Context, d *safefs.Dir, out chan<- change) string {
	pollCopy(ctx, d, time.Second, out)
	return ""
}

func openBy([]Name) []filapi.Program { return []filapi.Program{} }
