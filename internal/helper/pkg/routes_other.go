//go:build !linux

package pkg

import "net/netip"

func routes() ([]netip.Prefix, error) { return uniq(nil), nil }
