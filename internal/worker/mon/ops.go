// Package mon holds the operations of the Session Worker for the System
// Monitor: what only the account itself may see and do.
package mon

import (
	"github.com/nova-desktop/nova/internal/modules/mon/procs"
	"github.com/nova-desktop/nova/internal/ops"
)

// Register adds the operations.
func Register(r *ops.Registry) {
	var s procs.OwnScanner
	ops.Handle(r, "mon.own", func(*ops.Call, struct{}) ([]procs.Own, error) { return s.Scan() })
	ops.Handle(r, "mon.program", func(c *ops.Call, a procs.Act) (procs.Result, error) { return procs.Do(c, a) })
}
