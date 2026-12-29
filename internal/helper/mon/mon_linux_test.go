package mon

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/mon/procs"
)

// With root rights: a program of another account, and the ones that nobody may
// touch. Run it with tools/vm testroot.
func TestMON04_HelperEndsForeignPrograms(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root")
	}
	c := exec.Command("sleep", "80")
	c.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 65534, Gid: 65534}}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = c.Wait(); close(done) }()
	time.Sleep(50 * time.Millisecond)
	all, _, err := procs.NewScanner().Scan()
	if err != nil {
		t.Fatal(err)
	}
	find := func(id int) procs.Program {
		return all[slices.IndexFunc(all, func(p procs.Program) bool { return p.ID == id })]
	}
	p := find(c.Process.Pid)
	if p.UID != 65534 {
		t.Fatalf("%+v", p)
	}
	act := procs.Act{Key: p.Key(), UID: p.UID, How: procs.Ask}
	wrong := act
	wrong.Start++
	if _, err := procs.Do(context.Background(), wrong); err == nil {
		t.Fatal("another start time was accepted")
	}
	wrong = act
	wrong.UID = 0
	if _, err := procs.Do(context.Background(), wrong); err == nil {
		t.Fatal("another owner was accepted")
	}
	if r, err := procs.Do(context.Background(), act); err != nil || r.State != "ended" {
		t.Fatalf("%+v %v", r, err)
	}
	<-done
	n := 0
	for _, p := range all {
		if !p.Vital {
			continue
		}
		n++
		// Even root cannot touch what the server needs. The harmless way is
		// tried, in case the check is ever broken.
		if _, err := procs.Do(context.Background(), procs.Act{Key: p.Key(), UID: p.UID, How: procs.Lower}); err == nil {
			t.Fatalf("%s (%d) was changed", p.Name, p.ID)
		} else if fault.From(err).Status >= 500 {
			t.Fatalf("%s: %v", p.Name, err)
		}
	}
	t.Logf("%d vital programs were refused", n)
}
