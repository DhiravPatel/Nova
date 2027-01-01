package fw

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Names of NOVA's own tables. Nothing else is ever written to.
const (
	OwnTable   = "nova_firewall"
	BlockTable = "nova_block"
)

// Door is the wish for one door, in NOVA's own table.
type Door struct {
	Proto string `json:"proto"`
	Port  int    `json:"port"`
	Who   string `json:"who"` // everyone, private, list or nobody
	// From are networks that get in besides.
	From []netip.Prefix `json:"from"`
	// Until: after this moment Then counts.
	Until *time.Time `json:"until,omitempty"`
	Then  *Who       `json:"then,omitempty"`

	Reason string    `json:"reason,omitempty"`
	By     string    `json:"by,omitempty"`
	At     time.Time `json:"at"`
}

// Who is a choice of people without a time.
type Who struct {
	Who  string         `json:"who"`
	From []netip.Prefix `json:"from"`
}

// Now is what counts at a moment.
func (d Door) Now(at time.Time) Who {
	if d.Until != nil && d.Then != nil && !at.Before(*d.Until) {
		return *d.Then
	}
	return Who{d.Who, d.From}
}

// Lets tells whether a source gets past this door.
func (w Who) Lets(a netip.Addr) bool {
	a = a.Unmap()
	return w.Who == Everyone || w.Who == Private && in(PrivateNets, a) || in(w.From, a)
}

// Own is everything that NOVA has to say in the firewall.
type Own struct {
	// Basis closes every door for the internet that is not named.
	Basis bool   `json:"basis"`
	Doors []Door `json:"doors"`
}

// Lets tells whether NOVA's table lets a source to a door.
func (o Own) Lets(a netip.Addr, proto string, port int, at time.Time) bool {
	for _, d := range o.Doors {
		if d.Proto == proto && d.Port == port {
			return d.Now(at).Lets(a)
		}
	}
	return !o.Basis || IsPrivate(a)
}

const (
	MostDoors = 200
	MostFrom  = 200
)

var errOwn = errors.New("the rules contain a value that is not allowed")

func (w Who) check() error {
	if !slices.Contains([]string{Everyone, Private, List, Nobody}, w.Who) || len(w.From) > MostFrom || w.Who == List && len(w.From) == 0 {
		return errOwn
	}
	for _, n := range w.From {
		if !n.IsValid() || n.Bits() == 0 || n != n.Masked() || n.Addr().Is4In6() || n.Addr().Zone() != "" {
			return errOwn
		}
	}
	return nil
}

// Check examines everything again before it is written.
func (o Own) Check() error {
	if len(o.Doors) > MostDoors {
		return errOwn
	}
	seen := map[string]bool{}
	for _, d := range o.Doors {
		k := fmt.Sprint(d.Proto, d.Port)
		if d.Proto != "tcp" && d.Proto != "udp" || d.Port < 1 || d.Port > 65535 || seen[k] || (d.Until == nil) != (d.Then == nil) {
			return errOwn
		}
		seen[k] = true
		if err := (Who{d.Who, d.From}).check(); err != nil {
			return err
		}
		if d.Then != nil {
			if err := d.Then.check(); err != nil {
				return err
			}
		}
	}
	return nil
}

func (w Who) write(b *strings.Builder, before string) {
	if w.Who == Everyone {
		fmt.Fprintf(b, "\t\t%saccept\n", before)
		return
	}
	nets := slices.Clone(w.From)
	if w.Who == Private {
		nets = append(nets, PrivateNets...)
	}
	// Networks inside others would be refused as overlapping.
	slices.SortFunc(nets, func(a, b netip.Prefix) int {
		if a.Bits() != b.Bits() {
			return a.Bits() - b.Bits()
		}
		return a.Addr().Compare(b.Addr())
	})
	var four, six []string
	var kept []netip.Prefix
	for _, n := range nets {
		if covered(kept, n) {
			continue
		}
		kept = append(kept, n)
		if n.Addr().Is4() {
			four = append(four, n.String())
		} else {
			six = append(six, n.String())
		}
	}
	if len(four) > 0 {
		fmt.Fprintf(b, "\t\t%sip saddr { %s } accept\n", before, strings.Join(four, ", "))
	}
	if len(six) > 0 {
		fmt.Fprintf(b, "\t\t%sip6 saddr { %s } accept\n", before, strings.Join(six, ", "))
	}
}

var cardName = regexp.MustCompile(`^[a-zA-Z0-9_.@-]{1,15}$`)

// Text is the table for nft. It replaces an earlier one in one step, so there
// is no moment without rules. Times are in UTC; the unit that loads it sets
// that zone. cards are the present network cards.
//
// The table sits before the redirection to containers, so that a door has the
// number that people know, and the same rule counts for programs and for
// containers. It can only close: what another tool refuses stays refused.
func (o Own) Text(cards []string) (string, error) {
	if err := o.Check(); err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("# Written by NOVA. Change it in the Security app, not here.\n")
	fmt.Fprintf(&b, "table inet %s\ndelete table inet %s\n", OwnTable, OwnTable)
	if !o.Basis && len(o.Doors) == 0 {
		return b.String(), nil
	}
	fmt.Fprintf(&b, "table inet %s {\n", OwnTable)
	for _, d := range o.Doors {
		fmt.Fprintf(&b, "\tchain %s-%d {\n", d.Proto, d.Port)
		if d.Until != nil {
			now := "meta time < \"" + d.Until.UTC().Format(time.DateTime) + "\" "
			Who{d.Who, d.From}.write(&b, now)
			b.WriteString("\t\t" + now + "drop\n")
			d.Then.write(&b, "")
		} else {
			Who{d.Who, d.From}.write(&b, "")
		}
		b.WriteString("\t\tdrop\n\t}\n")
	}
	b.WriteString("\tchain doors {\n\t\ttype filter hook prerouting priority -150; policy accept;\n\t\tiifname \"lo\" accept\n")
	// Containers of this server count as the server itself. A card that only
	// looks like theirs, such as br-lan, must not slip through.
	inner := []string{"docker0", "podman*", "cni-podman*", "br-*"}
	if slices.ContainsFunc(cards, func(n string) bool { return strings.HasPrefix(n, "br-") && !InnerName(n) }) {
		inner = inner[:3]
		for _, n := range cards {
			if strings.HasPrefix(n, "br-") && InnerName(n) && cardName.MatchString(n) {
				inner = append(inner, n)
			}
		}
	}
	for _, n := range inner {
		fmt.Fprintf(&b, "\t\tiifname \"%s\" accept\n", n)
	}
	b.WriteString("\t\tct state established,related accept\n\t\tfib daddr type != local accept\n")
	for _, d := range o.Doors {
		fmt.Fprintf(&b, "\t\t%s dport %d goto %s-%d\n", d.Proto, d.Port, d.Proto, d.Port)
	}
	if o.Basis {
		Who{Private, nil}.write(&b, "")
		b.WriteString("\t\tmeta l4proto { tcp, udp } drop\n")
	}
	b.WriteString("\t}\n}\n")
	return b.String(), nil
}
