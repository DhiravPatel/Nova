package broker

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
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
	"github.com/nova-desktop/nova/internal/db/recipe"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
)

const (
	pullLimit  = 30 * time.Minute
	readyLimit = 2 * time.Minute
	hostname   = "database" // inside; the check of MongoDB uses it
)

func (e *engine) tooOld() error {
	f := fault.Spec("CTR-01-E2")
	f.Message, f.Next = "This "+e.name+" version no longer gets security updates.", "Looking works. Upgrade the engine to change containers here."
	return f
}

// ---- What is offered and what is there -------------------------------------

func (b *broker) dbOffer(*ops.Call, nothing) ([]api.DbOffer, error) { return offer(time.Now()), nil }

func offer(now time.Time) []api.DbOffer {
	out := []api.DbOffer{}
	for _, i := range recipe.Images {
		o := api.DbOffer{Image: i, Support: "supported"}
		if t, err := time.Parse(time.DateOnly, i.Until); err == nil {
			switch {
			case now.After(t):
				o.Support = "ended"
			case now.AddDate(1, 0, 0).After(t):
				o.Support = "ending"
			}
		}
		out = append(out, o)
	}
	return out
}

func known(x body) (recipe.Known, bool) {
	return recipe.Recognise(x.Config.Image, x.Config.Env, func(port int) bool {
		n := strconv.Itoa(port) + "/tcp"
		_, ok := x.NetworkSettings.Ports[n]
		if len(x.NetworkSettings.Ports) == 0 { // stopped, or in the network of the server
			_, ok = x.Config.ExposedPorts[n]
		}
		return ok
	})
}

func (b *broker) dbLook(c *ops.Call, in api.DbLookIn) ([]api.DbFound, error) {
	out := []api.DbFound{}
	e, err := b.open(c, in.Engine)
	if err != nil {
		return out, err
	}
	var l []struct{ ID string }
	if err := e.read(c, "/containers/json", url.Values{"all": {"1"}}, &l); err != nil {
		return out, e.plainly(err)
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for _, x := range l {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			x, _, err := e.one(c, x.ID)
			if err != nil {
				return // it was removed meanwhile
			}
			if k, ok := known(x); ok {
				mu.Lock()
				defer mu.Unlock()
				out = append(out, found(in.Engine, x, k))
			}
		})
	}
	wg.Wait()
	slices.SortFunc(out, func(a, b api.DbFound) int { return strings.Compare(a.Name, b.Name) })
	return out, c.Err()
}

func found(kind string, x body, k recipe.Known) api.DbFound {
	l := x.Config.Labels
	f := api.DbFound{Ref: api.Ref{Engine: kind, ID: x.ID, Name: x.Name}, Image: x.Config.Image, Kind: k.Kind, Version: k.Version, Running: x.State.Status == "running", Inside: k.Port, Access: k.Access,
		Project: l[composeProject], Service: l[composeService], Folder: l["com.docker.compose.project.working_dir"], Ports: []api.Port{}, Inner: []string{}, Mounts: []api.Mount{}}
	if f.Project == "" {
		f.Project = l[api.LabelProject]
	}
	if n := l[api.LabelDatabase]; n != "" && x.Name == api.DbPrefix+n {
		f.Installed = n
	}
	if h := x.State.Health; h != nil && h.Status != "none" {
		f.Health = h.Status
	}
	name := strconv.Itoa(k.Port) + "/tcp"
	ports := x.NetworkSettings.Ports[name]
	if len(ports) == 0 && !f.Running {
		ports = x.HostConfig.PortBindings[name] // as it will be when it starts
	}
	add := func(address string, port int) {
		f.Ports = append(f.Ports, api.Port{Address: address, Port: port, Inside: k.Port, Protocol: "tcp"})
	}
	for _, p := range ports {
		n, _ := strconv.Atoi(p.HostPort)
		if p.HostIp == "" { // the engine takes every address then
			p.HostIp = "0.0.0.0"
		}
		add(p.HostIp, n)
	}
	if x.HostConfig.NetworkMode == "host" {
		add("0.0.0.0", k.Port) // nothing lies between, and these images listen everywhere
	}
	for _, n := range x.NetworkSettings.Networks {
		for _, a := range []string{n.IPAddress, n.GlobalIPv6Address} {
			if a != "" {
				f.Inner = append(f.Inner, a)
			}
		}
	}
	slices.Sort(f.Inner)
	for _, m := range x.Mounts {
		f.Mounts = append(f.Mounts, api.Mount{Kind: m.Type, Name: m.Name, Source: m.Source, Target: m.Destination, ReadOnly: !m.RW})
	}
	return f
}

// ---- Installing ------------------------------------------------------------

// plan is a checked wish, with everything that is sent to the engine.
type plan struct {
	in      api.DbInstallIn
	img     recipe.Image
	command []string
	files   []file // put into the container before it starts
	account string // statements for the application's account
	made    string // mark of this installation
}

type file struct {
	path, content string
	owner         int
	mode          int64
}

func newPlan(in api.DbInstallIn) (p plan, err error) {
	img, ok := recipe.Find(in.Kind, in.Version)
	if !ok {
		return p, fault.Invalid("version", "NOVA does not install this kind and version.")
	}
	for _, err := range []error{recipe.Name(in.Name), recipe.Port(in.Port), recipe.Project(in.Project), recipe.NewPassword("adminPassword", in.AdminPassword)} {
		if err != nil {
			return p, err
		}
	}
	if in.MemoryMB < img.NeedsMB {
		return p, fault.Spec("DBS-03-E1").With("needsMB", img.NeedsMB)
	}
	set, err := recipe.Tune(in.Kind, in.Size, in.MemoryMB)
	if err != nil {
		return p, err
	}
	p = plan{in: in, img: img, made: rand.Text()}
	server := map[string]string{recipe.Postgres: "postgres", recipe.MySQL: "mysqld", recipe.MariaDB: "mariadbd", recipe.MongoDB: "mongod"}[in.Kind]
	if server == "" { // Valkey and Redis read everything from one file
		if in.Database != "" {
			return p, fault.Invalid("database", "This kind has no databases with names.")
		}
		who, err := recipe.Accounts(in.AdminPassword, in.User, in.Password)
		if err != nil {
			return p, err
		}
		p.command = []string{in.Kind + "-server", recipe.ServerFile}
		p.files = []file{{recipe.ServerFile, recipe.File(in.Kind, set) + "dir " + img.Data + "\n" + who, 0, 0o444}}
		return p, nil
	}
	p.command = append([]string{server}, recipe.Args(in.Kind, set)...)
	p.files = []file{{recipe.SecretFile, in.AdminPassword, img.SecretOwner, 0o400}}
	p.account, err = recipe.Application(in.Kind, in.Database, in.User, in.Password, "%")
	return p, err
}

func (p plan) thing() string { return api.DbPrefix + p.in.Name }

func (p plan) labels() map[string]string {
	l := map[string]string{api.LabelDatabase: p.in.Name, api.LabelKind: p.in.Kind, api.LabelVersion: p.in.Version, api.LabelMade: p.made}
	if p.in.Project != "" {
		l[api.LabelProject] = p.in.Project
	}
	return l
}

// body is the whole wish to the engine. The password is not in it: whoever may
// inspect a container reads its environment. The images take it from a file
// instead, which is put into the container before it starts and which only
// root on the server and in the container can read.
func (p plan) body(image string, podman bool) []byte {
	env := []string{}
	for _, v := range p.img.Variables {
		if strings.HasSuffix(v, "_FILE") {
			env = append(env, v+"="+recipe.SecretFile)
		} else {
			env = append(env, v+"="+p.img.Admin)
		}
	}
	logs := map[string]any{"Type": "json-file", "Config": map[string]string{"max-size": "10m", "max-file": "3"}}
	if podman {
		logs = map[string]any{"Type": "k8s-file", "Config": map[string]string{"max-size": "30m"}}
	}
	second := int64(time.Second)
	type m = map[string]any
	b, _ := json.Marshal(m{
		"Image": image, "Hostname": hostname, "Env": env, "Cmd": p.command, "Labels": p.labels(), "StopTimeout": p.img.StopSec,
		"Healthcheck": m{"Test": append([]string{"CMD"}, p.img.Check...), "Interval": 30 * second, "Timeout": 20 * second, "Retries": 3, "StartPeriod": 120 * second},
		"HostConfig": m{
			"Memory": int64(p.in.MemoryMB) << 20, "PidsLimit": 1024, "ShmSize": int64(max(p.in.MemoryMB/4, 64)) << 20,
			"CapDrop": []string{"ALL"}, "CapAdd": p.img.Rights, "SecurityOpt": []string{"no-new-privileges"},
			"RestartPolicy": m{"Name": "unless-stopped"}, "LogConfig": logs,
			// The address is not a value of the request (DBS-R4).
			"PortBindings": m{strconv.Itoa(p.img.Port) + "/tcp": []m{{"HostIp": "127.0.0.1", "HostPort": strconv.Itoa(p.in.Port)}}},
			"Mounts":       []m{{"Type": "volume", "Source": p.thing(), "Target": p.img.Data}},
		},
	})
	return b
}

func (p plan) archive() ([]byte, error) {
	var b bytes.Buffer
	t := tar.NewWriter(&b)
	err := t.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: "etc/nova/", Mode: 0o755})
	for _, f := range p.files {
		if err == nil {
			err = t.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: strings.TrimPrefix(f.path, "/"), Mode: f.mode, Uid: f.owner, Size: int64(len(f.content))})
		}
		if err == nil {
			_, err = io.WriteString(t, f.content)
		}
	}
	return b.Bytes(), errors.Join(err, t.Close())
}

// allowed asks the guard about the very bytes that will be sent. Nobody can
// give a reason here: what NOVA builds itself must need none.
func (p plan) allowed(body []byte, podman bool) error {
	r := p.in.Rules
	refused, asks := guard.Stops(guard.Check(body, guard.Facts{Policy: r.Policy, Podman: podman, Project: p.in.Project, Production: r.Production, Cloud: r.Cloud, Resolve: filepath.EvalSymlinks,
		Volume: func(n string) guard.Group { // the caller has just made it, marked for this project
			if n != p.thing() {
				return guard.Group{}
			}
			return guard.Group{Known: true, Project: p.in.Project, Driver: "local"}
		}}), false, false)
	if l := append(refused, asks...); len(l) > 0 {
		return fault.New(403, "CTR-GUARD-REFUSED", "The guard does not allow this container to run.", "An administrator can look at the reasons and change the rules.").With("findings", l)
	}
	return nil
}

func (b *broker) dbInstall(c *ops.Call, in api.DbInstallIn, s *rpc.Stream) (err error) {
	p, err := newPlan(in)
	if err != nil {
		return err
	}
	e, err := b.open(c, in.Engine)
	if err != nil {
		return err
	}
	if e.old {
		return e.tooOld()
	}
	if err := e.vacant(c, p.thing()); err != nil {
		return err
	}
	image, version, err := e.pull(c, p.img, s)
	if err != nil {
		return err
	}
	body := p.body(image, e.podman)
	if err := p.allowed(body, e.podman); err != nil {
		return err
	}
	step := func(n string) error { return s.Send(api.DbStep{Step: n}) }
	if err := step("create"); err != nil {
		return err
	}
	id := ""
	defer func() {
		if err != nil {
			e.takeBack(context.WithoutCancel(c), p, id, c)
		}
	}()
	vol, _ := json.Marshal(map[string]any{"Name": p.thing(), "Driver": "local", "Labels": p.labels()})
	if err := e.ask(c, http.MethodPost, "/volumes/create", nil, vol, nil); err != nil {
		return e.plainly(err)
	}
	// Creating a volume that exists is no error for the engine, so whose it is
	// has to be looked up.
	if v, err := e.volume(c, p.thing()); err != nil {
		return e.plainly(err)
	} else if v.Labels[api.LabelMade] != p.made || v.Driver != "local" || len(v.Options) > 0 {
		return taken()
	}
	var made struct{ ID string }
	if err := e.ask(c, http.MethodPost, "/containers/create", url.Values{"name": {p.thing()}}, body, &made); err != nil {
		var r *refusal
		if errors.As(err, &r) && r.status == http.StatusConflict {
			return taken()
		}
		return e.plainly(err)
	}
	if err := valid(made.ID); err != nil {
		return err
	}
	id = made.ID
	files, err := p.archive()
	if err != nil {
		return err
	}
	if err := e.put(c, "/containers/"+id+"/archive", url.Values{"path": {"/"}}, files); err != nil {
		return e.plainly(err)
	}
	if err := step("start"); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(c, readyLimit)
	defer cancel()
	if err := e.post(ctx, "/containers/"+id+"/start", nil); err != nil {
		var r *refusal
		if errors.As(err, &r) && (strings.Contains(r.message, "port is already allocated") || strings.Contains(r.message, "address already in use")) {
			return fault.Spec("DBS-03-E2").With("port", in.Port).WithDetail(r.message)
		}
		return e.plainly(err)
	}
	if err := step("wait"); err != nil {
		return err
	}
	if err := e.ready(ctx, id, p); err != nil {
		return err
	}
	if p.account != "" {
		if err := step("account"); err != nil {
			return err
		}
		if _, err := e.script(ctx, id, in.Kind, p.account, recipe.Access{User: p.img.Admin, Password: in.AdminPassword}); err != nil {
			return e.told(err, "DBS-ACCOUNT", "The database runs, but the account could not be created. Everything was taken back.", copyNext, in.AdminPassword, in.Password)
		}
	}
	return s.Send(api.DbStep{Step: "done", Installed: &api.DbInstalled{Ref: api.Ref{Engine: in.Engine, ID: id, Name: p.thing()}, Volume: p.thing(), Image: image, Version: version, Port: in.Port, Admin: p.img.Admin}})
}

func taken() error {
	return fault.New(409, "DBS-NAME-TAKEN", "There is a database of this name already.", "Choose another name.")
}

type volume struct {
	Driver  string
	Labels  map[string]string
	Options map[string]string
}

func (e *engine) volume(ctx context.Context, name string) (v volume, err error) {
	return v, e.read(ctx, "/volumes/"+name, nil, &v)
}

func absent(err error) bool {
	var r *refusal
	return errors.As(err, &r) && r.status == http.StatusNotFound
}

// vacant makes sure that nothing carries the name. thing is the fixed prefix
// and a checked name.
func (e *engine) vacant(ctx context.Context, thing string) error {
	var x body
	if err := e.read(ctx, "/containers/"+thing+"/json", nil, &x); err == nil {
		return taken()
	} else if !absent(err) {
		return e.plainly(err)
	}
	if _, err := e.volume(ctx, thing); err == nil {
		return fault.New(409, "DBS-DATA-LEFT", "The data of an earlier database of this name are still here.", "Choose another name, or remove the old data first.")
	} else if !absent(err) {
		return e.plainly(err)
	}
	return nil
}

func (e *engine) put(ctx context.Context, path string, q url.Values, archive []byte) error {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	res, err := e.carry(ctx, http.MethodPut, path, q, "application/x-tar", bytes.NewReader(archive))
	if err != nil {
		return err
	}
	return res.Body.Close()
}

// takeBack removes what this installation made, and nothing else.
func (e *engine) takeBack(ctx context.Context, p plan, id string, c *ops.Call) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if id != "" {
		if err := e.drop(ctx, "/containers/"+id, url.Values{"force": {"1"}, "v": {"1"}}); err != nil {
			c.Log.Warn("a container was left after a failed installation", "container", p.thing(), "err", err)
		}
	}
	if v, err := e.volume(ctx, p.thing()); err == nil && v.Labels[api.LabelMade] == p.made {
		if err := e.drop(ctx, "/volumes/"+p.thing(), nil); err != nil {
			c.Log.Warn("a volume was left after a failed installation", "volume", p.thing(), "err", err)
		}
	}
}

func (e *engine) drop(ctx context.Context, path string, q url.Values) error {
	res, err := e.send(ctx, http.MethodDelete, path, q)
	if err != nil {
		return err
	}
	return res.Body.Close()
}

// pull fetches the image by its tag and returns its name with the digest, by
// which the container is created, and its exact version.
func (e *engine) pull(ctx context.Context, img recipe.Image, s *rpc.Stream) (name, version string, err error) {
	ctx, cancel := context.WithTimeout(ctx, pullLimit)
	defer cancel()
	failed := func(detail string) error {
		return fault.New(502, "DBS-PULL", "The image of the database could not be fetched.", "Check whether this server reaches the internet, and try again.").WithDetail(detail)
	}
	if err := s.Send(api.DbStep{Step: "pull"}); err != nil {
		return "", "", err
	}
	res, err := e.send(ctx, http.MethodPost, "/images/create", url.Values{"fromImage": {img.Image}, "tag": {img.Version}})
	if err != nil {
		var r *refusal
		if errors.As(err, &r) {
			return "", "", failed(r.message)
		}
		return "", "", e.plainly(err)
	}
	defer res.Body.Close()
	var l layers
	d := json.NewDecoder(res.Body)
	for last := time.Now(); ; {
		var m pulled
		if err := d.Decode(&m); errors.Is(err, io.EOF) {
			break
		} else if ctx.Err() != nil {
			return "", "", ctx.Err()
		} else if err != nil {
			return "", "", failed(err.Error())
		}
		if m.Error != "" {
			return "", "", failed(m.Error)
		}
		if l.add(m); time.Since(last) > 300*time.Millisecond {
			last = time.Now()
			if err := s.Send(l.step()); err != nil {
				return "", "", err
			}
		}
	}
	if err := s.Send(l.step()); err != nil {
		return "", "", err
	}
	var i struct {
		RepoDigests []string
		Config      struct{ Env []string }
	}
	if err := e.read(ctx, "/images/"+img.Image+":"+img.Version+"/json", nil, &i); err != nil {
		return "", "", failed(err.Error())
	}
	reg, repo := guard.ImageName(img.Image)
	for _, r := range i.RepoDigests {
		a, n := guard.ImageName(r)
		if _, sum, ok := strings.Cut(r, "@sha256:"); ok && a == reg && n == repo && identity.MatchString(sum) {
			name = img.Image + "@sha256:" + sum
		}
	}
	if name == "" {
		return "", "", failed("the engine names no fingerprint")
	}
	for _, v := range i.Config.Env {
		if n, x, _ := strings.Cut(v, "="); n == img.Digits {
			version = recipe.Digits(x)
		}
	}
	return name, version, nil
}

type pulled struct {
	ID, Status, Error string
	ProgressDetail    struct{ Current, Total int64 }
}

// layers adds up the parts of an image, which arrive side by side.
type layers map[string]*[2]int64

func (l *layers) add(m pulled) {
	if *l == nil {
		*l = layers{}
	}
	switch m.Status {
	case "Downloading":
		if m.ProgressDetail.Total > 0 {
			(*l)[m.ID] = &[2]int64{m.ProgressDetail.Current, m.ProgressDetail.Total}
		}
	case "Download complete", "Pull complete":
		if x := (*l)[m.ID]; x != nil {
			x[0] = x[1]
		}
	}
}

func (l layers) step() api.DbStep {
	s := api.DbStep{Step: "pull"}
	for _, x := range l {
		s.Done, s.Total = s.Done+x[0], s.Total+x[1]
	}
	return s
}

// ready waits until the database answers. The check of the engine itself runs
// too seldom for that, so the same one is asked here.
func (e *engine) ready(ctx context.Context, id string, p plan) error {
	last := ""
	failed := func() error {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		end := &tail{most: 4 << 10}
		if res, err := e.send(ctx, http.MethodGet, "/containers/"+id+"/logs", url.Values{"stdout": {"1"}, "stderr": {"1"}, "tail": {"20"}}); err == nil {
			_ = split(res.Body, end, end)
			res.Body.Close()
		}
		return fault.New(502, "DBS-NOT-READY", "The database did not start properly. Everything was taken back.", copyNext).
			WithDetail(withoutSecrets(strings.TrimSpace(last+"\n"+strings.ToValidUTF8(string(end.b), "")), []string{p.in.AdminPassword, p.in.Password}))
	}
	for {
		x, _, err := e.one(ctx, id)
		switch {
		case ctx.Err() != nil:
		case err != nil:
			return e.plainly(err)
		case x.State.Status != "running" || x.RestartCount > 0:
			return failed()
		default:
			once, cancel := context.WithTimeout(ctx, 20*time.Second)
			err := e.exec(once, id, recipe.Command{Argv: p.img.Check}, nil, io.Discard)
			cancel()
			if err == nil {
				return nil
			}
			last = err.Error()
		}
		select {
		case <-time.After(500 * time.Millisecond):
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return failed()
			}
			return ctx.Err()
		}
	}
}

// ---- Removing --------------------------------------------------------------

// dbRemove looks for the container and the volume by the name that NOVA gives,
// and touches neither without NOVA's mark on it. What is not there any more
// counts as removed, so that a removal that was cut off can be repeated.
func (b *broker) dbRemove(c *ops.Call, in api.DbRemoveIn) (out api.DbRemoved, err error) {
	if err := recipe.Name(in.Name); err != nil {
		return out, err
	}
	e, err := b.open(c, in.Engine)
	if err != nil {
		return out, err
	}
	if e.old {
		return out, e.tooOld()
	}
	thing := api.DbPrefix + in.Name
	foreign := fault.New(403, "DBS-NOT-OURS", "NOVA did not install this database, so it does not remove it.", "Remove it where it was created.")
	// Both are looked at before anything is touched.
	var x body
	if err := e.read(c, "/containers/"+thing+"/json", nil, &x); err == nil {
		if strings.TrimPrefix(x.Name, "/") != thing || x.Config.Labels[api.LabelDatabase] != in.Name {
			return out, foreign
		}
		if err := valid(x.ID); err != nil {
			return out, err
		}
	} else if !absent(err) {
		return out, e.plainly(err)
	}
	if in.Data {
		v, err := e.volume(c, thing)
		if absent(err) {
			in.Data = false
		} else if err != nil {
			return out, e.plainly(err)
		} else if v.Labels[api.LabelDatabase] != in.Name {
			return out, foreign
		}
	}
	// What has begun is finished, also if the caller goes away.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c), 4*time.Minute)
	defer cancel()
	if x.ID != "" {
		// It gets its own time to write everything down. One that is stopped
		// already is no error.
		err := e.post(ctx, "/containers/"+x.ID+"/stop", nil)
		if err == nil { // v takes only volumes without a name along
			err = e.drop(ctx, "/containers/"+x.ID, url.Values{"v": {"1"}})
		}
		if err != nil && !absent(err) {
			return out, e.plainly(err)
		}
		out.Container = true
	}
	if in.Data {
		if err := e.drop(ctx, "/volumes/"+thing, nil); err != nil && !absent(err) {
			return out, e.plainly(err)
		}
		out.Data = true
	}
	return out, nil
}
