package carry

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// sameDisk also recognises another partition or volume of the same disk,
// because it is lost together with the rest.
func sameDisk(a, b uint64) bool {
	if a == b {
		return true
	}
	x := whole(a)
	return x != "" && x == whole(b)
}

// whole is the disk below a file system, or "" for shares and the like.
func whole(dev uint64) string {
	id := fmt.Sprintf("%d:%d", unix.Major(dev), unix.Minor(dev))
	dir, err := filepath.EvalSymlinks("/sys/dev/block/" + id)
	if err != nil { // btrfs has numbers of its own; the list of mounts names the device
		if dir = source(id); dir == "" {
			return ""
		}
	}
	for range 8 {
		if _, err := os.Stat(dir + "/partition"); err == nil {
			dir = filepath.Dir(dir)
			continue
		}
		below, _ := os.ReadDir(dir + "/slaves")
		if len(below) == 0 {
			break
		}
		if dir, err = filepath.EvalSymlinks(dir + "/slaves/" + below[0].Name()); err != nil {
			return ""
		}
	}
	return dir
}

func source(id string) string {
	raw, _ := os.ReadFile("/proc/self/mountinfo")
	for line := range strings.Lines(string(raw)) {
		head, tail, _ := strings.Cut(line, " - ")
		h, t := strings.Fields(head), strings.Fields(tail)
		if len(h) > 2 && h[2] == id && len(t) > 1 && strings.HasPrefix(t[1], "/dev/") {
			dev, err := filepath.EvalSymlinks(t[1])
			if err != nil {
				return ""
			}
			dir, _ := filepath.EvalSymlinks("/sys/class/block/" + filepath.Base(dev))
			return dir
		}
	}
	return ""
}
