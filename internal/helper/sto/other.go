//go:build !linux

package sto

import (
	"encoding/json"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/worker/sto/stoapi"
)

// What register_linux.go carries out.
var devicesOps = []string{stoapi.OpDevices, stoapi.OpFormat, stoapi.OpMount, stoapi.OpUnmount, stoapi.OpGrow, stoapi.OpSwap}

func (h *helper) registerDevices(r *ops.Registry) {
	no := func(*ops.Call, json.RawMessage) (struct{}, error) {
		return struct{}{}, fault.Unsupported("Work on disks")
	}
	for _, n := range devicesOps {
		ops.Handle(r, n, no)
	}
}
