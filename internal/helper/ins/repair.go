package ins

import (
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/repair"
)

// OpRepairCheck is the reading half of "Repair files from the install
// record". It takes no values: what is compared stands in the record. The
// repair itself needs root on the server and runs from its console.
const OpRepairCheck = "ins.repair-check"

func repairOps(r *ops.Registry) {
	ops.Handle(r, OpRepairCheck, func(c *ops.Call, _ struct{}) (repair.Report, error) {
		return repair.New(paths.FromEnv(), "").Check(c)
	})
}
