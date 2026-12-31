package units

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Inside names the programs in the control group of a unit, as the kernel
// calls them. Groups below, such as those of a session, are part of it.
func Inside(u *Unit) []string {
	if u.Group == "" || u.Group == "/" || strings.Contains(u.Group, "..") {
		return nil
	}
	var out []string
	n := 0
	_ = filepath.WalkDir(filepath.Join("/sys/fs/cgroup", u.Group), func(p string, d fs.DirEntry, err error) error {
		if err != nil || n > 200 {
			return filepath.SkipAll
		}
		if d.Name() != "cgroup.procs" {
			return nil
		}
		b, _ := os.ReadFile(p) //nolint:gosec // nobody without rights can change this tree
		for id := range strings.FieldsSeq(string(b)) {
			if n++; n > 200 {
				break
			}
			if c, err := os.ReadFile("/proc/" + id + "/comm"); err == nil {
				out = append(out, strings.TrimSpace(string(c)))
			}
		}
		return nil
	})
	return out
}
