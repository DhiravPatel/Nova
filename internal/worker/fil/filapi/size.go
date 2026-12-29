package filapi

import (
	"fmt"

	"github.com/nova-desktop/nova/internal/fault"
)

// Size is a size in words, as the interface writes it.
func Size(n int64) string {
	if n < 1000 {
		return fmt.Sprintf("%d bytes", n)
	}
	f := float64(n)
	for _, u := range []string{"kB", "MB", "GB", "TB", "PB"} {
		if f /= 1000; f < 999.5 {
			if f < 10 {
				return fmt.Sprintf("%.1f %s", f, u)
			}
			return fmt.Sprintf("%.0f %s", f, u)
		}
	}
	return fmt.Sprintf("%.0f EB", f/1000)
}

// TooSmall is FIL-07-E1.
func TooSmall(need, free int64) error {
	f := fault.Spec("FIL-07-E1").WithStatus(507).With("need", need).With("free", free)
	f.Message = fmt.Sprintf("This needs %s, and the target has %s free.", Size(need), Size(free))
	f.Next = "Nothing has started. Choose another target, or free some space."
	return f
}
