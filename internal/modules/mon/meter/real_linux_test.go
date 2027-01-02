package meter

import (
	"math"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

func cpuTime() time.Duration {
	var u syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &u)
	return time.Duration(u.Utime.Nano() + u.Stime.Nano())
}

func TestMON01_T01_RealMachine(t *testing.T) {
	s, err := New()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Read(); err != nil {
		t.Fatal(err)
	}
	before := cpuTime()
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				return
			default: //nolint:staticcheck // it shall burn time
			}
		}
	}()
	time.Sleep(time.Second)
	close(stop)
	x, err := s.Read()
	if err != nil {
		t.Fatal(err)
	}
	own := cpuTime() - before // the machine itself may be starved by its host
	m := s.Machine()
	t.Logf("%+v", m)
	for i, n := range Fixed {
		v := x.Values[i]
		t.Logf("%-12s %.2f", n, v)
		if n == DiskWait && math.IsNaN(v) {
			continue // nobody asked the disk, so nobody waited
		}
		if math.IsNaN(v) && m.Pressure || v < 0 || Percentage(n) && v > 100 {
			t.Errorf("%s = %v", n, v)
		}
	}
	if want := 80 * own.Seconds() / x.Span.Seconds() / float64(m.Cores); x.Get(CPU) < want {
		t.Errorf("%v of work in %v, but only %v percent are shown", own, x.Span, x.Get(CPU))
	}
	if x.Get(MemUsed) > float64(m.Memory) || m.Boot == "" || m.Cores != runtime.NumCPU() {
		t.Errorf("%+v", m)
	}
	fs, err := s.FileSystems()
	if err != nil || len(fs) == 0 || fs[0].Mount != "/" || fs[0].Percent() <= 0 || fs[0].Percent() > 100 {
		t.Fatalf("%+v %v", fs, err)
	}
	t.Logf("%+v", fs)
	gs, err := s.Groups()
	if err != nil || len(gs) < 5 {
		t.Fatalf("%+v %v", gs, err)
	}
	for _, g := range gs {
		if g.Path == "/system.slice/ssh.service" && (g.CPU == 0 || g.Memory == 0) {
			t.Errorf("%+v", g)
		}
	}
}

// The price of measuring, from the counters of the kernel for this program.
func TestMON_R1_Price(t *testing.T) {
	s, err := New()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const n = 500
	a := cpuTime()
	for range n {
		_, _ = s.Read()
	}
	one := (cpuTime() - a) / n
	a = cpuTime()
	for range 50 {
		_, _ = s.Groups()
	}
	groups := (cpuTime() - a) / 50
	a = cpuTime()
	for range 50 {
		_, _ = s.FileSystems()
	}
	fs := (cpuTime() - a) / 50
	t.Logf("one look %v, all groups %v, file systems %v; every 5 s, 30 s and 60 s that is %.4f percent of a core", one, groups, fs,
		100*(one.Seconds()/5+groups.Seconds()/30+fs.Seconds()/60))
}

func TestMON07_ContainerOnTheNetworkOfTheServer(t *testing.T) {
	m := func(in uint64) map[string]Card {
		return map[string]Card{"lo": {Name: "lo"}, "eth0": {Name: "eth0", In: in, Out: in}}
	}
	if _, _, ok := ownCards([]Card{{Name: "lo"}, {Name: "eth0", In: 105, Out: 105}}, m(100), m(110)); ok {
		t.Fatal("the cards of the server were taken for those of a container")
	}
	if in, out, ok := ownCards([]Card{{Name: "lo", In: 7}, {Name: "eth0", In: 5, Out: 6}}, m(100), m(110)); !ok || in != 5 || out != 6 {
		t.Fatal(in, out, ok)
	}
}

func TestMON05_MemoryAddsUp(t *testing.T) {
	s, err := New()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	m, err := s.Memory()
	if err != nil || m.Used+m.Cache+m.Free != m.Total || m.Kernel == 0 || m.Kernel > m.Used {
		t.Fatalf("%+v %v", m, err)
	}
	c, err := s.Cards()
	if err != nil || len(c) < 2 {
		t.Fatalf("%+v %v", c, err)
	}
	t.Logf("%+v %+v %+v", m, c, s.Hardware())
	if s.Killed() {
		t.Log("a program was stopped just now")
	}
}

// The limit of a container as the kernel knows it. A passing unit with the name
// of a container does the same as an engine; it writes nothing below /etc.
func TestMON05_LimitOfAContainer(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root")
	}
	for id, limit := range map[string]string{strings.Repeat("ab", 32): "64M", strings.Repeat("cd", 32): "infinity"} {
		unit := "docker-" + id + ".scope"
		c := exec.Command("systemd-run", "--scope", "--quiet", "--collect", "--unit", unit, "-p", "MemoryMax="+limit, "sleep", "60")
		if err := c.Start(); err != nil {
			t.Skip(err)
		}
		defer func() { _ = exec.Command("systemctl", "stop", unit).Run(); _ = c.Wait() }()
	}
	s, err := New()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	found := map[string]Group{}
	for range 50 {
		l, err := s.Groups()
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range l {
			if containerGroup(g.Path) {
				found[g.Path[strings.LastIndexByte(g.Path, '-')+1:][:2]] = g
			}
		}
		if len(found) == 2 && found["ab"].Limit > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if found["ab"].Limit != 64<<20 || found["ab"].Memory == 0 || found["cd"].Path == "" || found["cd"].Limit != 0 {
		t.Fatalf("%+v", found)
	}
}
