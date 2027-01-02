package ports

import (
	"fmt"
	"net/netip"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/modules/mon/procs"
)

func TestNET03_Together(t *testing.T) {
	now := time.Now()
	w := NewWatcher()
	w.now = func() time.Time { return now }
	ap := netip.MustParseAddrPort
	var l []Conn
	for i := range 18_400 {
		l = append(l, Conn{Local: ap("10.0.0.5:443"), Remote: netip.AddrPortFrom(netip.AddrFrom4([4]byte{198, 51, byte(i >> 8 % 4), byte(i % 4)}), uint16(1024+i%60000)), State: "open", UID: 33, Inode: uint64(i + 1), Sent: 2})
	}
	l = append(l, Conn{Local: ap("10.0.0.5:50000"), Remote: ap("203.0.113.1:5432"), State: "left", UID: 1000, Inode: 99_999},
		Conn{Local: ap("127.0.0.1:50001"), Remote: ap("127.0.0.1:443"), State: "closing"}, Conn{Local: ap("10.0.0.5:443"), Remote: ap("172.17.0.9:2000"), State: "opening", UID: 33, Inode: 88_888})
	doors := []Listener{{Address: netip.IPv4Unspecified(), Port: 443}}
	own := []netip.Addr{netip.MustParseAddr("10.0.0.5")}
	inner := []netip.Prefix{netip.MustParsePrefix("172.17.0.0/16")}
	who := func(c Conn) holder { return holder{program: fmt.Sprint("p", c.UID), unit: procs.Unit{ID: "u"}} }
	w.ages(l)
	now = now.Add(time.Minute)
	out := w.together(l, doors, own, inner, who, map[uint32]string{33: "www-data"}, Search{Text: "203.0.113.1"})
	if out.Total != len(l) || out.Found != 1 || out.Singles[0].State != "left" || out.Singles[0].Direction != OutTo {
		t.Fatalf("%d %d %+v", out.Total, out.Found, out.Singles)
	}
	n := out.Rest
	for _, s := range out.Streams {
		n += s.Count
		if s.Other == "172.17.0.9" && (!s.Inner || s.Direction != In || s.Opening != 1) || s.Door == 5432 && (s.Left != 1 || s.Exact || s.SinceMs < 59_000) {
			t.Errorf("%+v", s)
		}
	}
	if n != len(l) || len(out.Streams) > streamsMost || out.Streams[0].Account != "www-data" {
		t.Fatalf("%d of %d, %d streams", n, len(l), len(out.Streams))
	}
	// A new one has an exact age, and what has gone is forgotten.
	w.ages([]Conn{{Inode: 5_000_000}})
	if a := w.first[5_000_000]; len(w.first) != 1 || !a.exact {
		t.Fatalf("%+v", w.first)
	}
}
