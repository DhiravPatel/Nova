// Package logs holds the action "Read a log file that belongs to a service" of
// the closed list of the Privileged Helper (chapter 3.5 of the specification).
//
// The caller names a service, the kernel, or one file by an identity from a
// fixed table (files.go). It can never name a path. Two operations belong to
// this one action: the list of what can be read, and reading.
package logs

import (
	"regexp"
	"strings"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Register adds the operations.
func Register(r *ops.Registry) {
	ops.Handle(r, logapi.OpSources, func(c *ops.Call, _ struct{}) ([]logapi.Source, error) { return sources(c) })
	ops.Stream(r, logapi.OpFollow, func(c *ops.Call, in logapi.FollowIn, s *rpc.Stream) error {
		if err := check(in); err != nil {
			return err
		}
		return follow(c, in, s)
	})
}

// unit is stricter than systemd: no patterns (* ? [), which the reader of the
// journal would expand, and nothing that looks like an option.
var unit = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9:_.\\@-]{0,250}\.(service|socket|timer|mount|automount|swap|path|target|scope|slice)$`)

func check(in logapi.FollowIn) error {
	if in.Lines < 0 || in.Lines > 50_000 || in.Since < 0 || in.Limit < 0 {
		return fault.Invalid("lines", "Choose a number of lines from 1 to 50,000.")
	}
	switch in.Kind {
	case logapi.Service:
		if !unit.MatchString(in.Name) || strings.Contains(in.Name, "..") {
			return fault.Invalid("name", "This is not the name of a service.")
		}
		return nil
	case logapi.Kernel:
		if in.Name == "" {
			return nil
		}
	case logapi.File:
		if _, _, ok := find(in.Name); ok {
			return nil
		}
	}
	return fault.NotFound()
}
