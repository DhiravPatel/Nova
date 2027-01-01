package fil

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/sto/disks"
)

const marks = unix.IN_CREATE | unix.IN_DELETE | unix.IN_MOVED_FROM | unix.IN_MOVED_TO | unix.IN_MODIFY | unix.IN_ATTRIB | unix.IN_DELETE_SELF | unix.IN_MOVE_SELF | unix.IN_ONLYDIR

// watch reports changes of the opened folder until ctx ends. It returns why
// it has to look at intervals instead, or "", and the setting of the system
// that decides about it.
func watch(ctx context.Context, d *safefs.Dir, out chan<- change) (why, setting string) {
	if sp, err := disks.Of(d.FD()); err == nil && (sp.Network() || sp.Type == "fuse") {
		// The kernel does not hear about changes made on other computers.
		pollCopy(ctx, d, 10*time.Second, out)
		return "network", ""
	}
	setting = "fs.inotify.max_user_instances"
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err == nil {
		setting = "fs.inotify.max_user_watches"
		// By its descriptor: the opened folder is watched, wherever its path
		// leads now.
		_, err = unix.InotifyAddWatch(fd, "/proc/self/fd/"+strconv.Itoa(d.FD()), marks)
		if err != nil {
			unix.Close(fd)
		}
	}
	if err != nil {
		pollCopy(ctx, d, 10*time.Second, out)
		return "limit", setting
	}
	f := os.NewFile(uintptr(fd), "inotify")
	stop := context.AfterFunc(ctx, func() { f.Close() })
	go func() {
		defer stop()
		defer f.Close()
		buf := make([]byte, 64<<10)
		for {
			n, err := f.Read(buf)
			if err != nil {
				return
			}
			var ch change
			look := false
			events(buf[:n], func(_ int32, mask uint32, name Name) {
				switch {
				case mask&unix.IN_Q_OVERFLOW != 0:
					look = true
				case mask&(unix.IN_DELETE_SELF|unix.IN_MOVE_SELF|unix.IN_UNMOUNT|unix.IN_IGNORED) != 0:
					ch.gone = true
				case name != "" && !slices.Contains(ch.names, name):
					ch.names = append(ch.names, name)
				}
			})
			if look {
				ch.names = nil
			} else if len(ch.names) == 0 && !ch.gone {
				continue
			}
			select {
			case out <- ch:
			case <-ctx.Done():
				return
			}
		}
	}()
	return "", ""
}

// events takes the reports of the kernel apart.
func events(b []byte, fn func(wd int32, mask uint32, name Name)) {
	for len(b) >= unix.SizeofInotifyEvent {
		wd := int32(binary.NativeEndian.Uint32(b)) //nolint:gosec // as the kernel defines it
		mask := binary.NativeEndian.Uint32(b[4:])
		size := int(binary.NativeEndian.Uint32(b[12:]))
		if unix.SizeofInotifyEvent+size > len(b) {
			return
		}
		name, _, _ := bytes.Cut(b[unix.SizeofInotifyEvent:unix.SizeofInotifyEvent+size], []byte{0})
		b = b[unix.SizeofInotifyEvent+size:]
		fn(wd, mask, Name(name))
	}
}

// belowMax is the number of folders that one window may have followed. All
// programs of the account share the limit of the system, so that at most an
// eighth of it is used here.
const belowMax = 4000

type mark struct {
	top  Name // the entry of the list in which it lies
	path Name // below the opened folder
}

// watchBelow follows the folders below d and reports in which entry of the
// list something changed. Dependencies, build results and version data change
// all the time and are left out.
func watchBelow(ctx context.Context, d *safefs.Dir, out chan<- change) {
	most := belowMax
	if n := settingValue("fs.inotify.max_user_watches"); n > 0 {
		most = min(most, n/8)
	}
	root, err := d.Reopen()
	if err != nil {
		return
	}
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		root.Close()
		out <- change{deep: &filapi.Deep{Partial: true}}
		return
	}
	f := os.NewFile(uintptr(fd), "inotify")
	conn, err := f.SyscallConn()
	if err != nil {
		root.Close()
		f.Close()
		return
	}
	known := map[int32]mark{}
	state := filapi.Deep{}
	var add func(p *safefs.Dir, n, top, rel Name, depth int)
	add = func(p *safefs.Dir, n, top, rel Name, depth int) {
		if depth > 200 || ctx.Err() != nil || heavy(p, n) != "" || slices.Contains(versionData, string(n)) || own(n) {
			return
		}
		if len(known) >= most {
			state.Partial = true
			return
		}
		sub, err := p.Sub(n, true)
		if err != nil {
			return
		}
		defer sub.Close()
		wd := 0
		// The descriptor cannot be closed, and its number reused, in between.
		if e := conn.Control(func(fd uintptr) {
			wd, err = unix.InotifyAddWatch(int(fd), "/proc/self/fd/"+strconv.Itoa(sub.FD()), marks)
		}); e != nil || err != nil {
			state.Partial = true
			return
		}
		known[int32(wd)] = mark{top, rel} //nolint:gosec // as the kernel defines it
		_ = sub.Each(func(e safefs.Entry) error {
			if e.Kind == safefs.Folder {
				add(sub, e.Name, top, rel.Join(e.Name), depth+1)
			}
			return ctx.Err()
		})
	}
	stop := context.AfterFunc(ctx, func() { f.Close() })
	go func() {
		defer stop()
		defer f.Close()
		defer root.Close()
		_ = root.Each(func(e safefs.Entry) error {
			if e.Kind == safefs.Folder {
				add(root, e.Name, e.Name, e.Name, 0)
			}
			return ctx.Err()
		})
		say := func(ch change) bool {
			s := state
			s.Folders = len(known)
			ch.deep = &s
			select {
			case out <- ch:
				return true
			case <-ctx.Done():
				return false
			}
		}
		if !say(change{}) {
			return
		}
		buf := make([]byte, 64<<10)
		for {
			n, err := f.Read(buf)
			if err != nil {
				return
			}
			var tops []Name
			events(buf[:n], func(wd int32, mask uint32, name Name) {
				m, ok := known[wd]
				if !ok {
					return
				}
				if mask&unix.IN_IGNORED != 0 {
					delete(known, wd)
					return
				}
				if own(name) {
					return
				}
				if !slices.Contains(tops, m.top) {
					tops = append(tops, m.top)
				}
				if mask&unix.IN_ISDIR != 0 && mask&(unix.IN_CREATE|unix.IN_MOVED_TO) != 0 {
					if p, err := root.Walk(m.path, nil); err == nil {
						add(p, name, m.top, m.path.Join(name), 0)
						p.Close()
					}
				}
			})
			if len(tops) > 0 && !say(change{inside: tops}) {
				return
			}
		}
	}()
}

// openBy names the programs that hold one of the items open, or something
// inside. An ordinary account sees only its own programs.
func openBy(real []Name) []filapi.Program {
	out := []filapi.Program{}
	if len(real) == 0 || len(real) > 1000 {
		return out
	}
	self := os.Getpid()
	procs, _ := os.ReadDir("/proc")
	for _, p := range procs {
		pid, err := strconv.Atoi(p.Name())
		if err != nil || pid == self {
			continue
		}
		dir := "/proc/" + p.Name()
		links := []string{dir + "/cwd"}
		fds, _ := os.ReadDir(dir + "/fd")
		for _, f := range fds {
			links = append(links, dir+"/fd/"+f.Name())
		}
		for _, l := range links {
			to, err := os.Readlink(l)
			if err != nil || !strings.HasPrefix(to, "/") {
				continue
			}
			if slices.ContainsFunc(real, func(n Name) bool { return Name(to).Within(n) }) {
				comm, _ := os.ReadFile(dir + "/comm")
				out = append(out, filapi.Program{PID: pid, Name: strings.TrimSpace(string(comm)), Path: Name(to)})
				break
			}
		}
		if len(out) >= 50 {
			break
		}
	}
	return out
}
