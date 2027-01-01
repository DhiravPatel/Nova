package mon

import (
	"context"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/modules/mon/ask"
	"github.com/nova-desktop/nova/internal/modules/mon/meter"
	"github.com/nova-desktop/nova/internal/rpc"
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

// A hundred checks every minute may use one percent (MON-13). The asking part
// and the answering server run in this process too, so the real price is lower.
func TestMON13_T07_PriceOfAHundredChecks(t *testing.T) {
	if os.Getenv("NOVA_PRICE") == "" {
		t.Skip("NOVA_PRICE=1 measures for more than a minute")
	}
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(make([]byte, 20<<10)) }))
	defer s.Close()
	dir := t.TempDir()
	root := filepath.Join(dir, "root.pem") // read once, at the first connection
	if err := os.WriteFile(root, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSL_CERT_FILE", root)
	l, err := rpc.Listen(filepath.Join(dir, "s"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	h := ask.Handlers()
	srv := &rpc.Server{Allow: rpc.AllowUIDs(uint32(os.Getuid())), Handler: func(ctx context.Context, p rpc.Peer, r rpc.Request, st *rpc.Stream) (any, error) {
		return h[r.Op](ctx, p, r, st)
	}}
	go func() { _ = srv.Serve(t.Context(), l) }()
	var m *Module
	k := coretest.New(t, func(k *core.Kernel) error {
		m = &Module{k: k, now: time.Now, wake: make(chan struct{}, 1), subs: map[chan struct{}]struct{}{}, usual: map[string]usualValue{}, src: meter.NewSim(nil), manual: true}
		m.scan = &simPrograms{src: m.src}
		m.checks.dial = rpc.Unix(filepath.Join(dir, "s"))
		return m.register()
	})
	for i := range mostChecks {
		k.As("Owner").Do("mon.check.save", Check{Kind: ask.Web, Target: fmt.Sprintf("%s/%d", s.URL, i), Inner: true}, "", nil)
	}
	k.Go(m.checks.run)
	time.Sleep(3 * time.Second)
	at, before := time.Now(), used()
	time.Sleep(61 * time.Second)
	p := 100 * (used() - before).Seconds() / time.Since(at).Seconds()
	m.checks.mu.Lock()
	n := 0
	for _, r := range m.checks.list {
		for _, x := range r.recent {
			if x.OK {
				n++
			}
		}
	}
	m.checks.mu.Unlock()
	t.Logf("%.3f percent of a core, %d answers", p, n)
	if n < mostChecks {
		t.Error("not everything was asked")
	}
	if p > 1 {
		t.Error("too expensive")
	}
}
