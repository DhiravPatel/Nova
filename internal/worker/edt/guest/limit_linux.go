package guest

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nova-desktop/nova/internal/worker/run/unit"
)

// limited asks the kernel whether the limit is really there. That systemd
// accepted it proves nothing: without the right controller it is ignored.
func limited(s unit.State, want int64) (group string, ok bool) {
	if s.Unit == "" || want <= 0 {
		return "", false
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(s.Keeper) + "/cgroup")
	if err != nil {
		return "", false
	}
	for l := range strings.Lines(string(b)) {
		at, found := strings.CutPrefix(strings.TrimSpace(l), "0::")
		if !found || filepath.Base(at) != s.Unit {
			continue
		}
		group = filepath.Join("/sys/fs/cgroup", at)
		n := number(filepath.Join(group, "memory.max"))
		return group, n > 0 && n <= want
	}
	return "", false
}

func number(file string) int64 {
	b, err := os.ReadFile(file)
	if err != nil {
		return 0
	}
	n, _ := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64) // "max" is 0
	return n
}

func used(group string, s unit.State) (now, most int64) {
	if group == "" {
		n := unit.Used(s)
		return n, n
	}
	// Files that the kernel keeps for speed are no need of the program.
	now = number(filepath.Join(group, "memory.current"))
	if b, err := os.ReadFile(filepath.Join(group, "memory.stat")); err == nil {
		for l := range strings.Lines(string(b)) {
			if v, ok := strings.CutPrefix(l, "inactive_file "); ok {
				n, _ := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
				now = max(0, now-n)
			}
		}
	}
	return now, max(now, number(filepath.Join(group, "memory.peak")))
}

// Room is the memory of the machine: free for programs, and all of it.
func Room() (free, total int64) {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0
	}
	for l := range strings.Lines(string(b)) {
		f := strings.Fields(l)
		if len(f) < 2 {
			continue
		}
		n, _ := strconv.ParseInt(f[1], 10, 64)
		switch f[0] {
		case "MemAvailable:":
			free = n << 10
		case "MemTotal:":
			total = n << 10
		}
	}
	return free, total
}

// Waits is the share of the last ten seconds in which something waited for
// memory, in percent.
func Waits() float64 {
	b, err := os.ReadFile("/proc/pressure/memory")
	if err != nil {
		return 0
	}
	for f := range strings.FieldsSeq(string(b)) {
		if v, ok := strings.CutPrefix(f, "avg10="); ok {
			n, _ := strconv.ParseFloat(v, 64)
			return n
		}
	}
	return 0
}
