package builder

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// What a step may read. The unit has emptied /etc, /var, /run and the homes
// already; this also closes folders of the server that no list can know, such
// as /data. /proc shows only the processes of the sandbox.
var (
	readable = []string{"/usr", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/etc", "/proc", "/sys", "/dev", "/run"}
	// The control groups are not among these: a step cannot lift its limits.
	writable     = []string{"/var/tmp", "/tmp", "/dev"}
	writableDisk = []string{"/var/tmp", "/tmp"}
)

const (
	cgroupRoot = "/sys/fs/cgroup"
	// Accounts that systemd gives to a unit with DynamicUser and to nobody else.
	dynamicFirst, dynamicLast = 61184, 65519
	stepTasks                 = 2048
	endTime                   = 10 * time.Second
)

func attributes() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }

// groups are the control groups of a build, below the one of the unit. A nil
// value (development) only knows groups of processes.
type groups struct{ base string }

type group struct {
	dir string
	top int64
}

// newGroups moves this process out of the way, because a group with
// processes of its own cannot hand controllers on.
func newGroups() (*groups, error) {
	b, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return nil, err
	}
	p, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "0::/")
	if !ok || strings.Contains(p, "\n") || p == "" {
		return nil, errors.New("this system does not use the unified control groups")
	}
	g := &groups{base: filepath.Join(cgroupRoot, p)}
	// Another build under the same account could kill this one and look into
	// it. systemd gives each its own; this makes sure of it.
	l, _ := os.ReadDir(filepath.Dir(g.base))
	for _, e := range l {
		var st unix.Stat_t
		if e.IsDir() && e.Name() != filepath.Base(p) && unix.Stat(filepath.Join(filepath.Dir(g.base), e.Name()), &st) == nil && int(st.Uid) == os.Getuid() {
			return nil, errors.New("another build uses the same account")
		}
	}
	own := filepath.Join(g.base, "main")
	if err := os.Mkdir(own, 0o755); err != nil {
		return nil, err
	}
	if err := put(filepath.Join(own, "cgroup.procs"), strconv.Itoa(os.Getpid())); err != nil {
		return nil, err
	}
	return g, put(filepath.Join(g.base, "cgroup.subtree_control"), "+memory +pids")
}

func put(file, text string) error {
	f, err := os.OpenFile(file, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	return errors.Join(err, f.Close())
}

func (g *groups) add(n int, memory int64) (*group, error) {
	if g == nil {
		return &group{}, nil
	}
	x := &group{dir: filepath.Join(g.base, "step-"+strconv.Itoa(n))}
	if err := os.Mkdir(x.dir, 0o755); err != nil {
		return nil, err
	}
	err := errors.Join(
		put(x.dir+"/memory.max", strconv.FormatInt(memory, 10)),
		put(x.dir+"/memory.oom.group", "1"),
		put(x.dir+"/pids.max", strconv.Itoa(stepTasks)))
	// Missing where the kernel does not count swapped memory.
	_ = put(x.dir+"/memory.swap.max", strconv.FormatInt(memory, 10))
	return x, err
}

// end kills everything that a step has left and proves that it is gone.
func (g *groups) end(x *group, pid int) error {
	if g == nil {
		if pid > 1 {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		}
		return nil
	}
	x.measure()
	limit := time.Now().Add(endTime)
	// A step cannot leave its group, because it cannot write to the control
	// groups. On a kernel without Landlock it could, so all processes of this
	// account are killed as well. The account exists only for this build.
	for {
		if put(x.dir+"/cgroup.kill", "1") != nil {
			for _, p := range members(x.dir) {
				_ = syscall.Kill(p, syscall.SIGKILL)
			}
		}
		if dynamic(os.Getuid()) {
			_ = syscall.Kill(-1, syscall.SIGKILL)
		}
		if len(members(x.dir)) == 0 && len(others(pid)) == 0 {
			break
		}
		if time.Now().After(limit) {
			return errors.New("processes of a step could not be ended")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return nil
}

func dynamic(uid int) bool { return uid >= dynamicFirst && uid <= dynamicLast }

func members(dir string) (out []int) {
	b, _ := os.ReadFile(dir + "/cgroup.procs")
	for _, s := range strings.Fields(string(b)) {
		if p, err := strconv.Atoi(s); err == nil && p > 1 {
			out = append(out, p)
		}
	}
	return out
}

// others are the living processes of this account, without this one and one
// that is being waited for.
func others(but int) (out []int) {
	if !dynamic(os.Getuid()) {
		return nil
	}
	d, err := os.Open("/proc")
	if err != nil {
		return nil
	}
	defer d.Close()
	names, _ := d.Readdirnames(-1)
	for _, n := range names {
		p, err := strconv.Atoi(n)
		if err != nil || p == os.Getpid() || p == but {
			continue
		}
		var st unix.Stat_t
		if unix.Stat("/proc/"+n, &st) != nil {
			continue
		}
		b, err := os.ReadFile("/proc/" + n + "/stat")
		i := strings.LastIndexByte(string(b), ')')
		if err != nil || i < 0 || i+2 >= len(b) || b[i+2] == 'Z' || b[i+2] == 'X' {
			continue
		}
		s, err := os.ReadFile("/proc/" + n + "/status")
		if err == nil && strings.Contains(string(s), fmt.Sprintf("\nUid:\t%d\t", os.Getuid())) {
			out = append(out, p)
		}
	}
	return out
}

func (x *group) path() string { return x.dir }

func (x *group) number(file, key string) int64 {
	if x.dir == "" {
		return 0
	}
	b, _ := os.ReadFile(x.dir + "/" + file)
	for l := range strings.Lines(string(b)) {
		l = strings.TrimSpace(l)
		if key != "" {
			var ok bool
			if l, ok = strings.CutPrefix(l, key+" "); !ok {
				continue
			}
		}
		n, _ := strconv.ParseInt(l, 10, 64)
		return n
	}
	return 0
}

func (x *group) killed() bool { return x.number("memory.events", "oom_kill") > 0 }

// measure notes what programs hold themselves. Pages of files in the cache are
// not a need: they would make every build look as large as its limit.
func (x *group) measure() {
	x.top = max(x.top, x.number("memory.stat", "anon")+x.number("memory.stat", "shmem"))
}

func (x *group) peak(s *os.ProcessState) int64 {
	if x.dir == "" {
		if u, ok := s.SysUsage().(*syscall.Rusage); ok {
			return u.Maxrss << 10
		}
		return 0
	}
	if x.killed() { // it wanted more than it could have
		return x.number("memory.max", "")
	}
	if x.top == 0 { // too short for a look
		return x.number("memory.peak", "")
	}
	return x.top
}

func (x *group) freeze(on bool) {
	if x.dir == "" {
		return
	}
	v := "0"
	if on {
		v = "1"
	}
	_ = put(x.dir+"/cgroup.freeze", v)
}

func spareMemory() int64 {
	b, _ := os.ReadFile("/proc/meminfo")
	for l := range strings.Lines(string(b)) {
		if f := strings.Fields(l); len(f) > 1 && f[0] == "MemAvailable:" {
			n, _ := strconv.ParseInt(f[1], 10, 64)
			return n << 10
		}
	}
	return 1 << 40
}

func free(dir string) int64 {
	var s unix.Statfs_t
	if unix.Statfs(dir, &s) != nil {
		return 1 << 40
	}
	return int64(s.Bavail) * int64(s.Bsize)
}

func space(i fs.FileInfo) (size int64, node uint64, names uint64) {
	if s, ok := i.Sys().(*syscall.Stat_t); ok {
		return s.Blocks * 512, s.Ino, uint64(s.Nlink)
	}
	return i.Size(), 0, 1
}

// usedAt is when a file was last read or written.
func usedAt(i fs.FileInfo) time.Time {
	t := i.ModTime()
	if s, ok := i.Sys().(*syscall.Stat_t); ok {
		if a := time.Unix(int64(s.Atim.Sec), int64(s.Atim.Nsec)); a.After(t) { //nolint:unconvert // 32 bits on some processors
			return a
		}
	}
	return t
}

// harden keeps the steps, which run under the same account, from looking into
// this process.
func harden() error { return unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0) }
