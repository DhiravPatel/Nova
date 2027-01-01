// Package wire speaks with name servers and certificate authorities and opens
// addresses of this server. It runs only in the part `nova names`, which has
// contact with the network but no rights and no records, and may write nothing
// but proofs that are being shown.
package wire

import (
	"context"
	"crypto/x509"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/names"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
)

const (
	idleTime = time.Minute
	callsMax = 32
)

type Options struct {
	// Proofs is entrance.ProofRoot; tests and development choose another one.
	Proofs string
	// Dev permits an authority on this machine and keeps the part running
	// although nobody asks.
	Dev bool
}

type Part struct {
	dev    bool
	proofs proofs
	dns    *resolver
	me     selfCache
	// Replaced in tests:
	webPort string         // port of the web server
	roots   *x509.CertPool // nil: those of the system
	// system asks the name servers that this machine is set to.
	system func(ctx context.Context, name string) ([]netip.Addr, error)
	around func() ([]netip.Addr, []netip.Prefix)
	inner  func(v6 bool) netip.Addr
}

func New(o Options) *Part {
	return &Part{dev: o.Dev, proofs: proofs{o.Proofs}, dns: newResolver(), webPort: "80", around: around, inner: inner, system: system}
}

// Serve answers Core until the context ends or nobody has asked for a while.
// core is Core's account.
func Serve(ctx context.Context, l net.Listener, core uint32, log *slog.Logger, o Options) error {
	idle := idleTime
	if o.Dev {
		idle = 0
		if err := os.MkdirAll(o.Proofs, 0o755); err != nil { //nolint:gosec // read by a web server
			return err
		}
	}
	return New(o).serve(ctx, l, core, log, idle)
}

func (p *Part) serve(ctx context.Context, l net.Listener, core uint32, log *slog.Logger, idle time.Duration) error {
	if err := p.proofs.sweep(); err != nil {
		// Everything else still works; an order tells it to the person.
		log.Warn("the folder for proofs cannot be used", "err", err)
	}
	srv := &rpc.Server{Allow: rpc.AllowUIDs(core), Log: log, Idle: idle, MaxCalls: callsMax, Handler: p.handle}
	return srv.Serve(ctx, l)
}

func (p *Part) handle(ctx context.Context, _ rpc.Peer, r rpc.Request, s *rpc.Stream) (any, error) {
	switch r.Op {
	case names.OpSelf:
		return with(r, func(struct{}) (names.Self, error) { return p.self(ctx) })
	case names.OpLook:
		return with(r, func(in names.LookIn) (names.Look, error) { return p.look(ctx, in) })
	case names.OpAccount:
		return with(r, func(in names.AccountIn) (names.AccountOut, error) { return p.account(ctx, in) })
	case names.OpOrder:
		return with(r, func(in names.OrderIn) (struct{}, error) {
			return struct{}{}, p.order(ctx, in, func(x names.OrderStep) error { return s.Send(x) })
		})
	case names.OpAdvice:
		return with(r, func(in names.AdviceIn) (names.Advice, error) { return p.advice(ctx, in) })
	case names.OpProbe:
		return with(r, func(in names.ProbeIn) (names.ProbeOut, error) { return p.probe(ctx, in) })
	case names.OpCards:
		return with(r, func(struct{}) (names.Cards, error) { return cards(), nil })
	}
	return nil, fault.NotFound()
}

func with[In, Out any](r rpc.Request, fn func(In) (Out, error)) (any, error) {
	var in In
	if err := ops.Decode(r.Params, &in); err != nil {
		return nil, err
	}
	return fn(in)
}

func system(ctx context.Context, name string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", name)
}
