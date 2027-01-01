package main

import (
	"context"

	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/worker/edt/guest/enter"
)

// The first step of a language helper, a formatter or a checker of the editor.
func init() {
	extra[enter.Role] = func(_ context.Context, _ paths.Dirs, args []string) error { return enter.Run(args) }
}
