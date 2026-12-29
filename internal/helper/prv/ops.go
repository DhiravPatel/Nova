// Package prv holds the action "List ports with their programs" of the closed
// list of the Privileged Helper (chapter 3.5 of the specification). It takes
// no value and changes nothing.
package prv

import (
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
	"github.com/nova-desktop/nova/internal/ops"
)

// Register adds the operation.
func Register(r *ops.Registry) {
	ops.Handle(r, "prv.ports", func(*ops.Call, struct{}) ([]ports.Entry, error) { return ports.Scan() })
}
