//go:build !linux

package sec

// here is nil where NOVA cannot protect the server; every operation then says so.
func here() *system { return nil }
