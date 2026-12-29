// Package ops is the list of operations that a part (worker, helper, broker)
// offers to Core. Nothing runs without a valid ticket.
package ops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/ticket"
)

type Call struct {
	context.Context
	Claims ticket.Claims
	Log    *slog.Logger
}

type handler func(c *Call, params []byte, s *rpc.Stream) (any, error)

type Registry struct {
	name string
	mu   sync.RWMutex // tests add operations while the part already listens
	m    map[string]handler
}

func New(name string) *Registry { return &Registry{name: name, m: map[string]handler{}} }

func (r *Registry) add(name string, h handler) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.m[name]; dup {
		panic("operation registered twice: " + name)
	}
	r.m[name] = h
}

// Names lists all operations, for tests of the closed list.
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.m))
	for n := range r.m {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

func Handle[In, Out any](r *Registry, name string, fn func(*Call, In) (Out, error)) {
	r.add(name, func(c *Call, p []byte, _ *rpc.Stream) (any, error) {
		var in In
		if err := Decode(p, &in); err != nil {
			return nil, err
		}
		return fn(c, in)
	})
}

func Stream[In any](r *Registry, name string, fn func(*Call, In, *rpc.Stream) error) {
	r.add(name, func(c *Call, p []byte, s *rpc.Stream) (any, error) {
		var in In
		if err := Decode(p, &in); err != nil {
			return nil, err
		}
		return nil, fn(c, in, s)
	})
}

// Decode is strict: unknown fields and anything behind the value are refused.
func Decode(p []byte, v any) error {
	if len(bytes.TrimSpace(p)) == 0 {
		p = []byte("{}")
	}
	d := json.NewDecoder(bytes.NewReader(p))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return fault.New(422, "INVALID", "The request has a value that does not fit.", "Check the values and try again.").WithDetail(err.Error())
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return fault.New(422, "INVALID", "The request has a value that does not fit.", "Check the values and try again.")
	}
	return nil
}

// Handler checks the ticket and runs the operation. Each run is logged by the
// part itself, so that Core cannot conceal anything.
func (r *Registry) Handler(v *ticket.Verifier, log *slog.Logger) rpc.Handler {
	return func(ctx context.Context, _ rpc.Peer, req rpc.Request, s *rpc.Stream) (any, error) {
		c, err := v.Verify(req.Ticket, req.Op, req.Params)
		if err != nil {
			log.Warn("ticket refused", "op", req.Op)
			return nil, fault.New(403, "TICKET", "This request was not permitted by NOVA's core.", "Try again. If it stays, restart NOVA.")
		}
		r.mu.RLock()
		h, ok := r.m[req.Op]
		r.mu.RUnlock()
		if !ok {
			return nil, fault.New(404, "UNKNOWN-OPERATION", "This part of NOVA does not know that request.", "Restart NOVA so that all parts have the same version.").WithDetail(req.Op)
		}
		start := time.Now()
		res, err := h(&Call{Context: ctx, Claims: c, Log: log}, req.Params, s)
		l := log.With("op", req.Op, "person", c.Person, "audit", c.Audit, "ms", time.Since(start).Milliseconds())
		if err != nil {
			l.Info("operation refused or failed", "code", fault.From(err).Code)
		} else {
			l.Debug("operation done")
		}
		return res, err
	}
}
