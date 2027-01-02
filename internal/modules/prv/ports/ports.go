// Package ports finds what listens on this server and which program stands
// behind it. The Session Worker, the Privileged Helper and Core use it, each
// with what its own account may see.
package ports

import (
	"cmp"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/nova-desktop/nova/internal/modules/mon/procs"
)

// Listener is one listening socket.
type Listener struct {
	Address netip.Addr
	Port    int
	Only6   bool // answers on the newer address family alone
	UID     uint32
	Inode   uint64
	Cgroup  uint64 // of the program that made the socket, 0 if not known
}

// theirs corrects to whom a door belongs. The worker of an account never
// listens on the network by itself, so what listens in its control group was
// started by the person, for example in a terminal of NOVA.
func theirs(u procs.Unit, uid uint32) procs.Unit {
	if u.InWorker() {
		return procs.Session(uid)
	}
	return u
}

// Entry is a program that listens on a port, with all of its addresses.
type Entry struct {
	Port      int      `json:"port"`
	Addresses []string `json:"addresses"`
	Only6     bool     `json:"only6"`
	UID       uint32   `json:"uid"`
	Account   string   `json:"account"`
	// ID and Start name the program; 0 if it is not known.
	ID      int    `json:"id"`
	Start   uint64 `json:"start"`
	Started string `json:"started,omitempty"`
	Program string `json:"program"`
	Line    string `json:"line,omitempty"` // start line without secrets
	// Certain is false if only the group of the program is known, not which
	// one of several it is. Maybe names them.
	Certain bool       `json:"certain"`
	Maybe   []string   `json:"maybe,omitempty"`
	Unit    procs.Unit `json:"unit"`
	// Forwards is the port inside a container to which the engine passes on.
	Forwards int `json:"forwards,omitempty"`
	// Reach is inside, private or public, from the addresses alone. The
	// firewalls of the server and the provider are not part of it.
	Reach string `json:"reach"`
	// Around tells that the engine opens this port past the firewall.
	Around bool `json:"around"`

	Inodes []uint64 `json:"inodes"`
}

const (
	Inside  = "inside"
	Private = "private"
	Public  = "public"
)

var shared = netip.MustParsePrefix("100.64.0.0/10") // between a provider and its customers, also used by private networks

func inner(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsPrivate() || a.IsLinkLocalUnicast() || shared.Contains(a)
}

// ReachOf says who could get to a listener. own are the addresses of the
// network cards.
func ReachOf(a netip.Addr, own []netip.Addr) string {
	a = a.Unmap()
	switch {
	case a.IsLoopback():
		return Inside
	case !a.IsUnspecified() && inner(a):
		return Private
	case !a.IsUnspecified():
		return Public
	}
	for _, o := range own {
		if o = o.Unmap(); o.IsGlobalUnicast() && !inner(o) {
			return Public
		}
	}
	return Private
}

var width = map[string]int{Inside: 0, Private: 1, Public: 2}

// Wider compares two reaches.
func Wider(a, b string) bool { return width[a] > width[b] }

// Local returns the inner address on which a program answers. The older
// family is preferred, because it is the usual one.
func Local(addresses []string, only6 bool) (netip.Addr, bool) {
	v4, v6 := netip.AddrFrom4([4]byte{127, 0, 0, 1}), netip.IPv6Loopback()
	six := false
	for _, s := range addresses {
		a, err := netip.ParseAddr(s)
		if err != nil {
			continue
		}
		switch {
		case a == v4, a == netip.IPv4Unspecified(), a == netip.IPv6Unspecified() && !only6:
			return v4, true
		case a == v6, a == netip.IPv6Unspecified():
			six = true
		}
	}
	return v6, six
}

// group joins listeners of the same program on the same port.
func group(list []Listener, own []netip.Addr, who func(Listener) Entry) []Entry {
	out := []Entry{}
	for _, l := range list {
		e := who(l)
		i := slices.IndexFunc(out, func(o Entry) bool {
			return o.Port == l.Port && o.UID == l.UID && o.ID == e.ID && o.Unit.ID == e.Unit.ID
		})
		if i < 0 {
			e.Port, e.UID, e.Only6, e.Reach = l.Port, l.UID, true, Inside
			out = append(out, e)
			i = len(out) - 1
		}
		o := &out[i]
		if s := l.Address.String(); !slices.Contains(o.Addresses, s) {
			o.Addresses = append(o.Addresses, s)
		}
		o.Inodes = append(o.Inodes, l.Inode)
		o.Only6 = o.Only6 && l.Only6
		if r := ReachOf(l.Address, own); Wider(r, o.Reach) {
			o.Reach = r
		}
		if o.Program == "docker-proxy" && o.Reach != Inside {
			o.Around = true
		}
	}
	for i := range out {
		slices.Sort(out[i].Addresses)
		slices.Sort(out[i].Inodes)
	}
	slices.SortFunc(out, func(a, b Entry) int { return cmp.Or(cmp.Compare(a.Port, b.Port), cmp.Compare(a.UID, b.UID)) })
	return out
}

// proxied reads which port of the server a forwarder of the engine serves.
func proxied(line string) (host, inside int) {
	w := strings.Fields(line)
	for i := 0; i+1 < len(w); i++ {
		n, _ := strconv.Atoi(w[i+1])
		switch w[i] {
		case "-host-port":
			host = n
		case "-container-port":
			inside = n
		}
	}
	return host, inside
}
