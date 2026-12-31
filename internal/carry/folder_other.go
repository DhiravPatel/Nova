//go:build !linux

package carry

func sameDisk(a, b uint64) bool { return a == b }
