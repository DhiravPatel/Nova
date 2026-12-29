// Package broker is the Engine Broker: the only part that speaks with the
// container engine, after the guard has checked the final settings.
//
// To read it in one go: engine.go (finding the engine, versions, requests),
// containers.go (what is read), act.go (what is changed), logs.go (streams),
// and guard/ (the rules). There is no operation that passes a path, a body or
// a query of the caller on to the engine.
package broker

import (
	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/ops"
)

// Register adds the operations. This list is closed.
func Register(r *ops.Registry) { register(r, here()) }

func register(r *ops.Registry, b *broker) {
	ops.Handle(r, api.OpLook, b.look)
	ops.Stream(r, api.OpEvents, b.events)
	ops.Handle(r, api.OpList, b.list)
	ops.Handle(r, api.OpInspect, b.inspect)
	ops.Handle(r, api.OpChanges, b.changes)
	ops.Handle(r, api.OpReveal, b.reveal)
	ops.Handle(r, api.OpAct, b.act)
	ops.Stream(r, api.OpLogs, b.logs)
}
