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

// Unpack is only possible where the system has packages of NOVA.
func Unpack(context.Context, string, []string, string) (map[string]string, error) {
	return nil, fault.Unsupported("Opening a package")
}
