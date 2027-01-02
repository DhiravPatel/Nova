package sec

import (
	"bufio"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/accounts"
	"github.com/nova-desktop/nova/internal/helper/sec/secapi"
	"github.com/nova-desktop/nova/internal/ops"
)

const (
	cvtsudoers = "/usr/bin/cvtsudoers"
	novaLocked = 1 // the day that the account action of NOVA writes as the end
)

// standard are the accounts that images of providers bring. Their images give
// them every right without a password, because they have none.
var standard = map[string]string{"ubuntu": "Ubuntu", "debian": "Debian", "ec2-user": "Amazon", "admin": "Debian at Amazon", "centos": "CentOS", "rocky": "Rocky Linux",
	"almalinux": "AlmaLinux", "fedora": "Fedora", "cloud-user": "Red Hat", "azureuser": "Azure", "opc": "Oracle", "cloudadmin": "the provider"}

func noLogin(shell string) bool {
	switch path.Base(shell) {
	case "nologin", "false", "true", "sync", "halt", "shutdown", "git-shell":
		return true
	}
	return false
}

// shadow reads what Linux notes beside a password. The password itself goes
// no further than this function.
func (h *helper) shadow() (map[string]func(*secapi.Account), error) {
	f, err := h.sys.FS.Open("etc/shadow")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := map[string]func(*secapi.Account){}
	today := h.now().Unix() / 86400
	s := bufio.NewScanner(f)
	for s.Scan() {
		w := strings.Split(s.Text(), ":")
		if len(w) < 8 {
			continue
		}
		state := "set"
		switch {
		case w[1] == "":
			state = "empty"
		case w[1][0] == '!' || w[1][0] == '*':
			state = "none"
		}
		day, e1 := strconv.ParseInt(w[2], 10, 64)
		end, e2 := strconv.ParseInt(w[7], 10, 64)
		out[w[0]] = func(a *secapi.Account) {
			a.Password = state
			if state == "set" && e1 == nil && day > 0 {
				t := time.Unix(day*86400, 0).UTC()
				a.Changed = &t
			}
			a.Ended = e2 == nil && end <= today
			a.Locked = e2 == nil && end == novaLocked
		}
	}
	return out, s.Err()
}

// bare are accounts whose line in /etc/passwd has an empty field for the
// password: then no password is asked for, whatever shadow says.
func (h *helper) bare() (map[string]bool, error) {
	b, err := fs.ReadFile(h.sys.FS, "etc/passwd")
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for l := range strings.Lines(string(b)) {
		if w := strings.Split(strings.TrimRight(l, "\n"), ":"); len(w) == 7 && w[1] == "" {
			out[w[0]] = true
		}
	}
	return out, nil
}

func (h *helper) accounts(c *ops.Call, _ struct{}) (out secapi.Accounts, err error) {
	out = secapi.Accounts{Accounts: []secapi.Account{}, Rules: []secapi.Rule{}, Files: []string{}}
	all, err := h.sys.All()
	if err != nil {
		return out, err
	}
	shadow, err := h.shadow()
	if err != nil {
		return out, err
	}
	bare, err := h.bare()
	if err != nil {
		return out, err
	}
	strong, err := h.full(c)
	if err != nil {
		strong = nil // the rules are unreadable; see RulesProblem
	}
	running := h.running()
	lo, hi := h.sys.Range()
	groups := map[string][]string{}
	for _, a := range all {
		g, err := h.sys.Groups(a)
		if err != nil {
			return out, err
		}
		slices.Sort(g)
		g = slices.Compact(g)
		groups[a.Name] = g
		x := secapi.Account{Name: a.Name, UID: a.UID, Full: a.Full, Home: a.Home, Shell: a.Shell, Login: !noLogin(a.Shell), Password: "unknown", Groups: append([]string{}, g...), Strong: []string{}, Running: running[a.UID]}
		switch {
		case a.UID == 0:
			x.Kind = secapi.KindRoot
		case strings.HasPrefix(a.Name, "nova"):
			x.Kind = secapi.KindNova
		case a.UID >= lo && a.UID <= hi:
			x.Kind = secapi.KindPerson
		default:
			x.Kind = secapi.KindService
		}
		if fn := shadow[a.Name]; fn != nil {
			fn(&x)
		}
		if bare[a.Name] {
			x.Password = "empty"
		}
		if l, ok := strong[a.Name]; ok {
			x.Strong = append(x.Strong, l...)
		} else if x.Kind != secapi.KindNova {
			x.Strong = append(x.Strong, h.sys.FullControl(a)...)
		}
		if x.Kind == secapi.KindPerson {
			x.Standard = standard[a.Name]
		}
		out.Accounts = append(out.Accounts, x)
	}
	out.Files = append(out.Files, h.sudoFiles()...)
	if len(out.Files) == 0 {
		return out, nil // a server without sudo
	}
	raw, err := h.run(c, "", cvtsudoers, "-f", "json", "-e", "/etc/sudoers")
	if err == nil {
		out.Rules, err = h.sudoRules(raw, all, groups)
	}
	if err != nil {
		out.Rules, out.RulesProblem = []secapi.Rule{}, said("", err)
		return out, nil
	}
	where := h.whereRules(out.Files)
	for i := range out.Rules {
		r := &out.Rules[i]
		name := r.Name
		if r.Kind == "group" {
			name = "%" + name
		}
		r.Files = append([]string{}, where[name]...)
		if r.Root && len(r.Hosts) == 0 {
			for j := range out.Accounts {
				a := &out.Accounts[j]
				if mark := map[bool]string{true: "sudo-without-password", false: "sudo"}[r.Free]; slices.Contains(r.Accounts, a.Name) && a.UID != 0 && !slices.ContainsFunc(a.Strong, func(s string) bool { return strings.HasPrefix(s, "sudo") }) {
					a.Strong = append(a.Strong, mark)
				}
			}
		}
	}
	return out, nil
}

type entry map[string]any

func (e entry) not() bool { v, _ := e["negated"].(bool); return v }

func (e entry) text(k string) (string, bool) { s, ok := e[k].(string); return s, ok }

func (e entry) number(k string) (int, bool) {
	switch x := e[k].(type) {
	case float64:
		return int(x), true
	case string:
		n, err := strconv.Atoi(x)
		return n, err == nil
	}
	return 0, false
}

// sudoRules reads what cvtsudoers says and gives one rule for each name in front.
func (h *helper) sudoRules(raw string, all []accounts.Account, groups map[string][]string) ([]secapi.Rule, error) {
	i := strings.IndexByte(raw, '{') // warnings may stand in front
	if i < 0 {
		return nil, errors.New("no rules were shown")
	}
	var set struct {
		Specs []struct {
			Users []entry `json:"User_List"`
			Hosts []entry `json:"Host_List"`
			Cmnds []struct {
				Users   []entry          `json:"runasusers"`
				Groups  []entry          `json:"runasgroups"`
				Options []map[string]any `json:"Options"`
				Cmnds   []entry          `json:"Commands"`
			} `json:"Cmnd_Specs"`
		} `json:"User_Specs"`
	}
	if err := json.NewDecoder(strings.NewReader(raw[i:])).Decode(&set); err != nil {
		return nil, err
	}
	known, gids := map[string]bool{}, map[string]int{}
	if b, err := fs.ReadFile(h.sys.FS, "etc/group"); err == nil {
		for l := range strings.Lines(string(b)) {
			if w := strings.Split(strings.TrimSpace(l), ":"); len(w) > 2 {
				known[w[0]] = true
				gids[w[0]], _ = strconv.Atoi(w[2])
			}
		}
	}
	host := h.host()
	out := []secapi.Rule{}
	for _, s := range set.Specs {
		hosts := []string{}
		for _, x := range s.Hosts {
			n, ok := x.text("hostname")
			if ok && !x.not() && (n == "ALL" || n == host || strings.Split(host, ".")[0] == n) {
				hosts = []string{}
				break
			}
			if !ok {
				n = "a network or a group of servers"
			}
			if x.not() {
				n = "not " + n
			}
			hosts = append(hosts, n)
		}
		for _, u := range s.Users {
			who := secapi.Rule{Kind: "other", Not: u.not(), Accounts: []string{}, Hosts: hosts, Files: []string{}}
			hit := func(accounts.Account) bool { return false }
			if n, ok := u.text("username"); ok {
				who.Kind, who.Name = "user", n
				if n == "ALL" {
					who.Kind, hit = "everyone", func(accounts.Account) bool { return true }
				} else {
					hit = func(a accounts.Account) bool { return a.Name == n }
				}
			} else if n, ok := u.number("userid"); ok {
				who.Kind, who.Name, hit = "user", "#"+strconv.Itoa(n), func(a accounts.Account) bool { return a.UID == n }
			} else if n, ok := u.text("usergroup"); ok {
				who.Kind, who.Name, hit = "group", n, func(a accounts.Account) bool { return slices.Contains(groups[a.Name], n) }
				who.Missing = !known[n]
			} else if n, ok := u.number("usergid"); ok {
				who.Kind, who.Name = "group", "#"+strconv.Itoa(n)
				who.Missing = true
				for g, id := range gids {
					if id == n {
						who.Missing = false
						hit = func(a accounts.Account) bool { return slices.Contains(groups[a.Name], g) }
					}
				}
			} else {
				for k, v := range u {
					if t, ok := v.(string); ok && k != "negated" {
						who.Name = t
					}
				}
			}
			for _, a := range all {
				if hit(a) {
					who.Accounts = append(who.Accounts, a.Name)
				}
			}
			if who.Kind == "user" {
				who.Missing = len(who.Accounts) == 0
			}
			for _, x := range s.Cmnds {
				r := who
				r.Accounts, r.As, r.Commands = slices.Clone(who.Accounts), []string{}, []secapi.Command{}
				root := len(x.Users) == 0 && len(x.Groups) == 0
				for _, y := range slices.Concat(x.Users, x.Groups) {
					n, ok := y.text("username")
					if !ok {
						if n, ok = y.text("usergroup"); ok {
							n = "%" + n
						} else {
							n = "#?"
							if i, ok := y.number("userid"); ok {
								n = "#" + strconv.Itoa(i)
							}
						}
					}
					if y.not() {
						n = "!" + n
					}
					root = root || n == "ALL" || n == "root" || n == "#0" || n == "%ALL" || n == "%root" || n == "#?"
					r.As = append(r.As, n)
				}
				for _, o := range x.Options {
					if v, ok := o["authenticate"].(bool); ok {
						r.Free = !v
					}
				}
				for _, y := range x.Cmnds {
					t, ok := y.text("command")
					if !ok {
						t = "?"
					}
					k := secapi.Command{Text: t, Except: y.not()}
					if !k.Except {
						if t == "ALL" {
							r.All = root
						} else {
							k.Root = h.danger(t, who.Accounts, all)
						}
						r.Root = r.Root || root && !r.Not && (t == "ALL" || k.Root != "" || !ok)
					}
					r.Commands = append(r.Commands, k)
				}
				r.All = r.All && !r.Not
				out = append(out, r)
			}
		}
	}
	return out, nil
}

func (h *helper) host() string {
	b, _ := fs.ReadFile(h.sys.FS, "etc/hostname")
	return strings.TrimSpace(string(b))
}

// starters are programs that can start others or open a shell, writers those
// that can write any file. Whoever runs one of them as root can do everything.
var (
	starters = words(`sh bash dash zsh ksh fish csh tcsh ash busybox env su sudo doas chroot nsenter unshare setpriv runuser setsid nohup nice ionice time timeout watch xargs parallel strace ltrace gdb
		vi vim view vim.basic vim.tiny nvim nano pico emacs ed ex joe mcedit less more most man pg find awk gawk mawk nawk sed perl python python2 python3 ruby irb node nodejs deno bun lua php tclsh expect
		git tar zip make cmake gcc cc ssh scp sftp rsync screen tmux script docker podman nerdctl ctr kubectl lxc incus virsh snap flatpak pip pip3 npm npx yarn pnpm gem cargo composer go
		apt apt-get aptitude dpkg dnf yum rpm zypper apk pacman systemctl systemd-run systemd-nspawn journalctl service at batch crontab ansible ansible-playbook puppet salt-call openvpn nmap tcpdump wireshark
		mysql psql sqlite3 mongo mongosh redis-cli ftp telnet socat nc ncat netcat ld.so dbus-send busctl pkexec capsh update-alternatives debugfs iptables-save apache2ctl certbot logrotate run-parts start-stop-daemon`)
	writers = words(`cp mv dd tee install ln chmod chown chgrp chattr setfacl setcap touch truncate patch curl wget unzip gunzip cpio mount umount fuse usermod useradd adduser userdel groupmod gpasswd passwd chpasswd chsh vipw visudo sudoedit
		modprobe insmod kmod sysctl fdisk parted mkfs e2fsck resize2fs openssl base64 xxd split sort uniq shuf csplit`)
	deciding = []string{"/etc", "/root", "/usr", "/bin", "/sbin", "/lib", "/boot", "/var/spool/cron", "/opt", "/home"}
)

func words(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(s) {
		out[w] = true
	}
	return out
}

// plainProgram cuts the number from names such as python3.12 and php8.3.
func plainProgram(p string) string {
	b := path.Base(p)
	if t := strings.TrimRight(b, "0123456789.-"); t != "" && (starters[t] || writers[t]) {
		return t
	}
	return b
}

// danger says why a command gives full control although it looks limited.
func (h *helper) danger(text string, who []string, all []accounts.Account) string {
	w := strings.Fields(text)
	if len(w) == 0 {
		return "pattern"
	}
	p := w[0]
	if strings.Contains(p, ":") && !strings.HasPrefix(p, "/") && len(w) > 1 { // a digest in front, such as sha256:…
		p, w = w[1], w[1:]
	}
	if p == "sudoedit" {
		if len(w) < 2 || strings.ContainsAny(text, "*?[") || slices.ContainsFunc(w[1:], func(f string) bool {
			return slices.ContainsFunc(deciding, func(d string) bool { return f == d || strings.HasPrefix(f, d+"/") })
		}) {
			return "edit"
		}
		return ""
	}
	if !strings.HasPrefix(p, "/") {
		return "pattern" // an expression
	}
	if strings.HasSuffix(p, "/") {
		return "folder"
	}
	if strings.ContainsAny(p, "*?[") {
		return "pattern"
	}
	// Who can replace the program decides what runs.
	for _, a := range all {
		if slices.Contains(who, a.Name) && a.UID != 0 && h.mayReplace(a, p) {
			return "writable"
		}
	}
	n := plainProgram(p)
	// With fixed words some of these programs are harmless. systemctl restart
	// of one service is the usual case and starts nothing else.
	fixed := len(w) > 1 && !strings.ContainsAny(strings.Join(w[1:], " "), "*?[")
	switch n {
	case "systemctl", "service":
		if fixed && !slices.ContainsFunc(w[1:], func(x string) bool { return x == "edit" || x == "link" || strings.HasPrefix(x, "/") || x == "status" }) {
			return ""
		}
		return "starts"
	case "apt", "apt-get", "dnf", "yum":
		if fixed && len(w) == 2 && (w[1] == "update" || w[1] == "makecache") {
			return ""
		}
		return "starts"
	}
	switch {
	case starters[n]:
		return "starts"
	case writers[n] && !fixed:
		return "writes"
	case writers[n] && slices.ContainsFunc(w[1:], func(f string) bool { return strings.HasPrefix(f, "/etc/") || strings.HasPrefix(f, "/root") }):
		return "writes"
	case strings.Contains(text, "*") && len(w) > 1:
		return "pattern"
	}
	return ""
}

// mayReplace tells whether an account can write a program or a folder above it.
func (h *helper) mayReplace(a accounts.Account, p string) bool {
	groups, _ := h.sys.Groups(a)
	for q := path.Clean(p); ; q = path.Dir(q) {
		st, err := fs.Stat(h.sys.FS, strings.TrimPrefix(q, "/"))
		if q == "/" {
			return false
		}
		if err != nil {
			continue
		}
		m := st.Mode()
		sticky := m.IsDir() && m&fs.ModeSticky != 0
		if x, ok := st.Sys().(*syscall.Stat_t); ok {
			if int(x.Uid) == a.UID && a.UID != 0 {
				return true
			}
			if m&0o020 != 0 && !sticky && (int(x.Gid) == a.GID || slices.Contains(groups, h.groupName(int(x.Gid)))) {
				return true
			}
		}
		if m&0o002 != 0 && !sticky {
			return true
		}
	}
}

func (h *helper) groupName(gid int) string {
	b, _ := fs.ReadFile(h.sys.FS, "etc/group")
	for l := range strings.Lines(string(b)) {
		if w := strings.Split(l, ":"); len(w) > 2 && w[2] == strconv.Itoa(gid) {
			return w[0]
		}
	}
	return ""
}

// sudoFiles lists the files with rules as sudo itself reads them.
func (h *helper) sudoFiles() []string {
	var out []string
	if st, err := fs.Stat(h.sys.FS, "etc/sudoers"); err == nil && st.Mode().IsRegular() {
		out = append(out, "/etc/sudoers")
	}
	l, _ := fs.ReadDir(h.sys.FS, "etc/sudoers.d")
	for _, e := range l {
		if e.Type().IsRegular() && !strings.Contains(e.Name(), ".") && !strings.HasSuffix(e.Name(), "~") {
			out = append(out, "/etc/sudoers.d/"+e.Name())
		}
	}
	return out
}

// whereRules finds the files in which a name stands in front of a rule, so
// that a person can go there. It decides nothing.
func (h *helper) whereRules(files []string) map[string][]string {
	out, alias := map[string][]string{}, map[string][]string{}
	type found struct{ name, file string }
	var l []found
	for _, f := range files {
		b, err := fs.ReadFile(h.sys.FS, strings.TrimPrefix(f, "/"))
		if err != nil || len(b) > 1<<20 {
			continue
		}
		for s := range strings.Lines(strings.ReplaceAll(string(b), "\\\n", " ")) {
			s = strings.TrimSpace(s)
			if s == "" || s[0] == '@' || s[0] == '#' && (len(s) < 2 || s[1] < '0' || s[1] > '9') || strings.HasPrefix(s, "Defaults") {
				continue
			}
			if rest, ok := strings.CutPrefix(s, "User_Alias"); ok {
				for part := range strings.SplitSeq(rest, ":") {
					if n, v, ok := strings.Cut(part, "="); ok {
						for x := range strings.SplitSeq(v, ",") {
							alias[strings.TrimSpace(n)] = append(alias[strings.TrimSpace(n)], strings.TrimSpace(x))
						}
					}
				}
				continue
			}
			if i := strings.IndexByte(s, '='); i > 0 {
				s = strings.ReplaceAll(strings.ReplaceAll(s[:i], " ,", ","), ", ", ",")
				if w := strings.Fields(s); len(w) > 0 {
					for n := range strings.SplitSeq(w[0], ",") {
						l = append(l, found{strings.TrimLeft(n, "!"), f})
					}
				}
			}
		}
	}
	for _, x := range l {
		for _, n := range append([]string{x.name}, alias[x.name]...) {
			if !slices.Contains(out[n], x.file) {
				out[n] = append(out[n], x.file)
			}
		}
	}
	return out
}

// running counts the programs of every account.
func (h *helper) running() map[int]int {
	out := map[int]int{}
	l, _ := filepath.Glob(h.path("/proc") + "/[0-9]*")
	for _, p := range l {
		if st, err := os.Stat(p); err == nil {
			if x, ok := st.Sys().(*syscall.Stat_t); ok {
				out[int(x.Uid)]++
			}
		}
	}
	return out
}
