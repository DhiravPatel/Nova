package main

import (
	"context"
	"log/slog"
	"path/filepath"

	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/preview"
	"github.com/nova-desktop/nova/internal/preview/gate"
	"github.com/nova-desktop/nova/internal/rpc"
)

// runGate starts the gate for visitors of protected addresses beside the
// previews. The returned function ends it and waits, so that the last numbers
// reach Core.
func runGate(ctx context.Context, d paths.Dirs, log *slog.Logger) func() {
	socket := entrance.GateSocket
	if d.Dev {
		socket = filepath.Join(d.Run, "gate.sock")
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go preview.RunShares(ctx, preview.Options{Core: rpc.Unix(d.CoreSocket()), Log: log}, sharesSocket(d))
	go func() {
		defer close(done)
		gate.Run(ctx, gate.Options{Core: rpc.Unix(d.CoreSocket()), Log: log, Socket: socket})
	}()
	return func() { cancel(); <-done }
}

// sharesSocket is where the Front Door reaches the gate for shared previews (PRV-03).
func sharesSocket(d paths.Dirs) string {
	if d.Dev {
		return filepath.Join(d.Run, "share.sock")
	}
	return preview.ShareSocket
}
