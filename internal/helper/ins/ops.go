// Package ins holds actions of the closed list of the Privileged Helper
// (chapter 3.5 of the specification).
package ins

import "github.com/nova-desktop/nova/internal/ops"

// Register adds the operations.
func Register(r *ops.Registry) {
	repairOps(r)
	privateOps(r)
}
