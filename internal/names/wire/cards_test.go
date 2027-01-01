package wire

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, s string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "table")
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestINS10_Cards(t *testing.T) {
	v4 := write(t, `Iface	Destination	Gateway 	Flags	RefCnt	Use	Metric	Mask		MTU	Window	IRTT
eth0	00000000	0102A8C0	0003	0	0	100	00000000	0	0	0
eth0	0002A8C0	00000000	0001	0	0	100	00FFFFFF	0	0	0
wg0	0000080A	00000000	0001	0	0	0	00FFFFFF	0	0	0
half	00000000	00000000	0001	0	0	0	00000080	0	0	0
`)
	if w := ways(v4, ways4); len(w) != 1 || !w["eth0"] {
		t.Error(w)
	}
	v6 := write(t, `00000000000000000000000000000000 00 00000000000000000000000000000000 00 fe800000000000000000000000000001 00000400 00000001 00000000 00000003     eth1
fd7a115ca1e000000000000000000000 30 00000000000000000000000000000000 00 00000000000000000000000000000000 00000400 00000001 00000000 00000001 tailscale0
00000000000000000000000000000000 00 00000000000000000000000000000000 00 00000000000000000000000000000000 ffffffff 00000001 00000000 00200200       lo
`)
	if w := ways(v6, ways6); len(w) != 1 || !w["eth1"] {
		t.Error(w)
	}
	near := devices(write(t, `IP address       HW type     Flags       HW address            Mask     Device
10.8.0.7         0x1         0x2         aa:bb:cc:dd:ee:ff     *        lan1
10.8.0.8         0x1         0x0         00:00:00:00:00:00     *        lan1
`))
	if l := near["lan1"]; len(l) != 1 || l[0] != "10.8.0.7" {
		t.Error(near)
	}
	for _, x := range []struct {
		name, event string
		f           net.Flags
		want        string
	}{{"tailscale0", "", net.FlagPointToPoint, "tailscale"}, {"office", "DEVTYPE=wireguard\nINTERFACE=office\n", net.FlagPointToPoint, "wireguard"}, {"br-0123456789ab", "", 0, "containers"}, {"tun0", "", net.FlagPointToPoint, "tunnel"}, {"eth1", "INTERFACE=eth1\n", 0, "network"}} {
		if k := cardKind(x.name, x.event, x.f); k != x.want {
			t.Errorf("%s is %s", x.name, k)
		}
	}
	// The real ones of this machine.
	for _, c := range cards().Cards {
		if c.Name == "" || c.Kind == "" || c.Addresses == nil || c.Devices == nil {
			t.Errorf("%+v", c)
		}
	}
}
