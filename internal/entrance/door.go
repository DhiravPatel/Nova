package entrance

import (
	"errors"
	"net/netip"
	"slices"
	"strconv"

	"github.com/nova-desktop/nova/internal/fault"
)

// The address of NOVA itself is a site like the others, so that it uses the
// same port, certificates and renewals (INS-08, INS-09, DOM-03-T13). It leads to
// a socket of the Front Door, which decides by itself whom it answers.
//
// Only such a site may have bare addresses as names, and a port of its own.

const (
	// DoorSocket belongs to the Front Door.
	DoorSocket = "/run/nova-door/door.sock"
	// DoorField carries what a service in front of the web server said about the
	// visitor. The Front Door believes it only from services that it knows.
	DoorField = "Nova-Forwarded-For"
)

// IsDoor tells whether a site leads to NOVA itself.
func IsDoor(s Site) bool { return s.door() }

func (s *Site) door() bool { return len(s.Routes) == 1 && s.Routes[0].Target.Kind == Door }

// number tells whether the site is a bare address.
func (s *Site) number() bool {
	if len(s.Names) == 0 {
		return false
	}
	_, err := netip.ParseAddr(s.Names[0])
	return err == nil
}

func (s *Site) nameFits(n string) error {
	a, err := netip.ParseAddr(n)
	if err != nil || !s.door() {
		return nameFits(n)
	}
	if a.String() != n || a.Zone() != "" || a.Is4In6() || !a.IsGlobalUnicast() {
		return errors.New("This is not an address of a server.")
	}
	return nil
}

func checkDoors(s *State, r Rules) error {
	bare := false
	ports := map[int]bool{}
	for i := range s.Sites {
		x := &s.Sites[i]
		leads := slices.ContainsFunc(x.Routes, func(r Route) bool { return r.Target.Kind == Door })
		if !leads {
			if x.Port != 0 {
				return wrong("port", "Only the address of NOVA itself has a port of its own.").With("site", clip(x.ID, 64))
			}
			continue
		}
		q := x.Routes[0]
		if !x.door() || q.Path != "/" || q.Strip || q.Notice != nil || x.Gate != nil || x.Notice != nil || x.Hooks || x.Record || x.ToMain || len(x.Redirects) > 0 {
			return wrong("routes", "The address of NOVA itself has nothing but its one target.").With("site", clip(x.ID, 64))
		}
		numbers := 0
		for _, n := range x.Names {
			if _, err := netip.ParseAddr(n); err == nil {
				numbers++
			}
		}
		if numbers > 0 && numbers < len(x.Names) {
			return wrong("names", "Names and bare addresses cannot be mixed.").With("site", clip(x.ID, 64))
		}
		if x.Port == 0 {
			if numbers > 0 && bare {
				return wrong("names", "Only one site can answer for a bare address.").With("site", clip(x.ID, 64))
			}
			bare = bare || numbers > 0
			continue
		}
		if x.Port < 1 || x.Port > 65535 || x.Port == 80 || x.Port == 443 || x.Port == 22 || slices.Contains(r.OwnPorts, x.Port) || ports[x.Port] {
			return fault.New(422, "DOM-PORT", "Port "+strconv.Itoa(x.Port)+" cannot be used for the address of NOVA.", "Choose 443 or another free port.").With("field", "port").With("site", clip(x.ID, 64))
		}
		ports[x.Port] = true
	}
	return nil
}

// hostOf is the form of a name in an address.
func hostOf(n string) string {
	if a, err := netip.ParseAddr(n); err == nil && a.Is6() {
		return "[" + n + "]"
	}
	return n
}

// https is the port at which a site answers.
func (l Layout) https(x *site) int {
	if x.Port > 0 {
		return x.Port
	}
	return l.HTTPS
}

func (l Layout) portOf(x *site) string {
	if x.Port > 0 {
		return ":" + strconv.Itoa(x.Port)
	}
	return l.port()
}
