package guest

import (
	"bufio"
	"context"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/worker/edt/guest/enter"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
)

func TestMain(m *testing.M) {
	// The test program plays the keeper and the first step as well.
	if len(os.Args) > 2 {
		switch os.Args[1] {
		case "part":
			ctx, _ := signal.NotifyContext(context.Background(), syscall.SIGTERM)
			if unit.Run(ctx, os.Args[2]) != nil {
				os.Exit(1)
			}
			os.Exit(0)
		case enter.Role:
			_, _ = os.Stderr.WriteString(enter.Run(os.Args[2:]).Error())
			os.Exit(1)
		}
	}
	os.Exit(m.Run())
}

func house(t *testing.T, plain bool) *House {
	t.Helper()
	exe, _ := os.Executable()
	d, _ := filepath.EvalSymlinks(t.TempDir())
	u := &unit.Units{Root: d, Program: []string{exe, "part"}, Plain: plain}
	t.Cleanup(func() {
		for end := time.Now().Add(10 * time.Second); len(u.List("")) > 0 && time.Now().Before(end); {
			time.Sleep(20 * time.Millisecond)
		}
	})
	return &House{Units: u, Program: []string{exe, enter.Role}, Free: plain}
}

func sh(s string) Spec {
	return Spec{ID: NewID("t"), Title: "test", Dir: "/", Command: []string{"/bin/sh", "-c", s}, Env: map[string]string{"PATH": "/usr/bin:/bin"}, Memory: 200 << 20, Limit: 20 * time.Second}
}

func TestRun(t *testing.T) {
	h := house(t, true)
	big := strings.Repeat("0123456789abcdef", 40_000)
	r, err := h.Run(t.Context(), sh("cat; echo mistake >&2; exit 3"), []byte(big), 1<<20)
	if err != nil || string(r.Out) != big || r.Code != 3 || r.Said != "mistake" {
		t.Fatal(len(r.Out), r.Code, r.Said, err)
	}
	if r, err = h.Run(t.Context(), sh("yes"), nil, 1000); err != nil || !r.Cut || len(r.Out) != 1000 {
		t.Fatal(len(r.Out), r.Cut, err)
	}
	if l := h.Units.List(""); len(l) != 0 {
		t.Fatal("something stays behind:", l)
	}
	if _, err = h.Run(t.Context(), Spec{ID: NewID("t"), Dir: "/", Command: []string{"/no/such/program"}, Limit: 5 * time.Second}, nil, 10); err == nil {
		t.Fatal("a missing program")
	}
}

func TestEDT08_T04_SlowToolIsEnded(t *testing.T) {
	h := house(t, true)
	s := sh("cat >/dev/null; sleep 60")
	s.Limit = 700 * time.Millisecond
	at := time.Now()
	if _, err := h.Run(t.Context(), s, []byte("x"), 10); !errors.Is(err, ErrSlow) || time.Since(at) > 5*time.Second {
		t.Fatal(err, time.Since(at))
	}
}

func TestTalk(t *testing.T) {
	g, err := house(t, true).Start(t.Context(), sh("while read x; do echo got $x; done"))
	if err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(g.Out)
	for _, w := range []string{"one", "two"} {
		_, _ = g.In.WriteString(w + "\n")
		if l, err := r.ReadString('\n'); l != "got "+w+"\n" {
			t.Fatal(l, err)
		}
	}
	g.Stop()
	if g.State().Running() {
		t.Fatal("still there")
	}
}

// The limit is that of the kernel, and a guest without one is not let in.
func TestEDT06_T08_LimitOfTheKernel(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("control groups exist only on Linux")
	}
	if _, err := os.Stat("/run/user"); err != nil || os.Getuid() == 0 {
		t.Skip("needs the systemd of an ordinary account")
	}
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip(err)
	}
	h := house(t, false)
	s := sh("")
	s.Memory, s.Command = 128<<20, []string{py, "-c", "import sys\nsys.stdin.readline()\nx=[bytearray(1<<20) for i in range(600)]\nprint('no limit')"}
	if unit.CanConfine() {
		s.Sandbox = &unit.Sandbox{Must: true, Read: []string{"/usr", "/lib", "/lib64", "/bin", "/etc", "/proc", "/sys"}, Write: []string{"/dev"}}
	}
	g, err := h.Start(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Stop()
	if now, _ := g.Memory(); !g.Limited || now == 0 {
		t.Fatal("limited:", g.Limited, now)
	}
	_, _ = g.In.WriteString("go\n")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if st := g.Over(ctx); st.Reason != unit.ByMemory {
		t.Fatalf("%+v %s", st, g.Said(5))
	}
	h = house(t, true)
	h.Free = false
	if _, err := h.Start(t.Context(), sh("cat")); !errors.Is(err, error(ErrNoLimit)) {
		t.Fatal(err)
	}
}
