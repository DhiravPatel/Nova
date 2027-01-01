package svc

import (
	"os"
	"syscall"
	"time"
)

// changed is when a file was put in its place. Packages keep the old time of
// a file's content, so the one of its entry counts.
func changed(p string) (time.Time, bool) {
	st, err := os.Stat(p)
	if err != nil {
		return time.Time{}, false
	}
	s, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return st.ModTime(), true
	}
	return time.Unix(s.Ctim.Unix()), true
}
