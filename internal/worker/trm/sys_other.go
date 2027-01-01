//go:build !linux

package trm

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
)

func runtimeFolder() string { return "" }

func loginShell(string) string { return os.Getenv("SHELL") }

func isKeeper(pid int, id string) bool {
	if pid <= 1 {
		return false
	}
	b, _ := exec.Command("/bin/ps", "-o", "args=", "-p", strconv.Itoa(pid)).Output()
	return strings.HasSuffix(strings.TrimSpace(string(b)), " "+id)
}

func reserve() {}
func release() {}

func processes() (map[int][]int, map[int]int64) { return nil, nil }
