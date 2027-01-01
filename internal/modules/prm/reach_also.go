package prm

import "github.com/nova-desktop/nova/internal/core"

// also adds the lines of one module. Two lines for one action are a mistake
// that nobody would see later, so the program does not start with them.
func also(lines map[string]core.Reach) {
	for name, r := range lines {
		if _, twice := reach[name]; twice {
			panic("two lines in the reach table for " + name)
		}
		reach[name] = r
	}
}
