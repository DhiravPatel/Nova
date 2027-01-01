package ins

import (
	"context"

	"github.com/nova-desktop/nova/internal/install"
	"github.com/nova-desktop/nova/internal/ops"
)

// OpPrivate is "Start, stop a service" and "Switch the start of a service on or
// off" for one fixed service: the part that answers in a private network
// (INS-10). Which card, address and certificate it uses it learns from Core.
const OpPrivate = "ins.private"

// PrivateIn has no name of a service, so nothing else can be started with it.
type PrivateIn struct {
	On bool `json:"on"`
}

const privateUnit = "nova-private.service"

var systemctl = install.Systemctl // replaced in tests

func privateOps(r *ops.Registry) {
	ops.Handle(r, OpPrivate, func(c *ops.Call, in PrivateIn) (struct{}, error) { return struct{}{}, private(c, in) })
}

func private(ctx context.Context, in PrivateIn) error {
	word := "disable"
	if in.On {
		word = "enable"
	}
	_, err := systemctl(ctx, word, "--now", privateUnit)
	return err
}
