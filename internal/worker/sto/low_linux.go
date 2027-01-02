package sto

import (
	"context"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/sto/stoapi"
)

// gentle lets everything else on the server go first.
func gentle() {
	id := unix.Gettid()
	_ = unix.Setpriority(unix.PRIO_PROCESS, id, 19)
	const (
		whoProcess = 1
		classIdle  = 3 << 13
	)
	_, _, _ = unix.Syscall(unix.SYS_IOPRIO_SET, whoProcess, uintptr(id), classIdle)
}

type proc struct {
	name    string
	state   byte
	start   uint64
	written int64
}

// stat reads a program of this account. Others keep their counters to
// themselves.
func stat(pid int) (p proc, ok bool) {
	dir := "/proc/" + strconv.Itoa(pid)
	raw, err := os.ReadFile(dir + "/stat")
	if err != nil {
		return p, false
	}
	s := string(raw)
	a, b := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
	if a < 0 || b < a {
		return p, false
	}
	f := strings.Fields(s[b+1:])
	if len(f) < 20 {
		return p, false
	}
	p.name, p.state = s[a+1:b], f[0][0]
	p.start, _ = strconv.ParseUint(f[19], 10, 64)
	return p, true
}

func written(pid int) (int64, bool) {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/io")
	if err != nil {
		return 0, false
	}
	for line := range strings.Lines(string(raw)) {
		if v, ok := strings.CutPrefix(line, "write_bytes: "); ok {
			n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			return n, err == nil
		}
	}
	return 0, false
}

func snapshot() map[int]proc {
	out := map[int]proc{}
	l, _ := os.ReadDir("/proc")
	for _, e := range l {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == os.Getpid() {
			continue
		}
		w, ok := written(pid)
		if !ok {
			continue
		}
		if p, ok := stat(pid); ok {
			p.written = w
			out[pid] = p
		}
	}
	return out
}

// writers measures for a second which programs write the most. Paused ones are
// listed as well, so that they can go on.
func writers(ctx context.Context) ([]stoapi.Writer, error) {
	before, at := snapshot(), time.Now()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(time.Second):
	}
	secs := time.Since(at).Seconds()
	out := []stoapi.Writer{}
	for pid, p := range snapshot() {
		rate := int64(0)
		if b, ok := before[pid]; ok && b.start == p.start {
			rate = int64(float64(p.written-b.written) / secs)
		}
		if held := p.state == 'T'; rate >= 1<<20 || held {
			out = append(out, stoapi.Writer{PID: pid, Start: p.start, Name: p.name, Rate: rate, Held: held})
		}
	}
	slices.SortFunc(out, func(a, b stoapi.Writer) int { return int(min(1, max(-1, b.Rate-a.Rate))) })
	return out[:min(5, len(out))], nil
}

// hold pauses a program of this account, or lets it go on. The descriptor
// makes sure that a reused number does not lead to another program.
func hold(in stoapi.HoldIn) error {
	over := fault.New(409, "STO-NO-PROGRAM", "This program is not running any more.", "Look at the page again.")
	if in.PID <= 2 || in.PID == os.Getpid() || in.PID == os.Getppid() {
		return fault.Invalid("pid", "This program cannot be paused.")
	}
	fd, err := unix.PidfdOpen(in.PID, 0)
	if err != nil {
		return over
	}
	defer unix.Close(fd)
	if p, ok := stat(in.PID); !ok || p.start != in.Start || p.name != in.Name {
		return over
	}
	var st unix.Stat_t
	if unix.Stat("/proc/"+strconv.Itoa(in.PID), &st) != nil || (os.Getuid() == 0 && st.Uid == 0) || (os.Getuid() != 0 && int(st.Uid) != os.Getuid()) {
		return fault.New(403, "STO-NOT-YOURS", "This program belongs to another account.", "Use System Monitor, or ask an administrator.")
	}
	sig := unix.SIGCONT
	if in.Hold {
		sig = unix.SIGSTOP
	}
	if err := unix.PidfdSendSignal(fd, sig, nil, 0); err != nil {
		return over
	}
	return nil
}

// readsNoted tells whether this disk keeps the time when a file was read.
func readsNoted(fd int) bool {
	var s unix.Statfs_t
	return unix.Fstatfs(fd, &s) == nil && s.Flags&unix.ST_NOATIME == 0
}
