// Package mon holds the action "End a program or change its priority" of the
// closed list of the Privileged Helper (chapter 3.5 of the specification).
//
// The program is held by a handle of the kernel while its start time, its
// owner and its control group are compared, so that neither a reused number
// nor a chosen name can lead to another program. Vital programs are refused
// here again, whatever Core believes.
package mon

import (
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/mon/procs"
	"github.com/nova-desktop/nova/internal/ops"
)

// Register adds the operations.
func Register(r *ops.Registry) {
	ops.Handle(r, "mon.program", func(c *ops.Call, a procs.Act) (procs.Result, error) {
		if a.ID <= 2 || a.Start == 0 {
			return procs.Result{}, fault.Invalid("id", "This is not a program that can be ended.")
		}
		res, err := procs.Do(c, a)
		c.Log.Info("program", "how", a.How, "id", a.ID, "owner", a.UID, "person", c.Claims.Person, "state", res.State, "count", res.Count)
		return res, err
	})
}
