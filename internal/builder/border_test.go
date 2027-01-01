package builder

import (
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func addrs(l ...string) (out []netip.Addr) {
	for _, s := range l {
		out = append(out, netip.MustParseAddr(s))
	}
	return out
}

func TestNameServers(t *testing.T) {
	own := addrs("192.168.1.5", "203.0.113.9")
	for name, c := range map[string]struct{ configured, behind, use, allow []netip.Addr }{
		"public":               {addrs("9.9.9.9"), nil, addrs("9.9.9.9"), nil},
		"in the network":       {addrs("192.168.1.1", "9.9.9.9"), nil, addrs("192.168.1.1", "9.9.9.9"), addrs("192.168.1.1")},
		"stub, public behind":  {addrs("127.0.0.53"), addrs("9.9.9.9"), addrs("9.9.9.9"), nil},
		"stub, private behind": {addrs("127.0.0.53"), addrs("10.0.0.2"), addrs("10.0.0.2"), addrs("10.0.0.2")},
		"stub, cloud behind":   {addrs("127.0.0.53"), addrs("169.254.169.254"), addrs("127.0.0.53"), addrs("127.0.0.53")},
		"cloud only":           {addrs("169.254.169.254"), nil, nil, nil},
		"on this machine":      {addrs("127.0.0.1", "192.168.1.5"), nil, nil, nil},
		"stub without others":  {addrs("127.0.0.54"), nil, addrs("127.0.0.54"), addrs("127.0.0.54")},
	} {
		use, allow := nameServers(c.configured, c.behind, own)
		if !slices.Equal(use, c.use) || !slices.Equal(allow, c.allow) {
			t.Errorf("%s: %v, except %v", name, use, allow)
		}
	}
	got := strings.Join(borderArgs(addrs("127.0.0.1", "203.0.113.9", "::1", "fd00::5"), addrs("127.0.0.53")), "|")
	if got != "set-property|--runtime|novabuild.slice|IPAddressAllow=|IPAddressDeny=|IPAddressAllow=127.0.0.53|IPAddressDeny=203.0.113.9 fd00::5" {
		t.Error(got)
	}
	if a := descriptions; !denied(netip.MustParseAddr(a[0])) || denied(netip.MustParseAddr("9.9.9.9")) {
		t.Error("denied")
	}
}

// The units carry the border. They have to say the same as this package, and
// the two kinds may differ only in what makes the narrow one narrow.
func TestUnitsMatch(t *testing.T) {
	read := func(n string) string {
		b, err := os.ReadFile("../../packaging/systemd/" + n)
		if err != nil {
			t.Skip("the units are not here")
		}
		return string(b)
	}
	wide, narrow := read("nova-builder@.service"), read("nova-builder-narrow@.service")
	names := map[string][]string{"localhost": {"127.0.0.0/8", "::1/128"}, "link-local": {"169.254.0.0/16", "fe80::/64"}, "multicast": {"224.0.0.0/4", "ff00::/8"}}
	var got []string
	for _, m := range regexp.MustCompile(`(?m)^IPAddressDeny=(.*)$`).FindAllStringSubmatch(wide, -1) {
		for _, w := range strings.Fields(m[1]) {
			if l, ok := names[w]; ok {
				got = append(got, l...)
			} else {
				got = append(got, w)
			}
		}
	}
	want := slices.Clone(Denied)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("the unit denies\n%v\nthe package\n%v", got, want)
	}
	if strings.Contains(wide, "IPAddressAllow=") {
		t.Error("the wide unit has an exception")
	}
	a, b := strings.Split(wide, "\n"), strings.Split(narrow, "\n")
	var more []string
	i := 0
	for _, l := range b {
		if i < len(a) && a[i] == l {
			i++
			continue
		}
		if i < len(a) && (strings.HasPrefix(l, "Description=") || strings.HasPrefix(l, "ExecStart=") || strings.HasPrefix(l, "User=")) {
			i++
		}
		more = append(more, l)
	}
	if i != len(a) || len(more) != 7 || more[6] != "IPAddressAllow=127.0.0.1" || more[2] != "ExecStart=/usr/bin/nova builder narrow" {
		t.Errorf("%d of %d lines are the same, more:\n%s", i, len(a), strings.Join(more, "\n"))
	}
}
