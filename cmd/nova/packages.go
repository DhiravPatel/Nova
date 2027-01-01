package main

import (
	"context"

	"github.com/nova-desktop/nova/internal/helper/pkg"
	"github.com/nova-desktop/nova/internal/paths"
)

// Two programs that only systemd starts, for the Privileged Helper: one
// changes packages, the other looks which programs use replaced files.
func init() {
	extra[pkg.RunRole] = pkg.RunMain
	extra[pkg.ScanRole] = func(ctx context.Context, _ paths.Dirs, args []string) error { return pkg.ScanMain(ctx, args) }
}
