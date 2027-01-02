//go:build !linux

package fil

import "github.com/nova-desktop/nova/internal/worker/safefs"

func otherNames(*safefs.Dir, string) ([]string, error) { return nil, nil }
