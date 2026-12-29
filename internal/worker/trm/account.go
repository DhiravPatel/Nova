package trm

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

type acc struct {
	name, home string
	shell      string // empty if the account may not open shells
	shells     []string
}

func home() string {
	if u, err := user.Current(); err == nil && filepath.IsAbs(u.HomeDir) {
		return u.HomeDir
	}
	return "/"
}

func account() (acc, error) {
	u, err := user.Current()
	if err != nil {
		return acc{}, err
	}
	a := acc{name: u.Username, home: u.HomeDir, shells: installedShells()}
	if st, err := os.Stat(a.home); err != nil || !st.IsDir() {
		a.home = "/"
	}
	if s := loginShell(u.Username); s != "" && usable(s) {
		a.shell = s
		if !slices.Contains(a.shells, s) {
			a.shells = append([]string{s}, a.shells...)
		}
	}
	return a, nil
}

// usable refuses the programs that stand for "no shell".
func usable(s string) bool {
	switch filepath.Base(s) {
	case "nologin", "false", "true", "git-shell", "sync":
		return false
	}
	return filepath.IsAbs(s) && unix.Access(s, unix.X_OK) == nil
}

// installedShells reads /etc/shells. The same program under two paths is
// named once.
func installedShells() []string {
	var out []string
	seen := map[string]bool{}
	for _, l := range lines("/etc/shells") {
		b := filepath.Base(l)
		if !usable(l) || seen[b] || b == "tmux" || b == "screen" {
			continue
		}
		seen[b] = true
		out = append(out, l)
	}
	return out
}

func lines(file string) []string {
	f, err := os.Open(file)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []string
	s := bufio.NewScanner(f)
	for s.Scan() {
		if t := strings.TrimSpace(s.Text()); t != "" && t[0] != '#' {
			out = append(out, t)
		}
	}
	return out
}

func startFolder(want, home string) (string, error) {
	if want == "" {
		return home, nil
	}
	n := safefs.Name(want)
	if err := n.CheckPath(); err != nil {
		return "", fault.Invalid("folder", "This is not a complete path.")
	}
	st, err := os.Stat(want)
	switch {
	case err != nil:
		return "", fault.Invalid("folder", "The folder “"+n.Display()+"” does not exist or is closed to your account.")
	case !st.IsDir():
		return "", fault.Invalid("folder", "“"+n.Display()+"” is not a folder.")
	case unix.Access(want, unix.X_OK) != nil:
		return "", fault.Invalid("folder", "The folder “"+n.Display()+"” is closed to your account.")
	}
	return want, nil
}

// arguments begin with a dash for a login shell, as after a sign-in by SSH.
func arguments(shell string, plain bool) []string {
	b := filepath.Base(shell)
	if !plain {
		return []string{"-" + b}
	}
	switch b {
	case "bash", "rbash":
		return []string{b, "--noprofile", "--norc"}
	case "zsh":
		return []string{b, "-f"}
	case "fish":
		return []string{b, "--no-config"}
	}
	return []string{b}
}

// environment is what a sign-in would give and nothing from the worker.
func environment(a acc, shell, id string, project map[string]string) []string {
	m := map[string]string{"PATH": "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "LANG": "C.UTF-8"}
	assign := func(file string, only func(string) bool) {
		for _, l := range lines(file) {
			k, v, ok := strings.Cut(strings.TrimPrefix(l, "export "), "=")
			if ok && envName(k) && only(k) {
				m[k] = strings.Trim(v, `"'`)
			}
		}
	}
	language := func(k string) bool { return k == "LANG" || k == "LANGUAGE" || strings.HasPrefix(k, "LC_") }
	assign("/etc/environment", func(string) bool { return true })
	assign("/etc/locale.conf", language)
	assign("/etc/default/locale", language)
	for k, v := range project {
		if envName(k) && !strings.ContainsRune(v, 0) {
			m[k] = v
		}
	}
	m["HOME"], m["USER"], m["LOGNAME"], m["SHELL"] = a.home, a.name, a.name, shell
	m["TERM"], m["COLORTERM"], m["NOVA_SHELL"] = "xterm-256color", "truecolor", id
	if r := runtimeFolder(); r != "" {
		m["XDG_RUNTIME_DIR"] = r
		if _, err := os.Stat(r + "/bus"); err == nil {
			m["DBUS_SESSION_BUS_ADDRESS"] = "unix:path=" + r + "/bus"
		}
	}
	out := make([]string, 0, len(m))
	for k, v := range m {
		out = append(out, k+"="+v)
	}
	slices.Sort(out)
	return out
}

func envName(k string) bool {
	for i, r := range k {
		if !(r == '_' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || i > 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	return k != ""
}

var rootCheck struct {
	sync.Mutex
	at     time.Time
	answer bool
}

// becomesRoot asks sudo without ever waiting for a password. The answer is
// kept for a while, because sudo writes down each refused question.
func becomesRoot(ctx context.Context) bool {
	rootCheck.Lock()
	defer rootCheck.Unlock()
	if time.Since(rootCheck.at) < time.Hour {
		return rootCheck.answer
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, "/usr/bin/sudo", "-n", "/usr/bin/true")
	c.Env = []string{"PATH=/usr/bin:/bin", "LANG=C"}
	rootCheck.at, rootCheck.answer = time.Now(), c.Run() == nil
	return rootCheck.answer
}

func choices(ctx context.Context, in ChoicesIn) (ChoicesOut, error) {
	a, err := account()
	if err != nil {
		return ChoicesOut{}, err
	}
	if a.shells == nil {
		a.shells = []string{}
	}
	return ChoicesOut{Home: a.home, Shells: a.shells, Shell: a.shell, Root: in.AskRoot && becomesRoot(ctx)}, nil
}
