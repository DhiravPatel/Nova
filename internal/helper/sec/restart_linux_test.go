package sec

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/helper/safety"
	"github.com/nova-desktop/nova/internal/helper/sec/fw"
	"github.com/nova-desktop/nova/internal/helper/sec/secapi"
	"github.com/nova-desktop/nova/internal/paths"
)

// TestStepOfSafety makes one real change with the real safety timer and then
// kills its own process, as a crash would. It only runs in the container of
// test/linux/safety.sh, which looks at what becomes of the change.
func TestStepOfSafety(t *testing.T) {
	step := os.Getenv("NV_SEC_STEP")
	if step == "" {
		t.Skip("is a part of test/linux/safety.sh")
	}
	if _, err := os.Stat("/.dockerenv"); err != nil || os.Getuid() != 0 {
		t.Fatal("this would change the machine itself")
	}
	d := paths.FromEnv()
	h := &helper{system: here(), dir: filepath.Join(d.State, "helper", "firewall"), settle: 700 * time.Millisecond,
		keep: &safety.Keeper{Dir: filepath.Join(d.State, "helper", "safety"), M: &safety.Linux{Program: "/usr/bin/nova"}, Now: time.Now}}
	minutes := 1
	what, long := strings.CutSuffix(step, "-10")
	if long {
		minutes = 10
	}
	what = strings.TrimSuffix(what, "-1")
	var err error
	switch what {
	case "firewall":
		_, err = h.firewallSet(call(), secapi.Change{Minutes: minutes, Set: []fw.Door{door(5432, fw.Nobody)}})
	case "firewall-forget":
		_, err = h.firewallSet(call(), secapi.Change{Minutes: minutes, Forget: []secapi.DoorKey{{Proto: "tcp", Port: 5432}}})
	case "open":
		_, err = h.firewallSet(call(), secapi.Change{Minutes: minutes, Set: []fw.Door{door(5432, fw.Everyone)}})
	case "ssh":
		_, err = h.sshSet(call(), secapi.SSHSet{Choice: secapi.Choice{Passwords: "refuse", Root: "refuse", Methods: "modern"}, Minutes: minutes})
	default:
		t.Fatal("unknown step")
	}
	if err != nil {
		t.Fatalf("%v %+v", err, err)
	}
	fmt.Println("step: waits")
	_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
}
