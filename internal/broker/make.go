package broker

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/guard"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/redact"
	"github.com/nova-desktop/nova/internal/rpc"
)

// This file makes containers from plans (CTR-05). Every body that leaves here
// was built by put (plan.go) and judged by decide, in this order.

const makeLimit = 5 * time.Minute

// writable opens an engine that NOVA may change.
func (b *broker) writable(ctx context.Context, kind string) (*engine, error) {
	e, err := b.open(ctx, kind)
	if err != nil {
		return nil, err
	}
	if e.old {
		return nil, e.tooOld()
	}
	return e, nil
}

// changeable reads a container that NOVA may change.
func (e *engine) changeable(ctx context.Context, r api.Ref) (x body, raw json.RawMessage, err error) {
	if x, raw, err = e.same(ctx, r); err != nil {
		return x, raw, err
	}
	if t := toolOf(x.Config.Labels); t != "" {
		return x, raw, fault.New(409, "CTR-OTHER-TOOL", "This container is managed by "+t+".", "Change it there, so that two programs do not work against each other.").With("tool", t)
	}
	if rel := releaseOf(x); rel != nil {
		return x, raw, api.OfRelease(rel)
	}
	return x, raw, nil
}

// ---- Images ------------------------------------------------------------------

// says reads an image. ref is a full name or a fingerprint.
func (e *engine) says(ctx context.Context, ref string) (*imageSays, error) {
	var i imageSays
	if err := e.read(ctx, "/images/"+ref+"/json", nil, &i); err != nil {
		return nil, err
	}
	if !fingerprint.MatchString(i.ID) {
		return nil, errors.New("the engine names no fingerprint")
	}
	return &i, nil
}

// nameWithSum is the name of an image together with its fingerprint.
func nameWithSum(name string, i *imageSays) string {
	reg, repo := guard.ImageName(name)
	for _, r := range i.RepoDigests {
		a, n := guard.ImageName(r)
		if _, sum, ok := strings.Cut(r, "@"); ok && a == reg && n == repo && fingerprint.MatchString(sum) {
			return reg + "/" + repo + "@" + sum
		}
	}
	return ""
}

// Images whose makers describe an account without the rights of root, which
// they do not use by themselves.
var knownUsers = map[string]string{"library/node": "node"}

func facts(name string, i *imageSays, arch string) api.ImageFacts {
	f := api.ImageFacts{Name: name, Ports: []api.PlanPort{}, Folders: []string{}, Variables: []api.PlanVariable{}, Users: []string{}, Command: []string{}, Entrypoint: []string{}, ServerArch: arch}
	if i == nil {
		return f
	}
	c := i.Config
	f.Present, f.ID, f.Size, f.CreatedAt, f.Arch = true, i.ID, i.Size, moment(i.Created), i.Architecture
	f.Digest = nameWithSum(name, i)
	f.User, f.WorkFolder, f.HasCheck = c.User, c.WorkingDir, c.Healthcheck != nil && len(c.Healthcheck.Test) > 0 && c.Healthcheck.Test[0] != "NONE"
	for k := range c.ExposedPorts {
		in, proto, _ := strings.Cut(k, "/")
		if n, _ := strconv.Atoi(in); n > 0 {
			f.Ports = append(f.Ports, api.PlanPort{Inside: n, Protocol: cmp.Or(proto, "tcp"), Reach: api.ReachServer})
		}
	}
	slices.SortFunc(f.Ports, func(a, b api.PlanPort) int { return a.Inside - b.Inside })
	for p := range c.Volumes {
		f.Folders = append(f.Folders, path.Clean(p))
	}
	slices.Sort(f.Folders)
	hide := redact.New(nil)
	for _, v := range c.Env {
		n, x, _ := strings.Cut(v, "=")
		f.Variables = append(f.Variables, api.PlanVariable{Name: n, Value: cover(hide, n, x)})
	}
	if u := knownUsers[repoOf(name)]; u != "" && rootInside(c.User) {
		f.Users = append(f.Users, u)
	}
	f.Command, f.Entrypoint = append(f.Command, c.Cmd...), append(f.Entrypoint, c.Entrypoint...)
	return f
}

func repoOf(name string) string { _, r := guard.ImageName(name); return r }

func rootInside(user string) bool {
	u, _, _ := strings.Cut(user, ":")
	return u == "" || u == "root" || u == "0"
}

func (e *engine) arch(ctx context.Context) string {
	var v struct{ Arch string }
	_ = e.read(ctx, "/version", nil, &v)
	return v.Arch
}

func (b *broker) describe(c *ops.Call, in api.DescribeIn) (out api.ImageFacts, err error) {
	name, err := fullName(in.Image)
	if err != nil {
		return out, err
	}
	if err := origin(name, in.Rules); err != nil {
		return out, err
	}
	e, err := b.open(c, in.Engine)
	if err != nil {
		return out, err
	}
	i, err := e.says(c, name)
	if err != nil && !absent(err) {
		return out, e.plainly(err)
	}
	return facts(name, i, e.arch(c)), nil
}

// fetchImage gets an image if it is not here, for a container of a person.
func (b *broker) fetchImage(c *ops.Call, in api.DescribeIn, s *rpc.Stream) error {
	name, err := fullName(in.Image)
	if err != nil {
		return err
	}
	if err := origin(name, in.Rules); err != nil {
		return err
	}
	e, err := b.writable(c, in.Engine)
	if err != nil {
		return err
	}
	done, err := b.turns.take(c, "fetch")
	if err != nil {
		return err
	}
	defer done()
	i, err := e.says(c, name)
	if absent(err) {
		if _, err = e.bring(c, name, "", in.Login, in.Rules, func(p api.PullStep) error { return s.Send(api.FetchStep{Done: p.Done, Total: p.Total}) }); err == nil {
			i, err = e.says(c, name)
		}
	}
	if err != nil {
		return e.plainly(err)
	}
	f := facts(name, i, e.arch(c))
	return s.Send(api.FetchStep{Image: &f})
}

// ---- The guard ------------------------------------------------------------------

// fixed tells that only root can exchange a part of the way to p. What p
// itself is does not matter: its place in the folder above is what counts.
func fixed(p string) bool {
	for p != "/" {
		p = filepath.Dir(p)
		i, err := os.Lstat(p)
		if err != nil || !i.IsDir() {
			return false
		}
		s, ok := i.Sys().(*syscall.Stat_t)
		if !ok || s.Uid != 0 || i.Mode().Perm()&0o022 != 0 {
			return false
		}
	}
	return true
}

// wanted judges a body that is about to be sent. own are volumes without a
// name that the container had before.
func (s *scene) wanted(raw []byte, img *imageSays, project string, own []string) []guard.Finding {
	return s.wantedOf(raw, img, project, "", own)
}

// wantedOf is the same for a part of a stack that belongs to the project owner.
func (s *scene) wantedOf(raw []byte, img *imageSays, project, owner string, own []string) []guard.Finding {
	user, byNova := "", false
	if img != nil {
		user = img.Config.User
		byNova = slices.ContainsFunc(img.RepoTags, func(t string) bool { return strings.HasPrefix(ownTag(t), ownImages) })
	}
	project = s.rules.Same(project)
	return guard.Check(raw, guard.Facts{Policy: s.rules.Policy, Podman: s.podman, Project: project, Owner: owner, Folder: cmp.Or(s.rules.Folders[project], s.rules.Folders[owner]), ImageUser: user, Own: byNova,
		Production: s.rules.Production, Cloud: s.rules.Cloud, Resolve: filepath.EvalSymlinks, Fixed: fixed, Same: s.rules.Same,
		Network: func(n string) guard.Group { return s.networks()[n] },
		Volume: func(n string) guard.Group {
			g := s.volumes()[n]
			if slices.Contains(own, n) {
				g.Project = project
			}
			return g
		},
		Container: func(n string) guard.Group { return s.containers()[n] }})
}

// verdict applies findings to a person. An exception that an administrator
// made for the same findings counts for administrators only: somebody else
// could use the rights of the container with another program.
func verdict(l []guard.Finding, w api.Who, existing bool) (word string, f []guard.Finding, critical bool) {
	refused, asks := guard.Stops(l, w.Admin, existing)
	if len(refused) > 0 {
		return "refused", refused, false
	}
	if w.Admin && slices.Contains(w.Except, guard.Mark(l)) {
		asks = slices.DeleteFunc(asks, func(x guard.Finding) bool { return guard.Border(x.Rule) })
	}
	critical = slices.ContainsFunc(asks, func(x guard.Finding) bool { return x.Critical })
	if critical && !w.Critical || len(asks) > 0 && !w.Reason {
		return "asks", asks, critical
	}
	return "", nil, critical
}

func decide(l []guard.Finding, w api.Who) error { return decideOn(l, w, false) }

func decideOn(l []guard.Finding, w api.Who, existing bool) error {
	switch word, f, critical := verdict(l, w, existing); word {
	case "refused":
		// CTR-05-E1: the setting and its danger are in the findings.
		return fault.New(403, "CTR-GUARD-REFUSED", "The guard does not allow these settings.", "Change them, or ask an administrator.").With("findings", f)
	case "asks":
		return fault.New(409, "CTR-GUARD-ASKS", "These settings give the container rights over the server.", "Read what it may do, and give a reason if it shall be like this.").With("findings", f).With("critical", critical)
	}
	return nil
}

// ---- Making ------------------------------------------------------------------------

// finish fills in what NOVA sets by itself.
func finish(top, host obj, p api.Plan, project string, hidden []string, w api.Who, watched bool) ([]byte, error) {
	top["HostConfig"] = host
	raw, err := json.Marshal(top)
	if err != nil {
		return nil, err
	}
	if raw, err = guard.Tighten(raw, "", w.Admin); err != nil {
		return nil, err
	}
	if top, err = loose(raw); err != nil {
		return nil, err
	}
	host = top["HostConfig"].(obj)
	if watched {
		host["RestartPolicy"] = policy(p.Restart, p.Tries)
	}
	if p.Memory == 0 && !w.Admin {
		putMemory(host, guard.StandardMemory)
	}
	marks(top, project, hidden, true)
	return json.Marshal(top)
}

// loose reads a body without losing a digit of a number.
func loose(raw []byte) (o obj, err error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	err = d.Decode(&o)
	return o, err
}

func hiddenNames(l []string) ([]string, error) {
	for _, n := range l {
		if !envRule.MatchString(n) {
			return nil, fault.Invalid("hidden", "This is not the name of a variable.")
		}
	}
	return l, nil
}

// hides knows the values of a plan that look like secrets.
func hides(p api.Plan, hidden []string, more map[string]string) *redact.Redactor {
	x := redact.NewPrints()
	for _, v := range p.Variables {
		if v.Keep {
			v.Value = more[v.Name]
		}
		if slices.Contains(hidden, v.Name) || v.Secret || v.Keep || redact.SecretName(v.Name) {
			addSecret(x, v.Name, v.Value)
		}
	}
	return redact.New(nil, *x)
}

var portSaid = regexp.MustCompile(`:([0-9]{1,5})(?:[: ]|$)`)

// unmade explains why a container could not be made or started.
func (e *engine) unmade(err error, hide *redact.Redactor, name string) error {
	var r *refusal
	if !errors.As(err, &r) {
		return e.plainly(err)
	}
	said := hide.Text(short(r.message))
	low := strings.ToLower(said)
	switch {
	case strings.Contains(low, "port is already allocated"), strings.Contains(low, "address already in use"):
		f := fault.New(409, "CTR-PORT-TAKEN", "A port of this container is used by another program.", "Choose another port and try again.").WithDetail(said)
		if m := portSaid.FindStringSubmatch(said); m != nil {
			n, _ := strconv.Atoi(m[1])
			f.Message = "The port " + m[1] + " is used by another program."
			f = f.With("port", n)
		}
		return f
	case r.status == http.StatusConflict && strings.Contains(low, "name"):
		return nameTaken(name)
	case strings.Contains(low, "bind source path does not exist"):
		return fault.New(422, "CTR-FOLDER-ABSENT", "A folder that the container shall get does not exist.", "Create the folder first, or choose another one.").WithDetail(said)
	case strings.Contains(low, "no such image"):
		return fault.New(404, "CTR-IMAGE-ABSENT", "The image is not on this server.", "Fetch it first.").WithDetail(said)
	case strings.Contains(low, "network") && strings.Contains(low, "not found"):
		return fault.New(404, "CTR-NETWORK-ABSENT", "A network that the container shall join does not exist.", "Choose another network.").WithDetail(said)
	}
	return fault.New(422, "CTR-NOT-STARTED", "The container could not be started with these settings.", "Read the engine's own words in the details.").WithDetail(said)
}

func nameTaken(name string) error {
	f := fault.Spec("CTR-05-E3")
	return f.With("name", name)
}

func (e *engine) taken(ctx context.Context, name string) (bool, error) {
	var x body
	err := e.read(ctx, "/containers/"+name+"/json", nil, &x)
	if absent(err) {
		return false, nil
	}
	return err == nil, err
}

// connected tells whether data at this place are kept outside.
func connected(target string, l []api.PlanMount) bool {
	return slices.ContainsFunc(l, func(m api.PlanMount) bool {
		return m.Kind != "memory" && (m.Target == target || strings.HasPrefix(target, m.Target+"/"))
	})
}

func lostOf(i *imageSays, p api.Plan) []string {
	out := []string{}
	for t := range i.Config.Volumes {
		if t = path.Clean(t); !connected(t, p.Mounts) {
			out = append(out, t)
		}
	}
	slices.Sort(out)
	return out
}

// newVolumes makes the volumes that do not exist, with the mark of the
// project. undo removes those that were made.
func (e *engine) newVolumes(ctx context.Context, s *scene, p api.Plan, project string) (made []string, undo func(), err error) {
	made = []string{}
	undo = func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		for _, n := range made {
			_ = e.drop(ctx, "/volumes/"+n, nil)
		}
	}
	for _, m := range p.Mounts {
		if m.Kind != "volume" || s.volumes()[m.Source].Known || slices.Contains(made, m.Source) {
			continue
		}
		mark := rand.Text()
		b, _ := json.Marshal(obj{"Name": m.Source, "Driver": "local", "Labels": map[string]string{api.LabelProject: project, api.LabelMade: mark}})
		if err = e.ask(ctx, http.MethodPost, "/volumes/create", nil, b, nil); err != nil {
			undo()
			return made, undo, e.plainly(err)
		}
		// Creating one that exists is no error for the engine, and the guard
		// has judged this name as one that does not exist.
		v, err := e.volume(ctx, m.Source)
		if err == nil && (v.Labels[api.LabelMade] != mark || v.Driver != "local" || len(v.Options) > 0) {
			err = fault.New(409, "CTR-VOLUME-TAKEN", "Somebody else made a volume of this name at the same moment.", "Try again.").With("name", m.Source)
		}
		if err != nil {
			undo()
			return made, undo, e.plainly(err)
		}
		made = append(made, m.Source)
	}
	return made, undo, nil
}

func (b *broker) make(c *ops.Call, in api.MakeIn) (out api.MakeOut, err error) {
	p := in.Plan
	if err := checkPlan(&p, nil); err != nil {
		return out, err
	}
	hidden, err := hiddenNames(in.Hidden)
	if err != nil {
		return out, err
	}
	e, err := b.writable(c, in.Engine)
	if err != nil {
		return out, err
	}
	done, err := b.turns.take(c, "name:"+p.Name)
	if err != nil {
		return out, err
	}
	defer done()
	name, _ := fullName(p.Image)
	img, err := e.says(c, name)
	if absent(err) && !in.Dry {
		return out, fault.New(404, "CTR-IMAGE-ABSENT", "The image is not on this server.", "Fetch it first.")
	} else if err != nil && !absent(err) {
		return out, e.plainly(err)
	}
	if e.podman {
		p.Image = name // it would ask which registry a short name means
	}
	top, host := obj{}, obj{}
	put(top, host, nil, p, nil, e.podman)
	raw, err := finish(top, host, p, in.Project, hidden, in.Who, in.Watched)
	if err != nil {
		return out, err
	}
	s := e.scene(c, in.Rules)
	out = api.MakeOut{Ref: api.Ref{Engine: in.Engine, Name: p.Name}, Findings: s.wanted(raw, img, in.Project, nil), Lost: []string{}, Volumes: []string{}}
	out.Mark = guard.Mark(out.Findings)
	if img != nil {
		out.Image, out.Lost = img.ID, lostOf(img, p)
	}
	if in.Dry {
		out.Verdict, _, out.Critical = verdict(out.Findings, in.Who, false)
		if out.NameTaken, err = e.taken(c, p.Name); err != nil {
			err = e.plainly(err)
		}
		return out, err
	}
	if err := decide(out.Findings, in.Who); err != nil {
		return out, err
	}
	hide := hides(p, hidden, nil)
	ctx, cancel := context.WithTimeout(c, makeLimit)
	defer cancel()
	vols, undo, err := e.newVolumes(ctx, s, p, in.Project)
	if err != nil {
		return out, err
	}
	out.Volumes = vols
	id, err := e.create(ctx, p.Name, raw)
	if err == nil {
		if err = e.post(ctx, "/containers/"+id+"/start", nil); err != nil {
			_ = e.discard(ctx, id)
		}
	}
	if err != nil {
		undo()
		return out, e.unmade(err, hide, p.Name)
	}
	out.ID = id
	return out, nil
}

func (e *engine) create(ctx context.Context, name string, raw []byte) (string, error) {
	var made struct{ ID string }
	if err := e.ask(ctx, http.MethodPost, "/containers/create", url.Values{"name": {name}}, raw, &made); err != nil {
		return "", err
	}
	return made.ID, valid(made.ID)
}

// ---- Reading the plan of a container ---------------------------------------------------

// sharing are the containers that live in the network of x.
func (e *engine) sharing(ctx context.Context, x body) ([]string, error) {
	var l []struct {
		ID         string `json:"Id"`
		Names      []string
		HostConfig struct{ NetworkMode string }
	}
	out := []string{}
	if err := e.read(ctx, "/containers/json", url.Values{"all": {"1"}}, &l); err != nil {
		return out, err
	}
	for _, o := range l {
		if r, ok := strings.CutPrefix(o.HostConfig.NetworkMode, "container:"); ok && (r == x.ID || r == x.Name) && len(o.Names) > 0 {
			out = append(out, strings.TrimPrefix(o.Names[0], "/"))
		}
	}
	slices.Sort(out)
	return out, nil
}

// knownThing is a container together with what its image says, as far as it is
// still here.
type knownThing struct {
	x      body
	raw    json.RawMessage
	img    *imageSays
	plan   api.Plan
	values map[string]string
}

func (e *engine) known(ctx context.Context, r api.Ref) (k knownThing, err error) {
	if k.x, k.raw, err = e.same(ctx, r); err != nil {
		return k, err
	}
	ref := k.x.Image
	if identity.MatchString(ref) { // Podman leaves the kind of sum out
		ref = "sha256:" + ref
	}
	if fingerprint.MatchString(ref) {
		if k.img, err = e.says(ctx, ref); err != nil && !absent(err) {
			return k, e.plainly(err)
		}
	}
	k.plan, k.values, err = planOf(k.x, k.raw, k.img)
	return k, err
}

func (b *broker) plan(c *ops.Call, in api.PlanIn) (out api.PlanOut, err error) {
	e, err := b.open(c, in.Engine)
	if err != nil {
		return out, err
	}
	k, err := e.known(c, in.Ref)
	if err != nil {
		return out, err
	}
	name, err := fullName(k.plan.Image)
	if err != nil {
		name = k.plan.Image // NOVA's own, or only a fingerprint
	}
	out = api.PlanOut{Plan: k.plan, Image: facts(name, k.img, e.arch(c)), Project: k.x.Config.Labels[api.LabelProject]}
	out.Sharing, err = e.sharing(c, k.x)
	return out, e.plainly(err)
}
