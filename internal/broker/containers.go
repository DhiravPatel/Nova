package broker

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/guard"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/redact"
)

// body is what the engine tells about one container, as far as NOVA shows it.
type body struct {
	ID, Name, Image, Path string
	Created               string
	Args                  []string
	RestartCount          int
	State                 struct {
		Status, Error, StartedAt, FinishedAt string
		ExitCode                             int
		OOMKilled                            bool
		Health                               *struct {
			Status        string
			FailingStreak int
			Log           []struct {
				Start    string
				ExitCode int
				Output   string
			}
		}
	}
	Config struct {
		User, WorkingDir, Image, Hostname, StopSignal string
		StopTimeout                                   *int
		Tty                                           bool
		Env                                           []string
		Labels                                        map[string]string
		Healthcheck                                   *healthcheck
		ExposedPorts                                  map[string]struct{}
	}
	HostConfig struct {
		Memory, NanoCpus int64
		PidsLimit        *int64
		RestartPolicy    struct{ Name string }
		LogConfig        struct {
			Type   string
			Config map[string]string
		}
		PortBindings map[string][]struct{ HostIp, HostPort string } //nolint:revive // the engine's spelling
		NetworkMode  string
	}
	Mounts []struct {
		Type, Name, Source, Destination string
		RW                              bool
	}
	NetworkSettings struct {
		Ports    map[string][]struct{ HostIp, HostPort string } //nolint:revive // the engine's spelling
		Networks map[string]struct {
			IPAddress, GlobalIPv6Address string
			Aliases                      []string
		}
	}
}

// one reads a container and keeps the exact words for the guard.
func (e *engine) one(ctx context.Context, id string) (b body, raw json.RawMessage, err error) {
	if err = valid(id); err != nil {
		return
	}
	if err = e.read(ctx, "/containers/"+id+"/json", nil, &raw); err != nil {
		return
	}
	err = json.Unmarshal(raw, &b)
	b.Name = strings.TrimPrefix(b.Name, "/")
	return
}

// same reads a container that a person has confirmed by its name.
func (e *engine) same(ctx context.Context, r api.Ref) (body, json.RawMessage, error) {
	b, raw, err := e.one(ctx, r.ID)
	if err != nil {
		return b, raw, e.plainly(err)
	}
	if b.Name != r.Name {
		return b, raw, fault.New(409, "CTR-RENAMED", "This container has another name now.", "Look at the list again and repeat the action.").With("name", b.Name)
	}
	return b, raw, nil
}

// settings puts the answer of the engine into the form of "create a
// container", so that the guard judges both in the same way.
func settings(raw json.RawMessage) ([]byte, error) {
	var parts struct {
		Config, HostConfig json.RawMessage
		NetworkSettings    struct{ Networks json.RawMessage }
	}
	if err := json.Unmarshal(raw, &parts); err != nil {
		return nil, err
	}
	c := bytes.TrimSpace(parts.Config)
	if len(c) < 2 || c[0] != '{' || len(parts.HostConfig) == 0 {
		return nil, errors.New("the engine's answer has no settings")
	}
	var b bytes.Buffer
	b.WriteString(`{"HostConfig":`)
	b.Write(parts.HostConfig)
	if n := parts.NetworkSettings.Networks; len(n) > 0 {
		b.WriteString(`,"NetworkingConfig":{"EndpointsConfig":`)
		b.Write(n)
		b.WriteString(`}`)
	}
	if rest := bytes.TrimSpace(c[1:]); rest[0] != '}' {
		b.WriteByte(',')
	}
	b.Write(c[1:])
	return b.Bytes(), nil
}

const (
	composeProject = "com.docker.compose.project"
	composeService = "com.docker.compose.service"
)

// ownerOf is the project by Compose's name, or by the mark that NOVA sets.
func ownerOf(l map[string]string) string { return cmp.Or(l[composeProject], l[api.LabelProject]) }

// scene holds what the guard has to look up, read at most once.
type scene struct {
	networks, volumes, containers func() map[string]guard.Group
	rules                         api.Rules
	podman                        bool
}

func (e *engine) scene(ctx context.Context, r api.Rules) *scene {
	type thing struct {
		ID, Name, Driver string
		Id               string //nolint:revive // networks and containers are spelled differently
		Names            []string
		Options          map[string]string
		Labels           map[string]string
	}
	read := func(path string, q url.Values, into func(json.RawMessage) ([]thing, error)) func() map[string]guard.Group {
		return sync.OnceValue(func() map[string]guard.Group {
			out := map[string]guard.Group{}
			var raw json.RawMessage
			if e.read(ctx, path, q, &raw) != nil {
				return out // unknown, which is never an advantage
			}
			l, err := into(raw)
			if err != nil {
				return out
			}
			for _, t := range l {
				g := guard.Group{Known: true, Driver: t.Driver, Options: t.Options, Project: r.Same(ownerOf(t.Labels))}
				for _, n := range append(t.Names, t.ID, t.Id, t.Name) {
					if n = strings.TrimPrefix(n, "/"); n != "" {
						out[n] = g
					}
				}
			}
			return out
		})
	}
	list := func(raw json.RawMessage) (l []thing, err error) { err = json.Unmarshal(raw, &l); return }
	return &scene{rules: r, podman: e.podman,
		networks:   read("/networks", nil, list),
		containers: read("/containers/json", url.Values{"all": {"1"}}, list),
		volumes: read("/volumes", nil, func(raw json.RawMessage) ([]thing, error) {
			var v struct{ Volumes []thing }
			err := json.Unmarshal(raw, &v)
			return v.Volumes, err
		})}
}

// judge asks the guard about a container that exists.
func (s *scene) judge(b body, raw json.RawMessage) []guard.Finding {
	set, err := settings(raw)
	if err != nil {
		set = nil // the guard refuses what it cannot read
	}
	project := ownerOf(b.Config.Labels)
	return guard.Check(set, guard.Facts{Policy: s.rules.Policy, Existing: true, Podman: s.podman, Project: s.rules.Same(project), Folder: cmp.Or(s.rules.Folders[project], s.rules.Folders[b.Config.Labels[api.LabelProject]]),
		Production: s.rules.Production, Cloud: s.rules.Cloud, Resolve: filepath.EvalSymlinks,
		Network:   func(n string) guard.Group { return s.networks()[n] },
		Volume:    func(n string) guard.Group { return s.volumes()[n] },
		Container: func(n string) guard.Group { return s.containers()[n] }})
}

// tools that manage containers by themselves, by a label that they set.
var tools = []struct{ label, name string }{
	{"com.docker.swarm.service.name", "Docker Swarm"}, {"io.kubernetes.pod.name", "Kubernetes"}, {"coolify.managed", "Coolify"}, {"io.portainer.accesscontrol.teams", "Portainer"}, {"com.dokploy.managed", "Dokploy"}, {"com.hashicorp.nomad.alloc_id", "Nomad"}, {"io.rancher.container.name", "Rancher"},
}

func toolOf(l map[string]string) string {
	for _, t := range tools {
		if l[t.label] != "" {
			return t.name
		}
	}
	if strings.HasPrefix(l["com.docker.compose.project.working_dir"], "/data/compose/") {
		return "Portainer"
	}
	return ""
}

// moment leaves out the engine's zero time.
func moment(s string) string {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil || t.Year() < 1971 {
		return ""
	}
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

func (s *scene) row(kind string, b body, raw json.RawMessage, hide *redact.Redactor) api.Container {
	l := b.Config.Labels
	x := api.Container{Release: releaseOf(b), Engine: kind, ID: b.ID, Name: b.Name, Image: b.Config.Image, Project: l[composeProject], Service: l[composeService], Folder: l["com.docker.compose.project.working_dir"], Tool: toolOf(l),
		Status: b.State.Status, ExitCode: b.State.ExitCode, OOM: b.State.OOMKilled, Error: hide.Text(b.State.Error), Restarts: b.RestartCount, Restart: b.HostConfig.RestartPolicy.Name,
		CreatedAt: moment(b.Created), StartedAt: moment(b.State.StartedAt), FinishedAt: moment(b.State.FinishedAt),
		LogDriver: b.HostConfig.LogConfig.Type, MemoryLimit: b.HostConfig.Memory, StopTimeout: 10, Ports: []api.Port{}}
	x.CPULimit = limitsOf(raw).CPUs
	if x.Image == "" {
		x.Image = b.Image
	}
	if b.Config.StopTimeout != nil {
		x.StopTimeout = *b.Config.StopTimeout
	}
	if h := b.State.Health; h != nil && h.Status != "none" {
		x.Health, x.CheckKind = h.Status, checkKind(b.Config.Healthcheck)
		if h.Status == "unhealthy" {
			x.Failing = h.FailingStreak
		}
	}
	x.LogLimited = x.LogDriver != "json-file" || b.HostConfig.LogConfig.Config["max-size"] != ""
	for _, d := range strings.Split(l["com.docker.compose.depends_on"], ",") {
		if n, _, _ := strings.Cut(d, ":"); n != "" { // db:service_healthy:false
			x.DependsOn = append(x.DependsOn, n)
		}
	}
	ports := b.NetworkSettings.Ports
	if len(ports) == 0 { // a container that is not running
		ports = b.HostConfig.PortBindings
	}
	for k, l := range ports {
		in, proto, _ := strings.Cut(k, "/")
		p := api.Port{Protocol: proto}
		p.Inside, _ = strconv.Atoi(in)
		if len(l) == 0 {
			x.Ports = append(x.Ports, p)
		}
		for _, h := range l {
			p.Address = h.HostIp
			p.Port, _ = strconv.Atoi(h.HostPort)
			x.Ports = append(x.Ports, p)
		}
	}
	slices.SortFunc(x.Ports, func(a, b api.Port) int {
		if a.Inside != b.Inside {
			return a.Inside - b.Inside
		}
		return strings.Compare(a.Protocol+a.Address, b.Protocol+b.Address)
	})
	x.Findings = s.judge(b, raw)
	x.Mark = guard.Mark(x.Findings)
	return x
}

func (b *broker) list(c *ops.Call, in api.ListIn) (out api.ListOut, err error) {
	out.Containers = []api.Container{}
	e, err := b.open(c, in.Engine)
	if err != nil {
		return out, err
	}
	ids := in.IDs
	if ids == nil {
		var l []struct{ ID string }
		if err := e.read(c, "/containers/json", url.Values{"all": {"1"}}, &l); err != nil {
			return out, e.plainly(err)
		}
		for _, x := range l {
			ids = append(ids, x.ID)
		}
	}
	for _, id := range ids {
		if err := valid(id); err != nil {
			return out, err
		}
	}
	// The short list has the state only in words for people, so each
	// container is read by itself, a few at a time.
	s, hide := e.scene(c, in.Rules), redact.New(nil)
	rows := make([]*api.Container, len(ids))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for i, id := range ids {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			if x, raw, err := e.one(c, id); err == nil {
				r := s.row(in.Engine, x, raw, hide)
				rows[i] = &r
			}
		})
	}
	wg.Wait()
	if err := c.Err(); err != nil {
		return out, err
	}
	for _, r := range rows {
		if r != nil {
			out.Containers = append(out.Containers, *r)
		} else {
			out.Failed++
		}
	}
	return out, nil
}

// secrets takes the fingerprints of the variables that look like secrets.
func secrets(b body) *redact.Prints {
	p := redact.NewPrints()
	hidden := hiddenOf(b)
	for _, v := range b.Config.Env {
		n, x, _ := strings.Cut(v, "=")
		if hidden[n] {
			addSecret(p, n, x)
		} else if redact.SecretName(n) && x != "true" && x != "false" {
			p.Add(n, x)
		}
	}
	return p
}

func (b *broker) inspect(c *ops.Call, in api.InspectIn) (out api.Details, err error) {
	e, err := b.open(c, in.Engine)
	if err != nil {
		return out, err
	}
	x, raw, err := e.one(c, in.ID)
	if err != nil {
		return out, e.plainly(err)
	}
	hide := redact.New(nil, *secrets(x))
	out = api.Details{Container: e.scene(c, in.Rules).row(in.Engine, x, raw, hide), ImageID: x.Image, User: x.Config.User, WorkFolder: x.Config.WorkingDir, Hostname: x.Config.Hostname, StopSignal: x.Config.StopSignal,
		CPUs: float64(x.HostConfig.NanoCpus) / 1e9, Command: []string{}, Variables: []api.Variable{}, Mounts: []api.Mount{}, Networks: []api.Network{}, Labels: map[string]string{}}
	if p := x.HostConfig.PidsLimit; p != nil && *p > 0 {
		out.Pids = *p
	}
	hidden := hiddenOf(x)
	out.Command = strings.Split(hide.Text(strings.Join(append([]string{x.Path}, x.Args...), "\x00")), "\x00")
	for _, v := range x.Config.Env {
		n, val, _ := strings.Cut(v, "=")
		shown := hide.Text(val)
		o := api.Variable{Name: n, Value: shown}
		if val != "" && (redact.SecretName(n) || hidden[n] || shown != val) {
			o.Value, o.Secret = "", true
		}
		out.Variables = append(out.Variables, o)
	}
	for _, m := range x.Mounts {
		out.Mounts = append(out.Mounts, api.Mount{Kind: m.Type, Name: m.Name, Source: m.Source, Target: m.Destination, ReadOnly: !m.RW})
	}
	for n, w := range x.NetworkSettings.Networks {
		out.Networks = append(out.Networks, api.Network{Name: n, Address: w.IPAddress, Address6: w.GlobalIPv6Address, Aliases: w.Aliases})
	}
	slices.SortFunc(out.Networks, func(a, b api.Network) int { return strings.Compare(a.Name, b.Name) })
	for k, v := range x.Config.Labels {
		out.Labels[k] = cover(hide, k, v)
	}
	if h := x.Config.Healthcheck; h != nil {
		for _, t := range h.Test {
			out.Check = append(out.Check, hide.Text(t))
		}
	}
	if h := x.State.Health; h != nil {
		out.Failures = h.FailingStreak
		for _, l := range h.Log {
			o := l.Output
			if len(o) > 2000 {
				o = o[:2000]
			}
			out.Probes = append(out.Probes, api.Probe{At: moment(l.Start), Code: l.ExitCode, Output: hide.Text(o)})
		}
	}
	if in.Raw {
		var v any
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		if err := d.Decode(&v); err != nil {
			return out, err
		}
		out.Raw, err = json.Marshal(veil(hide, "", coverNamed(v, hidden)))
	}
	return out, err
}

const covered = "[hidden]"

func cover(hide *redact.Redactor, name, v string) string {
	if v != "" && redact.SecretName(name) {
		return covered
	}
	return hide.Text(v)
}

// veil hides secrets anywhere in the engine's own words.
func veil(hide *redact.Redactor, name string, v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, y := range x {
			x[k] = veil(hide, k, y)
		}
	case []any:
		for i, y := range x {
			if s, ok := y.(string); ok && name == "Env" {
				n, val, has := strings.Cut(s, "=")
				if has {
					x[i] = n + "=" + cover(hide, n, val)
					continue
				}
			}
			x[i] = veil(hide, name, y)
		}
	case string:
		return cover(hide, name, x)
	}
	return v
}

// reveal hands out one variable. Core has checked the right, the identity and
// written the record.
func (b *broker) reveal(c *ops.Call, in api.RevealIn) (out api.RevealOut, err error) {
	e, err := b.open(c, in.Engine)
	if err != nil {
		return out, err
	}
	x, _, err := e.same(c, in.Ref)
	if err != nil {
		return out, err
	}
	if hiddenOf(x)[in.Variable] {
		return out, fault.New(409, "CTR-FROM-SECRETS", "This value comes from Secrets.", "Look at it there, where its own rights apply.")
	}
	for _, v := range x.Config.Env {
		if n, val, _ := strings.Cut(v, "="); n == in.Variable {
			return api.RevealOut{Value: val}, nil
		}
	}
	return out, fault.NotFound()
}

const maxChanges = 500

func (b *broker) changes(c *ops.Call, in api.Ref) (out api.ChangesOut, err error) {
	out.Files = []api.FileChange{}
	e, err := b.open(c, in.Engine)
	if err != nil {
		return out, err
	}
	if err := valid(in.ID); err != nil {
		return out, err
	}
	var l []struct {
		Path string
		Kind int
	}
	if err := e.read(c, "/containers/"+in.ID+"/changes", nil, &l); err != nil {
		var r *refusal
		if errors.As(err, &r) && r.status == http.StatusConflict {
			return out, nil
		}
		return out, e.plainly(err)
	}
	out.Total = len(l)
	for _, x := range l[:min(len(l), maxChanges)] {
		if x.Kind >= 0 && x.Kind < 3 {
			out.Files = append(out.Files, api.FileChange{Path: x.Path, Kind: []string{"changed", "added", "deleted"}[x.Kind]})
		}
	}
	return out, nil
}
