package guard

import (
	"bytes"
	"encoding/json"
	"net/netip"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The three levels of "create a container" with every setting that NOVA knows
// (interface versions 1.41 to 1.52). nil means harmless with any value.
var configTable, hostTable, updateTable table

func init() {
	configTable = table{
		"Hostname": nil, "Domainname": nil, "AttachStdin": nil, "AttachStdout": nil, "AttachStderr": nil, "ExposedPorts": nil,
		"Tty": nil, "OpenStdin": nil, "StdinOnce": nil, "Env": nil, "Cmd": nil, "Entrypoint": nil, "Shell": nil, "ArgsEscaped": nil,
		"Volumes": nil, "WorkingDir": nil, "NetworkDisabled": nil, "MacAddress": nil, "OnBuild": nil, "StopSignal": nil, "StopTimeout": nil,
		"User": nil, "Image": nil, // judged in create, together with what the image says
		"Healthcheck": func(j *judge, s string, raw json.RawMessage) {
			j.walk(s, raw, table{"Test": nil, "Interval": nil, "Timeout": nil, "Retries": nil, "StartPeriod": nil, "StartInterval": nil})
		},
		"Labels":     as((*judge).labels),
		"HostConfig": func(j *judge, s string, raw json.RawMessage) { j.walk(s, raw, hostTable) },
		"NetworkingConfig": func(j *judge, s string, raw json.RawMessage) {
			j.walk(s, raw, table{"EndpointsConfig": (*judge).endpoints})
		},
	}
	resources := table{
		"CpuShares": nil, "NanoCpus": nil, "CpuPeriod": nil, "CpuQuota": nil, "CpusetCpus": nil, "CpusetMems": nil, "CpuCount": nil, "CpuPercent": nil,
		"BlkioWeight": nil, "BlkioWeightDevice": nil, "BlkioDeviceReadBps": nil, "BlkioDeviceWriteBps": nil, "BlkioDeviceReadIOps": nil, "BlkioDeviceWriteIOps": nil,
		"IOMaximumIOps": nil, "IOMaximumBandwidth": nil, "KernelMemory": nil, "KernelMemoryTCP": nil, "MemoryReservation": nil, "MemorySwap": nil, "MemorySwappiness": nil,
		"PidsLimit": nil, "Ulimits": nil,
		"Memory":             as(func(j *judge, s string, v int64) {}), // judged in create
		"CpuRealtimePeriod":  as((*judge).realtime),
		"CpuRealtimeRuntime": as((*judge).realtime),
		"OomKillDisable":     as((*judge).neverEnded),
		"CgroupParent":       as((*judge).cgroupParent),
		"Devices":            as((*judge).devices),
		"DeviceCgroupRules":  each((*judge).deviceRule),
		"DeviceRequests":     as((*judge).deviceRequests),
		"RestartPolicy":      (*judge).restart,
	}
	updateTable = resources
	hostTable = table{
		"ContainerIDFile": nil, "AutoRemove": nil, "ConsoleSize": nil, "CapDrop": nil, "Dns": nil, "DnsOptions": nil, "DnsSearch": nil,
		"ReadonlyRootfs": nil, "Tmpfs": nil, "ShmSize": nil, "Init": nil,
		"Privileged":      as((*judge).privileged),
		"Binds":           each((*judge).bind),
		"Mounts":          as((*judge).mounts),
		"VolumesFrom":     each((*judge).volumesFrom),
		"VolumeDriver":    as((*judge).volumeDriver),
		"NetworkMode":     as((*judge).network),
		"PidMode":         as(func(j *judge, s, v string) { j.space(HostPrograms, s, v) }),
		"IpcMode":         as(func(j *judge, s, v string) { j.space(HostAreas, s, v, "none", "shareable") }),
		"UTSMode":         as(func(j *judge, s, v string) { j.space(HostAreas, s, v) }),
		"UsernsMode":      as(func(j *judge, s, v string) { j.space(HostAreas, s, v, "auto") }),
		"CgroupnsMode":    as(func(j *judge, s, v string) { j.space(HostAreas, s, v) }),
		"Cgroup":          as(func(j *judge, s, v string) { j.space(HostAreas, s, v) }),
		"CapAdd":          each((*judge).capability),
		"SecurityOpt":     each((*judge).security),
		"MaskedPaths":     func(j *judge, s string, raw json.RawMessage) { j.paths(s, raw, maskedPaths) },
		"ReadonlyPaths":   func(j *judge, s string, raw json.RawMessage) { j.paths(s, raw, readonlyPaths) },
		"Sysctls":         as((*judge).sysctls),
		"OomScoreAdj":     as((*judge).oomScore),
		"PortBindings":    as((*judge).ports),
		"PublishAllPorts": as((*judge).allPorts),
		"Links":           each((*judge).link),
		"ExtraHosts":      each((*judge).extraHost),
		"GroupAdd":        each((*judge).group),
		"Runtime":         as((*judge).runtime),
		"Isolation":       as((*judge).isolation),
		"StorageOpt":      as((*judge).storage),
		"LogConfig":       as((*judge).logging),
		"Annotations":     as((*judge).annotations),
	}
	for k, c := range resources {
		hostTable[k] = c
	}
}

// some reads the few values that depend on each other.
type some struct {
	User, Image string
	HostConfig  struct {
		Memory      int64
		NetworkMode string
		IpcMode     string
		SecurityOpt []string
		Privileged  bool
	}
}

func (j *judge) create(body []byte) {
	j.walk("", body, configTable)
	var b some
	_ = json.Unmarshal(body, &b) // wrong types were already found above
	j.user(b.User)
	j.image(b.Image)
	if b.HostConfig.Memory <= 0 {
		j.add(NoMemoryLimit, "HostConfig.Memory", "", "")
	}
	if !slices.ContainsFunc(b.HostConfig.SecurityOpt, func(s string) bool { on, ok := gainOff(s); return ok && on }) && !b.HostConfig.Privileged {
		// Nothing was asked for: NOVA switches it off itself (see Tighten).
		f := j.add(GainRights, "HostConfig.SecurityOpt", "", "not-set")
		f.Others, f.Admins = Hint, Hint
	}
	if m := b.HostConfig.NetworkMode; j.Cloud && m != "none" && m != "host" && !strings.HasPrefix(m, "container:") {
		// The network of the engine leads there. Closing it needs a rule of
		// the firewall, which NOVA does not set yet: people are told.
		f := j.add(CloudService, "HostConfig.NetworkMode", m, "reachable")
		f.Others, f.Admins = Hint, Hint
	}
}

func (j *judge) update(body []byte) { j.walk("", body, updateTable) }

func (j *judge) privileged(s string, v bool) {
	if v {
		j.critical(Privileged, s, "true", "")
	}
}

// ---- Folders and volumes ---------------------------------------------------

// Sockets that hand over the server. Whoever sees a folder above one of them
// sees the socket.
var sockets = []string{"/run/docker.sock", "/run/docker", "/run/podman", "/run/containerd", "/run/crio", "/run/k3s", "/run/nova", "/run/systemd", "/run/dbus"}

// System folders: writing there, and mostly also reading, equals full rights.
var system = []string{"/etc", "/boot", "/dev", "/proc", "/sys", "/root", "/run", "/usr", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/var/lib", "/var/spool", "/var/backups", "/snap", "/efi"}

// Read-only views of these are common and tell nothing.
var plain = []string{"/etc/localtime", "/etc/timezone", "/etc/ssl/certs", "/usr/share/zoneinfo", "/usr/share/ca-certificates"}

// within reports whether p is dir or lies in it.
func within(p, dir string) bool { return p == dir || dir == "/" || strings.HasPrefix(p, dir+"/") }

// settle writes a path in one way. /var/run is a link to /run everywhere.
func settle(p string) string {
	p = path.Clean(p)
	if p == "/var/run" || strings.HasPrefix(p, "/var/run/") {
		p = strings.TrimPrefix(p, "/var")
	}
	return p
}

// hostPath judges a folder of the server that appears inside.
func (j *judge) hostPath(s, value, p string, readOnly bool) {
	if !path.IsAbs(p) || strings.ContainsAny(p, "\x00\n") {
		j.unknown(s, json.RawMessage(value))
		return
	}
	lexical := settle(p)
	real, known := lexical, false
	if j.Resolve != nil {
		if r, err := j.Resolve(lexical); err == nil && path.IsAbs(r) {
			real, known = settle(r), true
		}
	}
	for _, q := range []string{lexical, real} {
		for _, k := range sockets {
			if within(k, q) || within(q, k) {
				j.critical(EngineSocket, s, value, "")
				return
			}
		}
		if b := path.Base(q); b == "docker.sock" || b == "podman.sock" || b == "containerd.sock" {
			j.critical(EngineSocket, s, value, "")
			return
		}
	}
	f := settle(j.Folder)
	if j.Folder != "" && ownFolder(f) && known && within(lexical, f) && within(real, f) {
		if !j.Existing && (j.Fixed == nil || !j.Fixed(lexical)) {
			// The engine follows links anew at every start. Who owns a folder on
			// the way can put a link to any place of the server there later.
			j.add(HostFolder, s, value, "exchangeable").Admins = Hint
		}
		return
	}
	for _, q := range []string{lexical, real} {
		if readOnly && known && slices.ContainsFunc(plain, func(d string) bool { return within(q, d) }) {
			continue
		}
		if slices.ContainsFunc(system, func(d string) bool { return within(q, d) || within(d, q) }) {
			j.critical(HostFolder, s, value, "system")
			return
		}
	}
	detail := ""
	if !known {
		detail = "not-checked" // the broker cannot follow the links in this path
	}
	j.add(HostFolder, s, value, detail)
}

// ownFolder refuses to treat a system folder, or one directly below the root,
// as the folder of a project, whatever anybody says.
func ownFolder(f string) bool {
	return strings.Count(f, "/") >= 2 && !slices.ContainsFunc(system, func(d string) bool { return within(f, d) })
}

var volumeName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

var harmlessModes = []string{"", "ro", "rw", "z", "Z", "nocopy", "volume-nocopy", "cached", "delegated", "consistent", "private", "rprivate", "slave", "rslave", "noexec", "nosuid", "nodev", "rbind", "U"}

// bind judges "source:target:options".
func (j *judge) bind(s, v string) {
	p := strings.Split(v, ":")
	if len(p) == 1 {
		if !path.IsAbs(v) {
			j.unknown(s, json.RawMessage(v))
		}
		return // a volume without a name
	}
	if len(p) > 3 || !path.IsAbs(p[1]) {
		j.unknown(s, json.RawMessage(v))
		return
	}
	ro := false
	if len(p) == 3 {
		for _, o := range strings.Split(p[2], ",") {
			switch {
			case o == "ro":
				ro = true
			case o == "shared" || o == "rshared":
				j.critical(HostFolder, s, v, "shared")
			case !slices.Contains(harmlessModes, o):
				j.unknown(s, json.RawMessage(v))
				return
			}
		}
	}
	switch {
	case path.IsAbs(p[0]):
		j.hostPath(s, v, p[0], ro)
	case volumeName.MatchString(p[0]):
		j.volume(s, p[0])
	default:
		j.unknown(s, json.RawMessage(v))
	}
}

// volume judges the use of a named volume that may exist already.
func (j *judge) volume(s, name string) {
	if j.Volume == nil {
		j.add(ForeignVolume, s, name, "not-checked")
		return
	}
	g := j.Volume(name)
	if !g.Known {
		return // it will be created, empty and ordinary
	}
	j.driver(s, name, g.Driver, g.Options)
	if g.Project != j.Project {
		j.add(ForeignVolume, s, name, g.Project)
	}
}

// driver judges where a volume really lies. The ordinary driver can be told
// to show any folder or device of the server.
func (j *judge) driver(s, name, driver string, o map[string]string) {
	if driver != "" && driver != "local" {
		j.critical(HostFolder, s, strings.TrimSpace(name+" ("+driver+")"), "volume-driver")
		return
	}
	known := o["type"] == "tmpfs" && !strings.HasPrefix(o["device"], "/")
	for k := range o {
		if k != "type" && k != "o" && k != "device" && k != "size" {
			j.unknown(s, json.RawMessage(name+": "+k))
			return
		}
	}
	switch dev := o["device"]; {
	case known, len(o) == 0:
	case o["type"] == "" && dev == "" && !strings.Contains(o["o"], "bind"):
		// limits such as size
	case path.IsAbs(dev) && (o["type"] == "none" || o["type"] == "bind" || o["type"] == "") && bindOnly(o["o"]):
		j.hostPath(s, name+" = "+dev, dev, slices.Contains(strings.Split(o["o"], ","), "ro"))
	default: // a disk, a network share or an overlay
		j.critical(HostFolder, s, strings.TrimSpace(name+" = "+dev), "volume-options")
	}
}

func bindOnly(o string) bool {
	return !slices.ContainsFunc(strings.Split(o, ","), func(x string) bool {
		return !slices.Contains([]string{"bind", "rbind", "ro", "rw", "nosuid", "nodev", "noexec", ""}, x)
	})
}

func (j *judge) volumeDriver(s, v string) { j.driver(s, "", v, nil) }

func (j *judge) volumesFrom(s, v string) {
	// The mounts of the other container come along, and nobody sees them here.
	j.critical(HostFolder, s, v, "volumes-from")
}

func (j *judge) mounts(s string, l []json.RawMessage) {
	for _, raw := range l {
		var m struct {
			Type, Source, Target string
			ReadOnly             bool
			BindOptions          *struct{ Propagation string }
			VolumeOptions        *struct {
				DriverConfig *struct {
					Name    string
					Options map[string]string
				}
			}
			ImageOptions json.RawMessage
		}
		n := len(j.out)
		j.walk(s, raw, table{
			"Type": nil, "Source": nil, "Target": nil, "ReadOnly": nil, "Consistency": nil,
			"BindOptions": func(j *judge, s string, raw json.RawMessage) {
				j.walk(s, raw, table{"Propagation": nil, "NonRecursive": nil, "CreateMountpoint": nil, "ReadOnlyNonRecursive": nil, "ReadOnlyForceRecursive": nil})
			},
			"VolumeOptions": func(j *judge, s string, raw json.RawMessage) {
				j.walk(s, raw, table{"NoCopy": nil, "Subpath": nil, "Labels": as((*judge).labels),
					"DriverConfig": func(j *judge, s string, raw json.RawMessage) { j.walk(s, raw, table{"Name": nil, "Options": nil}) }})
			},
			"TmpfsOptions": func(j *judge, s string, raw json.RawMessage) {
				j.walk(s, raw, table{"SizeBytes": nil, "Mode": nil, "Options": nil})
			},
			"ImageOptions": func(j *judge, s string, raw json.RawMessage) { j.walk(s, raw, table{"Subpath": nil}) },
		})
		if len(j.out) != n && j.out[n].Rule == Unknown {
			continue
		}
		if json.Unmarshal(raw, &m) != nil {
			j.unknown(s, raw)
			continue
		}
		switch m.Type {
		case "bind":
			if b := m.BindOptions; b != nil && !slices.Contains([]string{"", "private", "rprivate", "slave", "rslave"}, b.Propagation) {
				j.critical(HostFolder, s, m.Source, "shared")
			}
			j.hostPath(s, m.Source+":"+m.Target, m.Source, m.ReadOnly)
		case "volume":
			if m.Source != "" && !volumeName.MatchString(m.Source) {
				j.unknown(s, raw)
				continue
			}
			if v := m.VolumeOptions; v != nil && v.DriverConfig != nil {
				j.driver(s, m.Source, v.DriverConfig.Name, v.DriverConfig.Options)
			}
			if m.Source != "" {
				j.volume(s, m.Source)
			}
		case "tmpfs":
		case "image":
			j.image(m.Source)
		default: // npipe, cluster, and whatever comes
			j.unknown(s, raw)
		}
	}
}

// ---- Networks and other shared areas ---------------------------------------

// space judges a separation of the kernel: own, of the server, or of another
// container.
func (j *judge) space(r Rule, s, v string, more ...string) {
	switch ref, other := strings.CutPrefix(v, "container:"); {
	case v == "" || v == "private" || slices.Contains(more, v):
	case v == "host":
		j.critical(r, s, v, "")
	case other:
		if !j.sameProject(ref) {
			j.add(r, s, v, "other-container")
		}
	default: // for example ns:/proc/1/ns/net
		j.critical(r, s, v, "path")
	}
}

func (j *judge) sameProject(ref string) bool {
	if j.Container == nil || ref == "" || j.Project == "" {
		return false
	}
	g := j.Container(ref)
	return g.Known && g.Project == j.Project
}

func (j *judge) network(s, v string) {
	switch v {
	case "", "default", "bridge", "none", "private", "slirp4netns", "pasta":
	default:
		if v == "host" || strings.HasPrefix(v, "container:") || strings.ContainsAny(v, ":/") {
			j.space(HostNetwork, s, v)
			return
		}
		j.namedNetwork(s, v)
	}
}

func (j *judge) namedNetwork(s, v string) {
	if j.Network == nil {
		j.add(ForeignNetwork, s, v, "not-checked")
		return
	}
	switch g := j.Network(v); {
	case !g.Known:
		j.add(ForeignNetwork, s, v, "not-checked")
	case g.Driver == "host": // the same network under its long number
		j.critical(HostNetwork, s, v, "")
	case g.Driver == "null":
	case g.Driver == "bridge" && (v == "bridge" || v == "podman"): // the common network
	case g.Driver != "bridge" && g.Driver != "overlay": // macvlan, ipvlan and plug-ins
		j.add(HostNetwork, s, v, "driver")
	case g.Project != j.Project:
		j.add(ForeignNetwork, s, v, g.Project)
	}
}

func (j *judge) endpoints(s string, raw json.RawMessage) {
	l, err := object(raw)
	if err != nil {
		j.unknown(s, raw)
		return
	}
	for _, f := range l {
		j.network(s, f.key)
		j.walk(s+"."+f.key, f.raw, table{
			"IPAMConfig": nil, "Aliases": nil, "MacAddress": nil, "NetworkID": nil, "EndpointID": nil, "Gateway": nil, "IPAddress": nil, "IPPrefixLen": nil,
			"IPv6Gateway": nil, "GlobalIPv6Address": nil, "GlobalIPv6PrefixLen": nil, "DNSNames": nil, "GwPriority": nil,
			"Links": each((*judge).link),
			"DriverOpts": as(func(j *judge, s string, o map[string]string) {
				for k, v := range o {
					if k != "com.docker.network.endpoint.ifname" { // among them sysctls
						j.add(KernelSettings, s, k+"="+v, "network-option")
					}
				}
			}),
		})
	}
}

func (j *judge) link(s, v string) {
	name, _, _ := strings.Cut(v, ":")
	if !j.sameProject(strings.TrimPrefix(name, "/")) {
		j.add(ForeignNetwork, s, v, "link")
	}
}

var describers = []netip.Prefix{netip.MustParsePrefix("169.254.0.0/16"), netip.MustParsePrefix("fd00:ec2::/32"), netip.MustParsePrefix("fd20:ce::/32"), netip.MustParsePrefix("fe80::/10"), netip.MustParsePrefix("100.100.100.200/32")}

func (j *judge) extraHost(s, v string) {
	i := strings.IndexAny(v, ":=")
	if i < 0 {
		j.unknown(s, json.RawMessage(v))
		return
	}
	to := strings.Trim(v[i+1:], "[]")
	if to == "host-gateway" {
		return
	}
	a, err := netip.ParseAddr(to)
	if err != nil {
		j.unknown(s, json.RawMessage(v))
		return
	}
	if a = a.Unmap().WithZone(""); slices.ContainsFunc(describers, func(p netip.Prefix) bool { return p.Contains(a) }) {
		j.add(CloudService, s, v, "named")
	}
}

type binding struct{ HostIp, HostPort string } //nolint:revive // the engine's spelling

func (j *judge) ports(s string, m map[string][]binding) {
	for port, l := range m {
		for _, b := range l {
			value := strings.TrimPrefix(b.HostIp+":"+b.HostPort+" → "+port, ":")
			a, err := netip.ParseAddr(strings.Trim(b.HostIp, "[]"))
			switch {
			case err != nil || a.Unmap().IsUnspecified():
				j.add(OpenPort, s, value, "all")
			case !a.Unmap().IsLoopback(): // also passes by the firewall
				j.add(OpenPort, s, value, "address").Admins = Hint
			}
		}
	}
}

func (j *judge) allPorts(s string, v bool) {
	if v {
		j.add(OpenPort, s, "true", "all")
	}
}

// ---- Rights and filters ----------------------------------------------------

// The engine gives these to every container by itself.
var usualRights = []string{"AUDIT_WRITE", "CHOWN", "DAC_OVERRIDE", "FOWNER", "FSETID", "KILL", "MKNOD", "NET_BIND_SERVICE", "NET_RAW", "SETFCAP", "SETGID", "SETPCAP", "SETUID", "SYS_CHROOT"}

// These equal full rights, alone or with one more step.
var fullRights = []string{"ALL", "BPF", "DAC_READ_SEARCH", "MAC_ADMIN", "MAC_OVERRIDE", "SYS_ADMIN", "SYS_BOOT", "SYS_MODULE", "SYS_PTRACE", "SYS_RAWIO"}

var otherRights = []string{"AUDIT_CONTROL", "AUDIT_READ", "BLOCK_SUSPEND", "CHECKPOINT_RESTORE", "IPC_LOCK", "IPC_OWNER", "LEASE", "LINUX_IMMUTABLE", "NET_ADMIN", "NET_BROADCAST", "PERFMON", "SYSLOG", "SYS_NICE", "SYS_PACCT", "SYS_RESOURCE", "SYS_TIME", "SYS_TTY_CONFIG", "WAKE_ALARM"}

func (j *judge) capability(s, v string) {
	switch n := strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(v)), "CAP_"); {
	case slices.Contains(usualRights, n):
	case slices.Contains(fullRights, n):
		j.critical(KernelRights, s, n, "")
	case slices.Contains(otherRights, n):
		j.add(KernelRights, s, n, "")
	default:
		j.unknown(s, json.RawMessage(v))
	}
}

// GainOff reads "no-new-privileges" in all its spellings.
func GainOff(v string) (on, ok bool) { return gainOff(v) }

// gainOff reads "no-new-privileges" in all its spellings.
func gainOff(v string) (on, ok bool) {
	k, val, has := strings.Cut(v, "=")
	if !has {
		k, val, has = strings.Cut(v, ":")
	}
	if k != "no-new-privileges" {
		return false, false
	}
	if !has {
		return true, true
	}
	b, err := strconv.ParseBool(val)
	return err == nil && b, true
}

func (j *judge) security(s, v string) {
	if on, ok := gainOff(v); ok {
		if !on {
			j.add(GainRights, s, v, "allowed")
		}
		return
	}
	k, val, ok := strings.Cut(v, "=")
	if !ok {
		k, val, _ = strings.Cut(v, ":")
	}
	switch k {
	case "seccomp":
		if val != "" && val != "builtin" {
			if val != "unconfined" {
				val = "own profile"
			}
			j.critical(FiltersOff, s, k+"="+val, "")
		}
	case "apparmor":
		if val != "" && val != "docker-default" && !strings.HasPrefix(val, "containers-default-") {
			j.critical(FiltersOff, s, v, "")
		}
	case "label":
		if val == "disable" || strings.HasPrefix(val, "type:") || strings.HasPrefix(val, "user:") || strings.HasPrefix(val, "role:") {
			j.critical(FiltersOff, s, v, "")
		} else if !strings.HasPrefix(val, "level:") && !strings.HasPrefix(val, "filetype:") {
			j.unknown(s, json.RawMessage(v))
		}
	case "mask":
	case "systempaths", "unmask", "writable-cgroups", "proc-opts":
		if val != "false" {
			j.critical(FiltersOff, s, v, "")
		}
	default:
		j.unknown(s, json.RawMessage(v))
	}
}

var maskedPaths = []string{"/proc/acpi", "/proc/kcore", "/proc/keys", "/proc/latency_stats", "/proc/sched_debug", "/proc/scsi", "/proc/timer_list", "/sys/firmware"}
var readonlyPaths = []string{"/proc/bus", "/proc/fs", "/proc/irq", "/proc/sys", "/proc/sysrq-trigger"}

// paths wants the engine's own protection to be complete. null means that the
// engine fills it in.
func (j *judge) paths(s string, raw json.RawMessage, want []string) {
	if string(bytes.TrimSpace(raw)) == "null" {
		return
	}
	var have []string
	if json.Unmarshal(raw, &have) != nil {
		j.unknown(s, raw)
		return
	}
	for _, w := range want {
		if !slices.Contains(have, w) {
			j.critical(FiltersOff, s, w, "path-open")
			return
		}
	}
}

// Settings of the kernel that belong to the container alone.
var ownSysctls = []string{"net.core.somaxconn", "net.ipv4.ip_local_port_range", "net.ipv4.ip_local_reserved_ports", "net.ipv4.ip_unprivileged_port_start", "net.ipv4.ping_group_range",
	"net.ipv4.tcp_fin_timeout", "net.ipv4.tcp_keepalive_intvl", "net.ipv4.tcp_keepalive_probes", "net.ipv4.tcp_keepalive_time", "net.ipv4.tcp_max_syn_backlog", "net.ipv4.tcp_syncookies", "net.ipv4.tcp_tw_reuse",
	"net.ipv6.conf.all.disable_ipv6", "net.ipv6.conf.default.disable_ipv6",
	"kernel.msgmax", "kernel.msgmnb", "kernel.msgmni", "kernel.sem", "kernel.shmall", "kernel.shmmax", "kernel.shmmni"}

func (j *judge) sysctls(s string, m map[string]string) {
	for k, v := range m {
		// The engine takes net/ipv4/x as well as net.ipv4.x.
		n := strings.ReplaceAll(strings.TrimSpace(k), "/", ".")
		if slices.Contains(ownSysctls, n) {
			continue // with a shared area the finding about the area stands
		}
		f := j.add(KernelSettings, s, k+"="+v, "")
		f.Critical = !strings.HasPrefix(n, "net.") || strings.Contains(n, "..")
	}
}

func (j *judge) realtime(s string, v int64) {
	if v != 0 {
		j.add(KernelSettings, s, strconv.FormatInt(v, 10), "realtime")
	}
}

func (j *judge) oomScore(s string, v int64) {
	if v < 0 {
		j.add(KernelSettings, s, strconv.FormatInt(v, 10), "never-ended")
	}
}

func (j *judge) neverEnded(s string, v *bool) {
	if v != nil && *v {
		j.add(KernelSettings, s, "true", "never-ended")
	}
}

func (j *judge) cgroupParent(s, v string) {
	if v == "" || j.Podman && v == "machine.slice" {
		return
	}
	j.add(HostAreas, s, v, "cgroup-parent")
}

// ---- Devices ---------------------------------------------------------------

var emptyDevices = []string{"/dev/null", "/dev/zero", "/dev/full", "/dev/random", "/dev/urandom"}

type device struct{ PathOnHost, PathInContainer, CgroupPermissions string }

func (j *judge) devices(s string, l []device) {
	for _, d := range l {
		p := d.PathOnHost
		if path.IsAbs(p) {
			p = path.Clean(p)
			if j.Resolve != nil {
				if r, err := j.Resolve(p); err == nil {
					p = path.Clean(r)
				}
			}
		}
		switch {
		case slices.Contains(emptyDevices, p):
		case graphics(p):
			j.add(Devices, s, d.PathOnHost, "graphics")
		case strings.HasPrefix(p, "/dev/tty") || strings.HasPrefix(p, "/dev/snd") || strings.HasPrefix(p, "/dev/video") || p == "/dev/fuse" || p == "/dev/net/tun":
			j.add(Devices, s, d.PathOnHost, "")
		default: // disks, memory, whole folders, and everything that is not known
			j.critical(Devices, s, d.PathOnHost, "")
		}
	}
}

func graphics(p string) bool {
	return within(p, "/dev/dri") || p == "/dev/kfd" || strings.HasPrefix(p, "/dev/nvidia") || strings.HasPrefix(p, "nvidia.com/gpu=") || strings.HasPrefix(p, "amd.com/gpu=")
}

func (j *judge) deviceRule(s, v string) {
	f := strings.Fields(v)
	if len(f) == 3 && f[0] == "c" && !strings.HasPrefix(f[1], "*") && !strings.HasPrefix(f[1], "1:") {
		j.add(Devices, s, v, "rule")
		return
	}
	j.critical(Devices, s, v, "rule")
}

func (j *judge) deviceRequests(s string, l []json.RawMessage) {
	for _, raw := range l {
		var r struct {
			Driver       string
			Capabilities [][]string
		}
		n := len(j.out)
		j.walk(s, raw, table{"Driver": nil, "Count": nil, "DeviceIDs": nil, "Capabilities": nil, "Options": as(func(j *judge, s string, o map[string]string) {
			if len(o) > 0 {
				j.unknown(s, raw)
			}
		})})
		if len(j.out) != n {
			continue
		}
		if json.Unmarshal(raw, &r) != nil {
			j.unknown(s, raw)
			continue
		}
		gpu := r.Driver == "" || r.Driver == "nvidia" || r.Driver == "amd"
		for _, c := range r.Capabilities {
			gpu = gpu && slices.Contains(c, "gpu")
		}
		if gpu && len(r.Capabilities) > 0 {
			j.add(Devices, s, "gpu", "graphics")
		} else {
			j.critical(Devices, s, string(raw), "")
		}
	}
}

// ---- The rest --------------------------------------------------------------

func (j *judge) user(v string) {
	if v == "" {
		v = j.ImageUser
	}
	name, _, _ := strings.Cut(v, ":")
	n, err := strconv.Atoi(name)
	if name == "" || name == "root" || err == nil && n == 0 {
		j.add(RootInside, "User", v, "")
	}
}

func (j *judge) group(s, v string) {
	if n, err := strconv.Atoi(v); err != nil || n < 1000 {
		j.add(RootInside, s, v, "group")
	}
}

func (j *judge) restart(s string, raw json.RawMessage) {
	n := len(j.out)
	j.walk(s, raw, table{"Name": nil, "MaximumRetryCount": nil})
	var p struct {
		Name              string
		MaximumRetryCount int
	}
	if len(j.out) != n {
		return
	}
	if json.Unmarshal(raw, &p) != nil {
		j.unknown(s, raw)
		return
	}
	switch p.Name {
	case "", "no":
	case "on-failure":
		if p.MaximumRetryCount <= 0 {
			j.add(RestartForever, s, p.Name, "")
		}
	case "always", "unless-stopped":
		j.add(RestartForever, s, p.Name, "")
	default:
		j.unknown(s, raw)
	}
}

func (j *judge) runtime(s, v string) {
	switch v {
	case "", "runc", "crun", "io.containerd.runc.v2":
	case "nvidia":
		j.add(Devices, s, v, "graphics")
	default:
		j.unknown(s, json.RawMessage(v))
	}
}

func (j *judge) isolation(s, v string) {
	if v != "" && v != "default" {
		j.unknown(s, json.RawMessage(v))
	}
}

func (j *judge) storage(s string, m map[string]string) {
	for k, v := range m {
		if k != "size" {
			j.unknown(s, json.RawMessage(k+"="+v))
		}
	}
}

var logOptions = []string{"max-size", "max-file", "compress", "labels", "labels-regex", "env", "env-regex", "tag", "mode", "max-buffer-size", "path"}

// logging: the engine itself, with full rights, opens what these options name
// (addresses, certificates, sockets).
func (j *judge) logging(s string, l struct {
	Type   string
	Config map[string]string
}) {
	if !slices.Contains([]string{"", "json-file", "local", "none", "journald", "k8s-file"}, l.Type) {
		j.add(HostAreas, s, l.Type, "log-target")
		return
	}
	for k, v := range l.Config {
		if !slices.Contains(logOptions, k) || k == "path" && !(j.Existing && j.Podman) {
			j.unknown(s, json.RawMessage(k+"="+v))
		}
	}
}

func (j *judge) annotations(s string, m map[string]string) {
	for k, v := range m {
		if j.Existing && j.Podman && (strings.HasPrefix(k, "io.podman.annotations.") || strings.HasPrefix(k, "org.opencontainers.image.") || k == "io.container.manager") {
			continue // Podman notes there what it was asked for
		}
		j.unknown(s, json.RawMessage(k+"="+v))
	}
}

// Marks that decide to which project something belongs.
var marks = []string{"com.docker.compose.project", "org.nova.project"}

func (j *judge) labels(s string, m map[string]string) {
	if j.Existing {
		return // the project was read from here
	}
	for _, k := range marks {
		if k == marks[1] && j.Owner != "" && m[k] == j.Owner {
			continue
		}
		if v := m[k]; v != "" && v != j.Project && (j.Same == nil || j.Same(v) != j.Project) {
			j.add(ForeignNetwork, s, k+"="+v, "project-mark")
		}
	}
}

var digest = regexp.MustCompile(`@sha256:[0-9a-f]{64}$`)

// ImageName writes the name of an image in full: registry, path.
func ImageName(v string) (registry, name string) {
	v, _, _ = strings.Cut(v, "@")
	first, rest, more := strings.Cut(v, "/")
	if !more || !strings.ContainsAny(first, ".:") && first != "localhost" {
		first, rest = "docker.io", v
		if !strings.Contains(v, "/") {
			rest = "library/" + v
		}
	}
	if i := strings.LastIndex(rest, ":"); i > strings.LastIndex(rest, "/") {
		rest = rest[:i]
	}
	if first = strings.ToLower(first); first == "index.docker.io" || first == "registry-1.docker.io" {
		first = "docker.io"
	}
	return first, rest
}

func (j *judge) image(v string) {
	id := regexp.MustCompile(`^(sha256:)?[0-9a-f]{64}$`).MatchString(v)
	if l := j.Policy.Registries; len(l) > 0 && !(j.Own && id) {
		reg, name := ImageName(v)
		if id || !slices.ContainsFunc(l, func(e string) bool { return within(reg+"/"+name, strings.TrimSuffix(e, "/")) }) {
			j.add(Origin, "Image", v, "")
		}
	}
	if !id && !digest.MatchString(v) {
		f := j.add(NoFingerprint, "Image", v, "")
		if j.Production && j.Policy.Fixed {
			f.Others = Refused
		}
	}
}
