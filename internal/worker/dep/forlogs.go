package dep

import "github.com/nova-desktop/nova/internal/release"

// OutputOf is the name of the folder in which the output of a running release
// is kept, for the Log Center.
func OutputOf(in release.UnitIn) string { return unitID(running, in) }
