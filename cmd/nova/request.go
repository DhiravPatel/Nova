package main

import (
	"context"

	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/worker/aut"
)

// A scheduled request, started by the keeper of its run.
func init() {
	extra["scheduled-request"] = func(ctx context.Context, _ paths.Dirs, _ []string) error { return aut.RunRequest(ctx) }
}
