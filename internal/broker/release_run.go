package broker

import (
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

	"crypto/rand"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/guard"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/redact"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
)

const (
	startLimit = 2 * time.Minute
	maxFinish  = time.Hour
	maxOnce    = 24 * time.Hour
	processes  = 1024
)

// A program in a container needs few of the engine's usual rights: to give
// files and itself to another account, and a port below 1024. The rights to
// build raw packets, devices and rights of files are not among them.
var releaseRights = []string{"CHOWN", "DAC_OVERRIDE", "FOWNER", "KILL", "NET_BIND_SERVICE", "SETGID", "SETUID"}

// lineOfStart runs the person's own line. The shell is the first program of
// the container then, and a polite signal would end there. So it passes the
// signal on to all and waits until the program has finished. The line is an
// argument and not part of this text.
const lineOfStart = `trap 'trap : TERM; kill -TERM 0' TERM
{ trap : TERM; eval "$1"; } &
p=$!; wait "$p"; c=$?
while kill -0 "$p" 2>/dev/null; do wait "$p"; c=$?; done
exit "$c"`

// task is a checked wish to run the image of a release.
type task struct {
	in     release.RunIn
	once   *release.Step
	name   string
	image  image
	mounts []mount
	hide   *redact.Redactor
}

type mount struct{ Type, Source, Target string }

func newTask(in release.RunIn, once *release.Step) (t *task, err error) {
	if err := checkUnit(in.UnitIn); err != nil {
		return nil, err
	}
	if err := checkImage(in.Image); err != nil {
		return nil, err
	}
	if !release.IDRule.MatchString(in.Project) {
		return nil, fault.Invalid("project", "This is not the identity of a project.")
	}
	if err := in.Plan.Check(); err != nil {
		return nil, err
	}
	if in.Plan.Style != release.Container {
		return nil, fault.Invalid("style", "This application does not run in a container.")
	}
	if once == nil && (in.Port < 1024 || in.Port > 65535) {
		return nil, fault.Invalid("port", "Choose a port from 1024 to 65535.")
	}
	if once != nil {
		if err := once.Check(); err != nil {
			return nil, err
		}
	}
	size, sets := 0, []map[string]string{in.Values}
	if in.Hand != nil {
		if len(in.Hand.Files) > 0 {
			// Tried with Docker 29: storage in memory exists only while the
			// container runs, so files put there before the start land on the
			// disk or nowhere, and a restart would lose them.
			return nil, fault.New(422, "DEP-SECRET-FILES", "A container cannot receive secrets as files.", "Hand them over as variables, or run this application from a folder.").With("names", sorted(in.Hand.Files))
		}
		sets = append(sets, in.Hand.Env)
	}
	for _, m := range sets {
		for n, v := range m {
			if !release.Variable(n) || strings.ContainsRune(v, 0) {
				return nil, fault.Invalid("values", "A variable has a name or a value that cannot be used.")
			}
			size += len(n) + len(v)
		}
	}
	if size > unit.HandMax {
		return nil, fault.Invalid("values", "These are too many values for one program.")
	}
	t = &task{in: in, once: once, name: thingOf(in.UnitIn), hide: hider(in.Hand)}
	if once != nil {
		t.name += onceEnd
	}
	return t, nil
}

func (t *task) network() string { return ownThings + t.in.App }

func (t *task) env() []string {
	all := map[string]string{"HOST": "0.0.0.0"}
	for n, v := range t.in.Values {
		all[n] = v
	}
	if t.in.Hand != nil {
		for n, v := range t.in.Hand.Env {
			all[n] = v
		}
	}
	all["PORT"] = strconv.Itoa(t.in.Plan.Port) // the published one leads there
	out := []string{}
	for _, n := range sorted(all) {
		out = append(out, n+"="+all[n])
	}
	return out
}

func (t *task) labels() map[string]string {
	// All are set, also if empty: the image could bring one of them.
	l := map[string]string{api.LabelApp: t.in.App, api.LabelEnv: t.in.Env, api.LabelRelease: t.in.Release, api.LabelProject: t.in.Project, api.LabelPort: strconv.Itoa(t.in.Port), api.LabelHidden: "", api.LabelDatabase: ""}
	if t.in.Hand != nil {
		l[api.LabelHidden] = strings.Join(sorted(t.in.Hand.Env), ",")
	}
	return l
}

// body is the whole wish to the engine. The values are in it, because the
// engine has to start the container again by itself after a crash; it keeps
// them in a file that only root can read. NOVA covers them wherever it shows
// the container.
func (t *task) body(podman bool) []byte {
	type m = map[string]any
	logs := m{"Type": "json-file", "Config": map[string]string{"max-size": "10m", "max-file": "3"}}
	if podman {
		logs = m{"Type": "k8s-file", "Config": map[string]string{"max-size": "30m"}}
	}
	memory := int64(guard.StandardMemory)
	if t.in.Plan.MemoryMB > 0 {
		memory = int64(t.in.Plan.MemoryMB) << 20
	}
	host := m{
		"Memory": memory, "MemorySwap": memory, "PidsLimit": processes,
		"CapDrop": []string{"ALL"}, "CapAdd": releaseRights, "SecurityOpt": []string{"no-new-privileges"},
		"NetworkMode": t.network(), "Mounts": t.mounts,
	}
	top := m{"Image": t.image.ID, "Env": t.env(), "Labels": t.labels(), "HostConfig": host}
	if t.once != nil {
		// Its output goes only to the caller, so the engine keeps no log.
		host["LogConfig"], host["RestartPolicy"] = m{"Type": "none"}, m{"Name": "no"}
		top["Entrypoint"], top["Cmd"] = []string{"/bin/sh", "-c"}, []string{t.once.Command}
		top["Healthcheck"] = m{"Test": []string{"NONE"}}
	} else {
		inside := strconv.Itoa(t.in.Plan.Port) + "/tcp"
		host["LogConfig"], host["RestartPolicy"] = logs, m{"Name": "unless-stopped"}
		// The address is not a value of the request.
		host["PortBindings"] = m{inside: []m{{"HostIp": "127.0.0.1", "HostPort": strconv.Itoa(t.in.Port)}}}
		top["ExposedPorts"] = m{inside: m{}}
		if s := strings.TrimSpace(t.in.Plan.Start); s != "" {
			top["Entrypoint"], top["Cmd"], top["StopSignal"] = []string{"/bin/sh", "-c", lineOfStart, "nova"}, []string{s}, "SIGTERM"
		}
	}
	b, _ := json.Marshal(top)
	return b
}

// allowed asks the guard about the very bytes that will be sent. Nobody can
// give a reason here: what NOVA builds itself must need none.
func (t *task) allowed(body []byte, podman bool) error {
	r := t.in.Rules
	ours := guard.Group{Known: true, Project: t.in.Project, Driver: "local"}
	refused, asks := guard.Stops(guard.Check(body, guard.Facts{Policy: r.Policy, Podman: podman, Project: t.in.Project, Production: r.Production, Cloud: r.Cloud,
		ImageUser: t.image.Config.User, Own: t.image.ofApp(t.in.App), Resolve: filepath.EvalSymlinks,
		Volume: func(n string) guard.Group { // looked up just now, with the marks of this application
			if slices.ContainsFunc(t.mounts, func(m mount) bool { return m.Source == n }) {
				return ours
			}
			return guard.Group{}
		},
		Network: func(n string) guard.Group {
			if n == t.network() {
				return guard.Group{Known: true, Project: t.in.Project, Driver: "bridge"}
			}
			return guard.Group{}
		}}), false, false)
	if l := append(refused, asks...); len(l) > 0 {
		return fault.New(403, "CTR-GUARD-REFUSED", "The guard does not allow this container to run.", "An administrator can look at the reasons and change the rules.").With("findings", l)
	}
	return nil
}

// ---- What a container needs ----------------------------------------------------

func foreignThing(what, name string) error {
	return fault.New(409, "DEP-NAME-TAKEN", "Something else on this server uses the name "+name+".", "Remove or rename the "+what+" with this name, if it is not needed.").With("name", name)
}

// ensureNetwork makes the application's own network. Containers in different
// networks of the engine do not reach each other.
func (e *engine) ensureNetwork(ctx context.Context, t *task) error {
	var n struct {
		Driver string
		Labels map[string]string
	}
	name := t.network()
	err := e.read(ctx, "/networks/"+name, nil, &n)
	if absent(err) {
		body, _ := json.Marshal(map[string]any{"Name": name, "Driver": "bridge", "Labels": map[string]string{api.LabelApp: t.in.App, api.LabelProject: t.in.Project}})
		err = e.ask(ctx, http.MethodPost, "/networks/create", nil, body, nil)
		var r *refusal
		if errors.As(err, &r) && strings.Contains(r.message, "address pool") {
			return fault.New(507, "DEP-NETWORKS", "The container engine has no address left for another network.", "Remove networks that are not used, or give the engine more addresses in its settings.").WithDetail(r.message)
		}
		if err == nil {
			err = e.read(ctx, "/networks/"+name, nil, &n)
		}
	}
	if err != nil {
		return e.plainly(err)
	}
	if n.Labels[api.LabelApp] != t.in.App || n.Labels[api.LabelProject] != t.in.Project || n.Driver != "bridge" {
		return foreignThing("network", name)
	}
	return nil
}

// ensureVolumes finds the volume of each kept folder by the folder's path, so
// that another order in the plan never exchanges two of them.
func (e *engine) ensureVolumes(ctx context.Context, t *task) error {
	t.mounts = []mount{}
	if len(t.in.Plan.Kept) == 0 {
		return nil
	}
	have, err := e.keptOf(ctx, t.in.App, t.in.Env)
	if err != nil {
		return e.plainly(err)
	}
	n := 0
	for _, k := range t.in.Plan.Kept {
		i := slices.IndexFunc(have, func(v keptVolume) bool { return v.Labels[api.LabelPath] == k.Path })
		if i >= 0 {
			if v := have[i]; v.Driver != "local" || len(v.Options) > 0 || v.Labels[api.LabelProject] != t.in.Project {
				return foreignThing("volume", v.Name)
			}
			t.mounts = append(t.mounts, mount{"volume", have[i].Name, k.Path})
			continue
		}
		name := ""
		for name == "" {
			if n++; n > 200 {
				return foreignThing("volume", ownThings+t.in.App+"-"+t.in.Env+"-1")
			}
			try := ownThings + t.in.App + "-" + t.in.Env + "-" + strconv.Itoa(n)
			if slices.ContainsFunc(have, func(v keptVolume) bool { return v.Name == try }) {
				continue
			}
			made := rand.Text()
			b, _ := json.Marshal(map[string]any{"Name": try, "Driver": "local", "Labels": map[string]string{
				api.LabelApp: t.in.App, api.LabelEnv: t.in.Env, api.LabelProject: t.in.Project, api.LabelPath: k.Path, api.LabelMade: made}})
			if err := e.ask(ctx, http.MethodPost, "/volumes/create", nil, b, nil); err != nil {
				return e.plainly(err)
			}
			// Creating one that exists is no error for the engine.
			v, err := e.volume(ctx, try)
			if err != nil {
				return e.plainly(err)
			}
			if v.Labels[api.LabelMade] == made && v.Driver == "local" && len(v.Options) == 0 {
				name = try
			}
		}
		t.mounts = append(t.mounts, mount{"volume", name, k.Path})
	}
	return nil
}

type keptVolume struct {
	Name string
	volume
}

func (e *engine) keptOf(ctx context.Context, app, env string) ([]keptVolume, error) {
	var l struct{ Volumes []keptVolume }
	if err := e.read(ctx, "/volumes", nil, &l); err != nil {
		return nil, err
	}
	return slices.DeleteFunc(l.Volumes, func(v keptVolume) bool {
		n, ours := strings.CutPrefix(v.Name, ownThings+app+"-"+env+"-")
		_, err := strconv.Atoi(n)
		return !ours || err != nil || v.Labels[api.LabelApp] != app || v.Labels[api.LabelEnv] != env
	}), nil
}

// named reads the container with a name that NOVA gives. ok is false if there
// is none; one of somebody else is an error.
func (e *engine) named(ctx context.Context, u release.UnitIn, name string) (x body, ok bool, err error) {
	err = e.read(ctx, "/containers/"+name+"/json", nil, &x)
	if absent(err) {
		return x, false, nil
	} else if err != nil {
		return x, false, e.plainly(err)
	}
	x.Name = strings.TrimPrefix(x.Name, "/")
	if r := releaseOf(x); r == nil || *r != (api.Release{App: u.App, Env: u.Env, Release: u.Release}) || x.Name != name {
		return x, false, foreignThing("container", name)
	}
	return x, true, valid(x.ID)
}

// discard removes a container of NOVA. v takes only volumes without a name
// along; kept folders have names.
func (e *engine) discard(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	if err := e.drop(ctx, "/containers/"+id, url.Values{"force": {"1"}, "v": {"1"}}); err != nil && !absent(err) {
		return err
	}
	return nil
}

// prepare makes everything that the container needs, and the container itself.
// The caller has the turn of the application.
func (e *engine) prepare(ctx context.Context, t *task) (id string, err error) {
	if t.image, err = e.image(ctx, t.in.Image); absent(err) {
		return "", fault.New(404, "DEP-IMAGE-GONE", "The image of this release is no longer on this server.", "Build or fetch the release again.")
	} else if err != nil {
		return "", e.plainly(err)
	}
	if !t.image.ofApp(t.in.App) {
		return "", fault.New(403, "DEP-IMAGE-FOREIGN", "This image was not built or fetched for this application.", "Build or fetch the release again.")
	}
	if err := e.ensureNetwork(ctx, t); err != nil {
		return "", err
	}
	if err := e.ensureVolumes(ctx, t); err != nil {
		return "", err
	}
	body := t.body(e.podman)
	if err := t.allowed(body, e.podman); err != nil {
		return "", err
	}
	var made struct{ ID string }
	if err := e.ask(ctx, http.MethodPost, "/containers/create", url.Values{"name": {t.name}}, body, &made); err != nil {
		return "", t.plainly(e, err)
	}
	return made.ID, valid(made.ID)
}

// plainly also hides the values in what the engine says.
func (t *task) plainly(e *engine, err error) error {
	var r *refusal
	if !errors.As(err, &r) {
		return e.plainly(err)
	}
	said := t.hide.Text(short(r.message))
	if strings.Contains(said, "port is already allocated") || strings.Contains(said, "address already in use") {
		return fault.New(409, "DEP-PORT-TAKEN", "The port "+strconv.Itoa(t.in.Port)+" is used by another program.", "Choose another port and try again.").With("port", t.in.Port).WithDetail(said)
	}
	return fault.New(422, "DEP-NOT-STARTED", "The container could not be started.", "Read the engine's own words in the details.").WithDetail(said)
}

// ---- Start, stop, look -----------------------------------------------------------

func (b *broker) releaseStart(c *ops.Call, in release.RunIn) (out release.State, err error) {
	t, err := newTask(in, nil)
	if err != nil {
		return out, err
	}
	e, err := b.ownEngine(c)
	if err != nil {
		return out, err
	}
	for _, key := range []string{"unit:" + t.name, "app:" + in.App} {
		done, err := b.turns.take(c, key)
		if err != nil {
			return out, err
		}
		defer done()
	}
	x, there, err := e.named(c, in.UnitIn, t.name)
	if err != nil {
		return out, err
	}
	if there {
		switch x.State.Status {
		case "running", "restarting", "paused":
			return e.state(c, x), nil
		}
		// It ended or never began. A new one gets the values of today.
		if err := e.discard(c, x.ID); err != nil {
			return out, e.plainly(err)
		}
	}
	id, err := e.prepare(c, t)
	if err == nil {
		ctx, cancel := context.WithTimeout(c, startLimit)
		defer cancel()
		if err = e.post(ctx, "/containers/"+id+"/start", nil); err == nil {
			if x, _, err = e.one(ctx, id); err == nil {
				return e.state(c, x), nil
			}
		}
		err = t.plainly(e, err)
	}
	if id != "" {
		if left := e.discard(c, id); left != nil {
			c.Log.Warn("a container was left after a failed start", "container", t.name)
		}
	}
	return out, err
}

func (b *broker) releaseStop(c *ops.Call, in release.UnitIn) (out release.State, err error) {
	if err := checkUnit(in); err != nil {
		return out, err
	}
	if in.Finish < 0 || in.Finish > maxFinish {
		return out, fault.Invalid("finish", "Choose at most one hour.")
	}
	wait := in.Finish
	if wait == 0 {
		wait = 10 * time.Second
	}
	e, err := b.ownEngine(c)
	if err != nil {
		return out, err
	}
	name := thingOf(in)
	done, err := b.turns.take(c, "unit:"+name)
	if err != nil {
		return out, err
	}
	defer done()
	now := time.Now().UTC()
	out = release.State{App: in.App, Env: in.Env, Release: in.Release, Phase: unit.Ended, Reason: unit.ByStop, EndedAt: &now}
	x, there, err := e.named(c, in, name)
	if err != nil || !there {
		return out, err // a stop that was cut off can be repeated
	}
	// What has begun is finished, also if the caller goes away.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c), wait+time.Minute)
	defer cancel()
	seconds := int((wait + time.Second - 1) / time.Second)
	if err := e.post(ctx, "/containers/"+x.ID+"/stop", url.Values{"t": {strconv.Itoa(seconds)}}); err != nil && !absent(err) {
		return out, e.plainly(err)
	}
	if y, _, err := e.one(ctx, x.ID); err == nil {
		s := e.state(ctx, y)
		out.Code, out.Restarts, out.Port, out.Since, out.Ref = s.Code, s.Restarts, s.Port, s.Since, s.Ref
	}
	if err := e.discard(ctx, x.ID); err != nil {
		return out, e.plainly(err)
	}
	// The engine has only some thirty networks. It refuses to remove one that
	// is used, and then it stays.
	if done, err := b.turns.take(ctx, "app:"+in.App); err == nil {
		defer done()
		_ = e.drop(ctx, "/networks/"+ownThings+in.App, nil)
	}
	return out, nil
}

// state turns the engine's words into those of a program of a folder.
func (e *engine) state(ctx context.Context, x body) release.State {
	l := x.Config.Labels
	s := release.State{App: l[api.LabelApp], Env: l[api.LabelEnv], Release: l[api.LabelRelease], Ref: x.ID, Restarts: x.RestartCount, Code: x.State.ExitCode}
	s.Port, _ = strconv.Atoi(l[api.LabelPort])
	s.Since, _ = time.Parse(time.RFC3339Nano, x.State.StartedAt)
	if s.Since.Year() < 1971 {
		s.Since, _ = time.Parse(time.RFC3339Nano, x.Created)
	}
	s.Since = s.Since.UTC()
	why := func() string {
		switch {
		case x.State.OOMKilled:
			return unit.ByMemory
		case x.State.Error != "":
			return unit.ByStart
		case x.State.ExitCode != 0:
			return unit.ByCrash
		}
		return unit.ByExit
	}
	switch x.State.Status {
	case "running":
		s.Phase = unit.Ready
		if h := x.State.Health; h != nil && h.Status != "none" && h.Status != "" && h.Status != "healthy" {
			s.Phase = unit.Starting
		}
		for _, l := range x.NetworkSettings.Ports {
			for _, p := range l {
				if n, _ := strconv.Atoi(p.HostPort); n > 0 && !slices.Contains(s.Listen, n) {
					s.Listen = append(s.Listen, n)
				}
			}
		}
		var m struct {
			Stats struct {
				Usage int64            `json:"usage"`
				Stats map[string]int64 `json:"stats"`
			} `json:"memory_stats"`
		}
		if e.read(ctx, "/containers/"+x.ID+"/stats", url.Values{"stream": {"false"}, "one-shot": {"true"}}, &m) == nil {
			s.MemoryMB = int(max(m.Stats.Usage-m.Stats.Stats["inactive_file"], 0) >> 20)
		}
	case "created", "paused":
		s.Phase = unit.Starting // it does not answer
		if x.State.Error != "" {
			s.Phase, s.Reason = unit.Ended, unit.ByStart
		}
	case "restarting":
		s.Phase, s.Reason = unit.Waiting, why()
	default: // exited, dead, removing
		s.Phase, s.Reason = unit.Ended, why()
		if t, err := time.Parse(time.RFC3339Nano, x.State.FinishedAt); err == nil && t.Year() > 1970 {
			t = t.UTC()
			s.EndedAt = &t
		}
	}
	return s
}

// releaseStates lists the containers of all releases in all environments.
func (b *broker) releaseStates(c *ops.Call, _ nothing) ([]release.State, error) {
	out := []release.State{}
	e, err := b.ownEngine(c)
	if err != nil {
		return out, err
	}
	var l []struct{ ID string }
	f := jsonText(map[string][]string{"label": {api.LabelRelease, api.LabelEnv}})
	if err := e.read(c, "/containers/json", url.Values{"all": {"1"}, "filters": {f}}, &l); err != nil {
		return out, e.plainly(err)
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	var broken error
	slots := make(chan struct{}, 4)
	for _, x := range l {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			y, _, err := e.one(c, x.ID)
			if err == nil && (releaseOf(y) == nil || strings.HasSuffix(y.Name, onceEnd)) {
				return
			}
			var s release.State
			if err == nil {
				s = e.state(c, y)
			}
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				out = append(out, s)
			} else if !absent(err) {
				broken = err // a release that is missing here would count as gone
			}
		})
	}
	wg.Wait()
	slices.SortFunc(out, func(a, b release.State) int {
		return strings.Compare(a.App+"/"+a.Env+"/"+a.Release, b.App+"/"+b.Env+"/"+b.Release)
	})
	return out, e.plainly(broken)
}

// keptRemove removes the kept folders of one environment, for good.
func (b *broker) keptRemove(c *ops.Call, in release.KeptIn) (out nothing, err error) {
	if !release.IDRule.MatchString(in.App) || !release.EnvRule.MatchString(in.Env) {
		return out, fault.Invalid("env", "This is not an environment of an application.")
	}
	e, err := b.ownEngine(c)
	if err != nil {
		return out, err
	}
	done, err := b.turns.take(c, "app:"+in.App)
	if err != nil {
		return out, err
	}
	defer done()
	l, err := e.keptOf(c, in.App, in.Env)
	if err != nil {
		return out, e.plainly(err)
	}
	inUse := fault.New(409, "DEP-KEPT-USED", "These folders are used by a container.", "Stop the environment first.")
	// All or none: no volume goes while another one is still used.
	var used []struct{ Names []string }
	for _, v := range l {
		if err := e.read(c, "/containers/json", url.Values{"all": {"1"}, "filters": {jsonText(map[string][]string{"volume": {v.Name}})}}, &used); err != nil {
			return out, e.plainly(err)
		}
		if len(used) > 0 {
			return out, inUse
		}
	}
	for _, v := range l {
		err := e.drop(c, "/volumes/"+v.Name, nil)
		var r *refusal
		if errors.As(err, &r) && r.status == http.StatusConflict {
			return out, inUse
		}
		if err != nil && !absent(err) {
			return out, e.plainly(err)
		}
	}
	return out, nil
}

// ---- One command -------------------------------------------------------------

// releaseOnce runs one command in a throwaway container of the release. How
// the command ended is told in the news and is no error of the operation.
func (b *broker) releaseOnce(c *ops.Call, in release.RunOnceIn, s *rpc.Stream) error {
	t, err := newTask(in.RunIn, &in.Step)
	if err != nil {
		return err
	}
	if in.Limit < time.Second || in.Limit > maxOnce {
		return fault.Invalid("limit", "Choose a time up to one day.")
	}
	e, err := b.ownEngine(c)
	if err != nil {
		return err
	}
	done, err := b.turns.take(c, "unit:"+t.name)
	if err != nil {
		return err
	}
	defer done()
	if x, there, err := e.named(c, in.UnitIn, t.name); err != nil {
		return err
	} else if there { // left by a broker that was ended
		if err := e.discard(c, x.ID); err != nil {
			return e.plainly(err)
		}
	}
	n := newTeller(s, t.hide)
	defer n.run(c)()
	step := in.Step.ID
	n.begin(step)
	code, reason, err := b.runOnce(c, e, t, n, in.Limit)
	switch {
	case c.Err() != nil:
		n.end(step, -1, "stopped")
		return c.Err()
	case errors.Is(err, errTime):
		code, reason = -1, "time"
	case err != nil:
		n.line(step, fault.From(err).Detail, true)
		n.end(step, -1, "start")
		return err
	}
	n.end(step, code, reason)
	return nil
}

// runOnce counts the time from the moment when the program begins. What the
// engine needs before has a limit of its own.
func (b *broker) runOnce(ctx context.Context, e *engine, t *task, n *teller, limit time.Duration) (code int, reason string, err error) {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	slow := time.AfterFunc(startLimit, func() {
		stop(fault.New(504, "DEP-NOT-STARTED", "The container could not be started in time.", "Look at the load of this server, and try again."))
	})
	defer slow.Stop()
	defer func() {
		if ctx.Err() != nil {
			err = context.Cause(ctx)
		}
	}()
	turn, err := b.turns.take(ctx, "app:"+t.in.App)
	if err != nil {
		return 0, "", err
	}
	free := sync.OnceFunc(turn)
	defer free()
	id, err := e.prepare(ctx, t)
	if id != "" {
		defer func() {
			if left := e.discard(ctx, id); left != nil && err == nil {
				err = e.plainly(left)
			}
		}()
	}
	if err != nil {
		return 0, "", err
	}
	// The line is open before the program begins, so nothing is missed.
	res, err := e.send(ctx, http.MethodPost, "/containers/"+id+"/attach", url.Values{"stream": {"1"}, "stdout": {"1"}, "stderr": {"1"}})
	if err != nil {
		return 0, "", t.plainly(e, err)
	}
	defer res.Body.Close()
	if err := e.post(ctx, "/containers/"+id+"/start", nil); err != nil {
		return 0, "", t.plainly(e, err)
	}
	if !slow.Stop() {
		return 0, "", context.Cause(ctx)
	}
	defer time.AfterFunc(limit, func() { stop(errTime) }).Stop()
	free()
	out := &liner{to: func(l string) { n.line(t.once.ID, l, false) }}
	bad := &liner{to: func(l string) { n.line(t.once.ID, l, true) }}
	err = split(res.Body, out, bad)
	out.flush()
	bad.flush()
	if err != nil {
		return 0, "", e.plainly(err)
	}
	for {
		x, _, err := e.one(ctx, id)
		if err != nil {
			return 0, "", e.plainly(err)
		}
		if x.State.Status == "exited" || x.State.Status == "dead" {
			switch {
			// The engine misses a lack of memory when everything ends at the
			// same moment. 137 says that the program was killed from outside,
			// and the limits of time go another way.
			case x.State.OOMKilled, x.State.ExitCode == 137:
				reason = "memory"
			case x.State.ExitCode != 0:
				reason = "exit"
			}
			return x.State.ExitCode, reason, nil
		}
		select { // it closed its output and goes on
		case <-time.After(100 * time.Millisecond):
		case <-ctx.Done():
			return 0, "", ctx.Err()
		}
	}
}
