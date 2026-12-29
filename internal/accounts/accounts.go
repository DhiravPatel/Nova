// Package accounts reads the Linux accounts of the server from the system's
// own files and says which of them a person may use and which of them lead to
// full control. It changes nothing and runs no program.
package accounts

import (
	"bufio"
	"errors"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Reader looks at one root folder, "/" on a server.
type Reader struct{ FS fs.FS }

type Account struct {
	Name  string
	UID   int
	GID   int
	Full  string // name of the person, from the comment field
	Home  string
	Shell string
}

// Why an account cannot be used by a person.
type Why string

const (
	Fine      Why = ""
	Missing   Why = "missing"
	Root      Why = "root"
	System    Why = "system"
	NoShell   Why = "no-shell"
	Malformed Why = "malformed"
)

// Name of an ordinary account. Narrower than what Linux allows: the name
// becomes part of a path and of a unit.
var nameRule = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,31}$`)

func ValidName(n string) bool { return nameRule.MatchString(n) }

func (r Reader) lines(name string, fn func([]string)) error {
	f, err := r.FS.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		if l := s.Text(); l != "" && l[0] != '#' {
			fn(strings.Split(l, ":"))
		}
	}
	return s.Err()
}

// All lists every account of /etc/passwd. Names that appear twice are left
// out, because it would be unclear which one is meant.
func (r Reader) All() ([]Account, error) {
	var out []Account
	seen := map[string]int{}
	err := r.lines("etc/passwd", func(f []string) {
		if len(f) != 7 {
			return
		}
		uid, err1 := strconv.Atoi(f[2])
		gid, err2 := strconv.Atoi(f[3])
		if err1 != nil || err2 != nil || uid < 0 || gid < 0 {
			return
		}
		seen[f[0]]++
		full, _, _ := strings.Cut(f[4], ",")
		out = append(out, Account{Name: f[0], UID: uid, GID: gid, Full: full, Home: f[5], Shell: f[6]})
	})
	return slices.DeleteFunc(out, func(a Account) bool { return seen[a.Name] > 1 }), err
}

// Range of accounts for people, from /etc/login.defs.
func (r Reader) Range() (lo, hi int) {
	lo, hi = 1000, 60000
	f, err := r.FS.Open("etc/login.defs")
	if err != nil {
		return
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		w := strings.Fields(s.Text())
		if len(w) < 2 {
			continue
		}
		n, err := strconv.Atoi(w[1])
		if err != nil || n <= 0 {
			continue
		}
		switch w[0] {
		case "UID_MIN":
			// A lower limit would let system accounts through.
			lo = max(n, 500)
		case "UID_MAX":
			hi = min(n, 65533) // 65534 is nobody
		}
	}
	return
}

func (r Reader) shells() []string {
	var out []string
	_ = r.lines("etc/shells", func(f []string) { out = append(out, strings.TrimSpace(f[0])) })
	if len(out) == 0 {
		out = []string{"/bin/sh", "/bin/bash", "/usr/bin/bash"}
	}
	// Some systems list them although nobody can work with them.
	return slices.DeleteFunc(out, func(s string) bool {
		b := path.Base(s)
		return b == "nologin" || b == "false" || b == "true" || b == "git-shell" || !path.IsAbs(s)
	})
}

// Usable looks an account up and says whether a person may use it.
func (r Reader) Usable(name string) (Account, Why, error) {
	if !ValidName(name) {
		return Account{}, Malformed, nil
	}
	all, err := r.All()
	if err != nil {
		return Account{}, Missing, err
	}
	i := slices.IndexFunc(all, func(a Account) bool { return a.Name == name })
	if i < 0 {
		return Account{}, Missing, nil
	}
	return all[i], r.judge(all, all[i]), nil
}

func (r Reader) judge(all []Account, a Account) Why {
	if a.UID == 0 || a.GID == 0 || a.Name == "root" {
		return Root
	}
	lo, hi := r.Range()
	if a.UID < lo || a.UID > hi || strings.HasPrefix(a.Name, "nova-") {
		return System
	}
	// A second name for the number of a system account is the same account.
	for _, o := range all {
		if o.Name != a.Name && o.UID == a.UID {
			return System
		}
	}
	if !slices.Contains(r.shells(), a.Shell) {
		return NoShell
	}
	return Fine
}

// People lists the accounts that a person may use.
func (r Reader) People() ([]Account, error) {
	all, err := r.All()
	out := []Account{}
	for _, a := range all {
		if ValidName(a.Name) && r.judge(all, a) == Fine {
			out = append(out, a)
		}
	}
	return out, err
}

// strong groups lead to full control of the server: by raising rights, by the
// engine's socket, by machines and containers with root inside, by direct
// access to disks and memory, or by reading the hashes of all passwords.
var strong = []string{"root", "sudo", "wheel", "admin", "docker", "lxd", "incus", "incus-admin", "libvirt", "disk", "kmem", "shadow", "sudoers"}

// Groups returns the names of all groups of an account.
func (r Reader) Groups(a Account) ([]string, error) {
	var out []string
	err := r.lines("etc/group", func(f []string) {
		if len(f) < 4 {
			return
		}
		gid, err := strconv.Atoi(f[2])
		if err == nil && gid == a.GID || slices.Contains(strings.Split(f[3], ","), a.Name) {
			out = append(out, f[0])
		}
	})
	return out, err
}

// vital places run or decide something as root. Whoever may write there has
// full control without any group.
var vital = []string{".", "etc", "etc/passwd", "etc/shadow", "etc/group", "etc/sudoers", "etc/sudoers.d", "etc/pam.d", "etc/profile", "etc/profile.d",
	"etc/ld.so.preload", "etc/ld.so.conf.d", "etc/systemd/system", "etc/cron.d", "etc/cron.daily", "etc/cron.hourly", "etc/cron.weekly", "etc/crontab",
	"etc/ssh", "etc/ssh/sshd_config", "etc/ssh/sshd_config.d", "etc/nova", "root", "usr", "usr/bin", "usr/sbin", "usr/lib", "usr/lib/systemd/system",
	"usr/local", "usr/local/bin", "usr/local/sbin", "usr/local/lib", "usr/lib/nova", "boot", "var/spool/cron", "run/docker.sock", "run/podman/podman.sock"}

// FullControl lists the reasons why an account has every right on the server,
// as short marks: "uid", "group:docker", "owns:/etc/cron.d", "unknown". An
// empty list means that none of the known ways was found.
func (r Reader) FullControl(a Account) []string {
	var why []string
	if a.UID == 0 {
		why = append(why, "uid")
	}
	groups, err := r.Groups(a)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		// Not knowing is not the same as harmless.
		why = append(why, "unknown")
	}
	for _, g := range groups {
		if slices.Contains(strong, g) {
			why = append(why, "group:"+g)
		}
	}
	gids := r.gids(a)
	for _, p := range vital {
		st, err := fs.Stat(r.FS, p)
		if err != nil {
			continue
		}
		uid, gid, ok := owner(st)
		m := st.Mode()
		if !ok || m&fs.ModeSymlink != 0 {
			continue
		}
		sticky := m.IsDir() && m&fs.ModeSticky != 0
		if uid == a.UID || (m&0o020 != 0 && !sticky && slices.Contains(gids, gid)) || (m&0o002 != 0 && !sticky) {
			why = append(why, "owns:/"+strings.TrimPrefix(p, "."))
		}
	}
	return why
}

func (r Reader) gids(a Account) []int {
	out := []int{a.GID}
	_ = r.lines("etc/group", func(f []string) {
		if len(f) >= 4 && slices.Contains(strings.Split(f[3], ","), a.Name) {
			if g, err := strconv.Atoi(f[2]); err == nil {
				out = append(out, g)
			}
		}
	})
	return out
}

// Here reads the files of this machine.
func Here() Reader { return Reader{FS: os.DirFS("/")} }
