package safety

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/helper/alone"
)

// The timer runs in a systemd of its own, in a container. It needs root and
// Docker: tools/vm testroot ./internal/helper/safety

func TestMain(m *testing.M) {
	// systemd calls this program as `... safety-return`.
	if p := os.Getenv("NOVA_TEST_SAFETY"); p != "" {
		if os.WriteFile(p, []byte(time.Now().Format(time.RFC3339Nano)), 0o600) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(alone.Main(m))
}

// Installing a package has systemd read its definitions again. The old state
// must not come back later because of that.
func TestSVC11_ReloadDoesNotPostpone(t *testing.T) {
	alone.NeedsSystem(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	mark := t.TempDir() + "/rang"
	m := &Linux{Program: self, Name: "nova-test-safety", Env: []string{"NOVA_TEST_SAFETY=" + mark}}
	ctx := context.Background()
	began := time.Now()
	if err := m.Arm(ctx, 8*time.Second); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Disarm(ctx) })
	for range 5 {
		time.Sleep(time.Second)
		if b, err := exec.Command("systemctl", "daemon-reload").CombinedOutput(); err != nil {
			t.Fatal(err, string(b))
		}
	}
	if _, err := os.Stat(mark); err == nil {
		t.Fatal("too early")
	}
	for time.Since(began) < 20*time.Second {
		if b, err := os.ReadFile(mark); err == nil && len(b) > 0 {
			at, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(b)))
			if took := at.Sub(began); err != nil || took < 7*time.Second || took > 10*time.Second {
				t.Fatal("it rang after", took, err)
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("it did not ring")
}
