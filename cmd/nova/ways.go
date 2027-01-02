package main

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/web"
	webui "github.com/nova-desktop/nova/web"
)

func init() { extra["private"] = runPrivate }

// runDoor answers the web server beside the inner address (INS-08, INS-09).
// The returned function waits for its end.
func runDoor(ctx context.Context, d paths.Dirs, s *web.Server) func() {
	path, more := entrance.DoorSocket, []uint32(nil)
	s.Shares = sharesSocket(d)
	if d.Dev {
		path, more = filepath.Join(d.Run, "door.sock"), []uint32{uint32(os.Getuid())} //nolint:gosec // an account number
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); s.ServeDoor(ctx, path, more...) }()
	return func() { cancel(); <-done }
}

// runPrivate is the part that answers in a private network (INS-10). It runs
// only while that way is chosen.
func runPrivate(ctx context.Context, d paths.Dirs, _ []string) error {
	s := &web.Server{Core: rpc.Unix(d.CoreSocket()), UI: webui.Files(), Log: slog.Default()}
	notifyReady()
	s.ServePrivate(ctx)
	return nil
}
