// Package logs holds the operations of the Session Worker for this module:
// following a growing file that the person's own account may read.
package logs

import (
	"errors"
	"io"
	"os"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	"github.com/nova-desktop/nova/internal/logline"
	"github.com/nova-desktop/nova/internal/logline/tail"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Register adds the operations.
func Register(r *ops.Registry) {
	ops.Stream(r, logapi.OpFollow, func(c *ops.Call, in logapi.FileIn, s *rpc.Stream) error {
		if err := in.Path.CheckPath(); err != nil {
			return err
		}
		if in.Lines < 0 || in.Lines > 50_000 || in.Since < 0 || in.Limit < 0 {
			return fault.Invalid("lines", "Choose a number of lines from 1 to 50,000.")
		}
		open := func() (*os.File, error) {
			d, n, err := safefs.Resolve(in.Path)
			if err != nil {
				return nil, err
			}
			defer d.Close()
			f, _, err := d.OpenFile(n)
			return f, err
		}
		t, err := tail.New(c, open, in.Lines, in.Since, in.Limit)
		if err != nil {
			return safefs.Fault(err, in.Path)
		}
		defer t.Close()
		if err := logline.Pump(c, t.Next, func(b logline.Batch) error { return s.Send(b) }); !errors.Is(err, io.EOF) {
			return err
		}
		return nil
	})
}
