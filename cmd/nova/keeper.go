package main

import (
	"context"
	"os"

	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/worker/trm/keep"
)

// The keeper of one shell, started by the Session Worker.
func init() {
	extra["keeper"] = func(ctx context.Context, _ paths.Dirs, _ []string) error {
		return keep.Run(ctx, os.Stdin, os.Stdout)
	}
}
