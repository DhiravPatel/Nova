//go:build !linux

package updater

import (
	"context"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/paths"
)

func newMachine(context.Context, paths.Dirs) (machine, error) {
	return nil, fault.Unsupported("Updating")
}
