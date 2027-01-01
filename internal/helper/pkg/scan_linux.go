package pkg

import (
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/nova-desktop/nova/internal/helper/pkg/pkgapi"
	"github.com/nova-desktop/nova/internal/modules/mon/procs"
)

var shimID = regexp.MustCompile(`\b[0-9a-f]{64}\b`)

// uses looks at every program of the server itself. What runs in containers
// has its own files, which packages of the server do not change.
func uses() ([]use, error) {
	all, units, err := procs.NewScanner().Scan()
	if err != nil {
		return nil, err
	}
	out := []use{}
	for _, p := range all {
		u := units[p.Group]
		if u.Kind == "container" {
			continue
		}
		b, err := os.ReadFile("/proc/" + strconv.Itoa(p.ID) + "/maps")
		if err != nil || len(b) == 0 {
			continue // ended, or a part of the kernel
		}
		x := use{user: pkgapi.User{Kind: u.Kind, Name: u.Name, UID: u.UID}, program: p.Name}
		// The keeper of a container lives in the group of the engine, but is
		// renewed only together with its container.
		if strings.HasPrefix(p.Name, "containerd-shim") || p.Name == "conmon" {
			if id := shimID.FindString(p.Line); id != "" {
				x.user = pkgapi.User{Kind: "container", Name: id}
			}
		}
		if u.Kind == "session" {
			x.account, x.user.Name = p.Account, p.Account
		}
		if x.files, x.gone = mapped(string(b)); len(x.files)+len(x.gone) > 0 {
			out = append(out, x)
		}
	}
	return out, nil
}
