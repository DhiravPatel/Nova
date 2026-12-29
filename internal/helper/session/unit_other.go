//go:build !linux

package session

import (
	"context"

	"github.com/nova-desktop/nova/internal/fault"
)

func startUnit(context.Context, string) error { return fault.Unsupported("Starting a session worker") }
