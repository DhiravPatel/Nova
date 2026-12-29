package main

import (
	"context"

	"github.com/nova-desktop/nova/internal/paths"
)

// extra holds small inner roles that parts start themselves, such as the
// keeper of a shell. Modules add theirs here.
var extra = map[string]func(ctx context.Context, d paths.Dirs, args []string) error{}
