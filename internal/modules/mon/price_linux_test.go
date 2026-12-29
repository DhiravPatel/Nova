package mon

import (
	"os"
	"runtime"
	"runtime/debug"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core/coretest"
)

func used() time.Duration {
	var r syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &r)
	return time.Duration(r.Utime.Nano() + r.Stime.Nano())
}

func resident() string {
	b, _ := os.ReadFile("/proc/self/status")
	for l := range strings.Lines(string(b)) {
		if v, ok := strings.CutPrefix(l, "RssAnon:"); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// The whole collector in a real Core: MON-R1 allows one percent of a core.
func TestMON_R1_CollectorInCore(t *testing.T) {
	if os.Getenv("NOVA_PRICE") == "" {
		t.Skip("NOVA_PRICE=1 measures for more than a minute")
	}
	debug.FreeOSMemory()
	t.Log("before:", resident())
	k := coretest.New(t, Register)
	time.Sleep(3 * time.Second)
	runtime.GC()
	var h struct {
		State   string
		Machine struct{ Simulated bool }
	}
	k.As("Viewer").Do("mon.health", nil, "", &h)
	if h.Machine.Simulated {
		t.Fatal("simulated on Linux")
	}
	at, before := time.Now(), used()
	time.Sleep(65 * time.Second)
	p := 100 * (used() - before).Seconds() / time.Since(at).Seconds()
	debug.FreeOSMemory()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	t.Logf("%.3f percent of a core, resident with Core %s, heap %.1f MB", p, resident(), float64(m.HeapAlloc)/1e6)
	if p > 1 {
		t.Error("too expensive")
	}
}
