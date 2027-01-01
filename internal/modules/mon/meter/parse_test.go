package meter

import (
	"math"
	"testing"
	"time"
)

// Memory looks full but is only used as a file store.
func TestMON01_T03_FileStoreIsFree(t *testing.T) {
	m := parseMem([]byte("MemTotal:        4000000 kB\nMemFree:          100000 kB\nMemAvailable:    3000000 kB\nBuffers:          200000 kB\nCached:          2700000 kB\nShmem:             50000 kB\nSReclaimable:     100000 kB\nSwapTotal:       1000 kB\nSwapFree:         400 kB\n"))
	if m.used() != 1000000*1024 || m.cache() != 2950000*1024 {
		t.Fatalf("%+v used %d cache %d", m, m.used()/1024, m.cache()/1024)
	}
	old := parseMem([]byte("MemTotal: 100 kB\nMemFree: 10 kB\nBuffers: 5 kB\nCached: 50 kB\nShmem: 5 kB\n"))
	if old.available != 60*1024 {
		t.Fatalf("%+v", old)
	}
}

func TestMON01_Parsing(t *testing.T) {
	c := parseStat([]byte("cpu  100 5 50 800 40 1 4 10 30 0\ncpu0 1 1 1 1\n"))
	if c != (cpuTimes{1010, 800, 40, 10}) {
		t.Fatalf("%+v", c)
	}
	some, full := parsePressure([]byte("some avg10=0.00 avg60=0.12 avg300=0.10 total=123456\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=789\n"))
	if some != 123456 || full != 789 {
		t.Fatal(some, full)
	}
	out := map[string]diskCount{}
	parseDisks([]byte(" 259       0 nvme0n1 100 0 2000 30 50 0 4000 60 0 70 90\n 259       1 nvme0n1p1 9 9 9 9 9 9 9 9 9 9 9\n"), map[string]bool{"nvme0n1": true}, out)
	if len(out) != 1 || out["nvme0n1"] != (diskCount{2000 * 512, 4000 * 512, 70, 100, 50, 90, 90}) {
		t.Fatalf("%+v", out)
	}
	in, o := parseNet([]byte("Inter-| Receive | Transmit\n face |bytes packets\n    lo: 9 9 9 9 9 9 9 9 9 9\n  eth0:1000 2 0 0 0 0 0 0 3000 4 0\n"), map[string]bool{"eth0": true})
	if in != 1000 || o != 3000 {
		t.Fatal(in, o)
	}
	if parseKills([]byte("a 1\noom_kill 3\nb 2\n")) != 3 || parseKills(nil) != 0 {
		t.Fatal("kills")
	}
	r, w := parseIO([]byte("259:0 rbytes=10 wbytes=20 rios=1\n8:0 rbytes=5 wbytes=6\n"))
	if r != 15 || w != 26 {
		t.Fatal(r, w)
	}
	m := parseMounts([]byte(`22 1 259:1 / / rw,relatime shared:1 - ext4 /dev/root rw
23 22 0:5 / /dev rw - devtmpfs udev rw
24 22 7:1 / /snap/x ro - squashfs /dev/loop1 ro
25 22 259:1 /home /mnt/a\040b rw - ext4 /dev/root rw
26 22 8:16 / /srv\040data ro - xfs /dev/sdb rw
27 22 0:50 / /net rw - nfs4 server:/x rw
`))
	if len(m) != 2 || m[0].point != "/" || m[1].point != "/srv data" || !m[1].ro {
		t.Fatalf("%+v", m)
	}
}

func TestMON02_CountersThatBeginAgainAreGaps(t *testing.T) {
	if !math.IsNaN(rate(5, 10, time.Second)) || !math.IsNaN(share(5, 10, 100)) || rate(20, 10, 2*time.Second) != 5 {
		t.Fatal("a counter that begins again is not a value")
	}
}

func TestSimulatedValuesFollowTheClock(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	read := func() Sample { s := NewSim(func() time.Time { return now }); x, _ := s.Read(); return x }
	a, b := read(), read()
	for i := range a.Values {
		if a.Values[i] != b.Values[i] || a.Values[i] < 0 || Percentage(Fixed[i]) && a.Values[i] > 100 {
			t.Fatal(Fixed[i], a.Values[i], b.Values[i])
		}
	}
	if !NewSim(nil).Machine().Simulated {
		t.Fatal("simulated values must be marked")
	}
}

func TestMON07_CardsAndWays(t *testing.T) {
	l := parseCards([]byte("Inter-| Receive | Transmit\n face |bytes packets\n    lo: 9 9 9 9 9 9 9 9 9 9\n  eth0:1000 2 0 0 0 0 0 0 3000 4 0\n"))
	if len(l) != 2 || l[1] != (Card{Name: "eth0", In: 1000, Out: 3000}) {
		t.Fatalf("%+v", l)
	}
	w := parseWays([]byte("Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\neth0\t00000000\t0102A8C0\t0003\t0\t0\t0\t00000000\t0\t0\t0\neth1\t0000000A\t00000000\t0001\t0\t0\t0\t000000FF\t0\t0\t0\n"),
		[]byte("00000000000000000000000000000000 00 00000000000000000000000000000000 00 fe80000000000000000000000000fe01 00000400 00000001 00000000 00000003     eth2\n00000000000000000000000000000000 00 00000000000000000000000000000000 00 00000000000000000000000000000000 ffffffff 00000001 00000000 00200200       lo\n"))
	if len(w) != 2 || !w["eth0"] || !w["eth2"] {
		t.Fatal(w)
	}
}
