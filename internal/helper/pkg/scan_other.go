//go:build !linux

package pkg

import "github.com/nova-desktop/nova/internal/fault"

func uses() ([]use, error) { return nil, fault.Unsupported("The list of running programs") }
