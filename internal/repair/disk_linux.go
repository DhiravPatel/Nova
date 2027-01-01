package repair

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// diskTrouble asks the kernel whether the disks below these paths have
// reported errors lately. Nothing is read from the disk itself.
func diskTrouble(paths ...string) string {
	for _, p := range paths {
		var f syscall.Statfs_t
		if syscall.Statfs(p, &f) == nil && f.Flags&1 != 0 { // ST_RDONLY
			return "the file system of " + p + " accepts no changes"
		}
		var st syscall.Stat_t
		if syscall.Stat(p, &st) != nil {
			continue
		}
		major, minor := (st.Dev>>8)&0xfff, st.Dev&0xff|(st.Dev>>12)&0xfff00
		dev, err := filepath.EvalSymlinks(fmt.Sprintf("/sys/dev/block/%d:%d", major, minor))
		if err != nil {
			continue
		}
		if s := ext4Errors("/sys/fs/ext4/"+filepath.Base(dev), time.Now()); s != "" {
			return s
		}
	}
	return ""
}

func number(path string) int64 {
	b, _ := os.ReadFile(path)
	n, _ := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	return n
}

// ext4Errors looks at the counter that the file system keeps until it is
// checked. Errors from long ago do not stop a repair.
func ext4Errors(dir string, now time.Time) string {
	n, last := number(dir+"/errors_count"), number(dir+"/last_error_time")
	if n == 0 || now.Sub(time.Unix(last, 0)) > 30*24*time.Hour {
		return ""
	}
	return fmt.Sprintf("the file system on %s counted %d errors, the last at %s", filepath.Base(dir), n, time.Unix(last, 0).UTC().Format(time.DateTime))
}
