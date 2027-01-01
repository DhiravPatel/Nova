package broker

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/guard"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/logline"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/redact"
)

// The engine cannot change most settings of a container. So a new one is made
// from the old one's own words with the differences of the plan (CTR-10). The
// old one is stopped and kept under another name until Core removes it.

var numbered = regexp.MustCompile(`^[0-9a-f]{64}$`) // a volume that got a number

// successor is the body of a container that takes the place of k. own are its
// volumes without a name, which the new one takes over under their numbers.
func (e *engine) successor(k knownThing, want api.Plan, in api.ReplaceIn) (raw []byte, own []string, err error) {
	set, err := settings(k.raw)
	if err != nil {
		return nil, nil, err
	}
	top, err := loose(set)
	if err != nil {
		return nil, nil, err
	}
	host, _ := top["HostConfig"].(obj)
	if host == nil {
		return nil, nil, fmt.Errorf("the engine's answer has no settings")
	}
	own = takeOver(top, host, k.x)
	if k.img != nil {
		subtract(top, k.x, k.img.Config)
	}
	if h := k.x.Config.Hostname; h == "" || strings.HasPrefix(k.x.ID, h) {
		delete(top, "Hostname")
	}
	delete(top, "MacAddress") // the engine gives a new one
	endpoints(top, k.x)
	if l, _ := host["Links"].([]any); l != nil { // "/db:/web/alias" in the answer, "db:alias" in a wish
		for i, v := range l {
			s, _ := v.(string)
			from, to, _ := strings.Cut(s, ":")
			l[i] = strings.TrimPrefix(from, "/") + ":" + path.Base(to)
		}
	}
	put(top, host, &k.plan, want, k.values, e.podman)
	if !in.Who.Admin && want.Memory == 0 && k.plan.Memory > 0 {
		putMemory(host, guard.StandardMemory)
	}
	if !in.Who.Admin && !in.Watched && want.Restart != k.plan.Restart {
		host["RestartPolicy"] = obj{"Name": "on-failure", "MaximumRetryCount": guard.StandardRetries}
	}
	was := hiddenOf(k.x)
	hidden := slices.Clone(in.Hidden)
	for _, v := range want.Variables {
		if v.Keep && was[v.Name] && !slices.Contains(hidden, v.Name) {
			hidden = append(hidden, v.Name)
		}
	}
	slices.Sort(hidden)
	marks(top, in.Project, hidden, false)
	top["HostConfig"] = host
	raw, err = json.Marshal(top)
	return raw, own, err
}

// takeOver names the volumes without a name, so that the new container gets
// the same ones and not new, empty ones.
func takeOver(top, host obj, x body) (own []string) {
	binds, _ := host["Binds"].([]any)
	mounts, _ := host["Mounts"].([]any)
	vols, _ := top["Volumes"].(obj)
	for _, m := range x.Mounts {
		if m.Type != "volume" || !numbered.MatchString(m.Name) {
			continue
		}
		own = append(own, m.Name)
		at := path.Clean(m.Destination)
		for v := range vols {
			if path.Clean(v) == at {
				delete(vols, v)
			}
		}
		binds = slices.DeleteFunc(binds, func(b any) bool {
			s, _ := b.(string)
			p := strings.Split(s, ":")
			return path.Clean(p[min(1, len(p)-1)]) == at
		})
		mounts = slices.DeleteFunc(mounts, func(v any) bool {
			o, _ := v.(obj)
			s, _ := o["Target"].(string)
			return path.Clean(s) == at
		})
		mounts = append(mounts, obj{"Type": "volume", "Source": m.Name, "Target": m.Destination, "ReadOnly": !m.RW})
	}
	if len(own) > 0 {
		host["Binds"], host["Mounts"] = binds, mounts
	}
	return own
}

// subtract takes out what came from the image, so that the new one brings its
// own.
func subtract(top obj, x body, img imageConfig) {
	same := func(key string, v any) bool {
		a, _ := json.Marshal(top[key])
		b, _ := json.Marshal(v)
		return string(a) == string(b)
	}
	if same("Entrypoint", []string(img.Entrypoint)) {
		delete(top, "Entrypoint")
		if same("Cmd", []string(img.Cmd)) {
			delete(top, "Cmd")
		}
	}
	for k, v := range map[string]string{"User": img.User, "WorkingDir": img.WorkingDir, "StopSignal": img.StopSignal} {
		if same(k, v) {
			delete(top, k)
		}
	}
	if h, ok := top["Healthcheck"]; ok && img.Healthcheck != nil {
		raw, _ := json.Marshal(h)
		var have healthcheck
		if json.Unmarshal(raw, &have) == nil && sameCheck(checkOf(&have), checkOf(img.Healthcheck)) {
			delete(top, "Healthcheck")
		}
	}
	if l, _ := top["Labels"].(obj); l != nil {
		for k, v := range img.Labels {
			if s, _ := l[k].(string); s == v {
				delete(l, k)
			}
		}
	}
	if l, _ := top["Volumes"].(obj); l != nil {
		for k := range img.Volumes {
			delete(l, k)
		}
	}
	if l, _ := top["ExposedPorts"].(obj); l != nil {
		for k := range img.ExposedPorts {
			if _, bound := x.HostConfig.PortBindings[k]; !bound {
				delete(l, k)
			}
		}
	}
}

// endpoints keeps of each network what somebody chose, and drops what the
// engine gave, such as the present address.
func endpoints(top obj, x body) {
	n, _ := top["NetworkingConfig"].(obj)
	l, _ := n["EndpointsConfig"].(obj)
	mode := x.HostConfig.NetworkMode
	if mode == "host" || mode == "none" || strings.HasPrefix(mode, "container:") {
		delete(top, "NetworkingConfig")
		return
	}
	for name, v := range l {
		old, _ := v.(obj)
		keep := obj{}
		if name != commonNet && name != podmanNet {
			for _, k := range []string{"IPAMConfig", "Links", "DriverOpts", "GwPriority"} {
				if old[k] != nil {
					keep[k] = old[k]
				}
			}
			if a, _ := old["Aliases"].([]any); a != nil {
				keep["Aliases"] = slices.DeleteFunc(a, func(v any) bool { s, _ := v.(string); return s != "" && strings.HasPrefix(x.ID, s) })
			}
		}
		l[name] = keep
	}
}

func (b *broker) replace(c *ops.Call, in api.ReplaceIn) (out api.ReplaceOut, err error) {
	out.Diffs, out.Findings, out.Lost, out.Volumes = []api.Diff{}, []guard.Finding{}, []string{}, []string{}
	if in.Hidden, err = hiddenNames(in.Hidden); err != nil {
		return out, err
	}
	e, err := b.writable(c, in.Engine)
	if err != nil {
		return out, err
	}
	done, err := b.turns.take(c, "name:"+in.Name)
	if err != nil {
		return out, err
	}
	defer done()
	if _, _, err := e.changeable(c, in.Ref); err != nil {
		return out, err
	}
	k, err := e.known(c, in.Ref)
	if err != nil {
		return out, err
	}
	var h struct{ HostConfig struct{ AutoRemove bool } }
	if _ = json.Unmarshal(k.raw, &h); h.HostConfig.AutoRemove {
		return out, fault.New(409, "CTR-GOES-BY-ITSELF", "This container is made to disappear as soon as it stops, so there would be no way back.", "Create a new one with the settings that you want.")
	}
	if l, err := e.sharing(c, k.x); err != nil {
		return out, e.plainly(err)
	} else if len(l) > 0 {
		return out, shared(l)
	}
	want := in.Plan
	if err := checkPlan(&want, &k.plan); err != nil {
		return out, err
	}
	img, err := e.imageFor(c, &want, k)
	if err != nil {
		return out, err
	}
	raw, own, err := e.successor(k, want, in)
	if err != nil {
		return out, err
	}
	s := e.scene(c, in.Rules)
	before := s.judge(k.x, k.raw)
	out.Ref, out.Old, out.OldMark, out.Diffs, out.Lost, out.Image = in.Ref, in.Ref, guard.Mark(before), diffs(k.plan, in.Plan), lostOf(img, want), img.ID
	out.Findings = s.wanted(raw, img, cmp.Or(in.Project, ownerOf(k.x.Config.Labels)), own)
	out.Mark = guard.Mark(out.Findings)
	out.Running = k.x.State.Status == "running" || k.x.State.Status == "restarting" || k.x.State.Status == "paused"
	out.Policy = policyOf(k.raw)
	if in.Dry {
		out.Verdict, _, out.Critical = verdict(out.Findings, in.Who, false)
		return out, nil
	}
	if err := decide(out.Findings, in.Who); err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(c, makeLimit)
	defer cancel()
	hide := hides(want, in.Hidden, k.values)
	vols, undo, err := e.newVolumes(ctx, s, want, in.Project)
	if err != nil {
		return out, err
	}
	out.Volumes = vols
	// The new one is made while the old one still works: what the engine does
	// not accept interrupts nothing.
	id, err := e.create(ctx, in.Name+api.KeptEnd+"new", raw)
	if err != nil {
		undo()
		return out, e.unmade(err, hide, in.Name+api.KeptEnd+"new")
	}
	kept := in.Name + api.KeptEnd + in.ID[:12]
	stay := context.WithoutCancel(ctx)
	err = e.aside(ctx, k.x, kept)
	if err == nil {
		err = e.fill(ctx, in.ID, id, want.Mounts)
	}
	if err == nil {
		err = e.rename(ctx, id, in.Name)
	}
	if err == nil && out.Running {
		err = e.post(ctx, "/containers/"+id+"/start", nil)
	}
	if err != nil {
		_ = e.discard(stay, id)
		undo()
		if back := e.back(stay, in.ID, in.Name, out.Policy, out.Running); back != nil {
			c.Log.Warn("the old container could not be put back", "container", in.Name, "err", hide.Text(back.Error()))
			return out, fault.New(500, "CTR-NOT-BACK", "The change failed, and the old container could not be started again.", "Start the container "+in.Name+" by hand.").WithDetail(hide.Text(err.Error() + "\n" + back.Error()))
		}
		return out, e.unmade(err, hide, in.Name)
	}
	out.ID, out.Old.Name = id, kept
	return out, nil
}

func shared(l []string) error {
	f := fault.Spec("CTR-11-E2").With("containers", l)
	f.Message = "\"" + l[0] + "\" shares the network of this container."
	return f
}

// imageFor finds the image of the new container. If it is not to change, the
// very same one is used, even if its name leads to a newer one by now.
func (e *engine) imageFor(ctx context.Context, want *api.Plan, k knownThing) (*imageSays, error) {
	if want.Image != k.plan.Image {
		name, err := fullName(want.Image)
		if err != nil {
			return nil, err
		}
		img, err := e.says(ctx, name)
		if absent(err) {
			return nil, fault.New(404, "CTR-IMAGE-ABSENT", "The image is not on this server.", "Fetch it first.")
		} else if err != nil {
			return nil, e.plainly(err)
		}
		if e.podman {
			want.Image = name
		}
		return img, nil
	}
	if k.img == nil {
		return nil, fault.New(404, "CTR-IMAGE-ABSENT", "The image of this container is no longer on this server.", "Choose an image that can be fetched.")
	}
	if name, err := fullName(want.Image); err == nil {
		if now, err := e.says(ctx, name); err != nil || now.ID != k.img.ID {
			// The tag was moved or removed.
			if want.Image = nameWithSum(name, k.img); want.Image == "" {
				want.Image = k.img.ID
			}
		}
	}
	return k.img, nil
}

func policyOf(raw json.RawMessage) api.Restart {
	var v struct {
		HostConfig struct {
			RestartPolicy struct {
				Name              string
				MaximumRetryCount int
			}
		}
	}
	_ = json.Unmarshal(raw, &v)
	p := v.HostConfig.RestartPolicy
	return api.Restart{Name: p.Name, Tries: p.MaximumRetryCount}
}

func (e *engine) rename(ctx context.Context, id, name string) error {
	return e.post(ctx, "/containers/"+id+"/rename", url.Values{"name": {name}})
}

// setPolicy changes the engine's rule for restarts.
func (e *engine) setPolicy(ctx context.Context, id string, p api.Restart) error {
	if p.Name == "" {
		p.Name = "no"
	}
	if !slices.Contains([]string{"no", "on-failure", "unless-stopped", "always"}, p.Name) || p.Tries < 0 || p.Tries > 100 {
		return fault.Invalid("policy", "This is not a rule for restarts.")
	}
	body, _ := json.Marshal(obj{"RestartPolicy": obj{"Name": p.Name, "MaximumRetryCount": p.Tries}})
	return e.ask(ctx, http.MethodPost, "/containers/"+id+"/update", nil, body, nil)
}

// aside stops a container and gives it another name. Without a rule for
// restarts it stays stopped when the server starts again.
func (e *engine) aside(ctx context.Context, x body, name string) error {
	if s := x.State.Status; s == "running" || s == "restarting" || s == "paused" {
		if err := e.halt(ctx, x); err != nil {
			return err
		}
	}
	if err := e.setPolicy(ctx, x.ID, api.Restart{Name: "no"}); err != nil {
		return err
	}
	return e.rename(ctx, x.ID, name)
}

func (e *engine) halt(ctx context.Context, x body) error {
	wait := 10
	if t := x.Config.StopTimeout; t != nil {
		wait = min(max(*t, 0), maxTimeout)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(wait+30)*time.Second)
	defer cancel()
	return e.post(ctx, "/containers/"+x.ID+"/stop", nil)
}

// back gives a container its name and its rule again.
func (e *engine) back(ctx context.Context, id, name string, p api.Restart, start bool) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	x, _, err := e.one(ctx, id)
	if err != nil {
		return err
	}
	if x.Name != name {
		if err := e.rename(ctx, id, name); err != nil {
			return err
		}
	}
	if err := e.setPolicy(ctx, id, p); err != nil {
		return err
	}
	if !start {
		return nil
	}
	return e.post(ctx, "/containers/"+id+"/start", nil)
}

// fill copies folders of the old container into the new volumes (CTR-10-E2).
func (e *engine) fill(ctx context.Context, from, to string, l []api.PlanMount) error {
	for _, m := range l {
		if !m.Fill {
			continue
		}
		res, err := e.send(ctx, http.MethodGet, "/containers/"+from+"/archive", url.Values{"path": {m.Target}})
		if absent(err) {
			continue // there was nothing
		} else if err != nil {
			return err
		}
		// The archive begins with the folder itself.
		in, err := e.carry(ctx, http.MethodPut, "/containers/"+to+"/archive", url.Values{"path": {path.Dir(m.Target)}}, "application/x-tar", res.Body)
		res.Body.Close()
		if err != nil {
			return err
		}
		in.Body.Close()
	}
	return nil
}

// swap puts the earlier container back (CTR-10: way back).
func (b *broker) swap(c *ops.Call, in api.SwapIn) (out api.SwapOut, err error) {
	out.Log = []string{}
	if in.Now.Engine != in.Old.Engine || in.Name == "" || !strings.HasPrefix(in.Old.Name, in.Name+api.KeptEnd) && in.Old.Name != in.Name {
		return out, fault.Invalid("old", "These two containers do not belong together.")
	}
	e, err := b.writable(c, in.Old.Engine)
	if err != nil {
		return out, err
	}
	done, err := b.turns.take(c, "name:"+in.Name)
	if err != nil {
		return out, err
	}
	defer done()
	old, raw, err := e.changeable(c, in.Old)
	if err != nil {
		return out, err
	}
	// The container existed before, and it is judged like any start.
	if in.Start {
		l := e.scene(c, in.Rules).judge(old, raw)
		if _, err := api.Ask(l, guard.Mark(l), api.ActIn{Admin: in.Who.Admin, Reason: in.Who.Reason, Except: in.Who.Except}); err != nil {
			return out, err
		}
	}
	// From here on it goes on even if the caller leaves.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c), makeLimit)
	defer cancel()
	now := body{}
	if in.Now.ID != "" {
		if now, raw, err = e.changeable(ctx, in.Now); err != nil {
			if fault.From(err).Code != "CTR-06-E1" {
				return out, err
			}
			now = body{}
		}
	}
	was := now.State.Status == "running" || now.State.Status == "restarting"
	if now.ID != "" {
		out.Policy = policyOf(raw)
		if in.Drop {
			out.Log = e.lastLines(ctx, now)
			if now.State.Status != "exited" {
				_ = e.halt(ctx, now)
			}
			if err := e.discardKeeping(ctx, now.ID); err != nil {
				return out, e.plainly(err)
			}
		} else {
			kept := in.Name + api.KeptEnd + now.ID[:12]
			if err := e.aside(ctx, now, kept); err != nil {
				_ = e.back(ctx, now.ID, in.Name, out.Policy, was)
				return out, e.plainly(err)
			}
			out.Kept = &api.Ref{Engine: in.Old.Engine, ID: now.ID, Name: kept}
		}
	}
	if err := e.back(ctx, old.ID, in.Name, in.Policy, in.Start); err != nil {
		if out.Kept != nil { // the present one works better than none
			_ = e.aside(ctx, old, in.Old.Name)
			if again := e.back(ctx, now.ID, in.Name, out.Policy, was); again != nil {
				c.Log.Warn("neither container could be started", "container", in.Name, "err", again)
			}
		}
		return out, e.unmade(err, hider(nil), in.Name)
	}
	out.Ref = api.Ref{Engine: in.Old.Engine, ID: old.ID, Name: in.Name}
	return out, nil
}

// discardKeeping removes a container and none of its volumes: its successor
// or predecessor uses the same ones.
func (e *engine) discardKeeping(ctx context.Context, id string) error {
	if err := e.drop(ctx, "/containers/"+id, url.Values{"force": {"1"}}); err != nil && !absent(err) {
		return err
	}
	return nil
}

// lastLines reads the end of a log, without secrets.
func (e *engine) lastLines(ctx context.Context, x body) []string {
	out := []string{}
	res, err := e.send(ctx, http.MethodGet, "/containers/"+x.ID+"/logs", url.Values{"stdout": {"1"}, "stderr": {"1"}, "tail": {"50"}})
	if err != nil {
		return out
	}
	defer res.Body.Close()
	hide := redact.New(nil, *secrets(x)).Stream()
	d := &demux{r: bufio.NewReaderSize(io.LimitReader(res.Body, 1<<20), 64<<10), tty: x.Config.Tty}
	for len(out) < 100 {
		l, err := d.next()
		if err != nil {
			break
		}
		_, text := stamp(l.Text)
		text, _ = hide.Line(logline.Clean(text))
		out = append(out, text)
	}
	return out
}

// ---- Limits (CTR-09) -------------------------------------------------------------

func limitsOf(raw json.RawMessage) (l api.Limits) {
	var v struct {
		HostConfig struct{ Memory, NanoCpus, CpuQuota, CpuPeriod int64 } //nolint:revive // the engine's spelling
	}
	_ = json.Unmarshal(raw, &v)
	h := v.HostConfig
	l.Memory, l.CPUs, l.Restart = max(h.Memory, 0), float64(h.NanoCpus)/1e9, policyOf(raw)
	if l.CPUs == 0 && h.CpuQuota > 0 {
		if h.CpuPeriod == 0 {
			h.CpuPeriod = 100_000
		}
		l.CPUs = float64(h.CpuQuota) / float64(h.CpuPeriod)
	}
	return l
}

func (b *broker) limits(c *ops.Call, in api.LimitsIn) (out api.LimitsOut, err error) {
	e, err := b.writable(c, in.Engine)
	if err != nil {
		return out, err
	}
	x, raw, err := e.changeable(c, in.Ref)
	if err != nil {
		return out, err
	}
	out.Before = limitsOf(raw)
	wish := obj{}
	if m := in.Memory; m != nil && *m != out.Before.Memory {
		if *m == 0 {
			return out, mustReplace("memory")
		}
		if *m < 6<<20 || *m > 1<<50 {
			return out, fault.Invalid("memory", "Choose at least 6 MB.")
		}
		wish["Memory"], wish["MemorySwap"] = *m, *m
	}
	if n := in.CPUs; n != nil && *n != out.Before.CPUs {
		if *n == 0 {
			return out, mustReplace("cpus")
		}
		if !(*n >= 0.01 && *n <= 4096) {
			return out, fault.Invalid("cpus", "Choose at least 0.01 processors.")
		}
		if x.HostConfig.NanoCpus == 0 && out.Before.CPUs > 0 { // it was set in the other way
			wish["CpuPeriod"], wish["CpuQuota"] = 100_000, int64(*n*100_000+0.5)
		} else {
			wish["NanoCpus"] = cores(*n)
		}
	}
	if r := in.Restart; r != nil && *r != out.Before.Restart {
		if !slices.Contains([]string{"no", "on-failure", "unless-stopped", "always"}, r.Name) || r.Tries < 0 || r.Tries > 100 || r.Tries > 0 && r.Name != "on-failure" {
			return out, fault.Invalid("restart", "Choose never, after a failure, or always.")
		}
		wish["RestartPolicy"] = obj{"Name": r.Name, "MaximumRetryCount": r.Tries}
	}
	if len(wish) == 0 {
		out.After = out.Before
		return out, nil
	}
	body, _ := json.Marshal(wish)
	if err := decide(guard.CheckUpdate(body, guard.Facts{Policy: in.Rules.Policy, Podman: e.podman}), in.Who); err != nil {
		return out, err
	}
	if err := e.ask(c, http.MethodPost, "/containers/"+in.ID+"/update", nil, body, nil); err != nil {
		return out, e.plainly(err)
	}
	if _, raw, err = e.one(c, in.ID); err != nil {
		return out, e.plainly(err)
	}
	out.After = limitsOf(raw)
	return out, nil
}

func mustReplace(what string) error {
	return fault.New(409, "CTR-NEEDS-NEW", "The engine cannot take a limit away while the container exists.", "Change this in the settings of the container: it is made anew with them.").With("limit", what)
}
