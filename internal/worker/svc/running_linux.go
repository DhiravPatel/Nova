package svc

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// shells start programs and are none that somebody wants as a service.
var shells = []string{"sh", "bash", "zsh", "fish", "dash", "ksh", "tmux", "screen", "ssh", "sshd", "vim", "vi", "nano", "emacs", "less", "man", "top", "htop", "sudo", "su", "mc", "systemd", "(sd-pam)", "nova", "nova-worker", "nova-keeper", "login", "scp", "sftp-server"}

// read takes what the kernel knows about one program of this account.
func read(pid int) (p Program, env []string, ok bool) {
	d := "/proc/" + strconv.Itoa(pid)
	st, err := os.Stat(d)
	if err != nil {
		return p, nil, false
	}
	if s, is := st.Sys().(*syscall.Stat_t); !is || int(s.Uid) != os.Getuid() {
		return p, nil, false
	}
	line, _ := os.ReadFile(d + "/cmdline")
	path, err1 := os.Readlink(d + "/exe")
	dir, err2 := os.Readlink(d + "/cwd")
	stat, err3 := os.ReadFile(d + "/stat")
	raw, err4 := os.ReadFile(d + "/environ")
	if len(line) == 0 || err1 != nil || err2 != nil || err3 != nil || err4 != nil {
		return p, nil, false
	}
	// The name in brackets may contain everything, so what follows it counts.
	f := strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:]))
	if len(f) < 20 {
		return p, nil, false
	}
	p = Program{Pid: pid, Began: f[19], Path: strings.TrimSuffix(path, " (deleted)"), Dir: dir, Command: strings.Split(strings.TrimRight(string(line), "\x00"), "\x00"), Vars: []string{}, Ports: []int{}}
	return p, strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00"), true
}

// terminal tells whether a program was begun in a session of a person, and not
// by a service or a schedule.
func terminal(pid int) bool {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cgroup")
	if err != nil {
		return false
	}
	g := string(b)
	if strings.Contains(g, "nova-part-") || strings.Contains(g, "/system.slice/") && !strings.Contains(g, "nova-") {
		return false
	}
	return strings.Contains(g, ".scope") || strings.Contains(g, "nova-") || !strings.Contains(g, "/app.slice/")
}

func programs() ([]Program, error) {
	out := []Program{}
	l, err := os.ReadDir("/proc")
	if err != nil {
		return out, err
	}
	for _, e := range l {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == os.Getpid() || len(out) >= 200 {
			continue
		}
		p, env, ok := read(pid)
		if !ok || slices.Contains(shells, filepath.Base(p.Path)) || !terminal(pid) {
			continue
		}
		for _, x := range env {
			if n, _, ok := pair(x); ok && !usual(n) {
				p.Vars = append(p.Vars, n)
			}
		}
		slices.Sort(p.Vars)
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b Program) int { return number(b.Began) - number(a.Began) })
	return out, nil
}

func take(in Take) (Taken, error) {
	out := Taken{Env: map[string]string{}}
	p, env, ok := read(in.Pid)
	if !ok || p.Began != in.Began {
		return out, errOver
	}
	for _, x := range env {
		if n, v, ok := pair(x); ok && slices.Contains(in.Vars, n) {
			out.Env[n] = v
		}
	}
	return out, nil
}
