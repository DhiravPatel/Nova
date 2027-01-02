package cards

import (
	"net"
	"testing"
)

func TestNET01_Gateways(t *testing.T) {
	g := gateways4("Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\tMask\neth0\t00000000\t0101A8C0\t0003\t0\t0\t100\t00000000\neth1\t0000000A\t00000000\t0001\t0\t0\t0\t000000FF\n")
	if g["eth0"] != "192.168.1.1" || len(g) != 1 {
		t.Fatal(g)
	}
	g = gateways6("00000000000000000000000000000000 00 00000000000000000000000000000000 00 fe800000000000000000000000000001 00000400 00000001 00000000 00000003 eth0\n")
	if g["eth0"] != "fe80::1" {
		t.Fatal(g)
	}
}

func TestNET01_Read(t *testing.T) {
	f, err := Read()
	if err != nil || f.Host == "" {
		t.Fatalf("%+v %v", f, err)
	}
	for _, c := range f.Cards {
		for _, a := range c.Addresses {
			if net.ParseIP(a.Address) == nil || a.Bits == 0 {
				t.Errorf("%+v", c)
			}
		}
	}
	t.Logf("%+v", f)
}
