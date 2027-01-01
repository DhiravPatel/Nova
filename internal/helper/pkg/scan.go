package pkg

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/helper/outside"
	"github.com/nova-desktop/nova/internal/helper/pkg/pkgapi"
)

// ScanRole is the inner program that looks at the files of running programs.
// The helper has no right to do that itself, and keeps it that way: systemd
// starts this for the moment. It takes names of packages and changes nothing.
const ScanRole = "packages-scan"

// ScanMain is that program.
func ScanMain(ctx context.Context, names []string) error {
	for _, n := range names {
		if !pkgapi.ValidName(n) {
			return fmt.Errorf("%q is not a package", n)
		}
	}
	f, err := detect(real{})
	if err != nil {
		return err
	}
	r, err := scan(ctx, f, names)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(r)
}

// askScan starts it and reads its answer.
func askScan(ctx context.Context, names []string) (*pkgapi.Running, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	s, err := outside.Run(ctx, 30*time.Second, outside.As{}, append([]string{self, ScanRole}, names...)...)
	if err != nil {
		return nil, err
	}
	r := &pkgapi.Running{}
	return r, json.Unmarshal([]byte(s), r)
}

// use is one running program with the files that it has in memory.
type use struct {
	user    pkgapi.User
	program string
	account string
	files   []string
	gone    []string
}

// usr gives the folders that were moved below /usr one name.
func usr(p string) string {
	for _, d := range []string{"/lib/", "/lib64/", "/bin/", "/sbin/", "/lib32/"} {
		if strings.HasPrefix(p, d) {
			return "/usr" + p
		}
	}
	return p
}

// mapped reads /proc/PID/maps: files with program code, and those among them
// that no longer exist under their name.
func mapped(s string) (files, gone []string) {
	for l := range strings.Lines(s) {
		w := strings.Fields(l)
		if len(w) < 6 || !strings.Contains(w[1], "x") || w[4] == "0" {
			continue
		}
		p := strings.Join(w[5:], " ")
		p, lost := strings.CutSuffix(p, " (deleted)")
		p, _, _ = strings.Cut(p, ".dpkg-") // the name while it was being replaced
		// Everything else was made by the program itself, such as translated
		// code in /tmp or /dev/shm.
		if !strings.HasPrefix(usr(p), "/usr/") && !strings.HasPrefix(p, "/opt/") {
			continue
		}
		p = usr(p)
		if lost {
			if !slices.Contains(gone, p) {
				gone = append(gone, p)
			}
		} else if !slices.Contains(files, p) {
			files = append(files, p)
		}
	}
	return files, gone
}

// judgeUses puts the programs together by what they belong to.
func judgeUses(l []use, owners map[string]string) ([]pkgapi.Stale, map[string][]pkgapi.User) {
	stale := map[string]*pkgapi.Stale{}
	order := []string{}
	users := map[string][]pkgapi.User{}
	for _, u := range l {
		for _, f := range append(slices.Clone(u.files), u.gone...) {
			if n := owners[f]; n != "" && !slices.Contains(users[n], u.user) {
				users[n] = append(users[n], u.user)
			}
		}
		if len(u.gone) == 0 {
			continue
		}
		key := fmt.Sprint(u.user)
		s := stale[key]
		if s == nil {
			s = &pkgapi.Stale{User: u.user, Programs: []string{}, Files: []string{}, Account: u.account}
			stale[key] = s
			order = append(order, key)
		}
		s.Count++
		if !slices.Contains(s.Programs, u.program) && len(s.Programs) < 5 {
			s.Programs = append(s.Programs, u.program)
		}
		for _, f := range u.gone {
			if !slices.Contains(s.Files, f) && len(s.Files) < 5 {
				s.Files = append(s.Files, f)
			}
		}
	}
	out := []pkgapi.Stale{}
	for _, k := range order {
		out = append(out, *stale[k])
	}
	return out, users
}

var flavour = regexp.MustCompile(`^(\d[\d.]*-[\d.]+)[-.](.+)$`)

// kernels compares the running kernel with the installed ones of its kind.
func (r at) kernels(out *pkgapi.Running) {
	out.Kernel = strings.TrimSpace(r.read("/proc/sys/kernel/osrelease"))
	kind := func(v string) string {
		if m := flavour.FindStringSubmatch(v); m != nil {
			if i := strings.LastIndexByte(m[2], '.'); i >= 0 {
				return m[2][i+1:] // el9_5.x86_64
			}
			return m[2]
		}
		return ""
	}
	files, _ := filepath.Glob(r.path("/boot/vmlinuz-*"))
	more, _ := filepath.Glob(r.path("/lib/modules/*/vmlinuz")) // where /boot is a place of its own
	for _, f := range more {
		files = append(files, "vmlinuz-"+filepath.Base(filepath.Dir(f)))
	}
	found := false
	for _, f := range files {
		v := strings.TrimPrefix(filepath.Base(f), "vmlinuz-")
		found = found || v == out.Kernel
		if kind(v) != "" && kind(v) == kind(out.Kernel) && (out.Installed == "" || newer(v, out.Installed) > 0) {
			out.Installed = v
		}
	}
	// A kernel that did not come from here, as in a container, says nothing.
	// One whose package was already removed still has to be replaced.
	if !found && out.Installed != "" && newer(out.Installed, out.Kernel) < 0 {
		out.Installed = ""
	}
	live, _ := filepath.Glob(r.path("/sys/kernel/livepatch/*/enabled"))
	for _, f := range live {
		if b, _ := os.ReadFile(f); strings.TrimSpace(string(b)) == "1" {
			out.Patched = filepath.Base(filepath.Dir(f))
		}
	}
	out.For = []string{}
	if t := r.time("/run/reboot-required"); !t.IsZero() {
		out.Marked, out.MarkedAt = true, t.UTC().Format(time.RFC3339)
		for n := range strings.FieldsSeq(r.read("/run/reboot-required.pkgs")) {
			if !slices.Contains(out.For, n) {
				out.For = append(out.For, n)
			}
		}
	}
}

func scan(ctx context.Context, f family, names []string) (*pkgapi.Running, error) {
	l, err := uses()
	if err != nil {
		return nil, err
	}
	owners := map[string]string{}
	if len(names) > 0 {
		files, err := f.files(ctx, names)
		if err != nil {
			return nil, err
		}
		for n, l := range files {
			for _, p := range l {
				owners[usr(p)] = n
			}
		}
	}
	r := &pkgapi.Running{}
	r.Stale, r.Users = judgeUses(l, owners)
	at("").kernels(r)
	return r, nil
}
