package web

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

const seFolder = "/sys/fs/selinux"

// confined asks SELinux which folder on the way the web server may not enter.
// /usr/bin/test runs outside of the web server's domain, so its answer knows
// nothing of this. Without SELinux, or if it only reports, nothing is closed.
func (h *helper) confined(ctx context.Context, p string) (string, error) {
	if b, err := os.ReadFile(seFolder + "/enforce"); errors.Is(err, fs.ErrNotExist) || err == nil && strings.TrimSpace(string(b)) != "1" {
		return "", nil
	} else if err != nil {
		return "", err
	}
	who := h.domain(ctx)
	for _, part := range parts(p) {
		buf := make([]byte, 512)
		n, err := unix.Getxattr(part, "security.selinux", buf)
		if err != nil {
			return "", err
		}
		need := []string{"search"}
		if part == p {
			need = []string{"search", "read", "open"}
		}
		ok, err := allowed(who, strings.TrimRight(string(buf[:n]), "\x00"), "dir", need)
		if err != nil {
			return "", err
		}
		if !ok {
			return part, nil
		}
	}
	return "", nil
}

// domain is the one of the running web server, or the usual one.
func (h *helper) domain(ctx context.Context) string {
	if n, err := h.note(); err == nil && n.Kind != "" {
		if u, err := h.sys.Unit(ctx, h.table[n.Kind].unit); err == nil && u.Main > 0 {
			if b, err := os.ReadFile("/proc/" + strconv.Itoa(int(u.Main)) + "/attr/current"); err == nil && len(b) > 0 {
				return strings.TrimRight(string(b), "\x00\n")
			}
		}
	}
	return "system_u:system_r:httpd_t:s0"
}

// allowed asks the kernel's own list of rules.
func allowed(who, what, class string, need []string) (bool, error) {
	number := func(p string) (uint64, error) {
		b, err := os.ReadFile(seFolder + "/class/" + class + p)
		if err != nil {
			return 0, err
		}
		return strconv.ParseUint(strings.TrimSpace(string(b)), 10, 32)
	}
	c, err := number("/index")
	if err != nil {
		return false, err
	}
	var want uint64
	for _, n := range need {
		i, err := number("/perms/" + n)
		if err != nil || i < 1 || i > 32 {
			return false, fmt.Errorf("SELinux does not know the right %s: %w", n, err)
		}
		want |= 1 << (i - 1)
	}
	f, err := os.OpenFile(seFolder+"/access", os.O_RDWR, 0)
	if err != nil {
		return false, err
	}
	defer f.Close()
	if _, err := fmt.Fprintf(f, "%s %s %d", who, what, c); err != nil {
		return false, err
	}
	b := make([]byte, 256)
	n, err := f.Read(b)
	if err != nil {
		return false, err
	}
	got, err := granted(string(b[:n]))
	return got&want == want, err
}
