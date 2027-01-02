package fil

import (
	"bufio"
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/fil/protapi"
	"github.com/nova-desktop/nova/internal/helper/outside"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// The list of refused files. It is judged by the real place of a file that was
// opened, never by the words of a request.
var (
	refusedFiles = []string{"/etc/shadow", "/etc/gshadow", "/etc/shadow-", "/etc/gshadow-", "/etc/passwd", "/etc/passwd-", "/etc/group", "/etc/group-",
		"/etc/subuid", "/etc/subgid", "/etc/subuid-", "/etc/subgid-", "/etc/machine-id", "/etc/ld.so.cache", "/etc/ld.so.preload", "/etc/security/opasswd", "/etc/mtab", "/etc/krb5.keytab"}
	refusedTrees = []string{"/proc", "/sys", "/dev", "/run", "/boot", "/etc/pam.d", "/etc/ssl/private", "/etc/pki/tls/private", "/etc/letsencrypt/accounts",
		"/var/lib/dpkg", "/var/lib/rpm", "/var/lib/apt", "/var/lib/systemd", "/var/lib/docker", "/var/lib/containerd", "/var/lib/postgresql", "/var/lib/mysql",
		"/bin", "/sbin", "/usr/bin", "/usr/sbin", "/usr/libexec", "/lost+found", "/var/log/audit", "/var/log/journal"}
	refusedFolders = []string{".ssh", ".gnupg"}
	novaUnit       = regexp.MustCompile(`^(/etc|/usr/lib|/usr/local/lib|/lib)/systemd/system/(.*/)?nova[-@.][^/]*(/.*)?$`)
	hostKey        = regexp.MustCompile(`^/etc/ssh/ssh_host_.*_key$`)
)

func within(p, tree string) bool { return p == tree || strings.HasPrefix(p, tree+"/") }

// refused says why a file is never handed over, or "".
func refused(p string) string {
	d := paths.FromEnv()
	for _, t := range []string{d.State, d.Config, d.Lib, d.Run, "/var/lib/nova", "/etc/nova", "/usr/lib/nova"} {
		if within(p, t) {
			return "This file belongs to NOVA itself."
		}
	}
	if novaUnit.MatchString(p) {
		return "This file belongs to NOVA itself."
	}
	switch {
	case slices.Contains(refusedFiles, p):
		return "Linux keeps its accounts or its identity in this file. Use People or the tools of the system for it."
	case slices.ContainsFunc(refusedTrees, func(t string) bool { return within(p, t) }):
		return "This place belongs to the system and is not edited by hand."
	case hostKey.MatchString(p):
		return "This is the secret key of the server."
	}
	for part := range strings.SplitSeq(path.Dir(p), "/") {
		if slices.Contains(refusedFolders, part) {
			return "Keys have their own place in NOVA and are not edited as text."
		}
	}
	return ""
}

func refusal(why string) error {
	return fault.New(403, "FIL-REFUSED", "This file cannot be changed here.", why).With("refused", true)
}

// checker is a fixed command that tests settings. Nothing in it comes from a
// request, except for the real path of the opened file where SELF stands.
type checker struct {
	name    string // for people, at the beginning of a sentence
	files   []string
	trees   []string
	ending  string
	tools   []string // the first that exists is called
	args    []string
	units   []string // the first that exists can take the settings over
	special string
	// like gives the program the environment of the service.
	like bool
}

const self = "\x00self"

var checkers = []checker{
	{name: "The web server", trees: []string{"/etc/nginx"}, tools: []string{"/usr/sbin/nginx", "/usr/bin/nginx"}, args: []string{"-t", "-q"}, units: []string{"nginx.service"}},
	{name: "The web server", trees: []string{"/etc/apache2"}, tools: []string{"/usr/sbin/apache2ctl"}, args: []string{"configtest"}, units: []string{"apache2.service"}},
	{name: "The web server", trees: []string{"/etc/httpd"}, tools: []string{"/usr/sbin/httpd"}, args: []string{"-t"}, units: []string{"httpd.service"}},
	{name: "The web server", trees: []string{"/etc/caddy"}, tools: []string{"/usr/bin/caddy"}, args: []string{"validate", "--config", "/etc/caddy/Caddyfile"}, units: []string{"caddy.service"}, like: true},
	{name: "HAProxy", trees: []string{"/etc/haproxy"}, tools: []string{"/usr/sbin/haproxy"}, args: []string{"-c", "-q", "-f", "/etc/haproxy/haproxy.cfg"}, units: []string{"haproxy.service"}, like: true},
	{name: "The name server", trees: []string{"/etc/bind"}, tools: []string{"/usr/bin/named-checkconf", "/usr/sbin/named-checkconf"}, units: []string{"named.service", "bind9.service"}},
	{name: "SSH", files: []string{"/etc/ssh/sshd_config"}, trees: []string{"/etc/ssh/sshd_config.d"}, tools: []string{"/usr/sbin/sshd"}, args: []string{"-t"}, units: []string{"ssh.service", "sshd.service"}, special: "ssh"},
	{name: "sudo", files: []string{"/etc/sudoers"}, trees: []string{"/etc/sudoers.d"}, tools: []string{"/usr/sbin/visudo", "/usr/bin/visudo"}, args: []string{"-c", "-f", "/etc/sudoers"}, special: "sudo"},
	{name: "The start of the server", files: []string{"/etc/fstab"}, tools: []string{"/usr/bin/findmnt"}, args: []string{"--verify", "--tab-file", "/etc/fstab"}, special: "start"},
	{name: "systemd", trees: []string{"/etc/systemd/system", "/usr/local/lib/systemd/system"}, ending: ".service", tools: []string{"/usr/bin/systemd-analyze"}, args: []string{"verify", self}},
	{name: "systemd", trees: []string{"/etc/systemd/system", "/usr/local/lib/systemd/system"}, ending: ".timer", tools: []string{"/usr/bin/systemd-analyze"}, args: []string{"verify", self}},
	{name: "systemd", trees: []string{"/etc/systemd/system", "/usr/local/lib/systemd/system"}, ending: ".socket", tools: []string{"/usr/bin/systemd-analyze"}, args: []string{"verify", self}},
	{name: "The rotation of logs", files: []string{"/etc/logrotate.conf"}, trees: []string{"/etc/logrotate.d"}, tools: []string{"/usr/sbin/logrotate"}, args: []string{"--debug", "/etc/logrotate.conf"}},
	{name: "Docker", files: []string{"/etc/docker/daemon.json"}, tools: []string{"/usr/bin/dockerd", "/usr/sbin/dockerd"}, args: []string{"--validate", "--config-file=/etc/docker/daemon.json"}, units: []string{"docker.service"}},
}

var phpPool = regexp.MustCompile(`^/etc/php/([0-9]\.[0-9]{1,2})/fpm/`)

func (h *helper) exists(p string) bool { _, err := os.Stat(h.at(p)); return err == nil }

// at is the real place of a path. root is empty on a server; tests put a copy
// of the settings there, so that no mistake can reach those of the machine.
func (h *helper) at(p string) string { return path.Join("/", h.root, p) }

// shown is the other way round. ok is false for a place outside of root.
func (h *helper) shown(p string) (string, bool) {
	if h.root == "" || h.root == "/" {
		return p, true
	}
	in, ok := strings.CutPrefix(p, h.root+"/")
	return "/" + in, ok
}

// checkerFor finds the test for a file. ok is false if there is none, or the
// program is not installed.
func (h *helper) checkerFor(p string) (c checker, tool string, ok bool) {
	all := checkers
	if m := phpPool.FindStringSubmatch(p); m != nil {
		n := "php-fpm" + m[1]
		all = []checker{{name: "PHP", trees: []string{"/etc/php"}, tools: []string{"/usr/sbin/" + n}, args: []string{"-t"}, units: []string{"php" + m[1] + "-fpm.service"}}}
	}
	for _, c := range all {
		if !slices.Contains(c.files, p) && !slices.ContainsFunc(c.trees, func(t string) bool { return within(p, t) }) || !strings.HasSuffix(p, c.ending) {
			continue
		}
		for _, t := range c.tools {
			if h.exists(t) {
				return c, t, true
			}
		}
		return c, "", c.special != "" // without its program a special file is not saved at all
	}
	return c, "", false
}

func (h *helper) unitThere(u string) bool {
	return slices.ContainsFunc([]string{"/etc/systemd/system/", "/usr/lib/systemd/system/", "/lib/systemd/system/", "/run/systemd/system/"}, func(d string) bool { return h.exists(d + u) })
}

// beside lists places for additions, where the program reads such a folder.
var beside = []struct{ file, folder, name string }{
	{"/etc/nginx/nginx.conf", "/etc/nginx/conf.d", "local.conf"},
	{"/etc/ssh/sshd_config", "/etc/ssh/sshd_config.d", "10-local.conf"},
	{"/etc/sudoers", "/etc/sudoers.d", "local"},
	{"/etc/sysctl.conf", "/etc/sysctl.d", "99-local.conf"},
	{"/etc/logrotate.conf", "/etc/logrotate.d", "local"},
	{"/etc/rsyslog.conf", "/etc/rsyslog.d", "60-local.conf"},
	{"/etc/systemd/journald.conf", "/etc/systemd/journald.conf.d", "local.conf"},
	{"/etc/systemd/system.conf", "/etc/systemd/system.conf.d", "local.conf"},
	{"/etc/systemd/logind.conf", "/etc/systemd/logind.conf.d", "local.conf"},
	{"/etc/systemd/resolved.conf", "/etc/systemd/resolved.conf.d", "local.conf"},
	{"/etc/systemd/timesyncd.conf", "/etc/systemd/timesyncd.conf.d", "local.conf"},
	{"/etc/apt/sources.list", "/etc/apt/sources.list.d", "local.list"},
	{"/etc/profile", "/etc/profile.d", "local.sh"},
	{"/etc/crontab", "/etc/cron.d", "local"},
	{"/etc/fail2ban/jail.conf", "/etc/fail2ban", "jail.local"},
	{"/etc/fail2ban/fail2ban.conf", "/etc/fail2ban", "fail2ban.local"},
	{"/etc/php.ini", "/etc/php.d", "99-local.ini"},
	{"/etc/redis/redis.conf", "", ""},
}

func (h *helper) about(p string) (a protapi.About) {
	if c, tool, ok := h.checkerFor(p); ok {
		a.Special = c.special
		if tool != "" {
			a.Checker = c.name
		}
		for _, u := range c.units {
			if h.unitThere(u) {
				a.Service = u
				break
			}
		}
		if c.name == "systemd" && strings.HasSuffix(p, ".service") {
			a.Service = path.Base(p)
		}
	}
	a.Package = h.owner(p)
	for _, b := range beside {
		if b.file == p && b.folder != "" {
			a.Beside = b.folder + "/" + b.name
		}
	}
	for _, d := range []string{"/usr/lib/systemd/system/", "/lib/systemd/system/"} {
		if u, ok := strings.CutPrefix(p, d); ok && !strings.Contains(u, "/") {
			a.Beside = "/etc/systemd/system/" + u + ".d/override.conf"
			a.Service = u
			if !strings.HasSuffix(u, ".service") {
				a.Service = ""
			}
		}
	}
	return a
}

// owner finds the package that brought a file, out of the lists of dpkg.
func (h *helper) owner(p string) string {
	l, _ := filepath.Glob(h.at("/var/lib/dpkg/info/*.conffiles"))
	for _, f := range l {
		if has(f, p) {
			n, _, _ := strings.Cut(strings.TrimSuffix(filepath.Base(f), ".conffiles"), ":")
			return n
		}
	}
	if h.exists("/usr/bin/rpm") && !h.exists("/usr/bin/dpkg") {
		n, err := outside.Ask(context.Background(), []string{"/usr/bin/rpm", "--query", "--file", "--queryformat", "%{NAME}", "--", p})
		if err != nil {
			return ""
		}
		return strings.TrimSpace(n)
	}
	if !within(p, "/usr") && !within(p, "/lib") {
		return ""
	}
	l, _ = filepath.Glob(h.at("/var/lib/dpkg/info/*.list"))
	for _, f := range l {
		if has(f, p) || has(f, strings.TrimPrefix(p, "/usr")) {
			n, _, _ := strings.Cut(strings.TrimSuffix(filepath.Base(f), ".list"), ":")
			return n
		}
	}
	return ""
}

func has(list, line string) bool {
	f, err := os.Open(list)
	if err != nil {
		return false
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		if w, _, _ := strings.Cut(s.Text(), " "); w == line {
			return true
		}
	}
	return false
}

// Places in which owner and mode may be changed, always below and never the
// place itself. Folders of the system are not among them.
var permitted = []string{"/home", "/srv", "/var/www", "/opt", "/mnt", "/media", "/data", "/var/local"}

// system are folders in which nothing changes its owner, also if a mount shows
// them below a permitted one.
var system = []string{"/etc", "/usr", "/bin", "/sbin", "/lib", "/lib64", "/boot", "/root", "/var/lib", "/var/spool", "/var/log", "/var/cache"}

func mayChange(d *safefs.Dir, n safefs.Name, st safefs.Info, owner bool) error {
	at, err := d.Path()
	if err != nil {
		return err
	}
	p := string(at.Join(n))
	if why := refused(p); why != "" {
		return fault.New(403, "FIL-REFUSED", "Owner and rights of this item are not changed here.", why)
	}
	if !slices.ContainsFunc(permitted, func(t string) bool { return p != t && within(p, t) }) {
		return fault.New(403, "FIL-SYSTEM-FOLDER", "This item lies in a folder of the system.", "Owner and rights can be changed in home folders, /srv, /var/www, /opt and on added disks.")
	}
	if n == ".ssh" || n == ".gnupg" {
		return fault.New(403, "FIL-REFUSED", "The folder with the keys of an account keeps its owner and its rights.", "Its owner can change it.")
	}
	if g := safefs.NewGuard(); g.Is(st) {
		return safefs.ErrProtected
	}
	// The same item under the other names that mounts give it.
	l, err := otherNames(d, p)
	if err != nil {
		return err
	}
	for _, a := range l {
		if refused(a) != "" || slices.ContainsFunc(system, func(t string) bool { return within(a, t) }) {
			return fault.New(403, "FIL-SYSTEM-FOLDER", "This item is also “"+a+"”, in a folder of the system.", "A mount shows it here. Owner and rights of the system's own files are not changed.")
		}
	}
	if in, err := inRefusedTree(d, ""); err != nil || in {
		return errors.Join(err, safefs.ErrProtected)
	}
	if owner && at == "/home" {
		return fault.New(403, "FIL-HOME", "A home folder stays with its account, which could not sign in otherwise.", "Change the items inside.")
	}
	return nil
}
