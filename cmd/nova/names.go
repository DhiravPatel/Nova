package main

import (
	"context"
	"errors"
	"log/slog"
	"os"

	"github.com/nova-desktop/nova/internal/names"
	"github.com/nova-desktop/nova/internal/names/wire"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/setup"
)

// The part for names asks name servers and certificate authorities and opens
// addresses of this server, because Core itself has no contact with the
// network (docs/decisions/domains.md).
func init() {
	extra["names"] = func(ctx context.Context, d paths.Dirs, _ []string) error {
		if os.Getuid() == 0 {
			return errors.New("the part for names never runs as root")
		}
		core, err := uidOf(d, setup.CoreAccount)
		if err != nil {
			return err
		}
		l, err := rpc.Listen(names.Socket(d), 0o600)
		if err != nil {
			return err
		}
		notifyReady()
		return wire.Serve(ctx, l, core, slog.Default(), wire.Options{Proofs: names.ProofRoot(d), Dev: d.Dev})
	}
}
