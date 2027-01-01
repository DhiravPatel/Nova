package unit

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

func attributes() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true, Pdeathsig: syscall.SIGKILL}
}

// adopt lets orphans of the program become children of the keeper, so that a
// program that went into the background is still found.
func adopt() { _ = unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0) }

// reap takes the ended orphans away. The program itself is waited for by its
// own thread; it is a direct child and has to be left alone.
func reap(program int) {
	for _, p := range descendants() {
		if s, parent := stat(p); p != program && s == 'Z' && parent == os.Getpid() {
			var w unix.WaitStatus
			_, _ = unix.Wait4(p, &w, unix.WNOHANG, nil)
		}
	}
}

func stat(pid int) (state byte, parent int) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, 0
	}
	// The name in brackets may contain anything, also brackets.
	i := strings.LastIndexByte(string(b), ')')
	f := strings.Fields(string(b[i+1:]))
	if i < 0 || len(f) < 2 {
		return 0, 0
	}
	parent, _ = strconv.Atoi(f[1])
	return f[0][0], parent
}

func processes() []int {
	d, err := os.Open("/proc")
	if err != nil {
		return nil
	}
	defer d.Close()
	names, _ := d.Readdirnames(-1)
	var out []int
	for _, n := range names {
		if p, err := strconv.Atoi(n); err == nil {
			out = append(out, p)
		}
	}
	return out
}

// descendants of this process.
func descendants() []int {
	parent := map[int]int{}
	for _, p := range processes() {
		_, parent[p] = stat(p)
	}
	me := os.Getpid()
	var out []int
	for p := range parent {
		for q, n := parent[p], 0; q > 1 && n < 1000; q, n = parent[q], n+1 {
			if q == me {
				out = append(out, p)
				break
			}
		}
	}
	slices.Sort(out)
	return out
}

// sockets lists what listens in the system: number of the socket to port.
func sockets() map[string]Listen {
	out := map[string]Listen{}
	for _, n := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		f, err := os.Open(n)
		if err != nil {
			continue
		}
		s := bufio.NewScanner(f)
		for s.Scan() {
			w := strings.Fields(s.Text())
			if len(w) < 10 || w[3] != "0A" {
				continue
			}
			a, p, ok := strings.Cut(w[1], ":")
			port, err := strconv.ParseUint(p, 16, 16)
			if !ok || err != nil {
				continue
			}
			inside := strings.HasSuffix(a, "7F") && len(a) == 8 || a == "00000000000000000000000001000000" || strings.HasPrefix(a, "0000000000000000FFFF0000") && strings.HasSuffix(a, "7F")
			out[w[9]] = Listen{Port: int(port), Open: !inside}
		}
		f.Close()
	}
	return out
}

func socketsOf(pid int, fn func(inode string)) {
	dir := "/proc/" + strconv.Itoa(pid) + "/fd"
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	defer d.Close()
	names, _ := d.Readdirnames(-1)
	for _, n := range names {
		if l, err := os.Readlink(dir + "/" + n); err == nil {
			if i, ok := strings.CutPrefix(l, "socket:["); ok {
				fn(strings.TrimSuffix(i, "]"))
			}
		}
	}
}

func listening(pids []int) ([]Listen, bool) {
	all := sockets()
	found := map[int]bool{}
	for _, p := range pids {
		socketsOf(p, func(i string) {
			if l, ok := all[i]; ok {
				found[l.Port] = found[l.Port] || l.Open
			}
		})
	}
	out := make([]Listen, 0, len(found))
	for p, open := range found {
		out = append(out, Listen{Port: p, Open: open})
	}
	slices.SortFunc(out, func(a, b Listen) int { return a.Port - b.Port })
	return out, true
}

// Holder is a program of this account that listens.
type Holder struct {
	Port int    `json:"port"`
	Pid  int    `json:"pid"`
	Name string `json:"name"`
	Dir  string `json:"dir"`
}

// Holders finds the programs of this account that listen.
func Holders() []Holder {
	all := sockets()
	var out []Holder
	for _, p := range processes() {
		seen := map[int]bool{}
		socketsOf(p, func(i string) {
			l, ok := all[i]
			if !ok || seen[l.Port] {
				return
			}
			seen[l.Port] = true
			h := Holder{Port: l.Port, Pid: p}
			b, _ := os.ReadFile("/proc/" + strconv.Itoa(p) + "/comm")
			h.Name = strings.TrimSpace(string(b))
			h.Dir, _ = os.Readlink("/proc/" + strconv.Itoa(p) + "/cwd")
			out = append(out, h)
		})
	}
	return out
}

// memoryKills counts the emergency stops in the control group of the keeper.
func memoryKills() int {
	b, err := os.ReadFile("/proc/self/cgroup")
	if err != nil || os.Getenv("NOVA_UNIT") == "" {
		return 0
	}
	for l := range strings.Lines(string(b)) {
		if g, ok := strings.CutPrefix(strings.TrimSpace(l), "0::"); ok {
			e, _ := os.ReadFile(filepath.Join("/sys/fs/cgroup", g, "memory.events"))
			for x := range strings.Lines(string(e)) {
				if n, ok := strings.CutPrefix(strings.TrimSpace(x), "oom_kill "); ok {
					v, _ := strconv.Atoi(n)
					return v
				}
			}
		}
	}
	return 0
}

// CanConfine reports whether the kernel supports the sandbox.
func CanConfine() bool {
	v, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	return e == 0 && int(v) >= 1
}

const readRights = unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_READ_DIR

// confine limits the present thread and everything that it starts. Nothing
// can take the limits back.
func confine(s Sandbox) error {
	v, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if e != 0 {
		return fmt.Errorf("the kernel offers no Landlock: %w", e)
	}
	all := uint64(unix.LANDLOCK_ACCESS_FS_MAKE_SYM<<1 - 1) // the first version
	file := uint64(readRights | unix.LANDLOCK_ACCESS_FS_WRITE_FILE)
	if v >= 2 {
		all |= unix.LANDLOCK_ACCESS_FS_REFER
	}
	if v >= 3 {
		all |= unix.LANDLOCK_ACCESS_FS_TRUNCATE
		file |= unix.LANDLOCK_ACCESS_FS_TRUNCATE
	}
	if v >= 5 {
		all |= unix.LANDLOCK_ACCESS_FS_IOCTL_DEV
		file |= unix.LANDLOCK_ACCESS_FS_IOCTL_DEV
	}
	attr := unix.LandlockRulesetAttr{Handled_access_fs: all}
	size := unsafe.Sizeof(attr.Handled_access_fs) // the size of the first version
	if v >= 6 {
		// No signals to programs outside, and no sockets without a file.
		attr.Scoped = unix.LANDLOCK_SCOPE_SIGNAL | unix.LANDLOCK_SCOPE_ABSTRACT_UNIX_SOCKET
		size = unsafe.Offsetof(attr.Scoped) + unsafe.Sizeof(attr.Scoped)
	}
	fd, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&attr)), size, 0) //nolint:gosec // the interface of the library or the kernel
	if e != 0 {
		return e
	}
	defer unix.Close(int(fd))
	add := func(p string, rights uint64, need bool) error {
		d, err := unix.Open(p, unix.O_PATH|unix.O_CLOEXEC, 0)
		if errors.Is(err, unix.ENOENT) && !need {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		defer unix.Close(d)
		var st unix.Stat_t
		if err := unix.Fstat(d, &st); err != nil {
			return err
		}
		if st.Mode&unix.S_IFMT != unix.S_IFDIR {
			rights &= file &^ unix.LANDLOCK_ACCESS_FS_READ_DIR
		}
		r := unix.LandlockPathBeneathAttr{Allowed_access: rights, Parent_fd: int32(d)}
		if _, _, e := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, fd, unix.LANDLOCK_RULE_PATH_BENEATH, uintptr(unsafe.Pointer(&r)), 0, 0, 0); e != 0 { //nolint:gosec // the interface of the library or the kernel
			return fmt.Errorf("%s: %w", p, e)
		}
		return nil
	}
	for _, p := range s.Read {
		if err := add(p, readRights, false); err != nil {
			return err
		}
	}
	for _, p := range s.Write {
		if err := add(p, all, true); err != nil {
			return err
		}
	}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return err
	}
	if _, _, e := unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, fd, 0, 0); e != 0 {
		return e
	}
	return noSockets()
}

var auditArch = map[string]uint32{"amd64": unix.AUDIT_ARCH_X86_64, "arm64": unix.AUDIT_ARCH_AARCH64}

// noSockets forbids new sockets of the kind that lies in the file system.
// Landlock does not cover them, and behind such a socket stand programs that
// act without limits for the account: its systemd, a container engine, an
// agent with keys. Pairs of sockets between a program and its children stay.
func noSockets() error {
	arch, ok := auditArch[runtime.GOARCH]
	if !ok {
		return errors.New("no filter for this processor")
	}
	const (
		load  = unix.BPF_LD | unix.BPF_W | unix.BPF_ABS
		equal = unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K
		least = unix.BPF_JMP | unix.BPF_JGE | unix.BPF_K
		ret   = unix.BPF_RET | unix.BPF_K
		deny  = unix.SECCOMP_RET_ERRNO | uint32(unix.EACCES)
	)
	// struct seccomp_data: number 0, architecture 4, arguments from 16 on.
	p := []unix.SockFilter{
		{Code: load, K: 4},
		{Code: equal, K: arch, Jt: 0, Jf: 7}, // calls of another architecture: refused
		{Code: load, K: 0},
		{Code: least, K: 0x40000000, Jt: 5}, // the second numbering of x86-64
		{Code: equal, K: unix.SYS_IO_URING_SETUP, Jt: 4},
		{Code: equal, K: unix.SYS_SOCKET, Jt: 0, Jf: 2},
		{Code: load, K: 16},
		{Code: equal, K: unix.AF_UNIX, Jt: 1},
		{Code: ret, K: unix.SECCOMP_RET_ALLOW},
		{Code: ret, K: deny},
	}
	f := unix.SockFprog{Len: uint16(len(p)), Filter: &p[0]}
	return unix.Prctl(unix.PR_SET_SECCOMP, unix.SECCOMP_MODE_FILTER, uintptr(unsafe.Pointer(&f)), 0, 0) //nolint:gosec // the interface of the library or the kernel
}

// Used is the memory of a unit of systemd in bytes, with everything that its
// program has started, or 0 if that is not known.
func Used(s State) int64 {
	if s.Unit == "" || s.Pid <= 0 {
		return 0
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(s.Pid) + "/cgroup")
	if err != nil {
		return 0
	}
	for l := range strings.Lines(string(b)) {
		p, ok := strings.CutPrefix(strings.TrimSpace(l), "0::")
		// The number of a process may belong to another one by now.
		if i := strings.Index(p, "/"+s.Unit); ok && i >= 0 {
			b, _ := os.ReadFile(filepath.Join("/sys/fs/cgroup", p[:i+1+len(s.Unit)], "memory.current"))
			n, _ := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
			return n
		}
	}
	return 0
}
