package main

import (
	"context"
	"errors"
	"os"

	"github.com/nova-desktop/nova/internal/broker/looker"
	"github.com/nova-desktop/nova/internal/paths"
)

// Looks into a volume, in a container of its own that the Engine Broker starts.
func init() {
	extra[looker.Role] = func(ctx context.Context, _ paths.Dirs, args []string) error {
		if len(args) != 1 {
			return errors.New("one operation is needed")
		}
		return looker.Run(ctx, args[0], os.Stdin, os.Stdout)
	}
}
