package builder

import (
	"errors"
	"fmt"
	"net"
	"os"
	"runtime"
	"strconv"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

func landlock() int {
	v, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if e != 0 {
		return 0
	}
	return int(v)
}

// canNarrow: the fourth version knows ports.
func canNarrow() bool { return landlock() >= 4 }

// begin turns this process into the shell of a step: it enters the group,
// takes its limits on and gives its rights up. It returns only on an error.
func begin(o order) error {
	// The limits belong to a thread until the shell replaces the program.
	runtime.LockOSThread()
	unix.CloseOnExec(3)
	if o.Group != "" {
		if err := put(o.Group+"/cgroup.procs", "0"); err != nil {
			return fmt.Errorf("group: %w", err)
		}
	}
	lim := unix.Rlimit{Cur: o.File, Max: o.File}
	if err := unix.Setrlimit(unix.RLIMIT_FSIZE, &lim); err != nil {
		return fmt.Errorf("limit: %w", err)
	}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return err
	}
	if err := fence(o); err != nil {
		return fmt.Errorf("landlock: %w", err)
	}
	if err := filter(o.Port > 0); err != nil {
		return fmt.Errorf("seccomp: %w", err)
	}
	if o.Probe > 0 {
		return probe(o.Probe)
	}
	return syscall.Exec("/bin/sh", []string{"sh", "-c", o.Command}, os.Environ())
}

// probe tells whether a step could open a port of this server.
func probe(port int) error {
	c, err := net.DialTimeout("tcp4", "127.0.0.1:"+strconv.Itoa(port), time.Second)
	if err == nil {
		c.Close()
		return errors.New("a port of this server can be reached")
	}
	if !errors.Is(err, unix.EACCES) && !errors.Is(err, unix.EPERM) {
		return fmt.Errorf("a port of this server is not forbidden: %w", err)
	}
	if fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM, 0); err == nil {
		unix.Close(fd)
		return errors.New("packets without a connection can be sent")
	}
	os.Exit(0)
	return nil
}

// From linux/landlock.h; the library does not have them yet.
type netPort struct{ access, port uint64 }

const ruleNetPort = 2

const readRights = unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_READ_DIR

// fence limits this thread to some folders and, if a port is named, to
// connections to that port. The first version of Landlock forbids to move
// files between folders, which no build survives; there the unit alone has to
// be enough, and its limits hold.
func fence(o order) error {
	v := landlock()
	if v < 4 && o.Port > 0 {
		return errors.New("this kernel cannot limit the network of a program")
	}
	if v < 2 {
		return nil
	}
	all := uint64(unix.LANDLOCK_ACCESS_FS_REFER<<1 - 1)
	file := uint64(readRights | unix.LANDLOCK_ACCESS_FS_WRITE_FILE)
	if v >= 3 {
		all |= unix.LANDLOCK_ACCESS_FS_TRUNCATE
		file |= unix.LANDLOCK_ACCESS_FS_TRUNCATE
	}
	attr := unix.LandlockRulesetAttr{Handled_access_fs: all}
	size := unsafe.Sizeof(attr.Handled_access_fs)
	if o.Port > 0 {
		attr.Handled_access_net = unix.LANDLOCK_ACCESS_NET_CONNECT_TCP
		size = unsafe.Offsetof(attr.Handled_access_net) + unsafe.Sizeof(attr.Handled_access_net)
	}
	if v >= 6 {
		attr.Scoped = unix.LANDLOCK_SCOPE_SIGNAL | unix.LANDLOCK_SCOPE_ABSTRACT_UNIX_SOCKET
		size = unsafe.Offsetof(attr.Scoped) + unsafe.Sizeof(attr.Scoped)
	}
	fd, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&attr)), size, 0) //nolint:gosec // the interface of the kernel
	if e != 0 {
		return e
	}
	defer unix.Close(int(fd))
	add := func(p string, rights uint64) error {
		d, err := unix.Open(p, unix.O_PATH|unix.O_CLOEXEC, 0)
		if errors.Is(err, unix.ENOENT) {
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
		if _, _, e := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, fd, unix.LANDLOCK_RULE_PATH_BENEATH, uintptr(unsafe.Pointer(&r)), 0, 0, 0); e != 0 { //nolint:gosec // the interface of the kernel
			return fmt.Errorf("%s: %w", p, e)
		}
		return nil
	}
	for _, p := range o.Read {
		if err := add(p, readRights); err != nil {
			return err
		}
	}
	for _, p := range o.Write {
		if err := add(p, all); err != nil {
			return err
		}
	}
	if o.Port > 0 {
		r := netPort{access: unix.LANDLOCK_ACCESS_NET_CONNECT_TCP, port: uint64(o.Port)}
		if _, _, e := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, fd, ruleNetPort, uintptr(unsafe.Pointer(&r)), 0, 0, 0); e != 0 { //nolint:gosec // the interface of the kernel
			return e
		}
	}
	if _, _, e := unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, fd, 0, 0); e != 0 {
		return e
	}
	return nil
}

var auditArch = map[string]uint32{"amd64": unix.AUDIT_ARCH_X86_64, "arm64": unix.AUDIT_ARCH_AARCH64}

// program writes a filter for calls of the kernel. Marks stand for places
// further down.
type program struct {
	code []unix.SockFilter
	need map[int][2]string
	mark map[string]int
}

func (p *program) load(at uint32) {
	p.code = append(p.code, unix.SockFilter{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: at})
}

// when goes on at yes or no; "" is the next line.
func (p *program) when(op uint16, k uint32, yes, no string) {
	p.need[len(p.code)] = [2]string{yes, no}
	p.code = append(p.code, unix.SockFilter{Code: unix.BPF_JMP | unix.BPF_K | op, K: k})
}

func (p *program) at(name string) { p.mark[name] = len(p.code) }

func (p *program) end(action uint32) {
	p.code = append(p.code, unix.SockFilter{Code: unix.BPF_RET | unix.BPF_K, K: action})
}

func (p *program) build() ([]unix.SockFilter, error) {
	for i, n := range p.need {
		var jump [2]uint8
		for k, name := range n {
			if name == "" {
				continue
			}
			to, ok := p.mark[name]
			if d := to - i - 1; !ok || d < 0 || d > 255 {
				return nil, errors.New("a mark cannot be reached: " + name)
			} else {
				jump[k] = uint8(d)
			}
		}
		p.code[i].Jt, p.code[i].Jf = jump[0], jump[1]
	}
	return p.code, nil
}

const fastOpen = 0x20000000 // MSG_FASTOPEN connects without a call of connect

// calls is the filter. narrow leaves only plain TCP, whose connections
// Landlock limits: other kinds, also MPTCP, would pass by it.
func calls(narrow bool) ([]unix.SockFilter, error) {
	arch, ok := auditArch[runtime.GOARCH]
	if !ok {
		return nil, errors.New("no filter for this processor")
	}
	// struct seccomp_data: number 0, architecture 4, arguments from 16 on.
	arg := func(n uint32) uint32 { return 16 + 8*n }
	p := &program{need: map[int][2]string{}, mark: map[string]int{}}
	p.load(4)
	p.when(unix.BPF_JEQ, arch, "", "deny")
	p.load(0)
	p.when(unix.BPF_JGE, 0x40000000, "deny", "") // the second numbering of x86-64
	p.when(unix.BPF_JEQ, unix.SYS_IO_URING_SETUP, "deny", "")
	if narrow {
		p.when(unix.BPF_JEQ, unix.SYS_SOCKET, "socket", "")
		p.when(unix.BPF_JEQ, unix.SYS_SENDTO, "flags3", "")
		p.when(unix.BPF_JEQ, unix.SYS_SENDMMSG, "flags3", "")
		p.when(unix.BPF_JEQ, unix.SYS_SENDMSG, "flags2", "allow")
		p.at("flags3")
		p.load(arg(3))
		p.when(unix.BPF_JSET, fastOpen, "deny", "allow")
		p.at("flags2")
		p.load(arg(2))
		p.when(unix.BPF_JSET, fastOpen, "deny", "allow")
		p.at("socket")
		p.load(arg(0))
		p.when(unix.BPF_JEQ, unix.AF_UNIX, "allow", "")
		p.when(unix.BPF_JEQ, unix.AF_NETLINK, "allow", "")
		p.when(unix.BPF_JEQ, unix.AF_INET, "kind", "")
		p.when(unix.BPF_JEQ, unix.AF_INET6, "kind", "deny")
		p.at("kind")
		p.load(arg(1))
		p.code = append(p.code, unix.SockFilter{Code: unix.BPF_ALU | unix.BPF_AND | unix.BPF_K, K: 0xf})
		p.when(unix.BPF_JEQ, unix.SOCK_STREAM, "", "deny")
		p.load(arg(2))
		p.when(unix.BPF_JEQ, 0, "allow", "")
		p.when(unix.BPF_JEQ, unix.IPPROTO_TCP, "allow", "deny")
	}
	p.at("allow")
	p.end(unix.SECCOMP_RET_ALLOW)
	p.at("deny")
	p.end(unix.SECCOMP_RET_ERRNO | uint32(unix.EACCES))
	return p.build()
}

func filter(narrow bool) error {
	p, err := calls(narrow)
	if err != nil {
		return err
	}
	f := unix.SockFprog{Len: uint16(len(p)), Filter: &p[0]}
	return unix.Prctl(unix.PR_SET_SECCOMP, unix.SECCOMP_MODE_FILTER, uintptr(unsafe.Pointer(&f)), 0, 0) //nolint:gosec // the interface of the kernel
}
