//go:build !linux

package web

import (
	"errors"
	"syscall"
)

var errClosed = errors.New("this way to NOVA is closed")

// Development on another system: the address has to be enough.
func onCard(string) func(string, string, syscall.RawConn) error { return nil }
