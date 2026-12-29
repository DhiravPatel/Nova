//go:build !linux

package logs

import (
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
)

func sources(*ops.Call) ([]logapi.Source, error) { return []logapi.Source{}, nil }

func follow(*ops.Call, logapi.FollowIn, *rpc.Stream) error {
	return fault.Unsupported("The log of the system")
}
