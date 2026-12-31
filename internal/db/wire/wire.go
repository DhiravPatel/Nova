// Package wire speaks with database servers. It runs only in the part
// `nova data`, which has contact with the network but no rights, no files and
// no records.
package wire

import (
	"context"
	"log/slog"
	"net"
	"time"

	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
)

const sessionsMax = 64

// Serve answers Core until the context ends. core is Core's account; stay
// keeps the process although nobody uses a database.
func Serve(ctx context.Context, l net.Listener, core uint32, log *slog.Logger, stay bool) error {
	idle := time.Minute
	if stay {
		idle = 0
	}
	srv := &rpc.Server{Allow: rpc.AllowUIDs(core), Log: log, Idle: idle, MaxCalls: sessionsMax, Handler: func(ctx context.Context, _ rpc.Peer, r rpc.Request, s *rpc.Stream) (any, error) {
		if r.Op != db.OpTest && r.Op != db.OpSession {
			return nil, fault.NotFound()
		}
		var a db.Address
		if err := ops.Decode(r.Params, &a); err != nil {
			return nil, err
		}
		if a.File != "" || a.Kind == db.SQLite {
			return nil, fault.NotFound() // files belong to the worker of a person
		}
		if r.Op == db.OpTest {
			return Test(ctx, a), nil
		}
		return nil, db.ServeSession(ctx, Open, a, s)
	}}
	return srv.Serve(ctx, l)
}
