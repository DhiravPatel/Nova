package broker

import (
	"archive/tar"
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/guard"
	"github.com/nova-desktop/nova/internal/compose"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/redact"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Stacks (CTR-21, CTR-22). Core reads the files; what arrives here is a
// compose.Stack, a closed list of settings. stackBody is the only place that
// turns it into words of the engine, and the guard judges exactly these bytes.
// plan and apply share stackWork, so the plan that a person saw is what
// happens. docs/decisions/stacks.md says why the official program is not used.

const (
	composeNumber = "com.docker.compose.container-number"
	composeOnce   = "com.docker.compose.oneoff"
	composeFiles  = "com.docker.compose.project.config_files"
	composeHash   = "com.docker.compose.config-hash"
	composeNeeds  = "com.docker.compose.depends_on"
	composeNet    = "com.docker.compose.network"
	// LabelFolders are places that only hold files which NOVA puts in.
	labelFolders = "app.nova.stack-folders"

	// Images that NOVA built for a stack: nova-stack/<stack>-<service>:<version>.
	// Nobody can fetch or name an image like this through NOVA.
	stackImages = "nova-stack/"

	stackLimit = 2 * time.Hour
	calm       = 4 * time.Second // that a part without a health check has to run
	longHealth = 10 * time.Minute
)

func (b *broker) stacksList(c *ops.Call, in api.StacksIn) ([]api.StackSeen, error) {
	out := []api.StackSeen{}
	e, err := b.open(c, in.Engine)
	if err != nil {
		return out, err
	}
	crew, err := e.crew(c, false)
	if err != nil {
		return out, err
	}
	at := map[string]int{}
	for _, m := range crew {
		n := m.Labels[composeProject]
		if n == "" || m.Labels[composeOnce] == "True" {
			continue
		}
		i, ok := at[n]
		if !ok {
			i = len(out)
			at[n] = i
			out = append(out, api.StackSeen{Name: n, Folder: m.Labels[composeFolder], Files: []string{}, Services: []string{}})
			for _, f := range strings.Split(m.Labels[composeFiles], ",") {
				if f != "" {
					out[i].Files = append(out[i].Files, f)
				}
			}
		}
		x := &out[i]
		if s := m.Labels[composeService]; !slices.Contains(x.Services, s) {
			x.Services = append(x.Services, s)
		}
		x.Made = x.Made || m.Labels[api.LabelStack] != ""
		if x.All++; m.State == "running" {
			x.Running++
		}
	}
	slices.SortFunc(out, func(a, b api.StackSeen) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// ---- The second look ----------------------------------------------------------------

func reserved(label string) bool {
	return strings.HasPrefix(label, "com.docker.compose.") || strings.HasPrefix(label, "app.nova.") || strings.HasPrefix(label, "org.nova.")
}

// checkStack looks at the forms once more. Core is not trusted with them.
func checkStack(in *api.StackIn) error {
	s := &in.Stack
	bad := func(what, name string) error {
		return fault.Invalid("stack", "This "+what+" cannot be used: "+short(name)+".")
	}
	if !compose.NameRule.MatchString(s.Name) || strings.HasPrefix(s.Name, ownThings) {
		return bad("name of a stack", s.Name)
	}
	if len(s.Services) == 0 || len(s.Services) > compose.MaxServices {
		return fault.Invalid("stack", "A stack has 1 to 100 services.")
	}
	if len(in.Key) < 16 {
		return fault.Invalid("key", "The key of the stack is missing.")
	}
	if in.Folder != "" && (!path.IsAbs(in.Folder) || !printable(in.Folder)) {
		return fault.Invalid("folder", "This is not a folder.")
	}
	for _, f := range in.Files {
		if !path.IsAbs(f) || strings.Contains(f, ",") || !printable(f) {
			return fault.Invalid("files", "This is not the path of a file.")
		}
	}
	names, services := map[string]bool{}, map[string]bool{}
	for i := range s.Services {
		x := &s.Services[i]
		n := s.ContainerName(x)
		if !networkRule.MatchString(x.Name) || services[x.Name] {
			return bad("service", x.Name)
		}
		if !volumeRule.MatchString(n) || names[n] || strings.HasPrefix(n, ownThings) || strings.Contains(n, api.KeptEnd) {
			return bad("name of a container", n)
		}
		services[x.Name], names[n] = true, true
		for k, v := range x.Labels {
			if k == "" || reserved(k) || !printable(k) || strings.ContainsRune(v, 0) {
				return bad("label", k)
			}
		}
		for k, v := range x.Env {
			if k == "" || strings.ContainsAny(k, "=\x00\n") || strings.ContainsRune(v, 0) {
				return bad("variable", k)
			}
		}
		for _, h := range x.Hidden {
			if strings.ContainsAny(h, ",") {
				return bad("variable", h)
			}
		}
		for _, f := range x.Files {
			if !path.IsAbs(f.Path) || path.Clean(f.Path) != f.Path || f.Path == "/" || !printable(f.Path) || len(f.Content) > compose.MaxText {
				return bad("file", f.Path)
			}
		}
	}
	for _, n := range s.Networks {
		if !networkRule.MatchString(n.Name) || slices.Contains(builtIn, n.Name) || !n.External && strings.HasPrefix(n.Name, ownThings) {
			return bad("network", n.Name)
		}
		for k := range n.Labels {
			if reserved(k) {
				return bad("label", k)
			}
		}
	}
	for _, v := range s.Volumes {
		if !volumeRule.MatchString(v.Name) || !v.External && strings.HasPrefix(v.Name, ownThings) {
			return bad("volume", v.Name)
		}
		for k := range v.Labels {
			if reserved(k) {
				return bad("label", k)
			}
		}
	}
	return nil
}

// Options of a network that change nothing outside of it.
var netOptions = []string{"com.docker.network.bridge.enable_icc", "com.docker.network.bridge.enable_ip_masquerade", "com.docker.network.driver.mtu"}

// judgeNetworks: the guard knows containers only. A network can show another
// card of the server, or the network of other servers, which is as much as the
// network of the server itself.
func judgeNetworks(s *compose.Stack) []guard.Finding {
	out := []guard.Finding{}
	add := func(n compose.Network, setting, value string) {
		out = append(out, guard.Finding{Rule: guard.HostNetwork, Setting: "networks." + n.Key + "." + setting, Value: value, Others: guard.Refused, Admins: guard.Asks})
	}
	for _, n := range s.Networks {
		if n.External {
			continue
		}
		if n.Driver != "" && n.Driver != "bridge" {
			add(n, "driver", n.Driver)
		}
		for _, k := range sorted(n.Options) {
			if !slices.Contains(netOptions, k) {
				add(n, "driver_opts", k)
			}
		}
	}
	return out
}

// ---- Settings --------------------------------------------------------------------------

// stackBody writes one service as the body of "create a container". old are
// volumes without a name that its former container used, by their place.
func stackBody(in *api.StackIn, x *compose.Service, image string, old map[string]string, podman bool) (raw []byte, err error) {
	s := &in.Stack
	set := func(o obj, k string, v any, on bool) {
		if on {
			o[k] = v
		}
	}
	top, host := obj{"Image": image}, obj{}
	if x.Command != nil {
		top["Cmd"] = *x.Command
	}
	if x.Entrypoint != nil {
		// An empty one removes that of the image; the engine wants it so.
		if top["Entrypoint"] = *x.Entrypoint; len(*x.Entrypoint) == 0 {
			top["Entrypoint"] = []string{""}
		}
	}
	env := []string{}
	for _, k := range sorted(x.Env) {
		env = append(env, k+"="+x.Env[k])
	}
	set(top, "Env", env, len(env) > 0)

	l := obj{}
	for k, v := range x.Labels {
		l[k] = v
	}
	needs := []string{}
	for _, n := range x.Needs {
		when := map[string]string{compose.Started: "service_started", compose.Healthy: "service_healthy", compose.Completed: "service_completed_successfully"}[n.When]
		needs = append(needs, n.Service+":"+when+":false")
	}
	l[composeProject], l[composeService], l[composeNumber], l[composeOnce] = s.Name, x.Name, "1", "False"
	l[composeNeeds], l[composeFolder], l[composeFiles] = strings.Join(needs, ","), in.Folder, strings.Join(in.Files, ",")
	l[composeHash] = "" // that of another program would be wrong here
	l[api.LabelStack], l[api.LabelStackImage] = prints(in, x), x.Image
	top["Labels"] = l

	ports, binds := obj{}, map[string][]obj{}
	for _, p := range x.Expose {
		ports[p] = obj{}
	}
	for _, p := range x.Ports {
		k := strconv.Itoa(p.Inside) + "/" + cmp.Or(p.Protocol, "tcp")
		ports[k] = obj{}
		binds[k] = append(binds[k], obj{"HostIp": p.Address, "HostPort": p.Port})
	}
	set(top, "ExposedPorts", ports, len(ports) > 0)
	set(host, "PortBindings", binds, len(binds) > 0)

	folders := []string{}
	if x.ReadOnly {
		// The engine puts files into a container that cannot be written only
		// where a volume is.
		for _, f := range x.Files {
			if d := path.Dir(f.Path); d != "/" && !slices.Contains(folders, d) && !slices.ContainsFunc(x.Mounts, func(m compose.Mount) bool { return m.Kind != compose.Tmpfs && m.Target == d }) {
				folders = append(folders, d)
			}
		}
	}
	l[labelFolders] = strings.Join(folders, ",")
	mounts := []obj{}
	at := map[string]bool{}
	for _, m := range x.Mounts {
		o := obj{"Type": m.Kind, "Target": m.Target, "ReadOnly": m.ReadOnly}
		at[m.Target] = true
		switch m.Kind {
		case compose.Bind:
			o["Source"] = m.Source
			bo := obj{"CreateMountpoint": true}
			set(bo, "Propagation", m.Propagation, m.Propagation != "")
			o["BindOptions"] = bo
		case compose.Named:
			if m.Source != "" {
				v := s.Volume(m.Source)
				if v == nil {
					return nil, fault.Invalid("stack", "This volume is not declared: "+m.Source+".")
				}
				o["Source"] = v.Name
			} else if n := old[m.Target]; n != "" {
				o["Source"] = n
			}
			o["VolumeOptions"] = obj{"NoCopy": m.NoCopy}
		case compose.Tmpfs:
			to := obj{}
			set(to, "SizeBytes", m.Size, m.Size > 0)
			set(to, "Mode", m.Mode, m.Mode > 0)
			o["TmpfsOptions"] = to
		default:
			return nil, fault.Invalid("stack", "This kind of storage is not known.")
		}
		mounts = append(mounts, o)
	}
	for _, t := range sorted(old) { // folders of the image that hold data
		if !at[t] {
			mounts = append(mounts, obj{"Type": compose.Named, "Source": old[t], "Target": t})
		}
	}
	for _, d := range folders {
		mounts = append(mounts, obj{"Type": compose.Named, "Target": d})
	}
	set(host, "Mounts", mounts, len(mounts) > 0)

	// A word about another service means its container.
	of := func(mode string) (string, error) {
		n, ok := strings.CutPrefix(mode, "service:")
		if !ok {
			return mode, nil
		}
		y := s.Service(n)
		if y == nil {
			return "", fault.Invalid("stack", "This service does not exist: "+short(n)+".")
		}
		return "container:" + s.ContainerName(y), nil
	}
	for k, v := range map[string]string{"NetworkMode": x.NetworkMode, "PidMode": x.PidMode, "IpcMode": x.IpcMode, "UTSMode": x.UTSMode, "UsernsMode": x.UsernsMode} {
		if v, err = of(v); err != nil {
			return nil, err
		}
		set(host, k, v, v != "")
	}
	if x.NetworkMode == "" {
		ends := obj{}
		for i, a := range x.Networks {
			n := s.Network(a.Network)
			if n == nil {
				return nil, fault.Invalid("stack", "This network is not declared: "+a.Network+".")
			}
			if i == 0 {
				host["NetworkMode"] = n.Name
			}
			names := []string{x.Name}
			for _, y := range a.Aliases {
				if !slices.Contains(names, y) {
					names = append(names, y)
				}
			}
			end := obj{"Aliases": names}
			if a.IPv4 != "" || a.IPv6 != "" {
				o := obj{}
				set(o, "IPv4Address", a.IPv4, a.IPv4 != "")
				set(o, "IPv6Address", a.IPv6, a.IPv6 != "")
				end["IPAMConfig"] = o
			}
			ends[n.Name] = end
		}
		if len(ends) > 0 {
			top["NetworkingConfig"] = obj{"EndpointsConfig": ends}
		} else {
			host["NetworkMode"] = "none" // the file says: no networks
		}
	}
	if h := x.Health; h != nil {
		if h.Off {
			top["Healthcheck"] = obj{"Test": []string{"NONE"}}
		} else {
			o := obj{}
			set(o, "Test", h.Test, len(h.Test) > 0)
			for k, v := range map[string]int64{"Interval": h.IntervalMs, "Timeout": h.TimeoutMs, "StartPeriod": h.PeriodMs, "StartInterval": h.FirstMs} {
				set(o, k, v*1e6, v > 0 && (k != "StartInterval" || !podman))
			}
			set(o, "Retries", h.Retries, h.Retries > 0)
			top["Healthcheck"] = o
		}
	}
	host["RestartPolicy"] = obj{"Name": cmp.Or(x.Restart, "no"), "MaximumRetryCount": x.Retries}

	set(top, "User", x.User, x.User != "")
	set(top, "WorkingDir", x.WorkingDir, x.WorkingDir != "")
	set(top, "Hostname", x.Hostname, x.Hostname != "")
	set(top, "Domainname", x.Domainname, x.Domainname != "")
	set(top, "Tty", true, x.TTY)
	set(top, "OpenStdin", true, x.Stdin)
	set(top, "StopSignal", x.StopSignal, x.StopSignal != "")
	if x.StopSec != nil {
		top["StopTimeout"] = *x.StopSec
	}
	if x.Init != nil {
		host["Init"] = *x.Init
	}
	set(host, "ReadonlyRootfs", true, x.ReadOnly)
	set(host, "ExtraHosts", x.ExtraHosts, len(x.ExtraHosts) > 0)
	set(host, "Dns", x.DNS, len(x.DNS) > 0)
	set(host, "DnsSearch", x.DNSSearch, len(x.DNSSearch) > 0)
	set(host, "DnsOptions", x.DNSOptions, len(x.DNSOptions) > 0)
	if x.Logging != nil {
		host["LogConfig"] = obj{"Type": cmp.Or(x.Logging.Driver, "json-file"), "Config": x.Logging.Options}
	} else {
		host["LogConfig"] = logBody(10, podman) // CTR-04: a log never fills the disk
	}
	set(host, "Sysctls", x.Sysctls, len(x.Sysctls) > 0)
	if len(x.Ulimits) > 0 {
		u := []obj{}
		for _, y := range x.Ulimits {
			u = append(u, obj{"Name": y.Name, "Soft": y.Soft, "Hard": y.Hard})
		}
		host["Ulimits"] = u
	}
	set(host, "GroupAdd", x.Groups, len(x.Groups) > 0)
	set(host, "Memory", x.Memory, x.Memory > 0)
	set(host, "MemoryReservation", x.MemoryLeast, x.MemoryLeast > 0)
	set(host, "MemorySwap", x.MemorySwap, x.MemorySwap != 0)
	set(host, "ShmSize", x.ShmSize, x.ShmSize > 0)
	set(host, "NanoCpus", cores(x.CPUs), x.CPUs > 0)
	set(host, "CpuShares", x.CPUShares, x.CPUShares > 0)
	set(host, "CpusetCpus", x.CPUSet, x.CPUSet != "")
	set(host, "PidsLimit", x.Pids, x.Pids != 0)
	set(host, "OomScoreAdj", x.OOMScore, x.OOMScore != 0)
	if x.GPUs != nil {
		host["DeviceRequests"] = []obj{{"Driver": "", "Count": *x.GPUs, "Capabilities": [][]string{{"gpu"}}}}
	}
	set(host, "Privileged", true, x.Privileged)
	set(host, "CapAdd", x.CapAdd, len(x.CapAdd) > 0)
	set(host, "CapDrop", x.CapDrop, len(x.CapDrop) > 0)
	set(host, "SecurityOpt", x.Security, len(x.Security) > 0)
	if len(x.Devices) > 0 {
		d := []obj{}
		for _, y := range x.Devices {
			d = append(d, obj{"PathOnHost": y.Host, "PathInContainer": y.Inside, "CgroupPermissions": y.Rights})
		}
		host["Devices"] = d
	}
	set(host, "CgroupParent", x.Cgroup, x.Cgroup != "")
	set(host, "Runtime", x.Runtime, x.Runtime != "")

	top["HostConfig"] = host
	if raw, err = json.Marshal(top); err != nil {
		return nil, err
	}
	if raw, err = guard.Tighten(raw, "", in.Who.Admin); err != nil {
		return nil, err
	}
	if top, err = loose(raw); err != nil {
		return nil, err
	}
	// The rule for restarts is that of the file: Core ends restarts that come
	// again and again (CTR-11).
	top["HostConfig"].(obj)["RestartPolicy"] = policy(cmp.Or(map[string]string{"no": api.RestartNever, "on-failure": api.RestartFailure}[x.Restart], x.Restart, api.RestartNever), x.Retries)
	marks(top, in.Owner, x.Hidden, true)
	return json.Marshal(top)
}

func sum(key string, v ...[]byte) string {
	h := hmac.New(sha256.New, []byte(key))
	for _, b := range v {
		h.Write(b)
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// prints are short fingerprints of each setting of a service. Without the key
// nobody can find out a value by trying.
func prints(in *api.StackIn, x *compose.Service) string {
	raw, _ := json.Marshal(x)
	m := map[string]json.RawMessage{}
	_ = json.Unmarshal(raw, &m)
	for _, k := range []string{"name", "image", "pull", "build", "platform"} {
		delete(m, k)
	}
	var names []string // what the keys mean at the engine
	for _, y := range x.Mounts {
		if v := in.Stack.Volume(y.Source); v != nil && y.Kind == compose.Named {
			names = append(names, v.Name)
		}
	}
	for _, y := range x.Networks {
		if n := in.Stack.Network(y.Network); n != nil {
			names = append(names, n.Name)
		}
	}
	m["names"], _ = json.Marshal(names)
	out := []string{}
	for _, k := range sorted(m) {
		out = append(out, k+"="+sum(in.Key, []byte(x.Name), []byte(k), m[k])[:12])
	}
	return strings.Join(out, ",")
}

// changedFields compares two of them.
func changedFields(a, b string) []string {
	read := func(s string) map[string]string {
		m := map[string]string{}
		for _, f := range strings.Split(s, ",") {
			if k, v, ok := strings.Cut(f, "="); ok {
				m[k] = v
			}
		}
		return m
	}
	x, y, out := read(a), read(b), []string{}
	for k, v := range x {
		if y[k] != v {
			out = append(out, k)
		}
	}
	for k := range y {
		if _, ok := x[k]; !ok {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// seal is a fingerprint of a container as it is. If it differs the next time,
// somebody has changed the container in between.
func seal(key string, raw json.RawMessage) (settings, networks string) {
	var x struct {
		Config, HostConfig map[string]any
		NetworkSettings    struct{ Networks map[string]any }
	}
	if json.Unmarshal(raw, &x) != nil {
		return "", ""
	}
	delete(x.Config, "Hostname") // the engine makes one up
	a, _ := json.Marshal(withoutEmpty(x.Config))
	b, _ := json.Marshal(withoutEmpty(x.HostConfig))
	n, _ := json.Marshal(sorted(x.NetworkSettings.Networks))
	return sum(key, a, b)[:24], sum(key, n)[:12]
}

// withoutEmpty leaves out what says nothing, which newer engines add.
func withoutEmpty(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, y := range x {
			if y = withoutEmpty(y); y != nil {
				out[k] = y
			}
		}
		if len(out) > 0 {
			return out
		}
		return nil
	case []any:
		if len(x) == 0 {
			return nil
		}
		return x
	case string:
		if x != "" {
			return x
		}
	case bool:
		if x {
			return x
		}
	case float64:
		if x != 0 {
			return x
		}
	}
	return nil
}

// ---- What has to be done -----------------------------------------------------------------

type stackPart struct {
	api.Part
	x     *compose.Service
	old   *body
	raw   json.RawMessage
	img   *imageSays
	name  string // of the image, for the engine
	bare  map[string]string
	body  []byte
	found []guard.Finding
}

type stackWork struct {
	plan  api.StackPlan
	parts []*stackPart
	gone  []*stackPart // containers without a service
	rows  []networkRow
}

func (e *engine) stackWork(ctx context.Context, in *api.StackIn) (w *stackWork, err error) {
	s := &in.Stack
	w = &stackWork{plan: api.StackPlan{Parts: []api.Part{}, Networks: []string{}, Volumes: []string{}, Taken: []string{}}}
	crew, err := e.crew(ctx, false)
	if err != nil {
		return nil, err
	}
	sc := e.scene(ctx, in.Rules)
	mine := guard.Group{Known: true, Project: in.Rules.Same(s.Name)}
	nets, vols, cons := copied(sc.networks()), copied(sc.volumes()), copied(sc.containers())

	// Networks and volumes of the file.
	if w.rows, err = e.networkRows(ctx); err != nil {
		return nil, err
	}
	for _, n := range s.Networks {
		g, have := nets[n.Name]
		switch {
		case n.External && !have:
			return nil, fault.New(404, "CTR-NETWORK-ABSENT", "The network “"+n.Name+"” does not exist. The file says that somebody else makes it.", "Create it first, or remove “external” from the file.").With("name", n.Name)
		case n.External:
		case !have:
			w.plan.Networks = append(w.plan.Networks, n.Name)
			g = mine
			g.Driver = cmp.Or(n.Driver, "bridge")
			nets[n.Name] = g
		case g.Project != mine.Project:
			w.plan.Taken = append(w.plan.Taken, "network "+n.Name)
		}
	}
	for _, v := range s.Volumes {
		g, have := vols[v.Name]
		switch {
		case v.External && !have:
			return nil, fault.New(404, "CTR-VOLUME-GONE", "The volume “"+v.Name+"” does not exist. The file says that somebody else makes it.", "Create it first, or remove “external” from the file.").With("name", v.Name)
		case v.External:
		case !have:
			w.plan.Volumes = append(w.plan.Volumes, v.Name)
			g = mine
			g.Driver, g.Options = cmp.Or(v.Driver, "local"), v.Options
			vols[v.Name] = g
		case g.Project != mine.Project:
			w.plan.Taken = append(w.plan.Taken, "volume "+v.Name)
		}
	}

	// Containers that exist, by service. More than one of a service are left
	// over from "--scale"; the first one is the one that goes on.
	have := map[string]crewman{}
	var more []crewman
	foreign := false
	for _, m := range crew {
		if m.Labels[composeProject] != s.Name || m.Labels[composeOnce] == "True" {
			continue
		}
		if t := toolOf(m.Labels); t != "" {
			return nil, fault.New(409, "CTR-OTHER-TOOL", "This stack is managed by "+t+".", "Change it there, so that two programs do not work against each other.").With("tool", t)
		}
		if m.release() != nil {
			continue
		}
		foreign = foreign || m.Labels[api.LabelStack] == ""
		sv := m.Labels[composeService]
		if strings.Contains(m.name(), api.KeptEnd) { // a former one, which its page looks after
			continue
		}
		first, twice := have[sv]
		switch {
		case s.Service(sv) == nil:
			more = append(more, m)
		case !twice:
			have[sv] = m
		case m.Labels[composeNumber] < first.Labels[composeNumber]:
			have[sv], more = m, append(more, first)
		default:
			more = append(more, m)
		}
	}
	w.plan.Adopt = foreign && !in.Known
	for i := range s.Services {
		cons[s.ContainerName(&s.Services[i])] = mine
	}
	sc.networks = func() map[string]guard.Group { return nets }
	sc.volumes = func() map[string]guard.Group { return vols }
	sc.containers = func() map[string]guard.Group { return cons }

	anew := map[string]bool{}
	all := judgeNetworks(s)
	for i := range s.Services {
		x := &s.Services[i]
		if len(in.Only) > 0 && !slices.Contains(in.Only, x.Name) {
			continue
		}
		p := &stackPart{x: x, Part: api.Part{Service: x.Name, Changed: []string{}, Findings: []guard.Finding{}, Image: x.Image}}
		if m, ok := have[x.Name]; ok {
			b, raw, err := e.one(ctx, m.ID)
			if err != nil {
				return nil, e.plainly(err)
			}
			p.old, p.raw = &b, raw
			p.Container, p.Running, p.State = &api.Ref{Engine: in.Engine, ID: b.ID, Name: b.Name}, b.State.Status == "running" || b.State.Status == "restarting", b.State.Status
		}
		for _, m := range crew {
			if m.name() == s.ContainerName(x) && (p.old == nil || m.ID != p.old.ID) && m.Labels[composeProject] != s.Name {
				w.plan.Taken = append(w.plan.Taken, "container "+m.name())
			}
		}
		if err := e.stackImage(ctx, in, p); err != nil {
			return nil, err
		}
		e.decidePart(in, p, anew)
		if p.Action != api.PartKeep && p.Action != api.PartStart {
			anew[x.Name] = true
			if err := p.build(in, e.podman); err != nil {
				return nil, err
			}
			p.judge(sc, in)
			p.Findings = p.found
		} else if p.Action == api.PartStart {
			p.found = sc.judge(*p.old, p.raw)
		}
		all = append(all, p.found...)
		w.parts = append(w.parts, p)
		w.plan.Parts = append(w.plan.Parts, p.Part)
	}
	if len(in.Only) == 0 {
		for _, m := range more {
			b, raw, err := e.one(ctx, m.ID)
			if err != nil {
				continue // gone meanwhile
			}
			p := &stackPart{old: &b, raw: raw, Part: api.Part{Service: m.Labels[composeService], Action: api.PartOrphan, Changed: []string{}, Findings: []guard.Finding{}, Container: &api.Ref{Engine: in.Engine, ID: m.ID, Name: m.name()}, Running: m.State == "running", State: m.State, Image: m.Image, Keeps: []string{}}}
			if in.Orphans {
				p.Action = api.PartRemove
			}
			for _, v := range m.Mounts {
				if v.Type == "volume" {
					p.Keeps = append(p.Keeps, v.Name)
				}
			}
			w.gone = append(w.gone, p)
			w.plan.Parts = append(w.plan.Parts, p.Part)
		}
	}
	w.plan.Mark = guard.Mark(all)
	w.plan.Verdict, _, w.plan.Critical = verdict(all, in.Who, false)
	return w, nil
}

func copied(m map[string]guard.Group) map[string]guard.Group {
	out := make(map[string]guard.Group, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// stackImage finds the image of a part, as far as it is here.
func (e *engine) stackImage(ctx context.Context, in *api.StackIn, p *stackPart) (err error) {
	x := p.x
	ref := in.Images[x.Name]
	if ref == "" {
		ref = x.Image
	}
	if ref == "" || x.Build != nil && in.Images[x.Name] == "" {
		p.Build = true // it gets its image later
		return nil
	}
	if fingerprint.MatchString(ref) {
		if p.img, err = e.says(ctx, ref); absent(err) {
			return fault.New(404, "CTR-IMAGE-ABSENT", "The image of an earlier version of “"+x.Name+"” is no longer on this server.", "Choose another version, or carry out the file as it is now.").With("service", x.Name)
		} else if err != nil {
			return e.plainly(err)
		}
		// Only an image that came under the name in the file, or that NOVA
		// built for a stack, may be used by its fingerprint.
		if stackBuilt(p.img) {
			p.name = ref
			return nil
		}
		name, err := fullName(cmp.Or(x.Image, "scratch"))
		if err != nil {
			return err
		}
		if err := origin(name, in.Rules); err != nil {
			return err
		}
		if nameWithSum(name, p.img) == "" {
			return fault.New(409, "CTR-IMAGE-OTHER", "This image does not belong to “"+x.Name+"”.", "Carry out the file as it is now.").With("service", x.Name)
		}
		p.name = ref
		return nil
	}
	if p.name, err = fullName(ref); err != nil {
		return err
	}
	if p.img, err = e.says(ctx, p.name); absent(err) {
		p.img, err = nil, nil
	}
	p.Fetch = !strings.HasPrefix(p.name, "docker.io/"+stackImages) && x.Pull != "never" && (p.img == nil || in.Pull || x.Pull == "always")
	return e.plainly(err)
}

func stackBuilt(i *imageSays) bool {
	return slices.ContainsFunc(i.RepoTags, func(t string) bool { return strings.HasPrefix(ownTag(t), stackImages) })
}

// decidePart compares what the file says with the container.
func (e *engine) decidePart(in *api.StackIn, p *stackPart, anew map[string]bool) {
	x, was := p.x, in.Seals[p.x.Name]
	if p.old == nil {
		p.Action = api.PartCreate
		if was != "" {
			p.ByHand, p.How = true, "gone"
		}
		return
	}
	if p.Foreign = p.old.Config.Labels[api.LabelStack] == ""; !p.Foreign && was != "" {
		a, b := seal(in.Key, p.raw)
		wa, wb, _ := strings.Cut(was, ".")
		switch {
		case a != wa:
			p.ByHand, p.How = true, "settings"
		case b != wb:
			p.ByHand, p.How = true, "networks"
		}
	}
	p.Changed = changedFields(p.old.Config.Labels[api.LabelStack], prints(in, x))
	// The other containers of this one's network or programs are new.
	with := false
	for _, m := range []string{x.NetworkMode, x.PidMode, x.IpcMode} {
		n, ok := strings.CutPrefix(m, "service:")
		with = with || ok && anew[n]
	}
	old := p.old.Image
	if identity.MatchString(old) {
		old = "sha256:" + old
	}
	switch {
	case p.Foreign:
		p.Action, p.Changed = api.PartSettings, []string{}
	case len(p.Changed) > 0 || p.ByHand || with:
		p.Action = api.PartSettings
	case p.img != nil && p.img.ID != old, p.img == nil && (p.Fetch || p.Build):
		p.Action = api.PartImage
	case in.All:
		p.Action = api.PartAgain
	case !p.Running && !(x.Restart == "" && p.old.State.Status == "exited" && p.old.State.ExitCode == 0):
		p.Action = api.PartStart
	default:
		p.Action = api.PartKeep // a job that did its work is not repeated
	}
}

// build writes the body.
func (p *stackPart) build(in *api.StackIn, podman bool) (err error) {
	p.bare = map[string]string{}
	if p.old != nil {
		fill := strings.Split(p.old.Config.Labels[labelFolders], ",")
		for _, m := range p.old.Mounts {
			if m.Type == "volume" && identity.MatchString(m.Name) && !slices.Contains(fill, m.Destination) {
				p.bare[m.Destination] = m.Name
			}
		}
	}
	name := p.name
	if name == "" {
		name = "docker.io/" + stackImages + in.Stack.Name + "-" + p.x.Name
	}
	p.body, err = stackBody(in, p.x, name, p.bare, podman)
	return err
}

func (p *stackPart) judge(sc *scene, in *api.StackIn) {
	img := p.img
	if img == nil {
		img = &imageSays{}
	}
	i := *img
	if p.name == "" || fingerprint.MatchString(p.name) || stackBuilt(img) && strings.Contains(p.name, "/"+stackImages) {
		// stackImage looked at the origin; the name alone does not show it.
		i.RepoTags = append(slices.Clone(i.RepoTags), ownImages+"stack")
	}
	own := []string{}
	for _, n := range p.bare {
		own = append(own, n)
	}
	p.found = sc.wantedOf(p.body, &i, in.Stack.Name, in.Owner, own)
	if p.img == nil { // nobody knows yet who works inside
		p.found = slices.DeleteFunc(p.found, func(f guard.Finding) bool { return f.Rule == guard.RootInside })
	}
	for i := range p.found {
		p.found[i].Setting = p.x.Name + ": " + p.found[i].Setting
	}
}

func (b *broker) stackPlan(c *ops.Call, in api.StackIn) (out api.StackPlan, err error) {
	if err := checkStack(&in); err != nil {
		return out, err
	}
	e, err := b.writable(c, in.Engine)
	if err != nil {
		return out, err
	}
	w, err := e.stackWork(c, &in)
	if err != nil {
		return out, err
	}
	return w.plan, nil
}

// ---- Carrying out ---------------------------------------------------------------------------

func (b *broker) stackApply(c *ops.Call, in api.StackIn, s *rpc.Stream) error {
	if err := checkStack(&in); err != nil {
		return err
	}
	e, err := b.writable(c, in.Engine)
	if err != nil {
		return err
	}
	done, err := b.turns.take(c, "stack:"+in.Stack.Name)
	if err != nil {
		return err
	}
	defer done()
	ctx, cancel := context.WithTimeout(c, stackLimit)
	defer cancel()
	w, err := e.stackWork(ctx, &in)
	if err != nil {
		return err
	}
	if err := w.allowed(&in); err != nil {
		return err
	}
	for _, p := range w.parts {
		if p.Build {
			return fault.New(409, "CTR-STACK-BUILD", "The image of “"+p.Service+"” was not built.", "Build it first.").With("service", p.Service)
		}
	}
	// First everything that can fail without touching what runs.
	if fetched, err := b.stackFetch(ctx, e, &in, w, s); err != nil {
		return err
	} else if fetched {
		pulled := in
		pulled.Pull = false
		for i := range pulled.Stack.Services {
			if pulled.Stack.Services[i].Pull == "always" {
				pulled.Stack.Services[i].Pull = ""
			}
		}
		if w, err = e.stackWork(ctx, &pulled); err != nil {
			return err
		}
		if err := w.allowed(&in); err != nil {
			return err
		}
	}
	r := &stackRun{e: e, in: &in, w: w, s: s, done: map[string]*api.PartDone{}, hide: stackHides(&in.Stack)}
	if err := r.things(ctx); err != nil {
		return err
	}
	for _, p := range w.gone {
		if p.Action == api.PartRemove {
			r.remove(ctx, p)
		}
	}
	for _, p := range w.parts {
		r.part(ctx, p)
	}
	r.settle(ctx)
	if err := c.Err(); err != nil {
		return err // the parts stay as they are; the next plan tells
	}
	return s.Send(api.StackNews{Over: &api.StackDone{Parts: r.all(ctx)}})
}

func (w *stackWork) allowed(in *api.StackIn) error {
	if len(w.plan.Taken) > 0 {
		kind, name, _ := strings.Cut(w.plan.Taken[0], " ")
		return fault.New(409, "CTR-STACK-TAKEN", "The "+kind+" “"+name+"” exists already and does not belong to this stack.", "Give the "+kind+" another name in the file, or remove the one that exists.").With("taken", w.plan.Taken)
	}
	if w.plan.Adopt {
		return fault.New(409, "CTR-STACK-FOREIGN", "Containers of this stack were started by another program.", "Confirm that NOVA may take over the stack.").With("name", in.Stack.Name)
	}
	all := judgeNetworks(&in.Stack)
	for _, p := range w.parts {
		all = append(all, p.found...)
	}
	if w.plan.Critical && in.Mark != w.plan.Mark {
		// A dangerous setting was confirmed for what was seen, nothing else.
		in.Who.Critical = false
	}
	return decide(all, in.Who)
}

func stackHides(s *compose.Stack) *redact.Redactor {
	p := redact.NewPrints()
	for _, x := range s.Services {
		for k, v := range x.Env {
			if slices.Contains(x.Hidden, k) || redact.SecretName(k) {
				addSecret(p, k, v)
			}
		}
		for _, f := range x.Files {
			if f.Secret {
				addSecret(p, path.Base(f.Path), f.Content)
			}
		}
	}
	return redact.New(nil, *p)
}

func (b *broker) stackFetch(ctx context.Context, e *engine, in *api.StackIn, w *stackWork, s *rpc.Stream) (any bool, err error) {
	seen := map[string]bool{}
	for _, p := range w.parts {
		if !p.Fetch || seen[p.name] {
			continue
		}
		seen[p.name], any = true, true
		reg, _ := guard.ImageName(p.name)
		var l *api.Login
		if i := slices.IndexFunc(in.Logins, func(l api.Login) bool { return l.Registry == reg }); i >= 0 {
			l = &in.Logins[i]
		}
		free, err := b.turns.take(ctx, "fetch")
		if err != nil {
			return any, err
		}
		_ = s.Send(api.StackNews{Service: p.Service, Step: "fetch"})
		_, err = e.bring(ctx, p.name, p.x.Platform, l, in.Rules, func(x api.PullStep) error {
			return s.Send(api.StackNews{Service: p.Service, Step: "fetch", Done: x.Done, Total: x.Total})
		})
		free()
		if err != nil {
			if p.img != nil && ctx.Err() == nil && in.Pull { // no newer one today; the one here goes on
				continue
			}
			return any, fault.From(err).With("service", p.Service)
		}
	}
	return any, nil
}

type stackRun struct {
	e    *engine
	in   *api.StackIn
	w    *stackWork
	s    *rpc.Stream
	done map[string]*api.PartDone
	gone []api.PartDone
	hide *redact.Redactor
}

func (r *stackRun) say(p *stackPart, step string) {
	_ = r.s.Send(api.StackNews{Service: p.Service, Step: step})
}

// things makes networks and volumes.
func (r *stackRun) things(ctx context.Context) error {
	for _, n := range r.in.Stack.Networks {
		if !slices.Contains(r.w.plan.Networks, n.Name) {
			continue
		}
		l := map[string]string{}
		for k, v := range n.Labels {
			l[k] = v
		}
		l[composeProject], l[composeNet], l[api.LabelProject] = r.in.Stack.Name, n.Key, r.in.Owner
		top := obj{"Name": n.Name, "Driver": cmp.Or(n.Driver, "bridge"), "Internal": n.Internal, "Options": n.Options, "Labels": l}
		if n.IPv6 {
			top["EnableIPv6"] = true
		}
		var ranges []obj
		for _, x := range n.Ranges {
			if x.Subnet == "" {
				continue
			}
			p, err := checkRange(x.Subnet, r.w.rows, append(ownRanges(), r.in.Used...))
			if err != nil {
				return err
			}
			o := obj{"Subnet": p.String()}
			for k, v := range map[string]string{"Gateway": x.Gateway, "IPRange": x.Part} {
				if v != "" {
					o[k] = v
				}
			}
			ranges = append(ranges, o)
		}
		if len(ranges) > 0 {
			top["IPAM"] = obj{"Driver": "default", "Config": ranges}
		}
		if _, err := r.e.createNetwork(ctx, top); err != nil {
			return err
		}
	}
	for _, v := range r.in.Stack.Volumes {
		if !slices.Contains(r.w.plan.Volumes, v.Name) {
			continue
		}
		l := map[string]string{}
		for k, x := range v.Labels {
			l[k] = x
		}
		l[composeProject], l[composeVolume], l[api.LabelProject] = r.in.Stack.Name, v.Key, r.in.Owner
		raw, _ := json.Marshal(obj{"Name": v.Name, "Driver": cmp.Or(v.Driver, "local"), "DriverOpts": v.Options, "Labels": l})
		if err := r.e.ask(ctx, http.MethodPost, "/volumes/create", nil, raw, nil); err != nil {
			return r.e.plainly(err)
		}
	}
	return nil
}

func (r *stackRun) remove(ctx context.Context, p *stackPart) {
	d := api.PartDone{Service: p.Service, Action: api.PartRemove, State: "removed"}
	if p.old.State.Status == "running" {
		_ = r.e.halt(ctx, *p.old)
	}
	if err := r.e.discardKeeping(ctx, p.old.ID); err != nil {
		d.State, d.Code = "failed", fault.From(r.e.plainly(err)).Code
	}
	r.gone = append(r.gone, d)
	r.say(p, d.State)
}

// part carries out one service. A failure is noted and ends nothing else
// (CTR-21-E3).
func (r *stackRun) part(ctx context.Context, p *stackPart) {
	d := &api.PartDone{Service: p.Service, Action: p.Action, Container: p.Container, State: "running"}
	r.done[p.Service] = d
	for _, n := range p.x.Needs {
		if len(r.in.Only) > 0 && !slices.Contains(r.in.Only, n.Service) || p.Action == api.PartKeep {
			continue
		}
		y := r.done[n.Service]
		if y == nil {
			continue
		}
		if n.When != compose.Started && y.State == "running" {
			r.say(p, "wait")
			r.await(ctx, y, n.When == compose.Completed)
		}
		good := y.State == "healthy" || y.State == "finished" || y.State == "running" && n.When == compose.Started
		if !good && !n.Optional {
			d.State, d.Detail = "waiting", n.Service
			if p.old != nil {
				d.State = "kept"
			}
			r.say(p, d.State)
			return
		}
	}
	if ctx.Err() != nil {
		d.State = "waiting"
		return
	}
	var err error
	switch p.Action {
	case api.PartKeep:
		if h := p.old.State.Health; !p.Running {
			d.State = "finished"
		} else if h != nil && (h.Status == "healthy" || h.Status == "unhealthy") {
			d.State = h.Status
		}
		return
	case api.PartStart:
		r.say(p, "start")
		if p.old.State.Status == "paused" {
			err = r.e.post(ctx, "/containers/"+p.old.ID+"/unpause", nil)
		} else {
			err = r.e.post(ctx, "/containers/"+p.old.ID+"/start", nil)
		}
	default:
		err = r.exchange(ctx, p, d)
	}
	if err != nil {
		f := fault.From(r.e.unmade(err, r.hide, r.in.Stack.ContainerName(p.x)))
		if d.State != "kept" {
			d.State = "failed"
		}
		d.Code, d.Detail = f.Code, strings.TrimSpace(f.Message+" "+f.Detail)
		r.say(p, "failed")
	}
}

// exchange makes the new container. The old one waits under another name until
// the new one has started, and comes back if it does not.
func (r *stackRun) exchange(ctx context.Context, p *stackPart, d *api.PartDone) (err error) {
	e, name := r.e, r.in.Stack.ContainerName(p.x)
	r.say(p, "create")
	old := p.old
	rule := api.Restart{}
	if old != nil {
		rule = policyOf(p.raw)
		if err := e.aside(ctx, *old, old.Name+api.KeptEnd+"stack"); err != nil {
			_ = e.back(context.WithoutCancel(ctx), old.ID, old.Name, rule, p.Running)
			d.State = "kept"
			return err
		}
	}
	id, err := e.create(ctx, name, p.body)
	if err == nil {
		d.Container = &api.Ref{Engine: r.in.Engine, ID: id, Name: name}
		if err = e.give(ctx, id, p.x); err == nil {
			r.say(p, "start")
			err = e.post(ctx, "/containers/"+id+"/start", nil)
		}
	}
	if err != nil {
		if id != "" {
			// With its new volumes without a name. Those that came from the old
			// one are still held by it, so the engine leaves them.
			_ = e.discard(ctx, id)
		}
		if d.Container = nil; old != nil {
			d.Container = p.Container
			if e.back(context.WithoutCancel(ctx), old.ID, old.Name, rule, p.Running) == nil {
				d.State = "kept"
			}
		}
		return err
	}
	if p.img != nil {
		d.ImageID = p.img.ID
		if p.x.Image != "" {
			if n, err := fullName(p.x.Image); err == nil {
				d.Digest = nameWithSum(n, p.img)
			}
		}
	}
	if old == nil {
		return nil
	}
	fill := strings.Split(old.Config.Labels[labelFolders], ",")
	if err := e.discardKeeping(ctx, old.ID); err != nil {
		return nil //nolint:nilerr // it stays beside the new one, stopped; the next look names it
	}
	for _, m := range old.Mounts { // files that NOVA had put in, secrets among them
		if m.Type == "volume" && identity.MatchString(m.Name) && slices.Contains(fill, m.Destination) {
			_ = e.drop(ctx, "/volumes/"+m.Name, nil)
		}
	}
	return nil
}

// give puts small files into a container before it starts. They never lie on
// the server as files of their own.
func (e *engine) give(ctx context.Context, id string, x *compose.Service) error {
	// A container that cannot be written takes files only in its volumes, and
	// only if the place is named exactly.
	by := map[string][]compose.Given{}
	for _, f := range x.Files {
		d := "/"
		if x.ReadOnly {
			d = path.Dir(f.Path)
		}
		by[d] = append(by[d], f)
	}
	for _, d := range sorted(by) {
		var b bytes.Buffer
		t := tar.NewWriter(&b)
		for _, f := range by[d] {
			err := t.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: strings.TrimPrefix(strings.TrimPrefix(f.Path, d), "/"), Size: int64(len(f.Content)), Mode: int64(f.Mode & 0o777), Uid: f.UID, Gid: f.GID, ModTime: time.Now()})
			if err == nil {
				_, err = t.Write([]byte(f.Content))
			}
			if err != nil {
				return err
			}
		}
		if err := t.Close(); err != nil {
			return err
		}
		if err := e.put(ctx, "/containers/"+id+"/archive", url.Values{"path": {d}}, b.Bytes()); err != nil {
			return err
		}
	}
	return nil
}

// await looks at a part until it is healthy, or has ended.
func (r *stackRun) await(ctx context.Context, d *api.PartDone, end bool) {
	if d.Container == nil || d.State != "running" {
		return
	}
	begin, limit := time.Now(), longHealth
	if end {
		limit = stackLimit
	}
	for {
		x, _, err := r.e.one(ctx, d.Container.ID)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			d.State, d.Code = "failed", "CTR-06-E1"
			return
		}
		h := ""
		if x.State.Health != nil && x.State.Health.Status != "none" {
			h = x.State.Health.Status
		}
		switch s := x.State.Status; {
		case s == "exited" && x.State.ExitCode == 0 && (x.HostConfig.RestartPolicy.Name == "no" || x.HostConfig.RestartPolicy.Name == "" || x.HostConfig.RestartPolicy.Name == "on-failure"):
			d.State = "finished"
		case s != "running", x.RestartCount > 0 && h != "healthy":
			d.State, d.Code, d.Exit = "failed", "CTR-21-E3", x.State.ExitCode
			d.Detail = r.hide.Text(strings.Join(last(r.e.lastLines(ctx, x), 20), "\n"))
		case h == "healthy" && !end:
			d.State = "healthy"
		case h == "unhealthy" && !end:
			d.State, d.Code = "unhealthy", "CTR-21-E3"
			d.Detail = r.hide.Text(strings.Join(last(r.e.lastLines(ctx, x), 20), "\n"))
		case h == "" && !end && time.Since(begin) > calm:
			return // runs, and has no check
		}
		if d.State != "running" {
			return
		}
		if time.Since(begin) > limit {
			d.State, d.Code = "unhealthy", "CTR-21-E3"
			return
		}
		select {
		case <-ctx.Done():
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func last(l []string, n int) []string { return l[max(len(l)-n, 0):] }

// settle waits for everything that was started.
func (r *stackRun) settle(ctx context.Context) {
	for _, p := range r.w.parts {
		d := r.done[p.Service]
		if p.Action != api.PartKeep {
			r.await(ctx, d, false)
		}
		switch d.State {
		case "failed", "unhealthy":
			r.say(p, "failed")
		case "running", "healthy", "finished":
			r.say(p, "ready")
		}
	}
}

func (r *stackRun) all(ctx context.Context) []api.PartDone {
	out := slices.Clone(r.gone)
	if out == nil {
		out = []api.PartDone{}
	}
	for _, p := range r.w.parts {
		d := *r.done[p.Service]
		if d.Container != nil {
			if x, raw, err := r.e.one(ctx, d.Container.ID); err == nil {
				a, b := seal(r.in.Key, raw)
				d.Seal = a + "." + b
				if d.ImageID == "" {
					if d.ImageID = x.Image; identity.MatchString(d.ImageID) {
						d.ImageID = "sha256:" + d.ImageID
					}
				}
			}
		}
		out = append(out, d)
	}
	return out
}

// ---- Removing ----------------------------------------------------------------------------------

func (b *broker) stackRemove(c *ops.Call, in api.StackRemoveIn) (out api.StackRemoved, err error) {
	out = api.StackRemoved{Containers: []string{}, Networks: []string{}, Volumes: []string{}, Kept: []string{}, Failed: map[string]string{}}
	if !compose.NameRule.MatchString(in.Name) {
		return out, fault.Invalid("name", "This is not the name of a stack.")
	}
	e, err := b.writable(c, in.Engine)
	if err != nil {
		return out, err
	}
	done, err := b.turns.take(c, "stack:"+in.Name)
	if err != nil {
		return out, err
	}
	defer done()
	crew, err := e.crew(c, false)
	if err != nil {
		return out, err
	}
	rows, err := e.volumeRows(c)
	if err != nil {
		return out, err
	}
	held := map[string]bool{}
	var l []crewman
	for _, m := range crew {
		if m.Labels[composeProject] != in.Name {
			continue
		}
		if t := toolOf(m.Labels); t != "" {
			return out, fault.New(409, "CTR-OTHER-TOOL", "This stack is managed by "+t+".", "Remove it there.").With("tool", t)
		}
		if m.release() != nil {
			continue
		}
		l = append(l, m)
		for _, v := range m.Mounts {
			if v.Type == "volume" {
				held[v.Name] = true
			}
		}
	}
	for _, v := range rows {
		if v.Labels[composeProject] == in.Name && v.release() == nil {
			held[v.Name] = true
		}
	}
	for _, v := range in.Volumes {
		if !held[v] {
			return out, fault.Invalid("volumes", "The volume “"+short(v)+"” does not belong to this stack.")
		}
	}
	// The youngest first: it was started last because it needs the others.
	slices.SortFunc(l, func(a, b crewman) int { return cmp.Compare(b.Created, a.Created) })
	failed := func(name string, err error) { out.Failed[name] = fault.From(e.plainly(err)).Message }
	for _, m := range l {
		x, _, err := e.one(c, m.ID)
		if absent(err) {
			continue
		}
		if err == nil && (x.State.Status == "running" || x.State.Status == "restarting" || x.State.Status == "paused") {
			err = e.halt(c, x)
		}
		if err == nil {
			err = e.discardKeeping(c, m.ID)
		}
		if err != nil {
			if c.Err() != nil {
				return out, c.Err()
			}
			failed(m.name(), err)
			continue
		}
		out.Containers = append(out.Containers, m.name())
	}
	nets, err := e.networkRows(c)
	if err != nil {
		return out, err
	}
	for _, n := range nets {
		if n.Labels[composeProject] != in.Name || slices.Contains(builtIn, n.Name) || n.release() != nil {
			continue
		}
		if err := e.dropNetwork(c, in.Engine, n); err != nil {
			failed(n.Name, err)
			continue
		}
		out.Networks = append(out.Networks, n.Name)
	}
	for _, v := range sorted(held) {
		if !slices.Contains(in.Volumes, v) {
			out.Kept = append(out.Kept, v)
			continue
		}
		if err := b.dropVolume(c, e, in.Engine, v); err != nil {
			failed(v, err)
			out.Kept = append(out.Kept, v)
			continue
		}
		out.Volumes = append(out.Volumes, v)
	}
	return out, c.Err()
}
