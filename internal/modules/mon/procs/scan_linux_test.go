package procs

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
)

func start(t testing.TB, name string, args ...string) (*exec.Cmd, func() bool) {
	t.Helper()
	c := exec.Command(name, args...)
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = c.Wait(); close(done) }()
	t.Cleanup(func() { _ = c.Process.Signal(syscall.SIGCONT); _ = c.Process.Kill(); <-done })
	return c, func() bool {
		select {
		case <-done:
			return true
		case <-time.After(3 * time.Second):
			return false
		}
	}
}

func look(t testing.TB, id int) Program {
	t.Helper()
	time.Sleep(30 * time.Millisecond) // until exec is done
	all, _, err := NewScanner().Scan()
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(all, func(p Program) bool { return p.ID == id })
	if i < 0 {
		t.Fatal("the program is not in the list")
	}
	return all[i]
}

func TestMON03_T01_List(t *testing.T) {
	c, _ := start(t, "sleep", "61")
	p := look(t, c.Process.Pid)
	if p.Name != "sleep" || p.Line != "sleep 61" || p.UID != uint32(os.Getuid()) || p.Parent != os.Getpid() || p.Memory == 0 || p.State != "sleeping" || p.Vital {
		t.Fatalf("%+v", p)
	}
	at, err := time.Parse(time.RFC3339, p.Started)
	if err != nil || time.Since(at) > 5*time.Second || time.Since(at) < -time.Second {
		t.Fatalf("started %s", p.Started)
	}
	if one := look(t, 1); !one.Vital || one.Account != "root" {
		t.Fatalf("%+v", one)
	}
	// A busy program shows its use from the second look on.
	b, _ := start(t, "sh", "-c", "while :; do :; done")
	s := NewScanner()
	_, _, _ = s.Scan()
	time.Sleep(500 * time.Millisecond)
	all, _, _ := s.Scan()
	for _, p := range all {
		if p.ID == b.Process.Pid && p.CPU < 50 {
			t.Fatalf("busy program shows %v percent", p.CPU)
		}
	}
}

// A program hides behind the name of another: the real file is shown.
func TestMON03_T03_RealFile(t *testing.T) {
	src, err := exec.LookPath("sleep")
	if err != nil {
		t.Fatal(err)
	}
	src, _ = filepath.EvalSymlinks(src)
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	miner := filepath.Join(t.TempDir(), "miner")
	if err := os.WriteFile(miner, b, 0o700); err != nil {
		t.Fatal(err)
	}
	c := &exec.Cmd{Path: miner, Args: []string{"[kworker/0:1]", "62"}}
	if err := c.Start(); err != nil {
		t.Skip("this system decides by the name what the file does: ", err)
	}
	defer func() { _ = c.Process.Kill(); _ = c.Wait() }()
	time.Sleep(50 * time.Millisecond)
	if err := os.Remove(miner); err != nil {
		t.Fatal(err)
	}
	var s OwnScanner
	own, err := s.Scan()
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(own, func(o Own) bool { return o.ID == c.Process.Pid })
	if i < 0 || own[i].File != miner || !own[i].Gone {
		t.Fatalf("%+v", own)
	}
}

func TestMON04_T01_AskWithChildren(t *testing.T) {
	c, ended := start(t, "sh", "-c", "sleep 63 & sleep 63 & wait")
	p := look(t, c.Process.Pid)
	r, err := Do(context.Background(), Act{Key: p.Key(), UID: p.UID, How: Ask, Children: true})
	if err != nil || r.State != "ended" || r.Count != 3 || !ended() {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestMON04_ForceWhenItDoesNotListen(t *testing.T) {
	c, ended := start(t, "sh", "-c", "trap '' TERM; while :; do sleep 0.05; done")
	p := look(t, c.Process.Pid)
	r, err := Do(context.Background(), Act{Key: p.Key(), UID: p.UID, How: Ask, Children: true})
	if err != nil || r.State != "asked" || r.Left == 0 {
		t.Fatalf("%+v %v", r, err)
	}
	if r, err = Do(context.Background(), Act{Key: p.Key(), UID: p.UID, How: Force, Children: true}); err != nil || r.State != "ended" || !ended() {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestMON04_PauseAndPriority(t *testing.T) {
	c, _ := start(t, "sleep", "64")
	p := look(t, c.Process.Pid)
	do := func(how string) {
		t.Helper()
		if _, err := Do(context.Background(), Act{Key: p.Key(), UID: p.UID, How: how}); err != nil {
			t.Fatal(how, err)
		}
	}
	do(Pause)
	if q := look(t, p.ID); q.State != "stopped" {
		t.Fatalf("%+v", q)
	}
	do(Continue)
	do(Lower)
	if q := look(t, p.ID); q.State != "sleeping" || q.Nice != 10 {
		t.Fatalf("%+v", q)
	}
	do(Pause)
	do(Ask) // a paused program can be asked as well
}

func refused(t *testing.T, a Act, code string) {
	t.Helper()
	_, err := Do(context.Background(), a)
	var f *fault.Fault
	if !errors.As(err, &f) || f.Code != code {
		t.Fatalf("%+v: %v, expected %s", a, err, code)
	}
}

func TestMON04_T04_Refusals(t *testing.T) {
	c, _ := start(t, "sleep", "65")
	p := look(t, c.Process.Pid)
	// The number was given to another program meanwhile.
	refused(t, Act{Key: Key{p.ID, p.Start - 1}, UID: p.UID, How: Force}, "MON-03-E1")
	// Core believes that it belongs to somebody else.
	refused(t, Act{Key: p.Key(), UID: p.UID + 1, How: Force}, "MON-03-E1")
	refused(t, Act{Key: p.Key(), UID: p.UID, How: "kill"}, "INVALID")
	one := look(t, 1)
	refused(t, Act{Key: one.Key(), UID: 0, How: Force}, "MON-VITAL")
	refused(t, Act{Key: one.Key(), UID: 0, How: Lower}, "MON-VITAL")
	all, _, _ := NewScanner().Scan()
	for _, q := range all {
		if q.Vital {
			_, err := Do(context.Background(), Act{Key: q.Key(), UID: q.UID, How: Lower})
			if c := fault.From(err).Code; err == nil || c != "MON-VITAL" && c != "MON-NOVA" && c != "MON-03-E1" {
				t.Fatalf("%s: %v", q.Name, err)
			}
		}
	}
	if q := look(t, p.ID); q.State != "sleeping" {
		t.Fatalf("%+v", q)
	}
}

func TestMON03_T02_ProgramHasEnded(t *testing.T) {
	c, ended := start(t, "sleep", "66")
	p := look(t, c.Process.Pid)
	_ = c.Process.Kill()
	ended()
	refused(t, Act{Key: p.Key(), UID: p.UID, How: Ask}, "MON-03-E1")
	refused(t, Act{Key: Key{ID: 1 << 22, Start: 5}, How: Ask}, "MON-03-E1")
}

// 2,000 programs that come and go while the list is read.
func TestMON03_T07_TwoThousandPrograms(t *testing.T) {
	if os.Getenv("NOVA_MANY") == "" {
		t.Skip("NOVA_MANY=1 starts 2,000 programs")
	}
	c := exec.Command("sh", "-c", "i=0; while [ $i -lt 1950 ]; do sleep 60 & i=$((i+1)); done; wait")
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = syscall.Kill(-c.Process.Pid, syscall.SIGKILL); _ = c.Wait() }()
	s := NewScanner()
	for range 100 {
		if all, _, _ := s.Scan(); len(all) > 2000 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	var before, after syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &before)
	const rounds = 30
	n := 0
	for range rounds {
		all, _, _ := s.Scan()
		n = len(all)
	}
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &after)
	used := time.Duration(after.Utime.Nano() + after.Stime.Nano() - before.Utime.Nano() - before.Stime.Nano())
	t.Logf("%d programs: %v of processor time for each look, %s percent of a core at one look every 2 seconds", n, used/rounds, strconv.FormatFloat(100*(used/rounds).Seconds()/2, 'f', 2, 64))
	if used/rounds > 100*time.Millisecond {
		t.Error("too slow")
	}
}

func BenchmarkScan(b *testing.B) {
	s := NewScanner()
	for b.Loop() {
		_, _, _ = s.Scan()
	}
}
