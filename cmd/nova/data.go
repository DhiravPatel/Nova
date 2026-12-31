package main

import (
	"context"
	"errors"
	"log/slog"
	"os"

	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/wire"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/setup"
)

// The part for databases holds the connections to database servers and carries
// what Core has written, because Core itself has no contact with the network
// (docs/decisions/databases.md).
func init() {
	extra["data"] = func(ctx context.Context, d paths.Dirs, _ []string) error {
		if os.Getuid() == 0 {
			return errors.New("the part for databases never runs as root")
		}
		core, err := uidOf(d, setup.CoreAccount)
		if err != nil {
			return err
		}
		l, err := rpc.Listen(db.Socket(d), 0o600)
		if err != nil {
			return err
		}
		notifyReady()
		return wire.Serve(ctx, l, core, slog.Default(), d.Dev)
	}
}
