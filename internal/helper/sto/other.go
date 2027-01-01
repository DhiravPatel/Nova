//go:build !linux

package sto

import (
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
)

func (h *helper) registerDevices(r *ops.Registry) {
	no := func(*ops.Call, struct{}) (struct{}, error) { return struct{}{}, fault.Unsupported("Work on disks") }
	for _, n := range devicesOps {
		ops.Handle(r, n, no)
	}
}
