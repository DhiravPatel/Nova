//go:build !linux

package logs

import (
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	"github.com/nova-desktop/nova/internal/logline/scan"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
)

func sources(*ops.Call) ([]logapi.Source, error) { return []logapi.Source{}, nil }

func follow(*ops.Call, logapi.FollowIn, *rpc.Stream) error {
	return fault.Unsupported("The log of the system")
}

func search(*ops.Call, logapi.SearchIn, func(scan.Part) error) error {
	return fault.Unsupported("The log of the system")
}

func around(*ops.Call, logapi.AroundIn) (logapi.AroundOut, error) {
	return logapi.AroundOut{}, fault.Unsupported("The log of the system")
}

func look(*ops.Call, logapi.LookIn) (logapi.Look, error) {
	return logapi.Look{}, fault.Unsupported("The log of the system")
}
