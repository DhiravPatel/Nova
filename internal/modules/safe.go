package modules

import (
	"fmt"
	"slices"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/iam"
	"github.com/nova-desktop/nova/internal/safemode"
)

// smallest is what safe mode starts with: sign-in, files with their editor,
// terminal, settings and the page with the repair (UPD-06).
var smallest = []string{"IAM", "INS", "PRM", "DSK", "FIL", "TRM", "EDT", "AUD", "SET", "UPD"}

// needed are modules without which nobody could get in or see what is wrong.
var needed = []string{"IAM", "UPD"}

// Codes lists the modules in the order in which they start.
func Codes() (out []string) {
	for _, m := range all {
		if !slices.Contains(out, m.code) {
			out = append(out, m.code)
		}
	}
	return out
}

// CanBeOff tells whether NOVA works without a module.
func CanBeOff(code string) bool {
	return slices.Contains(Codes(), code) && !slices.Contains(smallest, code)
}

// RegisterFor adds the modules that the mark of safe mode allows. Without a
// mark it is Register. Otherwise a broken module is left out and told, and
// only the needed ones can prevent the start.
func RegisterFor(k *core.Kernel, m safemode.Mark) error {
	if !m.Active && len(m.Off) == 0 {
		return Register(k)
	}
	left := []string{}
	for _, x := range all {
		out := slices.Contains(m.Without(), x.code)
		if m.Active {
			out = !slices.Contains(smallest, x.code) && !slices.Contains(m.On, x.code)
		}
		if out && !slices.Contains(smallest, x.code) {
			if !slices.Contains(left, x.code) {
				left = append(left, x.code)
			}
			continue
		}
		if err := k.Isolate(x.code, x.register); err != nil && slices.Contains(needed, x.code) {
			return fmt.Errorf("module %s: %w", x.code, err)
		}
	}
	k.Provide("modules.left-out", left)
	if m.Active {
		k.Doors = onlyTunnel
	}
	return nil
}

// onlyTunnel refuses everything that does not come from this server itself,
// where the tunnel ends.
func onlyTunnel(m core.Meta) error {
	if iam.Public(m) {
		return fault.New(403, "SAFE-MODE", "NOVA runs in safe mode and can only be reached through the tunnel.", "On your own computer, open the tunnel. The command is shown on the server by: sudo nova doctor")
	}
	return nil
}
