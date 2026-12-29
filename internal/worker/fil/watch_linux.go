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

// watch reports changes of the opened folder until ctx ends. It returns why
// it has to look at intervals instead, or "".
func watch(ctx context.Context, d *safefs.Dir, out chan<- change) string {
	if sp, err := disks.Of(d.FD()); err == nil && (sp.Network() || sp.Type == "fuse") {
		// The kernel does not hear about changes made on other computers.
		pollCopy(ctx, d, 10*time.Second, out)
		return "network"
	}
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err == nil {
		// By its descriptor: the opened folder is watched, wherever its path
		// leads now.
		_, err = unix.InotifyAddWatch(fd, "/proc/self/fd/"+strconv.Itoa(d.FD()), unix.IN_CREATE|unix.IN_DELETE|unix.IN_MOVED_FROM|unix.IN_MOVED_TO|
			unix.IN_MODIFY|unix.IN_ATTRIB|unix.IN_DELETE_SELF|unix.IN_MOVE_SELF|unix.IN_ONLYDIR)
		if err != nil {
			unix.Close(fd)
		}
	}
	if err != nil {
		pollCopy(ctx, d, 10*time.Second, out)
		return "limit"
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
			for b := buf[:n]; len(b) >= unix.SizeofInotifyEvent; {
				mask := binary.NativeEndian.Uint32(b[4:])
				size := int(binary.NativeEndian.Uint32(b[12:]))
				name, _, _ := bytes.Cut(b[unix.SizeofInotifyEvent:unix.SizeofInotifyEvent+size], []byte{0})
				b = b[unix.SizeofInotifyEvent+size:]
				switch {
				case mask&unix.IN_Q_OVERFLOW != 0:
					look = true
				case mask&(unix.IN_DELETE_SELF|unix.IN_MOVE_SELF|unix.IN_UNMOUNT|unix.IN_IGNORED) != 0:
					ch.gone = true
				case len(name) > 0:
					if v := Name(name); !slices.Contains(ch.names, v) {
						ch.names = append(ch.names, v)
					}
				}
			}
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
	return ""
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
