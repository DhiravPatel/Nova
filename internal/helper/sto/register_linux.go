package sto

import (
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/worker/sto/stoapi"
)

func (h *helper) registerDevices(r *ops.Registry) {
	ops.Handle(r, stoapi.OpDevices, func(c *ops.Call, in stoapi.DevicesIn) (*stoapi.Devices, error) { return h.readDevices(c, in) })
	ops.Handle(r, stoapi.OpFormat, h.format)
	ops.Handle(r, stoapi.OpMount, h.mount)
	ops.Handle(r, stoapi.OpUnmount, h.unmount)
	ops.Handle(r, stoapi.OpGrow, h.grow)
	ops.Handle(r, stoapi.OpSwap, h.setSwap)
}
