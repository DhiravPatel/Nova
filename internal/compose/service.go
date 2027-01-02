package compose

import (
	"fmt"
	"math"
	"net/netip"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const other = "Another setting of the same kind may help."

var topFields = fields{"version": "", "name": "", "services": "", "networks": "", "volumes": "", "secrets": "", "configs": "",
	"include": "Choose the other files as well, they are joined.", "models": other}

var serviceFields = fields{
	"image": "", "build": "", "pull_policy": "", "platform": "", "container_name": "", "command": "", "entrypoint": "", "environment": "", "env_file": "", "labels": "",
	"ports": "", "expose": "", "volumes": "", "networks": "", "network_mode": "", "depends_on": "", "healthcheck": "", "restart": "", "secrets": "", "configs": "", "profiles": "",
	"user": "", "working_dir": "", "hostname": "", "domainname": "", "read_only": "", "init": "", "tty": "", "stdin_open": "", "stop_signal": "", "stop_grace_period": "",
	"extra_hosts": "", "dns": "", "dns_search": "", "dns_opt": "", "logging": "", "sysctls": "", "ulimits": "", "group_add": "", "tmpfs": "",
	"mem_limit": "", "mem_reservation": "", "memswap_limit": "", "shm_size": "", "cpus": "", "cpu_shares": "", "cpuset": "", "pids_limit": "", "oom_score_adj": "", "gpus": "", "deploy": "", "scale": "",
	"privileged": "", "cap_add": "", "cap_drop": "", "security_opt": "", "devices": "", "pid": "", "ipc": "", "uts": "", "userns_mode": "", "cgroup_parent": "", "runtime": "",
	"attach": "ignored", "develop": "ignored",
	"extends": "Write the settings here, or use an anchor.", "label_file": "Write the labels here.", "links": "Services of a network find each other by name.", "external_links": "Put both into one network.",
	"volumes_from": "Name the volumes in both services.", "annotations": other, "blkio_config": other, "cgroup": other, "cpu_count": other, "cpu_percent": other, "cpu_period": "Use cpus.", "cpu_quota": "Use cpus.",
	"cpu_rt_period": other, "cpu_rt_runtime": other, "credential_spec": other, "device_cgroup_rules": other, "isolation": other, "mac_address": other, "mem_swappiness": other, "models": other, "oom_kill_disable": other,
	"post_start": other, "pre_stop": other, "provider": other, "storage_opt": other, "use_api_socket": "Nothing but NOVA gets access to the engine.", "volume_driver": "Name the driver at the volume.",
}

// Foreign labels decide what NOVA believes about a container.
var ownLabels = []string{"com.docker.compose.", "app.nova.", "org.nova."}

func (r *reader) labels(n *node) map[string]string {
	l, _ := r.pairsOf(n, "labels")
	for k := range l {
		if k == "" || slices.ContainsFunc(ownLabels, func(p string) bool { return strings.HasPrefix(k, p) }) {
			r.word(n, "label", k, `The label "`+clip(k)+`" is set by NOVA itself.`, "Remove it.")
		}
	}
	return l
}

func ptr[T any](v T) *T { return &v }

func (r *reader) oneService(k key) Service {
	n, s := k.val, Service{Name: k.name}
	set := func(to *string) func(*node) { return func(n *node) { *to = r.text(n) } }
	list := func(to *[]string) func(*node) { return func(n *node) { *to = r.texts(n) } }
	flag := func(to *bool) func(*node) { return func(n *node) { *to = r.yes(n) } }
	size := func(to *int64) func(*node) { return func(n *node) { *to = r.size(n) } }
	r.fields(n, "", serviceFields, map[string]func(*node){
		"image": set(&s.Image), "platform": set(&s.Platform), "user": set(&s.User), "working_dir": set(&s.WorkingDir), "hostname": set(&s.Hostname), "domainname": set(&s.Domainname),
		"stop_signal": set(&s.StopSignal), "cpuset": set(&s.CPUSet), "pid": set(&s.PidMode), "ipc": set(&s.IpcMode), "uts": set(&s.UTSMode), "userns_mode": set(&s.UsernsMode), "cgroup_parent": set(&s.Cgroup), "runtime": set(&s.Runtime),
		"dns": list(&s.DNS), "dns_search": list(&s.DNSSearch), "dns_opt": list(&s.DNSOptions), "group_add": list(&s.Groups), "cap_add": list(&s.CapAdd), "cap_drop": list(&s.CapDrop), "security_opt": list(&s.Security),
		"read_only": flag(&s.ReadOnly), "tty": flag(&s.TTY), "stdin_open": flag(&s.Stdin), "privileged": flag(&s.Privileged),
		"mem_limit": size(&s.Memory), "mem_reservation": size(&s.MemoryLeast), "memswap_limit": size(&s.MemorySwap), "shm_size": size(&s.ShmSize),
		"command":    func(n *node) { s.Command = r.words(n) },
		"entrypoint": func(n *node) { s.Entrypoint = r.words(n) },
		"container_name": func(n *node) {
			if s.Container = r.text(n); !thingRule.MatchString(s.Container) || strings.HasPrefix(strings.ToLower(s.Container), "nova-") {
				r.at(n, "name", "This cannot be the name of a container.", "Use letters, digits, dots, dashes and underscores. Names that begin with nova- belong to NOVA.")
			}
		},
		"pull_policy": func(n *node) {
			switch v := r.text(n); v {
			case "always", "never", "missing":
				s.Pull = v
			case "if_not_present", "build":
			default:
				r.at(n, "value", "Choose always, missing or never.", "")
			}
		},
		"init":              func(n *node) { s.Init = ptr(r.yes(n)) },
		"stop_grace_period": func(n *node) { s.StopSec = ptr(int(math.Ceil(r.span(n).Seconds()))) },
		"cpus":              func(n *node) { s.CPUs = r.fraction(n) },
		"cpu_shares":        func(n *node) { s.CPUShares = r.number(n, 2, 262144) },
		"pids_limit":        func(n *node) { s.Pids = r.number(n, -1, 1<<22) },
		"oom_score_adj":     func(n *node) { s.OOMScore = int(r.number(n, -1000, 1000)) },
		"scale":             r.once,
		"sysctls":           func(n *node) { s.Sysctls, _ = r.pairsOf(n, "sysctls") },
		"labels":            func(n *node) { s.Labels = r.labels(n) },
		"extra_hosts": func(n *node) {
			m, _ := r.pairsOf(n, "extra_hosts")
			for _, h := range keysOf(m) {
				if _, err := netip.ParseAddr(strings.Trim(m[h], "[]")); h == "" || err != nil && m[h] != "host-gateway" {
					r.word(n, "host", h, "Write a name and an address, such as db:10.0.0.5.", "")
				}
				s.ExtraHosts = append(s.ExtraHosts, h+":"+strings.Trim(m[h], "[]"))
			}
		},
		"restart": func(n *node) { s.Restart, s.Retries = r.restart(n, r.text(n)) },
		"expose": func(n *node) {
			for _, p := range r.texts(n) {
				if x, err := inside(p); err == "" {
					s.Expose = append(s.Expose, x...)
				} else {
					r.at(n, "port", err, "")
				}
			}
		},
		"ports":       func(n *node) { s.Ports = r.ports(n) },
		"build":       func(n *node) { s.Build = r.build(n) },
		"depends_on":  func(n *node) { s.Needs = r.needs(n) },
		"healthcheck": func(n *node) { s.Health = r.health(n) },
		"networks":    func(n *node) { s.Networks = r.attach(n) },
		"network_mode": func(n *node) {
			if s.NetworkMode = r.text(n); n.get("networks") != nil {
				r.at(n, "value", "Use either networks or network_mode.", "")
			}
		},
		"volumes": func(n *node) { s.Mounts = append(s.Mounts, r.mounts(n)...) },
		"tmpfs": func(n *node) {
			for _, t := range r.texts(n) {
				target, _, _ := strings.Cut(t, ":")
				if !path.IsAbs(target) {
					r.at(n, "path", "A place inside of a container begins with a slash.", "")
				}
				s.Mounts = append(s.Mounts, Mount{Kind: Tmpfs, Target: path.Clean(target)})
			}
		},
		"devices": func(n *node) { s.Devices = r.devices(n) },
		"gpus": func(n *node) {
			if s.GPUs = ptr(-1); n.kind != 's' || r.text(n) != "all" {
				if n.kind == 's' {
					s.GPUs = ptr(int(r.number(n, 1, 64)))
				} else {
					r.at(n, "value", "Write all, or how many graphics processors.", "")
				}
			}
		},
		"ulimits": func(n *node) { s.Ulimits = r.ulimits(n) },
		"logging": func(n *node) {
			s.Logging = &Logging{}
			r.fields(n, "logging", fields{"driver": "", "options": ""}, map[string]func(*node){"driver": set(&s.Logging.Driver), "options": func(n *node) { s.Logging.Options, _ = r.pairsOf(n, "options") }})
		},
		"deploy": func(n *node) { r.deploy(n, &s) },
	})
	s.Env, s.Hidden = r.environment(n)
	r.given(n.get("secrets"), r.secrets, true, &s)
	r.given(n.get("configs"), r.configs, false, &s)
	at := &node{file: n.file, line: k.line, col: k.col}
	if s.Image == "" && s.Build == nil {
		r.word(at, "image", k.name, `The service "`+k.name+`" has neither an image nor something to build.`, "Add image: or build:.")
	}
	if s.NetworkMode != "" && len(s.Networks) > 0 {
		r.at(n.get("network_mode"), "value", "Use either networks or network_mode.", "Remove one of them.")
	}
	if s.NetworkMode == "" && len(s.Networks) == 0 {
		s.Networks = []Attach{{Network: "default"}}
	}
	for _, c := range []string{"command", "entrypoint", "labels", "user"} { // everybody who sees the container reads these
		if anySecret(n.get(c)) {
			r.hint(n.get(c), "secret-open", c, `A secret stands in "`+c+`", where everybody who may look at the container can read it.`, "Hand it over under environment or secrets.")
		}
	}
	return s
}

func anySecret(n *node) bool {
	return n != nil && (n.secret || slices.ContainsFunc(n.list, anySecret) || slices.ContainsFunc(n.keys, func(k key) bool { return anySecret(k.val) }))
}

func keysOf[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func (r *reader) once(n *node) {
	if r.number(n, 0, 1000) != 1 {
		r.at(n, "unsupported", "NOVA runs each service once.", "Write a second service if you need two.")
	}
}

func (r *reader) restart(n *node, v string) (string, int) {
	name, count, _ := strings.Cut(v, ":")
	switch name {
	case "no", "false", "":
		return "no", 0
	case "always", "unless-stopped":
		if count == "" {
			return name, 0
		}
	case "on-failure":
		c, err := strconv.Atoi(count)
		if count == "" || err == nil && c >= 0 && c <= 1000 {
			return name, c
		}
	}
	r.at(n, "value", "Choose no, always, unless-stopped or on-failure.", "")
	return "", 0
}

func (r *reader) deploy(n *node, s *Service) {
	limits := fields{"cpus": "", "memory": "", "pids": "", "devices": ""}
	r.fields(n, "deploy", fields{"resources": "", "replicas": "", "restart_policy": "", "labels": "ignored", "mode": "ignored", "placement": "ignored", "update_config": "ignored", "rollback_config": "ignored", "endpoint_mode": "ignored"}, map[string]func(*node){
		"replicas": r.once,
		"restart_policy": func(n *node) {
			r.fields(n, "restart_policy", fields{"condition": "", "max_attempts": "", "delay": "ignored", "window": "ignored"}, map[string]func(*node){
				"condition": func(c *node) {
					if s.Restart != "" {
						return
					}
					v := map[string]string{"none": "no", "on-failure": "on-failure", "any": "always"}[r.text(c)]
					if v == "" {
						r.at(c, "value", "Choose none, on-failure or any.", "")
					}
					if s.Restart = v; v == "on-failure" && !n.get("max_attempts").none() {
						s.Retries = int(r.number(n.get("max_attempts"), 0, 1000))
					}
				},
			})
		},
		"resources": func(n *node) {
			r.fields(n, "resources", fields{"limits": "", "reservations": ""}, map[string]func(*node){
				"limits": func(n *node) {
					r.fields(n, "limits", limits, map[string]func(*node){
						"cpus": func(n *node) { s.CPUs = r.fraction(n) }, "memory": func(n *node) { s.Memory = r.size(n) }, "pids": func(n *node) { s.Pids = r.number(n, 1, 1<<22) }})
				},
				"reservations": func(n *node) {
					r.fields(n, "reservations", limits, map[string]func(*node){
						"memory": func(n *node) { s.MemoryLeast = r.size(n) },
						"devices": func(n *node) {
							for _, d := range n.list {
								caps := r.texts(d.get("capabilities"))
								if !slices.Contains(caps, "gpu") {
									r.at(d, "value", "Only graphics processors can be reserved here.", "")
									continue
								}
								if s.GPUs = ptr(-1); !d.get("count").none() && r.text(d.get("count")) != "all" {
									s.GPUs = ptr(int(r.number(d.get("count"), 1, 64)))
								}
							}
						}})
				}})
		}})
}

func (r *reader) environment(n *node) (env map[string]string, hidden []string) {
	env = map[string]string{}
	take := func(name, v string, secret bool) {
		if env[name] = v; secret && !slices.Contains(hidden, name) {
			hidden = append(hidden, name)
		} else if !secret {
			hidden = slices.DeleteFunc(hidden, func(x string) bool { return x == name })
		}
	}
	files := n.get("env_file")
	if files != nil {
		l := files.list
		if files.kind != 'l' {
			l = []*node{files}
		}
		for _, f := range l {
			p, optional := "", false
			if f.kind == 'm' {
				r.fields(f, "env_file", fields{"path": "", "required": "", "format": "ignored"}, map[string]func(*node){"path": func(n *node) { p = r.text(n) }, "required": func(n *node) { optional = !r.yes(n) }})
			} else {
				p = r.text(f)
			}
			if p == "" {
				continue
			}
			text, _ := r.beside(f, p, optional, true)
			for _, v := range EnvFile(text) {
				if !envRule.MatchString(v[0]) {
					r.word(f, "env", v[0], `"`+clip(p)+`" has a line that is no variable.`, "Write NAME=value on each line.")
					continue
				}
				// A file of this kind is where people keep passwords.
				take(v[0], v[1], v[1] != "")
			}
		}
	}
	e := n.get("environment")
	m, secret := r.pairsOf(e, "environment")
	for _, k := range keysOf(m) {
		if !envRule.MatchString(k) {
			r.word(e, "env", k, `"`+clip(k)+`" cannot be the name of a variable.`, "")
			continue
		}
		take(k, m[k], slices.Contains(secret, k))
	}
	slices.Sort(hidden)
	return env, hidden
}

// EnvFile reads NAME=value lines.
func EnvFile(text string) (out [][2]string) {
	for l := range strings.Lines(text) {
		l = strings.TrimSpace(l)
		if l == "" || l[0] == '#' {
			continue
		}
		name, v, _ := strings.Cut(strings.TrimPrefix(l, "export "), "=")
		v = strings.TrimSpace(v)
		if len(v) > 1 && (v[0] == '"' || v[0] == '\'') && strings.LastIndexByte(v, v[0]) > 0 {
			q := v[0]
			if v = v[1:strings.LastIndexByte(v, q)]; q == '"' {
				v = strings.NewReplacer(`\n`, "\n", `\"`, `"`, `\\`, `\`).Replace(v)
			}
		} else if i := strings.Index(v, " #"); i >= 0 {
			v = strings.TrimSpace(v[:i])
		}
		out = append(out, [2]string{strings.TrimSpace(name), v})
	}
	return out
}

// given reads the secrets or configs of a service.
func (r *reader) given(n *node, all map[string]*node, secret bool, s *Service) {
	if n.none() {
		return
	}
	if n.kind != 'l' {
		r.at(n, "form", "A list is expected here.", "")
		return
	}
	kind := "config"
	if secret {
		kind = "secret"
	}
	for _, x := range n.list {
		name, g := "", Given{Mode: 0o444, Secret: secret}
		if x.kind == 's' {
			name = r.text(x)
		} else {
			r.fields(x, kind, fields{"source": "", "target": "", "uid": "", "gid": "", "mode": ""}, map[string]func(*node){
				"source": func(n *node) { name = r.text(n) }, "target": func(n *node) { g.Path = r.text(n) },
				"uid": func(n *node) { g.UID = int(r.number(n, 0, 1<<31)) }, "gid": func(n *node) { g.GID = int(r.number(n, 0, 1<<31)) },
				"mode": func(n *node) { g.Mode = int(r.number(n, 0, 0o777)) }})
		}
		def, ok := all[name]
		if !ok {
			r.word(x, "missing", name, `There is no `+kind+` "`+clip(name)+`" in the file.`, "Describe it at the end of the file.")
			continue
		}
		switch {
		case g.Path == "" && secret:
			g.Path = "/run/secrets/" + name
		case g.Path == "":
			g.Path = "/" + name
		case !path.IsAbs(g.Path) && secret:
			g.Path = "/run/secrets/" + g.Path
		case !path.IsAbs(g.Path):
			r.at(x, "path", "A place inside of a container begins with a slash.", "")
			continue
		}
		g.Path = path.Clean(g.Path)
		r.fields(def, kind, fields{"file": "", "environment": "", "content": "", "name": "ignored", "external": "Keep the value in Secrets, and name it with environment:.", "labels": "ignored", "driver": other, "driver_opts": other, "template_driver": other}, map[string]func(*node){
			"file": func(n *node) { g.Content, _ = r.beside(n, r.text(n), false, secret) },
			"environment": func(n *node) {
				v, _, _ := r.value(n, r.text(n), "", "")
				g.Content, g.Secret = v, secret || r.in.Secrets[r.text(n)]
			},
			"content": func(n *node) { g.Content, g.Secret = r.text(n), secret || n.secret },
		})
		s.Files = append(s.Files, g)
	}
}

var urlContext = regexp.MustCompile(`^(?:[a-z]+://|git@|github\.com/)`)

func (r *reader) build(n *node) *Build {
	b := &Build{Context: ".", File: "Dockerfile"}
	at := n
	if n.kind == 's' {
		b.Context = r.text(n)
	} else {
		r.fields(n, "build", fields{"context": "", "dockerfile": "", "target": "", "args": "", "labels": "ignored", "cache_from": "ignored", "cache_to": "ignored", "pull": "ignored", "no_cache": "ignored", "tags": "ignored", "shm_size": "ignored",
			"dockerfile_inline": "Keep the build file in the project.", "secrets": "Build the image on the page of images, where secrets are handed over safely.", "ssh": other, "additional_contexts": other, "network": other, "extra_hosts": other, "platforms": other, "privileged": "A build never gets rights over the server.", "isolation": other, "ulimits": other, "entitlements": "A build never gets rights over the server.", "provenance": "ignored", "sbom": "ignored"}, map[string]func(*node){
			"context": func(n *node) { b.Context, at = r.text(n), n }, "dockerfile": func(n *node) { b.File = r.text(n) }, "target": func(n *node) { b.Target = r.text(n) },
			"args": func(n *node) {
				var secret []string
				if b.Args, secret = r.pairsOf(n, "args"); len(secret) > 0 {
					r.word(n, "build-secret", secret[0], `The secret "`+secret[0]+`" would stay in the image for ever.`, "Hand it to the running service instead.")
				}
			}})
	}
	if urlContext.MatchString(b.Context) {
		r.at(at, "unsupported", "NOVA builds only from the folder of the project.", "Fetch the repository into the project.")
		return b
	}
	b.Context, _ = r.below(at, b.Context)
	if b.File = path.Clean(b.File); path.IsAbs(b.File) || b.File == ".." || strings.HasPrefix(b.File, "../") {
		r.at(at, "outside", "The build file has to lie below the folder that is built.", "")
	}
	return b
}

func (r *reader) needs(n *node) (out []Need) {
	if n.kind == 'l' {
		for _, x := range r.texts(n) {
			out = append(out, Need{Service: x, When: Started})
		}
		return out
	}
	if r.named(n) == nil {
		return nil
	}
	for _, k := range n.keys {
		d := Need{Service: k.name, When: Started}
		r.fields(k.val, "depends_on", fields{"condition": "", "required": "", "restart": "ignored"}, map[string]func(*node){
			"required": func(n *node) { d.Optional = !r.yes(n) },
			"condition": func(n *node) {
				switch v := r.text(n); v {
				case "service_started":
				case "service_healthy":
					d.When = Healthy
				case "service_completed_successfully":
					d.When = Completed
				default:
					r.at(n, "value", "Choose service_started, service_healthy or service_completed_successfully.", "")
				}
			}})
		out = append(out, d)
	}
	return out
}

func (r *reader) health(n *node) *Health {
	h := &Health{}
	ms := func(to *int64) func(*node) { return func(n *node) { *to = r.span(n).Milliseconds() } }
	r.fields(n, "healthcheck", fields{"test": "", "interval": "", "timeout": "", "retries": "", "start_period": "", "start_interval": "", "disable": ""}, map[string]func(*node){
		"interval": ms(&h.IntervalMs), "timeout": ms(&h.TimeoutMs), "start_period": ms(&h.PeriodMs), "start_interval": ms(&h.FirstMs),
		"retries": func(n *node) { h.Retries = int(r.number(n, 0, 1000)) },
		"disable": func(n *node) { h.Off = r.yes(n) },
		"test": func(n *node) {
			if n.kind == 's' {
				h.Test = []string{"CMD-SHELL", r.text(n)}
				return
			}
			h.Test = r.texts(n)
			switch {
			case len(h.Test) == 1 && h.Test[0] == "NONE":
				h.Off = true
			case len(h.Test) < 2 || h.Test[0] != "CMD" && h.Test[0] != "CMD-SHELL":
				r.at(n, "value", "A check begins with CMD or CMD-SHELL, and then the command follows.", "")
			}
		}})
	if h.Off {
		return &Health{Off: true}
	}
	return h
}

func (r *reader) attach(n *node) (out []Attach) {
	if n.kind == 'l' {
		for _, x := range r.texts(n) {
			out = append(out, Attach{Network: x})
		}
		return out
	}
	if r.named(n) == nil {
		return nil
	}
	for _, k := range n.keys {
		a := Attach{Network: k.name}
		addr := func(to *string, six bool) func(*node) {
			return func(n *node) {
				if x, err := netip.ParseAddr(r.text(n)); err != nil || x.Is6() != six {
					r.at(n, "address", "This is not an address.", "")
				} else {
					*to = x.String()
				}
			}
		}
		r.fields(k.val, "networks", fields{"aliases": "", "ipv4_address": "", "ipv6_address": "", "priority": "ignored", "gw_priority": "ignored", "link_local_ips": other, "driver_opts": other, "mac_address": other, "interface_name": other}, map[string]func(*node){
			"aliases": func(n *node) { a.Aliases = r.texts(n) }, "ipv4_address": addr(&a.IPv4, false), "ipv6_address": addr(&a.IPv6, true)})
		out = append(out, a)
	}
	return out
}

func (r *reader) devices(n *node) (out []Device) {
	for _, x := range n.list {
		if x.kind != 's' {
			r.at(x, "form", "Write a device such as /dev/ttyUSB0.", "")
			continue
		}
		p := strings.Split(r.text(x), ":")
		d := Device{Host: p[0], Inside: p[0], Rights: "rwm"}
		if len(p) > 1 {
			d.Inside = p[1]
		}
		if len(p) > 2 {
			d.Rights = p[2]
		}
		if len(p) > 3 || !path.IsAbs(d.Host) || !path.IsAbs(d.Inside) || strings.Trim(d.Rights, "rwm") != "" {
			r.at(x, "form", "Write a device such as /dev/ttyUSB0.", "")
			continue
		}
		out = append(out, d)
	}
	return out
}

func (r *reader) ulimits(n *node) (out []Ulimit) {
	if r.named(n) == nil {
		return nil
	}
	for _, k := range n.keys {
		u := Ulimit{Name: k.name}
		if k.val.kind == 's' {
			u.Soft = r.number(k.val, -1, math.MaxInt64)
			u.Hard = u.Soft
		} else {
			r.fields(k.val, "ulimits", fields{"soft": "", "hard": ""}, map[string]func(*node){"soft": func(n *node) { u.Soft = r.number(n, -1, math.MaxInt64) }, "hard": func(n *node) { u.Hard = r.number(n, -1, math.MaxInt64) }})
		}
		out = append(out, u)
	}
	return out
}

// ---- Ports and mounts --------------------------------------------------------------

func portRange(s string) (from, to int, ok bool) {
	a, b, more := strings.Cut(s, "-")
	from, err := strconv.Atoi(a)
	if to = from; more && err == nil {
		to, err = strconv.Atoi(b)
	}
	return from, to, err == nil && from > 0 && to <= 65535 && from <= to && to-from < 200
}

func protocol(s string) (rest, proto string, ok bool) {
	rest, proto, has := strings.Cut(s, "/")
	if !has {
		proto = "tcp"
	}
	proto = strings.ToLower(proto)
	return rest, proto, proto == "tcp" || proto == "udp" || proto == "sctp"
}

const portForm = "Write a port such as 8080:80."

func inside(s string) ([]string, string) {
	rest, proto, ok := protocol(s)
	a, b, fine := portRange(rest)
	if !ok || !fine {
		return nil, portForm
	}
	out := []string{}
	for ; a <= b; a++ {
		out = append(out, fmt.Sprintf("%d/%s", a, proto))
	}
	return out, ""
}

func (r *reader) ports(n *node) (out []Port) {
	if n.kind != 'l' {
		r.at(n, "form", "A list of ports is expected here.", portForm)
		return nil
	}
	for _, x := range n.list {
		address, outside, in, proto := "", "", "", "tcp"
		if x.kind == 'm' {
			r.fields(x, "ports", fields{"target": "", "published": "", "protocol": "", "host_ip": "", "mode": "ignored", "name": "ignored", "app_protocol": "ignored"}, map[string]func(*node){
				"target": func(n *node) { in = r.text(n) }, "published": func(n *node) { outside = r.text(n) }, "protocol": func(n *node) { proto = r.text(n) }, "host_ip": func(n *node) { address = r.text(n) }})
			in += "/" + proto
		} else {
			s := r.text(x)
			i := strings.LastIndexByte(s, ':')
			if in = s[i+1:]; i >= 0 {
				if outside = s[:i]; strings.Contains(outside, ":") || strings.Contains(outside, ".") {
					if j := strings.LastIndexByte(outside, ':'); j >= 0 {
						address, outside = outside[:j], outside[j+1:]
					} else {
						address, outside = outside, ""
					}
				}
			}
		}
		rest, proto, ok := protocol(in)
		a, b, fine := portRange(rest)
		c, d := 0, 0
		if outside != "" {
			var good bool
			c, d, good = portRange(outside)
			fine = fine && good && (d-c == b-a)
		}
		if address = strings.Trim(address, "[]"); address != "" {
			ip, err := netip.ParseAddr(address)
			if fine = fine && err == nil; err == nil {
				address = ip.String()
			}
		} else if r.in.Private {
			address = "127.0.0.1"
		}
		if !ok || !fine {
			r.word(x, "port", clip(x.text), "This is not a port.", portForm+" Put it between quotation marks.")
			continue
		}
		for i := 0; i <= b-a; i++ {
			p := Port{Address: address, Inside: a + i, Protocol: proto}
			if c > 0 {
				p.Port = strconv.Itoa(c + i)
			}
			out = append(out, p)
		}
	}
	return out
}

func (r *reader) mounts(n *node) (out []Mount) {
	if n.kind != 'l' {
		r.at(n, "form", "A list of volumes is expected here.", "")
		return nil
	}
	const form = "Write a volume such as data:/var/lib/data."
	for _, x := range n.list {
		m := Mount{Kind: Named}
		if x.kind == 'm' {
			m.Kind = ""
			r.fields(x, "volumes", fields{"type": "", "source": "", "target": "", "read_only": "", "bind": "", "volume": "", "tmpfs": "", "consistency": "ignored", "image": other, "x": other}, map[string]func(*node){
				"type": func(n *node) { m.Kind = r.text(n) }, "source": func(n *node) { m.Source = r.text(n) }, "target": func(n *node) { m.Target = r.text(n) }, "read_only": func(n *node) { m.ReadOnly = r.yes(n) },
				"bind": func(n *node) {
					r.fields(n, "bind", fields{"propagation": "", "create_host_path": "ignored", "selinux": "ignored", "recursive": other}, map[string]func(*node){"propagation": func(n *node) { m.Propagation = r.text(n) }})
				},
				"volume": func(n *node) {
					r.fields(n, "volume", fields{"nocopy": "", "subpath": other}, map[string]func(*node){"nocopy": func(n *node) { m.NoCopy = r.yes(n) }})
				},
				"tmpfs": func(n *node) {
					r.fields(n, "tmpfs", fields{"size": "", "mode": ""}, map[string]func(*node){"size": func(n *node) { m.Size = r.size(n) }, "mode": func(n *node) { m.Mode = int(r.number(n, 0, 0o1777)) }})
				}})
			if !slices.Contains([]string{Bind, Named, Tmpfs}, m.Kind) {
				r.at(x, "value", "Choose the type volume, bind or tmpfs.", "")
				continue
			}
		} else {
			p := strings.Split(r.text(x), ":")
			switch len(p) {
			case 1:
				m.Target = p[0]
			case 2, 3:
				m.Source, m.Target = p[0], p[1]
			}
			bad := len(p) > 3
			if len(p) == 3 {
				for _, o := range strings.Split(p[2], ",") {
					switch o {
					case "ro":
						m.ReadOnly = true
					case "nocopy":
						m.NoCopy = true
					case "rw", "z", "Z", "cached", "delegated", "consistent":
					case "shared", "rshared", "slave", "rslave", "private", "rprivate":
						m.Propagation = o
					default:
						bad = true
					}
				}
			}
			if bad {
				r.word(x, "volume", clip(x.text), "This is not a volume.", form)
				continue
			}
			if s := m.Source; strings.HasPrefix(s, ".") || strings.HasPrefix(s, "/") || strings.HasPrefix(s, "~") {
				m.Kind = Bind
			}
		}
		if !path.IsAbs(m.Target) || path.Clean(m.Target) == "/" {
			r.word(x, "volume", clip(m.Target), "A place inside of a container begins with a slash.", form)
			continue
		}
		m.Target = path.Clean(m.Target)
		switch m.Kind {
		case Bind:
			switch {
			case m.Source == "" || strings.HasPrefix(m.Source, "~"):
				r.at(x, "path", "Write the folder in full, or as ./folder in the project.", "")
				continue
			case path.IsAbs(m.Source):
				m.Source = path.Clean(m.Source)
			case r.in.Dir == "":
				_, _ = r.below(x, m.Source)
				continue
			default: // also above the project: the guard judges where it leads
				m.Source = path.Join(r.in.Dir, r.in.Sub, m.Source)
			}
		case Named:
			if m.Source != "" && !thingRule.MatchString(m.Source) {
				r.word(x, "volume", clip(m.Source), "This cannot be the name of a volume.", form)
				continue
			}
		}
		if i := slices.IndexFunc(out, func(y Mount) bool { return y.Target == m.Target }); i >= 0 {
			r.word(x, "twice", m.Target, "Two volumes have the same place inside: "+clip(m.Target)+".", "")
		}
		out = append(out, m)
	}
	return out
}

// ---- Networks and volumes of the stack -----------------------------------------------

// Options of a network that stay within it. Others could rename or open
// interfaces of the server.
var networkOptions = []string{"com.docker.network.driver.mtu", "com.docker.network.bridge.enable_icc", "com.docker.network.bridge.enable_ip_masquerade"}

func (r *reader) external(n, item *node, name *string) bool {
	if n.kind == 's' {
		return r.yes(n)
	}
	r.fields(n, "external", fields{"name": ""}, map[string]func(*node){"name": func(n *node) { *name = r.text(n) }})
	return true
}

func (r *reader) networks(n *node) {
	seen := map[string]bool{}
	if n = r.named(n); n != nil {
		r.fill(n)
		for _, k := range n.keys {
			x := Network{Key: k.name, Driver: "bridge"}
			r.fields(k.val, "networks", fields{"name": "", "external": "", "driver": "", "driver_opts": "", "labels": "", "internal": "", "enable_ipv6": "", "ipam": "", "attachable": "ignored", "enable_ipv4": other}, map[string]func(*node){
				"name": func(n *node) { x.Name = r.text(n) }, "driver": func(n *node) { x.Driver = r.text(n) }, "labels": func(n *node) { x.Labels = r.labels(n) },
				"external": func(e *node) { x.External = r.external(e, k.val, &x.Name) }, "internal": func(n *node) { x.Internal = r.yes(n) }, "enable_ipv6": func(n *node) { x.IPv6 = r.yes(n) },
				"driver_opts": func(n *node) {
					x.Options, _ = r.pairsOf(n, "driver_opts")
					for o := range x.Options {
						if !slices.Contains(networkOptions, o) {
							r.word(n, "unsupported", o, `NOVA does not carry out the option "`+clip(o)+`".`, "Remove it.")
						}
					}
				},
				"ipam": func(n *node) {
					r.fields(n, "ipam", fields{"driver": "", "config": "", "options": other}, map[string]func(*node){"config": func(n *node) {
						for _, c := range n.list {
							var g Range
							r.fields(c, "config", fields{"subnet": "", "gateway": "", "ip_range": "", "aux_addresses": other}, map[string]func(*node){
								"subnet": func(n *node) { g.Subnet = r.prefix(n) }, "ip_range": func(n *node) { g.Part = r.prefix(n) }, "gateway": func(n *node) {
									if a, err := netip.ParseAddr(r.text(n)); err == nil {
										g.Gateway = a.String()
									} else {
										r.at(n, "address", "This is not an address.", "")
									}
								}})
							x.Ranges = append(x.Ranges, g)
						}
					}})
				}})
			r.nameOf(k, &x.Name, x.External)
			seen[x.Key] = true
			if r.wants(func(s *Service) bool {
				return slices.ContainsFunc(s.Networks, func(a Attach) bool { return a.Network == x.Key })
			}) {
				r.stack.Networks = append(r.stack.Networks, x)
			}
		}
	}
	if !seen["default"] && r.wants(func(s *Service) bool {
		return slices.ContainsFunc(s.Networks, func(a Attach) bool { return a.Network == "default" })
	}) {
		r.stack.Networks = append(r.stack.Networks, Network{Key: "default", Name: r.stack.Name + "_default", Driver: "bridge"})
	}
}

func (r *reader) wants(fn func(*Service) bool) bool {
	for i := range r.stack.Services {
		if fn(&r.stack.Services[i]) {
			return true
		}
	}
	return false
}

func (r *reader) nameOf(k key, name *string, external bool) {
	at := &node{file: k.val.file, line: k.line, col: k.col}
	if *name == "" {
		if *name = k.name; !external {
			*name = r.stack.Name + "_" + k.name
		}
	}
	if !thingRule.MatchString(*name) || !external && strings.HasPrefix(strings.ToLower(*name), "nova-") {
		r.word(at, "name", *name, `"`+clip(*name)+`" cannot be used as a name here.`, "Use letters, digits, dots, dashes and underscores. Names that begin with nova- belong to NOVA.")
	}
}

func (r *reader) prefix(n *node) string {
	p, err := netip.ParsePrefix(r.text(n))
	if err != nil {
		r.at(n, "address", "Write a range such as 172.30.0.0/24.", "")
		return ""
	}
	return p.Masked().String()
}

func (r *reader) volumes(n *node) {
	if n = r.named(n); n == nil {
		return
	}
	r.fill(n)
	for _, k := range n.keys {
		x := Volume{Key: k.name, Driver: "local"}
		r.fields(k.val, "volumes", fields{"name": "", "external": "", "driver": "", "driver_opts": "", "labels": ""}, map[string]func(*node){
			"name": func(n *node) { x.Name = r.text(n) }, "driver": func(n *node) { x.Driver = r.text(n) }, "labels": func(n *node) { x.Labels = r.labels(n) },
			"external":    func(e *node) { x.External = r.external(e, k.val, &x.Name) },
			"driver_opts": func(n *node) { x.Options, _ = r.pairsOf(n, "driver_opts") }})
		r.nameOf(k, &x.Name, x.External)
		if d := x.Options["device"]; d != "" && !path.IsAbs(d) && x.Options["type"] != "tmpfs" && x.Options["type"] != "nfs" {
			if r.in.Dir == "" {
				_, _ = r.below(k.val, d)
			} else {
				x.Options["device"] = path.Join(r.in.Dir, r.in.Sub, d)
			}
		}
		if r.wants(func(s *Service) bool {
			return slices.ContainsFunc(s.Mounts, func(m Mount) bool { return m.Kind == Named && m.Source == x.Key })
		}) {
			r.stack.Volumes = append(r.stack.Volumes, x)
		}
	}
}

// relations checks what services say about each other.
func (r *reader) relations(active []key) {
	names := map[string]string{}
	for i := range r.stack.Services {
		s, n := &r.stack.Services[i], active[i].val
		r.service = s.Name
		if c := r.stack.ContainerName(s); names[c] != "" {
			r.word(n.get("container_name"), "twice", c, `Two services have the container name "`+clip(c)+`".`, "")
		} else {
			names[c] = s.Name
		}
		for j := 0; j < len(s.Needs); j++ {
			d := s.Needs[j]
			if r.stack.Service(d.Service) != nil {
				continue
			}
			if d.Optional {
				s.Needs = slices.Delete(s.Needs, j, j+1)
				j--
				continue
			}
			next := "Correct the name."
			if slices.Contains(r.out.Services, d.Service) {
				next = "It belongs to a profile that is not chosen."
			}
			r.add(n.get("depends_on"), Issue{Code: "missing", Word: d.Service, Suggest: Closest(d.Service, r.out.Services), Message: `It waits for "` + clip(d.Service) + `", which is not there.`, Next: next})
		}
		if of, ok := strings.CutPrefix(s.NetworkMode, "service:"); ok {
			if r.stack.Service(of) == nil {
				r.word(n.get("network_mode"), "missing", of, `It uses the network of "`+clip(of)+`", which is not there.`, "")
			} else if !slices.ContainsFunc(s.Needs, func(d Need) bool { return d.Service == of }) {
				s.Needs = append(s.Needs, Need{Service: of, When: Started})
			}
		}
		for _, a := range s.Networks {
			if r.stack.Network(a.Network) == nil {
				r.word(n.get("networks"), "missing", a.Network, `The network "`+clip(a.Network)+`" is not described in the file.`, "Add it below networks: at the end of the file.")
			}
		}
		for _, m := range s.Mounts {
			if m.Kind == Named && m.Source != "" && r.stack.Volume(m.Source) == nil {
				r.word(n.get("volumes"), "missing", m.Source, `The volume "`+clip(m.Source)+`" is not described in the file.`, "Add it below volumes: at the end of the file.")
			}
		}
		r.service = ""
	}
	sorted, circle := order(r.stack.Services)
	if circle != nil {
		at := active[slices.IndexFunc(active, func(k key) bool { return k.name == circle[0] })].val.get("depends_on")
		r.word(at, "circle", circle[0], "These services wait for each other: "+strings.Join(circle, ", ")+".", "Remove one depends_on.")
		return
	}
	r.stack.Services = sorted
	if r.stack.Networks == nil {
		r.stack.Networks = []Network{}
	}
	if r.stack.Volumes == nil {
		r.stack.Volumes = []Volume{}
	}
}
