//go:build !linux

package diag

import "context"

func clock(context.Context) Link { return Link{ID: "clock", State: Unknown, Finding: "unknown"} }
