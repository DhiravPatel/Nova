package broker

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/guard"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/redact"
)

// This file turns what people choose (api.Plan) into the body that the engine
// receives, and back. There is no way to hand over a body: every field of a
// plan is checked here, and the guard judges the finished body in make.go.

type obj = map[string]any

const (
	maxPlanned  = 200
	maxValue    = 64 << 10
	maxValues   = 512 << 10
	logFiles    = 3
	ownProgram  = "nova-" // names that NOVA gives by itself
	commonNet   = "bridge"
	podmanNet   = "podman"
	checkMarker = api.CheckMarker
)

var (
	nameRule   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,99}$`)
	envRule    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,199}$`)
	userRule   = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,63}(:[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,63})?$`)
	hostRule   = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
	rightRule  = regexp.MustCompile(`^[A-Z_]{2,40}$`)
	webPath    = regexp.MustCompile(`^/[A-Za-z0-9._~/%?=&+,:@-]{0,300}$`)
	deviceRule = regexp.MustCompile(`^/dev/[A-Za-z0-9._/-]{1,200}$`)
)

func printable(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r == 0x7f })
}

func checkName(n string) error {
	if !nameRule.MatchString(n) {
		return fault.Invalid("name", "Use letters, digits, dots and dashes, and begin with a letter or digit.")
	}
	if strings.HasPrefix(n, ownProgram) || strings.Contains(n, api.KeptEnd) {
		return fault.Invalid("name", "Names that begin with nova- belong to NOVA itself.")
	}
	return nil
}

func inPath(field, p string) error {
	if !path.IsAbs(p) || path.Clean(p) != p || p == "/" || len(p) > 1000 || !printable(p) || strings.Contains(p, ":") {
		return fault.Invalid(field, "Enter a whole path, such as /data.")
	}
	return nil
}

// check refuses everything that does not fit. replaced is the present plan of
// a container: what is kept from it may be of a kind that nobody can enter.
func checkPlan(p *api.Plan, was *api.Plan) error {
	wrong := func(field, text string) error { return fault.Invalid(field, text) }
	if was == nil {
		if err := checkName(p.Name); err != nil {
			return err
		}
	} else if p.Name != was.Name {
		return wrong("name", "The name of a container stays when its settings change.")
	}
	if was == nil || p.Image != was.Image {
		if _, err := fullName(p.Image); err != nil {
			return err
		}
	}
	if len(p.Variables) > maxPlanned || len(p.Ports) > maxPlanned || len(p.Mounts) > maxPlanned || len(p.Networks) > 20 || len(p.Command) > maxPlanned || len(p.Entrypoint) > maxPlanned || len(p.Rights) > 50 || len(p.Devices) > 50 {
		return wrong("plan", "These are too many entries for one container.")
	}
	seen, size := map[string]bool{}, 0
	for _, v := range p.Variables {
		old := was != nil && slices.ContainsFunc(was.Variables, func(o api.PlanVariable) bool { return o.Name == v.Name })
		switch {
		case !old && !envRule.MatchString(v.Name):
			return wrong("variables", "The name of a variable has only letters, digits and underscores.")
		case seen[v.Name]:
			return wrong("variables", "The variable "+v.Name+" appears twice.")
		case strings.ContainsRune(v.Value, 0) || len(v.Value) > maxValue:
			return wrong("variables", "The value of "+v.Name+" cannot be used.")
		case v.Keep && !old:
			return wrong("variables", "The variable "+v.Name+" has no value yet.")
		}
		seen[v.Name] = true
		size += len(v.Name) + len(v.Value)
	}
	if size > maxValues {
		return wrong("variables", "These are too many values for one container.")
	}
	inside, outside := map[string]bool{}, map[string]bool{}
	for _, x := range p.Ports {
		if was != nil && slices.Contains(was.Ports, x) {
			continue
		}
		in, out := fmt.Sprint(x.Inside, "/", x.Protocol), fmt.Sprint(x.Port, "/", x.Protocol)
		switch {
		case x.Inside < 1 || x.Inside > 65535 || x.Port < 0 || x.Port > 65535:
			return wrong("ports", "A port is a number from 1 to 65535.")
		case x.Protocol != "tcp" && x.Protocol != "udp":
			return wrong("ports", "Choose TCP or UDP.")
		case !slices.Contains([]string{api.ReachNone, api.ReachServer, api.ReachAll}, x.Reach) || x.Address != "":
			return wrong("ports", "Choose not at all, from the server, or from everywhere.")
		case inside[in]:
			return wrong("ports", "The port "+in+" appears twice.")
		case x.Port > 0 && outside[out]:
			return wrong("ports", "Two entries use the port "+out+" of the server.")
		}
		inside[in], outside[out] = true, x.Reach != api.ReachNone
	}
	places := map[string]bool{}
	for _, m := range p.Mounts {
		if places[m.Target] {
			return wrong("mounts", "Two entries use the place "+m.Target+".")
		}
		places[m.Target] = true
		plain := m
		plain.Fill = false
		if was != nil && slices.Contains(was.Mounts, plain) {
			if m.Fill {
				return wrong("mounts", "Only a new volume can take over files.")
			}
			continue
		}
		if err := inPath("mounts", m.Target); err != nil {
			return err
		}
		switch m.Kind {
		case "volume":
			if !nameRule.MatchString(m.Source) {
				return wrong("mounts", "The name of a volume has letters, digits, dots and dashes.")
			}
		case "folder":
			if s := m.Source; !path.IsAbs(s) || path.Clean(s) != s || !printable(s) || len(s) > 1000 {
				return wrong("mounts", "Enter the whole path of the folder.")
			}
		case "memory":
			if m.Source != "" {
				return wrong("mounts", "A place in memory has no name.")
			}
		default:
			return wrong("mounts", "Choose a volume, a folder, or a place in memory.")
		}
		if m.Fill && (m.Kind != "volume" || was == nil) {
			return wrong("mounts", "Only a new volume can take over files.")
		}
	}
	for _, n := range p.Networks {
		if !nameRule.MatchString(n) && (was == nil || !slices.Contains(was.Networks, n)) {
			return wrong("networks", "This is not the name of a network.")
		}
	}
	if slices.Contains(p.Networks, "host") || slices.Contains(p.Networks, "none") && len(p.Networks) > 1 {
		return wrong("networks", "This network cannot be chosen together with others.")
	}
	if p.HostNetwork && len(p.Networks) > 0 {
		return wrong("networks", "With the network of the server there are no others.")
	}
	if p.Memory < 0 || p.Memory > 0 && p.Memory < 6<<20 || p.Memory > 1<<50 {
		return wrong("memory", "Choose at least 6 MB, or no limit.")
	}
	if !(p.CPUs >= 0 && p.CPUs <= 4096) || p.CPUs > 0 && p.CPUs < 0.01 {
		return wrong("cpus", "Choose at least 0.01 processors, or no limit.")
	}
	if !slices.Contains([]string{api.RestartNever, api.RestartFailure, api.RestartStopped, api.RestartAlways}, p.Restart) {
		return wrong("restart", "Choose never, after a failure, or always.")
	}
	if p.Tries < 0 || p.Tries > 100 || p.Tries > 0 && p.Restart != api.RestartFailure {
		return wrong("tries", "Choose up to 100 attempts after a failure.")
	}
	if was == nil || !sameCheck(p.Check, was.Check) {
		if err := checkCheck(&p.Check); err != nil {
			return err
		}
	}
	covers := func(s string) bool { return strings.Contains(s, redact.Mark("")[:9]) }
	if covers(p.Check.Command) && (was == nil || !sameCheck(p.Check, was.Check)) {
		return wrong("check", "Write the hidden part of this command again.")
	}
	for i, l := range [][]string{p.Command, p.Entrypoint} {
		same := was != nil && slices.Equal(l, [][]string{was.Command, was.Entrypoint}[i])
		for _, w := range l {
			if covers(w) && !same {
				return wrong("command", "Write the hidden part of this command again.")
			}
			if strings.ContainsRune(w, 0) || len(w) > maxValue {
				return wrong("command", "This command cannot be used.")
			}
		}
	}
	changed := func(a, b string) bool { return a != "" && (was == nil || a != b) }
	before := api.Plan{}
	if was != nil {
		before = *was
	}
	if changed(p.User, before.User) && !userRule.MatchString(p.User) {
		return wrong("user", "Enter a name or a number, if needed with a group after a colon.")
	}
	if changed(p.Hostname, before.Hostname) && !hostRule.MatchString(p.Hostname) {
		return wrong("hostname", "Use letters, digits and dashes.")
	}
	if changed(p.WorkFolder, before.WorkFolder) && (!path.IsAbs(p.WorkFolder) || !printable(p.WorkFolder) || len(p.WorkFolder) > 1000) {
		return wrong("workFolder", "Enter a whole path, such as /app.")
	}
	if p.Processes < 0 || p.Processes > 1<<22 || p.StopSec < 0 || p.StopSec > 600 || p.LogMB < 0 || p.LogMB > 500 {
		return wrong("plan", "A number is outside of its limits.")
	}
	for _, r := range p.Rights {
		if !rightRule.MatchString(r) {
			return wrong("rights", "A right is a word such as NET_ADMIN.")
		}
	}
	for _, d := range p.Devices {
		if (!deviceRule.MatchString(d) || path.Clean(d) != d) && !slices.Contains(before.Devices, d) {
			return wrong("devices", "A device is a path such as /dev/dri/card0.")
		}
	}
	return nil
}

// ---- Checks of the health ----------------------------------------------------

func sameCheck(a, b api.PlanCheck) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

// checkCheck also fills in what was left out.
func checkCheck(c *api.PlanCheck) error {
	c.Words = nil
	switch c.Kind {
	case api.CheckNone, api.CheckImage:
		*c = api.PlanCheck{Kind: c.Kind}
		return nil
	case api.CheckWeb:
		if c.Path == "" {
			c.Path = "/"
		}
		if !webPath.MatchString(c.Path) {
			return fault.Invalid("check", "Enter the path of an address, such as /health.")
		}
		c.Command = ""
	case api.CheckPort:
		c.Path, c.Command = "", ""
	case api.CheckCommand:
		if c.Command = strings.TrimSpace(c.Command); c.Command == "" || len(c.Command) > 4000 || strings.ContainsRune(c.Command, 0) {
			return fault.Invalid("check", "Enter a command that ends with 0 when all is well.")
		}
		c.Path, c.Port = "", 0
	default:
		return fault.Invalid("check", "Choose a web address, a port, a command, or none.")
	}
	if c.Kind != api.CheckCommand && (c.Port < 1 || c.Port > 65535) {
		return fault.Invalid("check", "Enter the port inside of the container.")
	}
	c.EverySec, c.Failures, c.TimeoutSec = cmp.Or(c.EverySec, 30), cmp.Or(c.Failures, 3), cmp.Or(c.TimeoutSec, min(cmp.Or(c.EverySec, 30), 10))
	if c.EverySec < 5 || c.EverySec > 600 {
		return fault.Invalid("check", "Choose a time from 5 seconds to 10 minutes.")
	}
	if c.TimeoutSec < 1 || c.TimeoutSec > 600 || c.Failures < 1 || c.Failures > 20 || c.GraceSec < 0 || c.GraceSec > 3600 {
		return fault.Invalid("check", "A number of the check is outside of its limits.")
	}
	return nil
}

func checkLine(c api.PlanCheck) string { return api.CheckLine(c) }

var (
	webLine  = regexp.MustCompile(`--max-time \d+ 'http://127\.0\.0\.1:(\d+)(/[^']*)';.*` + checkMarker + `$`)
	portLine = regexp.MustCompile(`^grep -qE ':([0-9A-F]{4}) 0\+:0000 0A'.*` + checkMarker + `$`)
)

func checkBody(c api.PlanCheck) obj {
	sec := func(n int) int64 { return int64(n) * int64(time.Second) }
	return obj{"Test": api.CheckCommandOf(c), "Interval": sec(c.EverySec), "Timeout": sec(c.TimeoutSec), "Retries": c.Failures, "StartPeriod": sec(c.GraceSec)}
}

type healthcheck struct {
	Test                           []string
	Interval, Timeout, StartPeriod int64
	Retries                        int
}

func checkOf(h *healthcheck) api.PlanCheck {
	if h == nil || len(h.Test) == 0 {
		return api.PlanCheck{Kind: api.CheckImage}
	}
	if h.Test[0] == "NONE" {
		return api.PlanCheck{Kind: api.CheckNone}
	}
	sec := func(n int64, or int) int {
		if n <= 0 {
			return or
		}
		return int(max(n/int64(time.Second), 1))
	}
	c := api.PlanCheck{Kind: api.CheckCommand, EverySec: sec(h.Interval, 30), TimeoutSec: sec(h.Timeout, 30), Failures: cmp.Or(h.Retries, 3), GraceSec: sec(h.StartPeriod, 0)}
	if h.Test[0] != "CMD-SHELL" || len(h.Test) != 2 {
		c.Words, c.Command = h.Test, strings.Join(h.Test[1:], " ")
		return c
	}
	c.Command = h.Test[1]
	if m := webLine.FindStringSubmatch(c.Command); m != nil {
		c.Port, _ = strconv.Atoi(m[1])
		c.Kind, c.Path, c.Command = api.CheckWeb, m[2], ""
	} else if m := portLine.FindStringSubmatch(c.Command); m != nil {
		n, _ := strconv.ParseInt(m[1], 16, 32)
		c.Kind, c.Port, c.Command = api.CheckPort, int(n), ""
	}
	return c
}

func checkKind(h *healthcheck) string { return checkOf(h).Kind }

// ---- From a plan to a body -----------------------------------------------------

func portKey(p api.PlanPort) string { return strconv.Itoa(p.Inside) + "/" + p.Protocol }

func bindings(p api.PlanPort) []obj {
	port := ""
	if p.Port > 0 {
		port = strconv.Itoa(p.Port)
	}
	switch {
	case p.Address != "":
		return []obj{{"HostIp": p.Address, "HostPort": port}}
	case p.Reach == api.ReachServer:
		return []obj{{"HostIp": "127.0.0.1", "HostPort": port}}
	case p.Reach == api.ReachAll:
		return []obj{{"HostIp": "", "HostPort": port}}
	}
	return nil
}

func putPorts(top, host obj, l []api.PlanPort) {
	open, bound := obj{}, map[string][]obj{}
	for _, p := range l {
		open[portKey(p)] = obj{}
		if b := bindings(p); b != nil {
			bound[portKey(p)] = append(bound[portKey(p)], b...)
		}
	}
	top["ExposedPorts"], host["PortBindings"] = open, bound
}

func mountBody(m api.PlanMount) obj {
	switch m.Kind {
	case "folder":
		return obj{"Type": "bind", "Source": m.Source, "Target": m.Target, "ReadOnly": m.ReadOnly}
	case "memory":
		return obj{"Type": "tmpfs", "Target": m.Target}
	}
	return obj{"Type": "volume", "Source": m.Source, "Target": m.Target, "ReadOnly": m.ReadOnly}
}

func putMemory(host obj, n int64) {
	// Without this the program could use as much again on the disk.
	host["Memory"], host["MemorySwap"] = n, n
	if n == 0 {
		delete(host, "MemoryReservation")
	}
}

func cores(n float64) int64 { return int64(n*1e9 + 0.5) }

func policy(name string, tries int) obj {
	engine := map[string]string{api.RestartNever: "no", api.RestartFailure: "on-failure", api.RestartStopped: "unless-stopped", api.RestartAlways: "always"}[name]
	return obj{"Name": engine, "MaximumRetryCount": tries}
}

func logBody(mb int, podman bool) obj {
	if podman {
		return obj{"Type": "k8s-file", "Config": obj{"max-size": strconv.Itoa(mb*logFiles) + "m"}}
	}
	return obj{"Type": "json-file", "Config": obj{"max-size": strconv.Itoa(mb) + "m", "max-file": strconv.Itoa(logFiles)}}
}

func securityOf(host obj, gain bool) {
	var opts []any
	old, _ := host["SecurityOpt"].([]any)
	for _, o := range old {
		if s, _ := o.(string); !strings.HasPrefix(s, "no-new-privileges") {
			opts = append(opts, o)
		}
	}
	if gain {
		opts = append(opts, "no-new-privileges=false")
	} else {
		opts = append(opts, "no-new-privileges")
	}
	host["SecurityOpt"] = opts
}

func putNetworks(top, host obj, l []string, podman bool) {
	old, _ := top["NetworkingConfig"].(obj)
	have, _ := old["EndpointsConfig"].(obj)
	ends := obj{}
	for _, n := range l {
		if ends[n] = have[n]; ends[n] == nil {
			ends[n] = obj{}
		}
	}
	switch {
	case len(l) > 0:
		host["NetworkMode"] = l[0]
	case podman:
		host["NetworkMode"] = commonNet
	default:
		host["NetworkMode"] = "default"
	}
	delete(top, "NetworkingConfig")
	if len(ends) > 0 && l[0] != "none" {
		top["NetworkingConfig"] = obj{"EndpointsConfig": ends}
	}
}

// marks sets NOVA's own labels, also if empty: the image could bring one.
func marks(top obj, project string, hidden []string, fresh bool) {
	l, _ := top["Labels"].(obj)
	if l == nil {
		l = obj{}
	}
	clear := []string{api.LabelApp, api.LabelEnv, api.LabelRelease, api.LabelHelper}
	if fresh {
		clear = append(clear, api.LabelDatabase, api.LabelKind, api.LabelVersion, api.LabelMade, api.LabelPort, api.LabelPath)
	}
	for _, k := range clear {
		l[k] = ""
	}
	l[api.LabelProject], l[api.LabelHidden] = project, strings.Join(hidden, ",")
	top["Labels"] = l
}

// put writes the fields of want into the two levels of a body. With was it
// touches only what is different, so that everything else of a container that
// another tool made stays as it is.
func put(top, host obj, was *api.Plan, want api.Plan, values map[string]string, podman bool) {
	diff := func(same bool) bool { return was == nil || !same }
	w := api.Plan{}
	if was != nil {
		w = *was
	}
	top["Image"] = want.Image
	env := []string{}
	for _, v := range want.Variables {
		if v.Keep {
			v.Value = values[v.Name]
		}
		env = append(env, v.Name+"="+v.Value)
	}
	top["Env"] = env
	if diff(slices.Equal(w.Ports, want.Ports)) {
		putPorts(top, host, want.Ports)
		delete(host, "PublishAllPorts")
	}
	var mounts []any
	if was != nil {
		mounts = keepMounts(host, was.Mounts, want.Mounts)
	}
	for _, m := range want.Mounts {
		m.Fill = false
		if was == nil || !slices.Contains(was.Mounts, m) {
			mounts = append(mounts, mountBody(m))
		}
	}
	if host["Mounts"] = mounts; len(mounts) == 0 {
		delete(host, "Mounts")
	}
	if diff(slices.Equal(w.Networks, want.Networks) && w.HostNetwork == want.HostNetwork) {
		if want.HostNetwork {
			host["NetworkMode"] = "host"
			delete(top, "NetworkingConfig")
		} else {
			putNetworks(top, host, want.Networks, podman)
		}
	}
	if diff(w.Memory == want.Memory) {
		putMemory(host, want.Memory)
	}
	if diff(w.CPUs == want.CPUs) {
		host["NanoCpus"] = cores(want.CPUs)
		for _, k := range []string{"CpuPeriod", "CpuQuota"} {
			delete(host, k)
		}
	}
	if diff(w.Restart == want.Restart && w.Tries == want.Tries) {
		host["RestartPolicy"] = policy(want.Restart, want.Tries)
	}
	if diff(sameCheck(w.Check, want.Check)) {
		switch want.Check.Kind {
		case api.CheckImage:
			delete(top, "Healthcheck")
		case api.CheckNone:
			top["Healthcheck"] = obj{"Test": []string{"NONE"}}
		default:
			top["Healthcheck"] = checkBody(want.Check)
		}
	}
	text := func(key, old, v string) {
		if diff(old == v) {
			if top[key] = v; v == "" {
				delete(top, key)
			}
		}
	}
	text("User", w.User, want.User)
	text("WorkingDir", w.WorkFolder, want.WorkFolder)
	text("Hostname", w.Hostname, want.Hostname)
	list := func(key string, old, v []string) {
		if diff(slices.Equal(old, v)) {
			if top[key] = v; len(v) == 0 {
				delete(top, key)
			}
		}
	}
	list("Cmd", w.Command, want.Command)
	list("Entrypoint", w.Entrypoint, want.Entrypoint)
	if want.StopSec > 0 && diff(w.StopSec == want.StopSec) {
		top["StopTimeout"] = want.StopSec
	}
	if diff(w.Processes == want.Processes) {
		if host["PidsLimit"] = want.Processes; want.Processes == 0 {
			delete(host, "PidsLimit")
		}
	}
	if diff(w.ReadOnly == want.ReadOnly) {
		host["ReadonlyRootfs"] = want.ReadOnly
	}
	if diff(w.Init == want.Init) {
		host["Init"] = want.Init
	}
	if want.LogMB > 0 && diff(w.LogMB == want.LogMB) {
		host["LogConfig"] = logBody(want.LogMB, podman)
	}
	if diff(w.Privileged == want.Privileged) {
		host["Privileged"] = want.Privileged
	}
	if diff(w.GainRights == want.GainRights) {
		securityOf(host, want.GainRights)
	}
	if diff(slices.Equal(w.Rights, want.Rights)) {
		host["CapAdd"] = want.Rights
	}
	if diff(slices.Equal(w.Devices, want.Devices)) {
		l := []obj{}
		for _, d := range want.Devices {
			l = append(l, obj{"PathOnHost": d, "PathInContainer": d, "CgroupPermissions": "rwm"})
		}
		host["Devices"] = l
	}
}

// keepMounts takes out of Binds, Mounts and Tmpfs what is no longer wanted,
// and returns the rest of Mounts.
func keepMounts(host obj, was, want []api.PlanMount) []any {
	stays := func(target string) bool {
		target = path.Clean(target)
		i := slices.IndexFunc(was, func(m api.PlanMount) bool { return m.Target == target })
		return i < 0 || slices.Contains(want, was[i]) // what the plan does not show is not touched
	}
	if l, _ := host["Binds"].([]any); l != nil {
		host["Binds"] = slices.DeleteFunc(l, func(x any) bool {
			s, _ := x.(string)
			p := strings.Split(s, ":")
			return !stays(p[min(1, len(p)-1)])
		})
	}
	if t, _ := host["Tmpfs"].(obj); t != nil {
		for k := range t {
			if !stays(k) {
				delete(t, k)
			}
		}
	}
	l, _ := host["Mounts"].([]any)
	return slices.DeleteFunc(l, func(x any) bool {
		m, _ := x.(obj)
		s, _ := m["Target"].(string)
		return !stays(s)
	})
}

// ---- From a container to a plan ------------------------------------------------

// planSays is the rest of what a plan needs from the engine's words.
type planSays struct {
	Config struct {
		Cmd, Entrypoint words
		Healthcheck     *healthcheck
		Volumes         map[string]struct{}
		StopSignal      string
	}
	HostConfig struct {
		CpuPeriod, CpuQuota int64 //nolint:revive // the engine's spelling
		RestartPolicy       struct {
			Name              string
			MaximumRetryCount int
		}
		Privileged          bool
		ReadonlyRootfs      bool
		Init                *bool
		CapAdd, SecurityOpt []string
		Binds               []string
		Mounts              []struct {
			Type, Source, Target string
			ReadOnly             bool
		}
		Tmpfs   map[string]string
		Devices []struct{ PathOnHost, PathInContainer, CgroupPermissions string }
	}
}

// words is a command, which old containers write as one text.
type words []string

func (w *words) UnmarshalJSON(b []byte) error {
	var l []string
	if err := json.Unmarshal(b, &l); err == nil {
		*w = l
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	*w = []string{s}
	return nil
}

// planOf reads the plan out of a container. Values that look like secrets are
// left out; values gives all of them, for the same container only.
func planOf(x body, raw json.RawMessage, img *imageSays) (p api.Plan, values map[string]string, err error) {
	var w planSays
	if err = json.Unmarshal(raw, &w); err != nil {
		return p, nil, err
	}
	own := imageConfig{}
	if img != nil {
		own = img.Config
	}
	h := w.HostConfig
	p = api.Plan{Name: x.Name, Image: x.Config.Image, Variables: []api.PlanVariable{}, Ports: []api.PlanPort{}, Mounts: []api.PlanMount{}, Networks: []string{}, Memory: max(x.HostConfig.Memory, 0), CPUs: float64(x.HostConfig.NanoCpus) / 1e9,
		Tries: h.RestartPolicy.MaximumRetryCount, Privileged: h.Privileged, ReadOnly: h.ReadonlyRootfs, Init: h.Init != nil && *h.Init, Rights: []string{}, Devices: []string{}}
	if p.CPUs == 0 && h.CpuQuota > 0 {
		p.CPUs = float64(h.CpuQuota) / float64(cmp.Or(h.CpuPeriod, 100_000))
	}
	p.Restart = map[string]string{"on-failure": api.RestartFailure, "unless-stopped": api.RestartStopped, "always": api.RestartAlways}[h.RestartPolicy.Name]
	if p.Restart == "" {
		p.Restart = api.RestartNever
	}
	if p.Restart != api.RestartFailure {
		p.Tries = 0
	}
	values = map[string]string{}
	hide, hidden := secrets(x), hiddenOf(x)
	cover := redact.New(nil, *hide)
	for _, v := range x.Config.Env {
		n, val, _ := strings.Cut(v, "=")
		if slices.Contains(own.Env, v) {
			continue // it comes with the image
		}
		if _, twice := values[n]; twice {
			p.Variables = slices.DeleteFunc(p.Variables, func(o api.PlanVariable) bool { return o.Name == n })
		}
		values[n] = val
		o := api.PlanVariable{Name: n, Value: val}
		if val != "" && (redact.SecretName(n) || hidden[n] || cover.Text(val) != val) {
			o.Value, o.Secret, o.Keep = "", true, true
		}
		p.Variables = append(p.Variables, o)
	}
	for k := range x.Config.ExposedPorts {
		in, proto, _ := strings.Cut(k, "/")
		n, _ := strconv.Atoi(in)
		if _, bound := x.HostConfig.PortBindings[k]; n > 0 && !bound {
			p.Ports = append(p.Ports, api.PlanPort{Inside: n, Protocol: cmp.Or(proto, "tcp"), Reach: api.ReachNone})
		}
	}
	for k, l := range x.HostConfig.PortBindings {
		in, proto, _ := strings.Cut(k, "/")
		n, _ := strconv.Atoi(in)
		for _, b := range l {
			o := api.PlanPort{Inside: n, Protocol: cmp.Or(proto, "tcp"), Reach: api.ReachAll}
			o.Port, _ = strconv.Atoi(b.HostPort)
			switch b.HostIp {
			case "127.0.0.1":
				o.Reach = api.ReachServer
			case "", "0.0.0.0":
			default:
				o.Address = b.HostIp
			}
			p.Ports = append(p.Ports, o)
		}
	}
	slices.SortFunc(p.Ports, func(a, b api.PlanPort) int {
		return cmp.Or(a.Inside-b.Inside, strings.Compare(a.Protocol+a.Address, b.Protocol+b.Address), a.Port-b.Port)
	})
	for _, m := range x.Mounts {
		o := api.PlanMount{Kind: map[string]string{"volume": "volume", "bind": "folder", "tmpfs": "memory"}[m.Type], Source: m.Source, Target: path.Clean(m.Destination), ReadOnly: !m.RW}
		if o.Kind == "volume" {
			o.Source = m.Name
		}
		if o.Kind == "memory" {
			o.Source = ""
		}
		if o.Kind != "" {
			p.Mounts = append(p.Mounts, o)
		}
	}
	for t := range h.Tmpfs {
		if t = path.Clean(t); !slices.ContainsFunc(p.Mounts, func(m api.PlanMount) bool { return m.Target == t }) {
			p.Mounts = append(p.Mounts, api.PlanMount{Kind: "memory", Target: t})
		}
	}
	slices.SortFunc(p.Mounts, func(a, b api.PlanMount) int { return strings.Compare(a.Target, b.Target) })
	mode := x.HostConfig.NetworkMode
	p.HostNetwork = mode == "host"
	if !p.HostNetwork && !strings.HasPrefix(mode, "container:") {
		for n := range x.NetworkSettings.Networks {
			if n != mode && n != commonNet && n != podmanNet {
				p.Networks = append(p.Networks, n)
			}
		}
		slices.Sort(p.Networks)
		if !slices.Contains([]string{"", "default", commonNet, podmanNet}, mode) {
			p.Networks = append([]string{mode}, p.Networks...)
		}
	}
	p.Check = checkOf(w.Config.Healthcheck)
	p.Check.Command = cover.Text(p.Check.Command)
	if p.Check.Kind != api.CheckImage && own.Healthcheck != nil {
		if sameCheck(p.Check, checkOf(own.Healthcheck)) {
			p.Check = api.PlanCheck{Kind: api.CheckImage}
		}
	}
	if x.Config.User != own.User {
		p.User = x.Config.User
	}
	if x.Config.WorkingDir != own.WorkingDir {
		p.WorkFolder = x.Config.WorkingDir
	}
	if h := x.Config.Hostname; h != "" && !strings.HasPrefix(x.ID, h) && !p.HostNetwork {
		p.Hostname = h
	}
	if !slices.Equal(w.Config.Entrypoint, own.Entrypoint) {
		p.Entrypoint = w.Config.Entrypoint
	}
	// With an entry point of its own a container takes no command from the image.
	if len(p.Entrypoint) > 0 || !slices.Equal(w.Config.Cmd, own.Cmd) {
		p.Command = w.Config.Cmd
	}
	for _, l := range []*[]string{&p.Entrypoint, &p.Command} {
		for i, s := range *l {
			if t := cover.Text(s); t != s {
				*l = slices.Clone(*l) // the image says the same slice
				(*l)[i] = t
			}
		}
	}
	if n := x.HostConfig.PidsLimit; n != nil && *n > 0 {
		p.Processes = *n
	}
	if t := x.Config.StopTimeout; t != nil {
		p.StopSec = *t
	}
	if s, ok := strings.CutSuffix(x.HostConfig.LogConfig.Config["max-size"], "m"); ok && x.HostConfig.LogConfig.Type == "json-file" {
		p.LogMB, _ = strconv.Atoi(s)
	}
	for _, r := range h.CapAdd {
		p.Rights = append(p.Rights, strings.TrimPrefix(strings.ToUpper(r), "CAP_"))
	}
	p.GainRights = true
	for _, s := range h.SecurityOpt {
		if on, ok := guard.GainOff(s); ok && on {
			p.GainRights = false
		}
	}
	for _, d := range h.Devices {
		p.Devices = append(p.Devices, d.PathOnHost)
	}
	return p, values, nil
}

// ---- Differences -------------------------------------------------------------

// diffs names what is different. Values of variables are never in it.
func diffs(a, b api.Plan) []api.Diff {
	out := []api.Diff{}
	add := func(field, x, y string) {
		if x != y {
			out = append(out, api.Diff{Field: field, Before: x, After: y})
		}
	}
	add("image", a.Image, b.Image)
	old := map[string]api.PlanVariable{}
	for _, v := range a.Variables {
		old[v.Name] = v
	}
	for _, v := range b.Variables {
		o, had := old[v.Name]
		delete(old, v.Name)
		switch {
		case !had:
			out = append(out, api.Diff{Field: "variable", After: v.Name})
		case v.Keep, !o.Secret && o.Value == v.Value && v.From == "":
		default:
			out = append(out, api.Diff{Field: "variable", Before: v.Name, After: v.Name})
		}
	}
	for _, v := range a.Variables {
		if _, gone := old[v.Name]; gone {
			out = append(out, api.Diff{Field: "variable", Before: v.Name})
		}
	}
	port := func(p api.PlanPort) string {
		s := portKey(p)
		if p.Reach == api.ReachNone {
			return s
		}
		at := cmp.Or(p.Address, map[string]string{api.ReachServer: "127.0.0.1", api.ReachAll: "0.0.0.0"}[p.Reach])
		return at + ":" + strconv.Itoa(p.Port) + " → " + s
	}
	mount := func(m api.PlanMount) string {
		s := cmp.Or(m.Source, "memory") + " → " + m.Target
		if m.ReadOnly {
			s += " (ro)"
		}
		return s
	}
	sets(&out, "port", each(a.Ports, port), each(b.Ports, port))
	sets(&out, "mount", each(a.Mounts, mount), each(b.Mounts, mount))
	sets(&out, "network", a.Networks, b.Networks)
	num := func(n int64) string {
		if n == 0 {
			return ""
		}
		return strconv.FormatInt(n, 10)
	}
	yes := func(v bool) string { return strconv.FormatBool(v) }
	add("memory", num(a.Memory), num(b.Memory))
	add("cpus", strings.TrimSuffix(fmt.Sprintf("%.2f", a.CPUs), ".00"), strings.TrimSuffix(fmt.Sprintf("%.2f", b.CPUs), ".00"))
	rule := func(p api.Plan) string {
		if p.Tries > 0 {
			return p.Restart + " " + strconv.Itoa(p.Tries)
		}
		return p.Restart
	}
	add("restart", rule(a), rule(b))
	check := func(c api.PlanCheck) string {
		switch c.Kind {
		case api.CheckNone, api.CheckImage:
			return c.Kind
		}
		return strings.TrimSpace(fmt.Sprintf("%s %s %ds × %d, %ds", c.Kind, cmp.Or(c.Command, strings.TrimPrefix(fmt.Sprint(c.Port, c.Path), "0")), c.EverySec, c.Failures, c.GraceSec))
	}
	add("check", check(a.Check), check(b.Check))
	add("user", a.User, b.User)
	add("command", strings.Join(a.Command, " "), strings.Join(b.Command, " "))
	add("entrypoint", strings.Join(a.Entrypoint, " "), strings.Join(b.Entrypoint, " "))
	add("workFolder", a.WorkFolder, b.WorkFolder)
	add("hostname", a.Hostname, b.Hostname)
	add("processes", num(a.Processes), num(b.Processes))
	add("readOnly", yes(a.ReadOnly), yes(b.ReadOnly))
	add("init", yes(a.Init), yes(b.Init))
	add("stopSec", num(int64(a.StopSec)), num(int64(b.StopSec)))
	add("logMB", num(int64(a.LogMB)), num(int64(b.LogMB)))
	add("privileged", yes(a.Privileged), yes(b.Privileged))
	add("hostNetwork", yes(a.HostNetwork), yes(b.HostNetwork))
	add("gainRights", yes(a.GainRights), yes(b.GainRights))
	sets(&out, "rights", a.Rights, b.Rights)
	sets(&out, "devices", a.Devices, b.Devices)
	return out
}

func each[T any](l []T, fn func(T) string) []string {
	out := make([]string, len(l))
	for i := range l {
		out[i] = fn(l[i])
	}
	return out
}

func sets(out *[]api.Diff, field string, a, b []string) {
	for _, x := range a {
		if !slices.Contains(b, x) {
			*out = append(*out, api.Diff{Field: field, Before: x})
		}
	}
	for _, x := range b {
		if !slices.Contains(a, x) {
			*out = append(*out, api.Diff{Field: field, After: x})
		}
	}
}

// withoutValues takes secrets out of a plan, so that it can be kept and shown.
func withoutValues(p api.Plan) api.Plan {
	p.Variables = slices.Clone(p.Variables)
	for i := range p.Variables {
		if v := &p.Variables[i]; v.Secret || v.From != "" || redact.SecretName(v.Name) {
			v.Value, v.Secret, v.Keep = "", true, false
		}
	}
	return p
}

// imageSays is what an image brings along.
type imageSays struct {
	ID                    string `json:"Id"`
	RepoTags, RepoDigests []string
	Size                  int64
	Created               string
	Architecture, Os      string
	Config                imageConfig
}

type imageConfig struct {
	User, WorkingDir, StopSignal string
	Env                          []string
	Cmd, Entrypoint              words
	Labels                       map[string]string
	Volumes, ExposedPorts        map[string]struct{}
	Healthcheck                  *healthcheck
}
