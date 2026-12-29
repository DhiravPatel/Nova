//go:build !linux

package install

import "github.com/nova-desktop/nova/internal/fault"

func freeSpace(string) (int64, error)   { return 0, fault.Unsupported("Reading free space") }
func clockSynced() (synced, known bool) { return false, false }
