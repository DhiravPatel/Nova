package main

import (
	"context"
	"errors"
	"os"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/updater"
)

// count-records tells the Updater how much a copy of the records holds
// (UPD-07). It runs as Core's account on a copy, never on the records in use.
func init() {
	// carry-records keeps in older records what was withdrawn since.
	extra["carry-records"] = func(ctx context.Context, _ paths.Dirs, args []string) error { return updater.RunCarry(ctx, args) }
	extra["count-records"] = func(ctx context.Context, _ paths.Dirs, args []string) error {
		if len(args) != 1 || os.Getuid() == 0 {
			return errors.New("counting needs a copy and an account without rights")
		}
		s, err := core.OpenStore(args[0])
		if err != nil {
			return err
		}
		return errors.Join(updater.PrintCounts(ctx, s.Read()), s.Close())
	}
}
