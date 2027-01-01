package api

import (
	"fmt"
	"strconv"
)

// CheckMarker is a remark for the shell, by which NOVA recognises its checks.
const CheckMarker = "# nova-check"

// CheckLine is what runs inside. The path has been checked, so that it holds
// nothing that a shell reads between quotes; a port is a number.
func CheckLine(c PlanCheck) string {
	switch c.Kind {
	case CheckWeb:
		u := "'http://127.0.0.1:" + strconv.Itoa(c.Port) + c.Path + "'"
		t := strconv.Itoa(c.TimeoutSec)
		return "if command -v curl >/dev/null 2>&1; then curl -fsS -o /dev/null --max-time " + t + " " + u + "; else wget -q -T " + t + " -O /dev/null " + u + "; fi " + CheckMarker
	case CheckPort:
		// The table of the kernel tells whether somebody listens. This costs
		// nothing and needs no program but grep.
		return fmt.Sprintf("grep -qE ':%04X 0+:0000 0A' /proc/net/tcp /proc/net/tcp6 %s", c.Port, CheckMarker)
	}
	return c.Command
}

// CheckCommandOf is the command as the engine and Compose write it. Empty if
// the image decides, or nobody.
func CheckCommandOf(c PlanCheck) []string {
	switch {
	case c.Kind == CheckNone || c.Kind == CheckImage || c.Kind == "":
		return nil
	case len(c.Words) > 0:
		return c.Words
	}
	return []string{"CMD-SHELL", CheckLine(c)}
}
