package install

import (
	"bufio"
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
)

// Levels of a finding.
const (
	Fine     = "fine"
	Note     = "worth knowing"
	Blocking = "blocking"
)

type Finding struct {
	ID    string `json:"id"`
	Level string `json:"level"`
	Text  string `json:"text"`
	Fix   string `json:"fix,omitempty"`
	Code  string `json:"code,omitempty"`
}

type Report struct {
	At          time.Time `json:"at"`
	Verdict     string    `json:"verdict"` // yes, yes with warnings, no
	System      string    `json:"system"`
	Arch        string    `json:"arch"`
	Processors  int       `json:"processors"`
	MemoryTotal int64     `json:"memoryTotal"`
	MemoryFree  int64     `json:"memoryFree"`
	DiskFree    int64     `json:"diskFree"`
	LowMemory   bool      `json:"lowMemory"`
	Engine      string    `json:"engine,omitempty"` // socket of a container engine
	WebServer   string    `json:"webServer,omitempty"`
	Findings    []Finding `json:"findings"`
}

type CheckOptions struct {
	Strict bool
	Skip   string // "", network, performance
	// LowMemory accepts a machine that is a little too small.
	LowMemory bool
	// TimeSource answers with a Date header; empty means none is asked.
	TimeSource string
	// Installed leaves out what only matters before the installation.
	Installed bool

	root    string // for tests
	arch    string
	now     func() time.Time
	free    func(path string) (int64, error)
	synced  func() (synced, known bool)
	manager func(context.Context) (version string, err error)
}

// ParseChoices reads the two choices of INS-01 and refuses anything else.
func ParseChoices(strictness, skip string) (o CheckOptions, err error) {
	switch strictness {
	case "", "normal":
	case "strict":
		o.Strict = true
	default:
		return o, fault.Invalid("strictness", "Strictness is normal or strict.")
	}
	switch skip {
	case "", "none":
	case "network", "performance":
		o.Skip = skip
	default:
		return o, fault.Invalid("skip", "Areas to skip are none, network or performance.")
	}
	return o, nil
}

type system struct {
	id, version, name string
}

var supported = []system{
	{"ubuntu", "24.04", "Ubuntu 24.04 LTS"}, {"ubuntu", "26.04", "Ubuntu 26.04 LTS"},
	{"debian", "12", "Debian 12"}, {"debian", "13", "Debian 13"},
	{"amzn", "2023", "Amazon Linux 2023"},
}

// panels are recognised by a folder that only they create.
var panels = [][2]string{
	{"cPanel", "/usr/local/cpanel"}, {"Plesk", "/usr/local/psa"}, {"aaPanel", "/www/server/panel"},
	{"CyberPanel", "/usr/local/CyberCP"}, {"Webmin", "/etc/webmin"}, {"CloudPanel", "/home/clp"},
	{"HestiaCP", "/usr/local/hestia"}, {"VestaCP", "/usr/local/vesta"}, {"ISPConfig", "/usr/local/ispconfig"},
	{"DirectAdmin", "/usr/local/directadmin"}, {"Coolify", "/data/coolify"}, {"Dokploy", "/etc/dokploy"},
	{"CasaOS", "/etc/casaos"}, {"1Panel", "/opt/1panel"}, {"RunCloud", "/etc/runcloud"},
}

const (
	mib           = 1 << 20
	needMemory    = 512 * mib
	smallMemory   = 384 * mib // the shortfall that low-memory mode makes good
	lowMemoryHost = 1536 * mib
	needDisk      = 600 * mib // the package, the version before and a copy of the records
	wantDisk      = 2 << 30
	maxClockError = 2 * time.Minute
)

type checker struct {
	CheckOptions
	r *Report
}

func (c *checker) add(id, level, text, fix string) {
	c.r.Findings = append(c.r.Findings, Finding{ID: id, Level: level, Text: text, Fix: fix})
}

// spec adds an error of the specification with its fixed wording.
func (c *checker) spec(id, level, code, more, fix string) {
	f := fault.Spec(code)
	if more != "" {
		more = " " + more
	}
	c.r.Findings = append(c.r.Findings, Finding{ID: id, Level: level, Text: f.Message + more, Fix: fix, Code: code})
}

func (c *checker) path(p string) string { return filepath.Join(c.root, p) }
func (c *checker) exists(p string) bool { _, err := os.Stat(c.path(p)); return err == nil }
func (c *checker) read(p string) string {
	b, _ := os.ReadFile(c.path(p))
	return string(b)
}

// Check reads the machine and changes nothing.
func Check(ctx context.Context, o CheckOptions) *Report {
	if o.root == "" {
		o.root = "/"
	}
	if o.arch == "" {
		o.arch = runtime.GOARCH
	}
	if o.now == nil {
		o.now = time.Now
	}
	if o.free == nil {
		o.free = freeSpace
	}
	if o.synced == nil {
		o.synced = clockSynced
	}
	if o.manager == nil {
		o.manager = managerVersion
	}
	c := &checker{o, &Report{At: o.now().UTC().Truncate(time.Second), Arch: o.arch, Processors: runtime.NumCPU()}}
	c.system()
	c.systemd(ctx)
	if o.Skip != "performance" {
		c.resources()
	}
	c.ports()
	if o.Skip != "network" {
		c.clock(ctx)
	}
	c.neighbours()
	c.r.Verdict = "yes"
	for _, f := range c.r.Findings {
		if f.Level == Blocking || (o.Strict && f.Level == Note) {
			c.r.Verdict = "no"
			break
		}
		if f.Level == Note {
			c.r.Verdict = "yes with warnings"
		}
	}
	return c.r
}

func osRelease(s string) map[string]string {
	m := map[string]string{}
	for l := range strings.Lines(s) {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), "="); ok {
			m[k] = strings.Trim(v, `"'`)
		}
	}
	return m
}

func (c *checker) system() {
	m := osRelease(c.read("/etc/os-release"))
	c.r.System = m["PRETTY_NAME"]
	if c.r.System == "" {
		c.r.System = "an unknown system"
	}
	ok := slices.ContainsFunc(supported, func(s system) bool { return s.id == m["ID"] && s.version == m["VERSION_ID"] })
	if ok {
		c.add("system", Fine, c.r.System+" is supported.", "")
	} else {
		list := slices.Clone(supported)
		near := func(s system) int {
			switch {
			case s.id == m["ID"]:
				return 0
			case slices.Contains(strings.Fields(m["ID_LIKE"]), s.id):
				return 1
			}
			return 2
		}
		slices.SortStableFunc(list, func(a, b system) int { return near(a) - near(b) })
		names := make([]string, len(list))
		for i, s := range list {
			names[i] = s.name
		}
		c.spec("system", Blocking, "INS-01-E1", "This is "+c.r.System+".", "Supported systems: "+strings.Join(names, ", ")+".")
	}
	if c.arch == "amd64" || c.arch == "arm64" {
		c.add("processor", Fine, "The processor type is supported ("+c.arch+").", "")
	} else {
		c.add("processor", Blocking, "The processor type "+c.arch+" is not supported.", "Use a server with a 64-bit Intel, AMD or ARM processor.")
	}
}

func (c *checker) systemd(ctx context.Context) {
	kind := strings.TrimSpace(c.read("/run/systemd/container"))
	if kind == "" {
		for _, e := range strings.Split(c.read("/proc/1/environ"), "\x00") {
			if v, ok := strings.CutPrefix(e, "container="); ok {
				kind = v
			}
		}
	}
	if kind == "" && c.exists("/.dockerenv") {
		kind = "docker"
	}
	if kind != "" {
		c.add("container", Blocking, "This is the inside of a container ("+kind+"), which cannot host NOVA.", "Install NOVA on the server that runs the container.")
	}
	v, err := c.manager(ctx)
	n, _, _ := strings.Cut(strings.TrimLeft(v, "v"), ".")
	n, _, _ = strings.Cut(n, " ")
	n, _, _ = strings.Cut(n, "-")
	major, _ := strconv.Atoi(n)
	switch {
	case err != nil || major == 0:
		c.add("systemd", Blocking, "systemd does not manage this machine.", "NOVA needs a system that is started by systemd.")
	case major < 249:
		c.add("systemd", Blocking, fmt.Sprintf("systemd %d is too old; NOVA needs version 249 or later.", major), "Upgrade the system to a supported version.")
	default:
		c.add("systemd", Fine, fmt.Sprintf("systemd %d manages this machine.", major), "")
	}
	modern := false
	for l := range strings.Lines(c.read("/proc/mounts")) {
		f := strings.Fields(l)
		modern = modern || (len(f) > 2 && f[1] == "/sys/fs/cgroup" && f[2] == "cgroup2")
	}
	if modern {
		c.add("cgroups", Fine, "Control groups use the modern layout.", "")
	} else {
		c.add("cgroups", Blocking, "Control groups use the old layout, so limits for projects cannot work.", "Start the system with systemd.unified_cgroup_hierarchy=1, or upgrade it.")
	}
}

func human(n int64) string {
	if n >= 1<<30 {
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	}
	return fmt.Sprintf("%d MB", n/mib)
}

func (c *checker) resources() {
	m := map[string]int64{}
	for l := range strings.Lines(c.read("/proc/meminfo")) {
		if f := strings.Fields(l); len(f) > 1 {
			n, _ := strconv.ParseInt(f[1], 10, 64)
			m[strings.TrimSuffix(f[0], ":")] = n * 1024
		}
	}
	c.r.MemoryTotal, c.r.MemoryFree = m["MemTotal"], m["MemAvailable"]
	c.r.LowMemory = c.LowMemory || c.r.MemoryTotal < lowMemoryHost
	const swap = "Add swap space, end something, or use a larger machine."
	switch {
	case c.r.MemoryFree < needMemory && c.Installed:
		c.add("memory", Note, human(c.r.MemoryFree)+" of memory are available, which is little.", swap)
	case c.r.MemoryFree < needMemory && (!c.LowMemory || c.r.MemoryFree < smallMemory):
		fix := swap
		if c.r.MemoryFree >= smallMemory {
			fix += " Little is missing: low-memory mode (--low-memory) makes it possible."
		}
		c.spec("memory", Blocking, "INS-01-E3", human(c.r.MemoryFree)+" are available, 512 MB are needed.", fix)
	case c.r.LowMemory:
		c.add("memory", Note, "Low-memory mode is switched on, because the machine has "+human(c.r.MemoryTotal)+" of memory.",
			"Editor helpers and builds start only after a question, and measurements are taken less often. You can change this in the settings.")
	default:
		c.add("memory", Fine, human(c.r.MemoryFree)+" of memory are available.", "")
	}
	free := int64(-1)
	for _, p := range []string{"/usr", "/var"} {
		if n, err := c.free(c.path(p)); err == nil && (free < 0 || n < free) {
			free = n
		}
	}
	c.r.DiskFree = free
	switch {
	case free < 0:
		c.add("disk", Note, "The free disk space could not be read.", "Look at it with df -h.")
	case free < needDisk:
		c.add("disk", Blocking, "Only "+human(free)+" of disk space are free, and NOVA needs 600 MB for itself and its way back.", "Free some space or enlarge the disk.")
	case free < wantDisk:
		c.add("disk", Note, human(free)+" of disk space are free; 2 GB are recommended.", "Free some space soon.")
	default:
		c.add("disk", Fine, human(free)+" of disk space are free.", "")
	}
}

type listener struct {
	port    int
	program string
}

// listeners reads the kernel's table of waiting ports and finds the program
// behind each through its open files.
func (c *checker) listeners() []listener {
	ports := map[string]int{} // inode -> port
	for _, f := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		s := bufio.NewScanner(strings.NewReader(c.read(f)))
		for s.Scan() {
			v := strings.Fields(s.Text())
			if len(v) < 10 || v[3] != "0A" {
				continue
			}
			_, p, _ := strings.Cut(v[1], ":")
			b, err := hex.DecodeString(p)
			if err == nil && len(b) == 2 {
				ports[v[9]] = int(b[0])<<8 | int(b[1])
			}
		}
	}
	name := map[int]string{}
	for _, p := range ports {
		name[p] = ""
	}
	fds, _ := filepath.Glob(c.path("/proc/[0-9]*/fd/*"))
	for _, fd := range fds {
		l, err := os.Readlink(fd)
		if err != nil {
			continue
		}
		if in, ok := strings.CutPrefix(l, "socket:["); ok {
			if p, ok := ports[strings.TrimSuffix(in, "]")]; ok {
				comm, _ := os.ReadFile(filepath.Join(filepath.Dir(filepath.Dir(fd)), "comm"))
				if n := strings.TrimSpace(string(comm)); n != "systemd" || name[p] == "" {
					name[p] = n
				}
			}
		}
	}
	out := make([]listener, 0, len(name))
	for p, n := range name {
		out = append(out, listener{p, n})
	}
	slices.SortFunc(out, func(a, b listener) int { return a.port - b.port })
	return out
}

func (c *checker) ports() {
	var all []string
	busy := false
	for _, l := range c.listeners() {
		who := l.program
		if who == "" {
			who = "an unknown program"
		}
		all = append(all, fmt.Sprintf("%d (%s)", l.port, who))
		if (l.port == 8443 || l.port == 8444) && l.program != "nova" {
			busy = true
			c.add("port", Blocking, fmt.Sprintf("Port %d is needed by NOVA but used by %s.", l.port, who),
				"End that program, or choose other ports with NOVA_PORT and NOVA_PREVIEW_PORT in /etc/nova/environment before the installation.")
		}
	}
	if !busy {
		t := "Ports 8443 and 8444 on the inner address are free."
		if c.Installed {
			t = "Ports 8443 and 8444 are not used by another program."
		}
		if len(all) > 0 {
			t += " In use: " + strings.Join(all, ", ") + "."
		}
		c.add("port", Fine, t, "")
	}
}

func (c *checker) clock(ctx context.Context) {
	const fix = "Switch on time synchronisation with: timedatectl set-ntp true. Then repeat the check."
	if c.TimeSource != "" {
		if off, err := clockError(ctx, c.TimeSource, c.now); err == nil {
			if off.Abs() > maxClockError {
				c.spec("clock", Blocking, "INS-01-E4", "", fix)
				return
			}
			c.add("clock", Fine, "The clock is right.", "")
			return
		}
	}
	switch s, known := c.synced(); {
	case !known:
		c.add("clock", Note, "The clock could not be compared with a time source.", fix)
	case !s:
		c.add("clock", Note, "The clock is not synchronised with a time source.", fix)
	default:
		c.add("clock", Fine, "The clock is synchronised.", "")
	}
}

// clockError compares the clock with the date in the answer of a web server.
func clockError(ctx context.Context, url string, now func() time.Time) (time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, url, nil)
	if err != nil {
		return 0, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	res.Body.Close()
	t, err := http.ParseTime(res.Header.Get("Date"))
	if err != nil {
		return 0, err
	}
	return now().Sub(t), nil
}

func (c *checker) neighbours() {
	for _, p := range panels {
		if c.exists(p[1]) {
			c.spec("panel", Note, "INS-01-E2", "Found: "+p[0]+".", "You can continue side by side: NOVA leaves the web server, the firewall and scheduled tasks alone until told otherwise.")
		}
	}
	if c.exists("/etc/nova/nova.conf") || c.exists("/etc/nova/nova-compute.conf") {
		c.add("name", Blocking, "OpenStack Nova is installed here and uses the same folders.", "Use a server without OpenStack.")
	}
	for _, w := range [][2]string{{"nginx", "/usr/sbin/nginx"}, {"Apache", "/usr/sbin/apache2"}, {"Apache", "/usr/sbin/httpd"}, {"Caddy", "/usr/bin/caddy"}} {
		if c.exists(w[1]) {
			c.r.WebServer = w[0]
			c.add("web", Fine, "The web server "+w[0]+" is installed. NOVA does not touch it.", "")
			break
		}
	}
	for _, e := range [][2]string{{"Docker", "/run/docker.sock"}, {"Podman", "/run/podman/podman.sock"}} {
		if c.exists(e[1]) {
			c.r.Engine = e[1]
			c.add("engine", Fine, e[0]+" is running and can be connected after the first sign-in.", "")
			break
		}
	}
	switch {
	case strings.TrimSpace(c.read("/sys/fs/selinux/enforce")) == "1":
		c.add("security", Fine, "SELinux is enforcing. NOVA runs as an ordinary service program and needs no exception.", "")
	case strings.HasPrefix(c.read("/sys/module/apparmor/parameters/enabled"), "Y"):
		c.add("security", Fine, "AppArmor is on. NOVA needs no exception.", "")
	}
}

// Print writes one line for each finding.
func (r *Report) Print(w io.Writer) {
	mark := map[string]string{Fine: "  fine    ", Note: "  note    ", Blocking: "  BLOCKED "}
	for _, f := range r.Findings {
		fmt.Fprintln(w, mark[f.Level]+f.Text)
		if f.Fix != "" {
			fmt.Fprintln(w, "          "+f.Fix)
		}
	}
	switch r.Verdict {
	case "yes":
		fmt.Fprintln(w, "\nYes: NOVA can run here.")
	case "no":
		fmt.Fprintln(w, "\nNo: NOVA cannot be installed here yet. Nothing was changed.")
	default:
		fmt.Fprintln(w, "\nYes, with warnings: NOVA can run here, but read the notes above.")
	}
}
