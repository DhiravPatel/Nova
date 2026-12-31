package meter

import (
	"math"
	"runtime"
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
