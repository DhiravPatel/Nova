package chain

import (
	"net/netip"
	"os"
	"slices"
	"strings"
)

// NameServers are those that this place is set to use. If the system has a part
// of its own in between, the servers behind it are named, because they are the
// ones that can differ.
func NameServers() []string {
	l := serversIn("/etc/resolv.conf")
	if len(l) == 1 && l[0] == "127.0.0.53" {
		if up := serversIn("/run/systemd/resolve/resolv.conf"); len(up) > 0 {
			return up
		}
	}
	return l
}

func serversIn(file string) []string {
	b, err := os.ReadFile(file)
	if err != nil {
		return []string{}
	}
	return readServers(string(b))
}

func readServers(s string) []string {
	out := []string{}
	for l := range strings.Lines(s) {
		w := strings.Fields(l)
		if len(w) < 2 || w[0] != "nameserver" || len(out) == 8 {
			continue
		}
		if a, err := netip.ParseAddr(w[1]); err == nil && !slices.Contains(out, a.String()) {
			out = append(out, a.String())
		}
	}
	return out
}
