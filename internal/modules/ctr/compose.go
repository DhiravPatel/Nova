package ctr

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/nova-desktop/nova/internal/broker/api"
)

// composeText writes a plan as a Compose file (CTR-05: "offer it as a file").
// Values of secrets are never in it: they become references to variables that
// the reader has to set.
func composeText(p api.Plan) string {
	var b strings.Builder
	line := func(depth int, s string) { b.WriteString(strings.Repeat("  ", depth) + s + "\n") }
	// JSON strings are valid YAML, whatever is in them. "$" begins a variable
	// in a Compose file.
	q := func(s string) string { return strings.ReplaceAll(strconv.Quote(s), "$", "$$") }
	list := func(name string, l []string) {
		if len(l) > 0 {
			line(2, name+":")
			for _, s := range l {
				line(3, "- "+q(s))
			}
		}
	}
	line(0, "services:")
	line(1, plainName(p.Name)+":")
	line(2, "image: "+q(p.Image))
	line(2, "container_name: "+q(p.Name))
	line(2, "restart: "+q(map[string]string{api.RestartNever: "no", api.RestartFailure: "on-failure", api.RestartStopped: "unless-stopped", api.RestartAlways: "always"}[p.Restart]))
	if len(p.Variables) > 0 {
		line(2, "environment:")
		for _, v := range p.Variables {
			if v.Secret || v.From != "" {
				name := v.From
				if name == "" {
					name = v.Name
				}
				line(3, fmt.Sprintf("%s: \"${%s:?}\"", q(v.Name), name))
				continue
			}
			line(3, q(v.Name)+": "+q(v.Value))
		}
	}
	ports := []string{}
	for _, x := range p.Ports {
		out := ""
		if x.Port > 0 {
			out = strconv.Itoa(x.Port)
		}
		switch x.Reach {
		case api.ReachServer:
			ports = append(ports, fmt.Sprintf("127.0.0.1:%s:%d/%s", out, x.Inside, x.Protocol))
		case api.ReachAll:
			ports = append(ports, strings.TrimPrefix(fmt.Sprintf("%s:%d/%s", out, x.Inside, x.Protocol), ":"))
		}
	}
	list("ports", ports)
	mounts, memory, volumes := []string{}, []string{}, []string{}
	for _, x := range p.Mounts {
		s := x.Source + ":" + x.Target
		if x.ReadOnly {
			s += ":ro"
		}
		switch x.Kind {
		case "memory":
			memory = append(memory, x.Target)
			continue
		case "volume":
			volumes = append(volumes, x.Source)
		}
		mounts = append(mounts, s)
	}
	list("volumes", mounts)
	list("tmpfs", memory)
	list("networks", p.Networks)
	if p.HostNetwork {
		line(2, "network_mode: host")
	}
	if p.Memory > 0 {
		line(2, "mem_limit: "+strconv.FormatInt(p.Memory, 10))
	}
	if p.CPUs > 0 {
		line(2, "cpus: "+strconv.FormatFloat(p.CPUs, 'f', -1, 64))
	}
	if p.Processes > 0 {
		line(2, "pids_limit: "+strconv.FormatInt(p.Processes, 10))
	}
	if p.User != "" {
		line(2, "user: "+q(p.User))
	}
	list("command", p.Command)
	list("entrypoint", p.Entrypoint)
	if p.WorkFolder != "" {
		line(2, "working_dir: "+q(p.WorkFolder))
	}
	if p.Hostname != "" {
		line(2, "hostname: "+q(p.Hostname))
	}
	if p.ReadOnly {
		line(2, "read_only: true")
	}
	if p.Init {
		line(2, "init: true")
	}
	if p.StopSec > 0 {
		line(2, fmt.Sprintf("stop_grace_period: %ds", p.StopSec))
	}
	if p.Privileged {
		line(2, "privileged: true")
	}
	list("cap_add", p.Rights)
	list("devices", p.Devices)
	if !p.GainRights {
		list("security_opt", []string{"no-new-privileges"})
	}
	if c := p.Check; c.Kind == api.CheckNone {
		line(2, "healthcheck:")
		line(3, "disable: true")
	} else if t := api.CheckCommandOf(c); len(t) > 0 {
		line(2, "healthcheck:")
		line(3, "test:")
		for _, s := range t {
			line(4, "- "+q(s))
		}
		line(3, fmt.Sprintf("interval: %ds", c.EverySec))
		line(3, fmt.Sprintf("timeout: %ds", c.TimeoutSec))
		line(3, fmt.Sprintf("retries: %d", c.Failures))
		line(3, fmt.Sprintf("start_period: %ds", c.GraceSec))
	}
	if p.LogMB > 0 {
		line(2, "logging:")
		line(3, "driver: json-file")
		line(3, fmt.Sprintf("options: {max-size: \"%dm\", max-file: \"3\"}", p.LogMB))
	}
	named := func(title string, l []string) {
		if len(l) == 0 {
			return
		}
		line(0, title+":")
		for _, n := range l {
			line(1, q(n)+":")
			if title == "networks" {
				line(2, "external: true")
			} else {
				line(2, "name: "+q(n))
			}
		}
	}
	named("volumes", volumes)
	named("networks", p.Networks)
	return b.String()
}
