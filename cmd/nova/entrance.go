package main

import (
	"context"

	web "github.com/nova-desktop/nova/internal/helper/entrance"
	"github.com/nova-desktop/nova/internal/paths"
)

// entrance-return takes a change of the web server back that nobody confirmed,
// because the helper or the whole server ended in the middle. systemd calls it.
func init() {
	extra["entrance-return"] = func(ctx context.Context, _ paths.Dirs, args []string) error { return web.Return(ctx, args) }
}
