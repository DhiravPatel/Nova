//go:build !linux

package run

// MNT_NOATIME of macOS.
const noAccessTimes = 0x10000000
