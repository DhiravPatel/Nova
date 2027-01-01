// Package aut holds what the Session Worker does for schedules: it runs their
// work as the account that it belongs to, keeps the output within limits, and
// reads and changes the account's own table of repeated jobs.
package aut

import (
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Register adds the operations.
func Register(r *ops.Registry) { Default().Register(r) }

type none struct{}

func (m *Module) Register(r *ops.Registry) {
	ops.Handle(r, "aut.start", func(c *ops.Call, in Work) (State, error) { return m.Start(c, in) })
	ops.Handle(r, "aut.state", func(_ *ops.Call, in RunIn) (State, error) { return m.State(in.Run) })
	ops.Handle(r, "aut.wait", func(c *ops.Call, in RunIn) (State, error) { return m.Wait(c, in.Run) })
	ops.Handle(r, "aut.stop", func(c *ops.Call, in RunIn) (State, error) { return m.Stop(c, in.Run) })
	ops.Handle(r, "aut.tail", func(_ *ops.Call, in LogIn) (LogOut, error) { return m.Tail(in) })
	ops.Stream(r, "aut.log", func(c *ops.Call, in LogIn, s *rpc.Stream) error {
		return m.Follow(c, in, func(o LogOut) error { return s.Send(o) })
	})
	ops.Handle(r, "aut.keep", func(_ *ops.Call, in KeepIn) (KeepOut, error) { return m.Keep(in) })
	ops.Handle(r, "aut.look", func(c *ops.Call, in Work) (LookOut, error) { return m.Look(c, in) })
	ops.Handle(r, "aut.tables", func(c *ops.Call, _ none) ([]Table, error) { return m.Tables(c) })
	ops.Handle(r, "aut.take", func(c *ops.Call, in TakeIn) (none, error) { return none{}, m.Take(c, in) })
	ops.Handle(r, "aut.give", func(c *ops.Call, in GiveIn) (GiveOut, error) { return m.Give(c, in) })
}
