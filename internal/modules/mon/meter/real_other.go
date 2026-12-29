//go:build !linux

package meter

import "github.com/nova-desktop/nova/internal/fault"

// New needs the interfaces of a Linux kernel.
func New() (Source, error) { return nil, fault.Unsupported("Measuring the server") }
