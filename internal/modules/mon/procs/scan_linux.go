package procs

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/user"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
)

const (
	hertz    = 100 // USER_HZ, the same on every supported processor
	refresh  = 15  // looks after which slowly changing facts are read again
	maxNames = 5000
)

var pageSize = uint64(os.Getpagesize())

type known struct {
	p      Program
	kernel bool
	looks  int
	seen   uint64
}

// Scanner remembers what does not change, so that a repeated look costs one
// small read for each program.
type Scanner struct {
	mu    sync.Mutex
	buf   []byte
	last  map[int]*known
	round uint64
	at    time.Duration
	names map[uint32]string
}

func NewScanner() *Scanner {
	return &Scanner{buf: make([]byte, 8192), last: map[int]*known{}, names: map[uint32]string{}}
}

func boottime() time.Duration {
	var t unix.Timespec
	_ = unix.ClockGettime(unix.CLOCK_BOOTTIME, &t)
	return time.Duration(t.Nano())
}

func readInto(buf []byte, path string) ([]byte, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer unix.Close(fd)
	n := 0
	for n < len(buf) {
		m, err := unix.Read(fd, buf[n:])
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return nil, err // the program has just ended
		}
		if m == 0 {
			break
		}
		n += m
	}
	return buf[:n], nil
}

func ids() ([]int, error) {
	d, err := os.Open("/proc")
	if err != nil {
		return nil, err
	}
	defer d.Close()
	names, err := d.Readdirnames(-1)
	out := make([]int, 0, len(names))
	for _, n := range names {
		if n[0] >= '1' && n[0] <= '9' {
			if id, err := strconv.Atoi(n); err == nil {
				out = append(out, id)
			}
		}
	}
	return out, err
}

func (s *Scanner) account(uid uint32) string {
	if n, ok := s.names[uid]; ok {
		return n
	}
	if len(s.names) > maxNames {
		clear(s.names)
	}
	id := strconv.FormatUint(uint64(uid), 10)
	n := id
	if u, err := user.LookupId(id); err == nil {
		n = u.Username
	}
	s.names[uid] = n
	return n
}

// slow reads what seldom changes: account, start line and control group.
func (s *Scanner) slow(k *known) error {
	dir := "/proc/" + strconv.Itoa(k.p.ID)
	b, err := readInto(s.buf, dir+"/status")
	if err != nil {
		return err
	}
	for l := range strings.Lines(string(b)) {
		if v, ok := strings.CutPrefix(l, "Uid:"); ok {
			if f := strings.Fields(v); len(f) > 1 {
				n, _ := strconv.ParseUint(f[1], 10, 32) // the account whose rights count
				k.p.UID = uint32(n)
			}
			break
		}
	}
	k.p.Account = s.account(k.p.UID)
	if b, err = readInto(s.buf, dir+"/cmdline"); err != nil {
		return err
	}
	k.p.Line = Line(b)
	if b, err = readInto(s.buf, dir+"/cgroup"); err != nil {
		return err
	}
	k.p.Group = ""
	for l := range strings.Lines(string(b)) {
		if v, ok := strings.CutPrefix(l, "0::"); ok {
			k.p.Group = strings.TrimSpace(v)
		}
	}
	return nil
}

// Scan returns all programs and what they belong to. Programs that vanish
// while it looks are left out.
func (s *Scanner) Scan() ([]Program, map[string]Unit, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := ids()
	if err != nil {
		return nil, nil, err
	}
	now := boottime()
	wall := time.Now()
	span := now - s.at
	s.at = now
	s.round++
	units := map[string]Unit{}
	out := make([]Program, 0, len(list))
	var path [32]byte
	for _, id := range list {
		b, err := readInto(s.buf, string(append(strconv.AppendInt(append(path[:0], "/proc/"...), int64(id), 10), "/stat"...)))
		if err != nil {
			continue
		}
		st, ok := parseStat(b)
		if !ok {
			continue
		}
		k := s.last[id]
		if k == nil || k.p.Start != st.start {
			k = &known{kernel: st.kernel, p: Program{ID: id, Start: st.start, ticks: st.ticks, Read: -1, Write: -1}}
			age := now - time.Duration(st.start)*time.Second/hertz
			k.p.Started = wall.Add(-age).UTC().Format("2006-01-02T15:04:05.000Z")
			// A new program is judged by its whole life so far.
			if age > 0 {
				k.p.CPU = round(100*float64(st.ticks)/hertz/max(age.Seconds(), 0.5), 1)
			}
			if err := s.slow(k); err != nil {
				continue
			}
			s.last[id] = k
		} else {
			if span > 0 && st.ticks >= k.p.ticks {
				k.p.CPU = round(100*float64(st.ticks-k.p.ticks)/hertz/span.Seconds(), 1)
			}
			k.p.ticks = st.ticks
			if k.looks++; k.looks%refresh == id%refresh || k.p.Name != st.name {
				if err := s.slow(k); err != nil {
					continue
				}
			}
		}
		k.seen = s.round
		k.p.Name, k.p.Parent, k.p.State, k.p.Threads, k.p.Nice = strings.ToValidUTF8(st.name, "?"), st.parent, stateName(st.state), st.threads, st.nice
		k.p.Memory = st.rss * pageSize
		u := UnitOf(k.p.Group)
		units[u.ID] = u
		k.p.Vital = Vital(id, k.kernel, st.name, u)
		p := k.p
		p.Group = u.ID
		out = append(out, p)
	}
	for id, k := range s.last {
		if k.seen != s.round {
			delete(s.last, id)
		}
	}
	slices.SortFunc(out, func(a, b Program) int { return a.ID - b.ID })
	return out, units, nil
}

// Own is what only the account itself can see of its programs.
type Own struct {
	Key
	File  string  `json:"file"`
	Gone  bool    `json:"gone"` // the file has been removed since the start
	Read  float64 `json:"read"`
	Write float64 `json:"write"`
	// Connections are open ones on the network.
	Connections int `json:"connections"`
}

// established reads the sockets of open connections. Listening and ending ones
// are none that somebody would lose.
func established() map[string]bool {
	out := map[string]bool{}
	for _, f := range []string{"/proc/self/net/tcp", "/proc/self/net/tcp6"} {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for l := range strings.Lines(string(b)) {
			if w := strings.Fields(l); len(w) > 9 && w[3] == "01" {
				out["socket:["+w[9]+"]"] = true
			}
		}
	}
	return out
}

// mostFiles limits the look at the open files of one program.
const mostFiles = 4096

func connections(dir string, open map[string]bool) (n int) {
	if len(open) == 0 {
		return 0
	}
	f, err := os.Open(dir + "/fd")
	if err != nil {
		return 0
	}
	defer f.Close()
	names, _ := f.Readdirnames(mostFiles)
	seen := map[string]bool{}
	for _, x := range names {
		if l, err := os.Readlink(dir + "/fd/" + x); err == nil && open[l] && !seen[l] {
			seen[l] = true
			n++
		}
	}
	return n
}

type OwnScanner struct {
	mu   sync.Mutex
	at   time.Duration
	last map[Key][2]uint64
}

func (s *OwnScanner) Scan() ([]Own, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := ids()
	if err != nil {
		return nil, err
	}
	me := uint32(os.Getuid())
	now := boottime()
	span := (now - s.at).Seconds()
	next := map[Key][2]uint64{}
	out := []Own{}
	buf := make([]byte, 4096)
	open := established()
	for _, id := range list {
		dir := "/proc/" + strconv.Itoa(id)
		var info unix.Stat_t
		if unix.Stat(dir, &info) != nil || info.Uid != me {
			continue
		}
		b, err := readInto(buf, dir+"/stat")
		if err != nil {
			continue
		}
		st, ok := parseStat(b)
		if !ok {
			continue
		}
		o := Own{Key: Key{id, st.start}, Read: -1, Write: -1}
		if f, err := os.Readlink(dir + "/exe"); err == nil {
			o.File, o.Gone = strings.CutSuffix(strings.ToValidUTF8(f, "?"), " (deleted)")
		}
		o.Connections = connections(dir, open)
		if b, err = readInto(buf, dir+"/io"); err == nil {
			var c [2]uint64
			for l := range strings.Lines(string(b)) {
				if v, ok := strings.CutPrefix(l, "read_bytes: "); ok {
					c[0], _ = strconv.ParseUint(strings.TrimSpace(v), 10, 64)
				} else if v, ok := strings.CutPrefix(l, "write_bytes: "); ok {
					c[1], _ = strconv.ParseUint(strings.TrimSpace(v), 10, 64)
				}
			}
			next[o.Key] = c
			if p, ok := s.last[o.Key]; ok && span > 0 && c[0] >= p[0] && c[1] >= p[1] {
				o.Read, o.Write = round(float64(c[0]-p[0])/span, 0), round(float64(c[1]-p[1])/span, 0)
			}
		}
		out = append(out, o)
	}
	s.last, s.at = next, now
	return out, nil
}

// handle holds on to one program, so that a signal can never reach another
// one that received the same number.
type handle struct {
	id   int
	fd   int // -1 on kernels without such handles
	st   stat
	unit Unit
	uid  uint32
}

func gone() error { return fault.Spec("MON-03-E1").WithStatus(404) }

func grab(id int, start uint64) (*handle, error) {
	h := &handle{id: id, fd: -1}
	fd, err := unix.PidfdOpen(id, 0)
	switch {
	case err == nil:
		h.fd = fd
	case errors.Is(err, unix.ESRCH), errors.Is(err, unix.EINVAL):
		return nil, gone()
	case !errors.Is(err, unix.ENOSYS):
		return nil, err
	}
	// Looked at after the handle exists: it is this program or an error.
	if err := h.look(); err != nil || h.st.start != start {
		h.close()
		return nil, gone()
	}
	return h, nil
}

func (h *handle) look() error {
	dir := "/proc/" + strconv.Itoa(h.id)
	b, err := os.ReadFile(dir + "/stat")
	if err != nil {
		return err
	}
	st, ok := parseStat(b)
	if !ok {
		return fs.ErrNotExist
	}
	h.st = st
	k := &known{p: Program{ID: h.id}}
	s := Scanner{buf: make([]byte, 8192), names: map[uint32]string{}}
	if err := s.slow(k); err != nil {
		return err
	}
	h.uid, h.unit = k.p.UID, UnitOf(k.p.Group)
	return nil
}

func (h *handle) close() {
	if h.fd >= 0 {
		unix.Close(h.fd)
	}
}

func (h *handle) signal(sig unix.Signal) error {
	if h.fd >= 0 {
		return unix.PidfdSendSignal(h.fd, sig, nil, 0)
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(h.id) + "/stat")
	if err != nil {
		return unix.ESRCH
	}
	if st, ok := parseStat(b); !ok || st.start != h.st.start {
		return unix.ESRCH
	}
	return unix.Kill(h.id, sig)
}

// state returns the present state, or "" when the program is gone. A program
// that has ended and waits to be collected by its parent counts as gone.
func (h *handle) state() string {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(h.id) + "/stat")
	if err != nil {
		return ""
	}
	st, ok := parseStat(b)
	if !ok || st.start != h.st.start || stateName(st.state) == "ended" {
		return ""
	}
	return stateName(st.state)
}

func vital(nova bool) error {
	if nova {
		return fault.New(409, "MON-NOVA", "This program is a part of NOVA itself.", "Look at the health of NOVA instead of ending it.")
	}
	return fault.New(409, "MON-VITAL", "The server cannot work without this program, so NOVA does not touch it.", "Restart the service that it belongs to, if there is one.")
}

// Do acts on a program. The whole tree is checked before the first signal.
func Do(ctx context.Context, a Act) (Result, error) {
	if !slices.Contains([]string{Ask, Force, Pause, Continue, Lower, Normal}, a.How) {
		return Result{}, fault.Invalid("how", "Choose one of the offered ways.")
	}
	root, err := grab(a.ID, a.Start)
	if err != nil {
		return Result{}, err
	}
	hs := []*handle{root}
	defer func() {
		for _, h := range hs {
			h.close()
		}
	}()
	if root.uid != a.UID {
		return Result{}, gone()
	}
	add := func() (n int) {
		if !a.Children {
			return 0
		}
		all, _, err := NewScanner().Scan()
		if err != nil {
			return 0
		}
		for _, p := range Tree(all, a.ID) {
			if slices.ContainsFunc(hs, func(h *handle) bool { return h.id == p.ID && h.st.start == p.Start }) {
				continue
			}
			if h, err := grab(p.ID, p.Start); err == nil {
				hs = append(hs, h)
				n++
			}
		}
		return n
	}
	add()
	for _, h := range hs {
		if Vital(h.id, h.st.kernel, h.st.name, h.unit) || h.id == os.Getpid() {
			return Result{}, vital(h.unit.Kind == "nova" || h.id == os.Getpid())
		}
	}
	r := Result{Count: len(hs)}
	send := func(sig unix.Signal) error {
		for i, h := range hs {
			if err := h.signal(sig); err != nil && !errors.Is(err, unix.ESRCH) {
				if i == 0 {
					return denied(err)
				}
			}
		}
		return nil
	}
	switch a.How {
	case Lower, Normal:
		nice, r2 := 10, "lowered"
		if a.How == Normal {
			nice, r2 = 0, "normal"
		}
		for i, h := range hs {
			if err := h.priority(nice, a.How == Lower); err != nil && i == 0 {
				return r, denied(err)
			}
		}
		r.State = r2
		return r, nil
	case Pause:
		r.State = "paused"
		return r, send(unix.SIGSTOP)
	case Continue:
		r.State = "running"
		return r, send(unix.SIGCONT)
	case Ask:
		// The parent hears it first, so that it does not start a child
		// again. A paused program can only listen when it goes on.
		if err := send(unix.SIGTERM); err != nil {
			return r, err
		}
		_ = send(unix.SIGCONT)
	case Force:
		// Standing still first: nothing new is started while the tree falls.
		if err := send(unix.SIGSTOP); err != nil {
			return r, err
		}
		for range 5 {
			if add() == 0 {
				break
			}
			_ = send(unix.SIGSTOP)
		}
		for _, h := range hs {
			if Vital(h.id, h.st.kernel, h.st.name, h.unit) {
				_ = send(unix.SIGCONT)
				return r, vital(false)
			}
		}
		r.Count = len(hs)
		if err := send(unix.SIGKILL); err != nil {
			return r, err
		}
	}
	// A moment to see the effect. Whoever needs longer is reported as asked.
	disk := false
	for end := time.Now().Add(900 * time.Millisecond); ; {
		r.Left, disk = 0, false
		for _, h := range hs {
			if st := h.state(); st != "" {
				r.Left++
				disk = disk || st == "disk"
			}
		}
		if r.Left == 0 {
			r.State = "ended"
			return r, nil
		}
		if time.Now().After(end) || ctx.Err() != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	r.State = "asked"
	if disk {
		r.State = "waiting-for-disk"
	}
	return r, nil
}

func denied(err error) error {
	if errors.Is(err, unix.ESRCH) {
		return gone()
	}
	if errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) {
		return fault.New(403, "MON-FOREIGN", "This program belongs to another account.", "Ask an administrator.")
	}
	return err
}

const (
	ioprioWho  = 1
	ioprioIdle = 3 << 13
	ioprioNone = 0
)

// priority changes all threads, since Linux keeps it for each one.
func (h *handle) priority(nice int, low bool) error {
	list, err := os.ReadDir("/proc/" + strconv.Itoa(h.id) + "/task")
	if err != nil || h.state() == "" {
		return unix.ESRCH
	}
	io := ioprioNone
	if low {
		io = ioprioIdle
	}
	for i, t := range list {
		id, _ := strconv.Atoi(t.Name())
		if err := unix.Setpriority(unix.PRIO_PROCESS, id, nice); err != nil && i == 0 {
			return err
		}
		_, _, _ = unix.Syscall(unix.SYS_IOPRIO_SET, ioprioWho, uintptr(id), uintptr(io))
	}
	return nil
}
