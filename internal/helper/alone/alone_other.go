//go:build !linux

package alone

import "testing"

// Run skips the test, because other systems have no namespaces.
func Run(t *testing.T) { t.Skip("needs Linux") }

// Main runs the tests.
func Main(m *testing.M) int { return m.Run() }

// NeedsSystem skips the test, because other systems have no systemd.
func NeedsSystem(t *testing.T) { t.Skip("needs Linux") }
