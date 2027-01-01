package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strconv"

	"github.com/nova-desktop/nova/internal/builder"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/setup"
)

// The Builder runs foreign code in a throwaway sandbox, one process and one
// account for each build (docs/decisions/releases.md).
func init() {
	extra["builder"] = func(ctx context.Context, d paths.Dirs, args []string) error {
		if os.Getuid() == 0 {
			return errors.New("the Builder never runs as root")
		}
		core, err := uidOf(d, setup.CoreAccount)
		if err != nil {
			return err
		}
		port, err := strconv.Atoi(envOr("NOVA_PORT", "8443"))
		if err != nil {
			return err
		}
		o := builder.Options{Dev: d.Dev, Narrow: len(args) == 1 && args[0] == "narrow", Port: port}
		if !d.Dev {
			return builder.ServeOne(ctx, core, slog.Default(), o)
		}
		l, err := rpc.Listen(builder.Socket(d, false), 0o600)
		if err != nil {
			return err
		}
		return builder.Serve(ctx, l, core, slog.Default(), o)
	}
	extra[builder.StepRole] = func(_ context.Context, _ paths.Dirs, args []string) error { return builder.Step(args) }
	extra[builder.BorderRole] = func(ctx context.Context, _ paths.Dirs, _ []string) error { return builder.PrepareBorder(ctx) }
}
