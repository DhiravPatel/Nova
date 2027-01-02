package ctr

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/guard"
	"github.com/nova-desktop/nova/internal/compose"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/prj"
	"github.com/nova-desktop/nova/internal/modules/scr"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Images (CTR-12 to CTR-14). An image belongs to the whole server; people with
// rights in one project see those that their containers use or that were built
// for it. updates.go compares them with the registries.

var imageSteps = `
CREATE TABLE ctr_newer (engine TEXT NOT NULL, name TEXT NOT NULL, image TEXT NOT NULL, have TEXT NOT NULL, target TEXT NOT NULL, digest TEXT NOT NULL, kind TEXT NOT NULL, large TEXT NOT NULL, skip TEXT NOT NULL, fault TEXT NOT NULL, at TEXT NOT NULL, PRIMARY KEY (engine, name)) STRICT;
CREATE TABLE ctr_follow (engine TEXT NOT NULL, name TEXT NOT NULL, follow TEXT NOT NULL CHECK (follow IN ('fixes','small','exact')), how TEXT NOT NULL CHECK (how IN ('tell','window')), hour_from INTEGER NOT NULL, hour_to INTEGER NOT NULL, at TEXT NOT NULL, person TEXT NOT NULL, PRIMARY KEY (engine, name)) STRICT;
CREATE TABLE ctr_update (id TEXT PRIMARY KEY, engine TEXT NOT NULL, name TEXT NOT NULL, project TEXT NOT NULL, before TEXT NOT NULL, after TEXT NOT NULL, result TEXT NOT NULL, error TEXT NOT NULL, copies TEXT NOT NULL, at TEXT NOT NULL, person TEXT NOT NULL) STRICT;
CREATE INDEX ctr_update_name ON ctr_update(engine, name, at);
CREATE TABLE ctr_volume (engine TEXT NOT NULL, name TEXT NOT NULL, label TEXT NOT NULL, size INTEGER NOT NULL, sized_at TEXT NOT NULL, seen TEXT NOT NULL, seen_at TEXT NOT NULL, PRIMARY KEY (engine, name)) STRICT;
CREATE TABLE ctr_stay (engine TEXT NOT NULL, kind TEXT NOT NULL, id TEXT NOT NULL, at TEXT NOT NULL, person TEXT NOT NULL, PRIMARY KEY (engine, kind, id)) STRICT;
`

func (m *Module) registerImages(read func(name, feature string) core.Action) {
	k := m.k
	look := func(name, feature, permission string) core.Action {
		return core.Action{Name: name, Feature: feature, Permission: permission, Risk: core.View, Fresh: core.No, Timeout: time.Minute}
	}
	core.Handle(k, read("images.list", "CTR-14"), m.imageList)
	core.Handle(k, look("images.look", "CTR-12", "images.manage"), m.imageLook)
	core.Handle(k, core.Action{Name: "images.pull", Feature: "CTR-12"}, m.imagePull)
	core.Handle(k, look("images.layers", "CTR-14", "images.manage"), m.imageLayers)
	core.Handle(k, core.Action{Name: "images.name", Feature: "CTR-14"}, m.imageName)
	core.Handle(k, core.Action{Name: "images.push", Feature: "CTR-14"}, m.imagePush)
	core.Handle(k, core.Action{Name: "images.remove", Feature: "CTR-14", Timeout: 5 * time.Minute}, m.imageRemove)
	core.Handle(k, look("images.build.look", "CTR-13", "images.build"), m.buildLook)
	core.Handle(k, core.Action{Name: "images.build", Feature: "CTR-13"}, m.imageBuild)
	m.registerUpdates(read)
}

// ---- Looking ------------------------------------------------------------------------

type EngineIn struct {
	Engine string `json:"engine"`
}

type imagesOut struct {
	api.ImagesOut
	// Whole: the person sees everything, so the sums are shown.
	Whole bool `json:"whole"`
}

func (m *Module) imageList(c *core.Ctx, in EngineIn) (out imagesOut, err error) {
	if _, err := m.known(in.Engine); err != nil {
		return out, err
	}
	if out.ImagesOut, err = core.Call[api.ImagesOut](c, c.Broker(), api.OpImages, api.ImagesIn{Engine: in.Engine}); err != nil {
		return out, err
	}
	if out.Whole = c.MayAll("containers.read"); out.Whole {
		return out, nil
	}
	l := []api.Image{}
	for _, x := range out.Images {
		x.Users = m.users(c, x.Users)
		if p := x.Labels[api.LabelProject]; len(x.Users) > 0 || p != "" && c.MayIn("containers.read", p) {
			l = append(l, x)
		}
	}
	out.ImagesOut = api.ImagesOut{Images: l}
	return out, nil
}

// users leaves out containers that the person may not see.
func (m *Module) users(c *core.Ctx, l []api.User) []api.User {
	return slices.DeleteFunc(slices.Clone(l), func(u api.User) bool {
		r, _, ok := m.row(u.Engine, u.ID)
		return !ok || !m.may(c, "containers.read", &r)
	})
}

type ImageLookIn struct {
	Engine  string `json:"engine"`
	Image   string `json:"image"`
	Project string `json:"project,omitempty"`
}

type ImageLooked struct {
	api.ImageLookOut
	// Official: the makers of the public registry look after it.
	Official bool `json:"official"`
	// Alike is a well-known name that differs by one letter.
	Alike string `json:"alike,omitempty"`
}

func (m *Module) imageLook(c *core.Ctx, in ImageLookIn) (out ImageLooked, err error) {
	if _, err := m.known(in.Engine); err != nil {
		return out, err
	}
	if err := m.mayUse(c, "images.manage", in.Project); err != nil {
		return out, err
	}
	l, err := m.accessFor(c, in.Project, in.Image)
	if err != nil {
		return out, err
	}
	out.ImageLookOut, err = core.Call[api.ImageLookOut](c, c.Broker(), api.OpImageLook, api.ImageLookIn{Engine: in.Engine, Image: in.Image, Login: l, Rules: m.facts(c)})
	out.Official, out.Alike = origin(in.Image)
	return out, err
}

// mayUse checks a project that was named for an action; "" is the server.
func (m *Module) mayUse(c *core.Ctx, permission, project string) error {
	if project != "" && m.projectNames()[project] == "" || !sees(c, permission, core.Object{Kind: "project", ID: project, Project: project}) {
		if project == "" {
			return fault.Invalid("project", "Choose the project for which this is done.")
		}
		return fault.NotFound()
	}
	return nil
}

// famous are names of the public registry that others like to imitate.
var famous = []string{"adminer", "alpine", "busybox", "caddy", "debian", "elasticsearch", "ghost", "golang", "grafana", "haproxy", "httpd", "influxdb", "jenkins", "joomla", "kibana", "mariadb", "memcached",
	"mongo", "mosquitto", "mysql", "nextcloud", "nginx", "node", "openjdk", "php", "postgres", "prometheus", "python", "rabbitmq", "redis", "registry", "ruby", "tomcat", "traefik", "ubuntu", "valkey", "vault", "wordpress"}

func origin(image string) (official bool, alike string) {
	reg, name := guard.ImageName(image)
	if reg != "docker.io" {
		return false, ""
	}
	base, main := strings.CutPrefix(name, "library/")
	if slices.Contains(famous, base) {
		return true, ""
	}
	for _, part := range strings.Split(base, "/") {
		for _, f := range famous {
			// Short names are close to each other by chance: code and node.
			if short := len(f) < 5; (!short || len(f) == 4 && len(part) != 4) && part != f && compose.Distance(part, f) == 1 {
				return false, f
			}
		}
	}
	return main, ""
}

// ---- Fetching (CTR-12) -----------------------------------------------------------------

type PullIn struct {
	Engine string `json:"engine"`
	Image  string `json:"image"`
	// Project chooses the access to the registry.
	Project string `json:"project,omitempty"`
	// Sure: the name resembles a famous one, and the person means it.
	Sure bool `json:"sure,omitempty"`
}

func (i PullIn) Object() core.Object {
	return core.Object{Kind: "image", ID: i.Engine + "/" + i.Image, Name: i.Image, Project: i.Project}
}

func (m *Module) imagePull(c *core.Ctx, in PullIn) (job core.JobInfo, err error) {
	if err := m.usable(in.Engine); err != nil {
		return job, err
	}
	if err := m.mayUse(c, "images.manage", in.Project); err != nil {
		return job, err
	}
	if _, alike := origin(in.Image); alike != "" && !in.Sure {
		return job, fault.New(409, "CTR-IMAGE-ALIKE", "This name is one letter away from “"+alike+"”.", "Check whether you mean “"+alike+"”. Others publish harmful images under such names.").With("alike", alike).With("image", in.Image)
	}
	return m.job(c, core.JobSpec{Kind: "images.pull", Title: "Fetch " + in.Image, Object: in.Object(), CanStop: true, StopEffect: "Finished parts are kept.", Locks: []string{"image:" + in.Engine + "/" + in.Image}}, func(j *core.Job, note core.Data) (any, error) {
		p, err := m.bring(j, in.Engine, in.Image, in.Project, true)
		if err != nil {
			return nil, err
		}
		note["image"], note["fingerprint"], note["size"] = p.Name, p.Digest, p.Size
		return p, nil
	})
}

// bring fetches an image and tells the other modules.
func (m *Module) bring(j *core.Job, engine, image, project string, count bool) (p api.Pulled, err error) {
	l, err := m.accessFor(j, project, image)
	if err != nil {
		return p, err
	}
	j.Step("Fetching " + image)
	call, err := core.Open(j.Ctx, j.Broker(), api.OpImagePull, api.PullIn{Engine: engine, Image: image, Login: l, Rules: m.facts(j)})
	if err != nil {
		return p, err
	}
	defer call.Close()
	if err := m.transfer(j, call, count, &p); err != nil {
		return p, err
	}
	if p.ID == "" {
		return p, errors.New("the broker said nothing about the image")
	}
	if !p.Same {
		j.EmitFor("image.pulled", core.Object{Kind: "image", ID: p.ID, Name: p.Name, Project: project}, core.Data{"name": p.Name, "fingerprint": p.Digest, "size": p.Size})
	}
	return p, nil
}

func (m *Module) transfer(j *core.Job, call *rpc.Call, count bool, p *api.Pulled) error {
	for {
		f, err := call.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
		var s api.PullStep
		if err := json.Unmarshal(f.Message, &s); err != nil {
			return err
		}
		if s.Pulled != nil {
			*p = *s.Pulled
		} else if s.Total > 0 && count {
			j.Progress(s.Done, s.Total, "bytes")
		}
	}
}

// ---- One image (CTR-14) -------------------------------------------------------------------

func (m *Module) imageLayers(c *core.Ctx, in ImageRef) (api.LayersOut, error) {
	return core.Call[api.LayersOut](c, c.Broker(), api.OpImageLayers, in.ref())
}

// ImageRef names an image by its fingerprint, and by what the person saw.
type ImageRef struct {
	Engine string `json:"engine"`
	ID     string `json:"id"`
	Name   string `json:"name"`
}

func (r ImageRef) ref() api.ImageRef { return api.ImageRef{Engine: r.Engine, ID: r.ID} }

func (r ImageRef) Object() core.Object {
	return core.Object{Kind: "image", ID: r.ID, Name: r.Name}
}

type ImageNameIn struct {
	ImageRef
	Add    string `json:"add,omitempty"`
	Remove string `json:"remove,omitempty"`
}

func (m *Module) imageName(c *core.Ctx, in ImageNameIn) (none struct{}, err error) {
	if err := m.usable(in.Engine); err != nil {
		return none, err
	}
	c.Note("added", in.Add)
	c.Note("removed", in.Remove)
	return core.Call[struct{}](c, c.Broker(), api.OpImageName, api.NameIn{ImageRef: in.ref(), Add: in.Add, Remove: in.Remove})
}

type ImagePushIn struct {
	ImageRef
	// To is the name with its registry.
	To      string `json:"to"`
	Project string `json:"project,omitempty"`
}

func (m *Module) imagePush(c *core.Ctx, in ImagePushIn) (job core.JobInfo, err error) {
	if err := m.usable(in.Engine); err != nil {
		return job, err
	}
	l, err := m.accessFor(c, in.Project, in.To)
	if err != nil {
		return job, err
	}
	c.Note("to", in.To)
	return m.job(c, core.JobSpec{Kind: "images.push", Title: "Send " + in.To, Object: in.Object(), CanStop: true, Locks: []string{"image:" + in.Engine + "/" + in.To}}, func(j *core.Job, note core.Data) (any, error) {
		j.Step("Sending to the registry")
		call, err := core.Open(j.Ctx, j.Broker(), api.OpImagePush, api.PushIn{Engine: in.Engine, ID: in.ID, Name: in.To, Login: l})
		if err != nil {
			return nil, err
		}
		defer call.Close()
		var p api.Pulled
		err = m.transfer(j, call, true, &p)
		note["fingerprint"] = p.Digest
		return p, err
	})
}

type ImageRemoveIn struct {
	ImageRef
	// Names are all names that the person saw.
	Names []string `json:"names"`
}

func (m *Module) imageRemove(c *core.Ctx, in ImageRemoveIn) (out api.DropOut, err error) {
	if err := m.usable(in.Engine); err != nil {
		return out, err
	}
	out, err = core.Call[api.DropOut](c, c.Broker(), api.OpImageDrop, api.DropIn{ImageRef: in.ref(), Names: in.Names})
	if err != nil {
		return out, err
	}
	c.Note("names", in.Names)
	c.Note("freed", out.Freed)
	c.Emit("image.removed", core.Data{"name": in.Name, "fingerprint": in.ID, "freed": out.Freed})
	return out, nil
}

// ---- Building (CTR-13) -----------------------------------------------------------------------

type places interface {
	Find(c *core.Ctx, id string) (prj.ReleasePlace, error)
}

func (m *Module) placeOf(c *core.Ctx, project string) (p prj.ReleasePlace, err error) {
	w, ok := core.Use[places](m.k, "prj.releases")
	if !ok {
		return p, fault.Unavailable("Projects")
	}
	return w.Find(c, project)
}

type ProjectIn struct {
	Project string `json:"project"`
}

func (i ProjectIn) Object() core.Object {
	return core.Object{Kind: "project", ID: i.Project, Project: i.Project}
}

// BuildFile is one that was found in the project.
type BuildFile struct {
	Dir  string `json:"dir"`
	File string `json:"file"`
}

type BuildLooked struct {
	Repository bool        `json:"repository"`
	Branch     string      `json:"branch,omitempty"`
	Commit     string      `json:"commit,omitempty"`
	Unsent     bool        `json:"unsent,omitempty"` // changes that are in no commit are not built
	Files      []BuildFile `json:"files"`
	// Secrets that the project could hand to the build, by name.
	Secrets []string `json:"secrets"`
}

func (m *Module) buildLook(c *core.Ctx, in ProjectIn) (out BuildLooked, err error) {
	p, err := m.placeOf(c, in.Project)
	if err != nil {
		return out, err
	}
	l, err := core.Call[release.Look](c, c.WorkerOf(p.Account), release.OpLook, release.LookIn{Dir: p.Dir})
	if err != nil {
		return out, err
	}
	out = BuildLooked{Repository: l.Repository, Branch: l.Branch, Commit: l.Commit, Unsent: l.Unsent, Files: []BuildFile{}, Secrets: []string{}}
	for _, a := range l.Apps {
		for _, x := range a.Choices {
			if f := (BuildFile{Dir: x.Plan.Dir, File: x.Plan.File}); x.Plan.Method == release.File && !slices.Contains(out.Files, f) {
				out.Files = append(out.Files, f)
			}
		}
	}
	if s, ok := core.Use[*scr.Module](m.k, "scr"); ok {
		h, err := s.Hand(c, in.Project, standard, buildProgram)
		if err != nil {
			return out, err
		}
		if h != nil {
			for n := range h.Env {
				out.Secrets = append(out.Secrets, n)
			}
		}
	}
	slices.Sort(out.Secrets)
	return out, nil
}

// buildProgram is the name under which a secret can be assigned to builds.
const buildProgram = "build"

type ImageBuildIn struct {
	Engine  string `json:"engine"`
	Project string `json:"project"`
	// Name of the image with its version, such as shop:2.
	Name   string `json:"name"`
	Commit string `json:"commit,omitempty"` // the present one if empty
	Dir    string `json:"dir,omitempty"`
	File   string `json:"file"`
	Target string `json:"target,omitempty"`
	// Secrets are names. Steps read them from memory; they never get into the
	// image.
	Secrets []string `json:"secrets,omitempty"`
	Fresh   bool     `json:"fresh,omitempty"`
	// Anyway: files that look like secrets may get into the image.
	Anyway bool `json:"anyway,omitempty"`
	// MemoryMB and Minutes are limits; 0 lets NOVA choose.
	MemoryMB int               `json:"memoryMB,omitempty"`
	Minutes  int               `json:"minutes,omitempty"`
	args     map[string]string // of a Compose file
}

func (i ImageBuildIn) Object() core.Object {
	return core.Object{Kind: "image", ID: i.Engine + "/" + i.Name, Name: i.Name, Project: i.Project}
}

// BuildStep is what the log shows of one step.
type BuildStep struct {
	ID    string         `json:"id"`
	Title string         `json:"title"`
	Ms    int64          `json:"ms"`
	Code  int            `json:"code"`
	Why   string         `json:"why,omitempty"`
	Lines []release.Line `json:"lines"`
	// Cut: earlier lines were left out.
	Cut bool `json:"cut,omitempty"`
}

type ImageBuilt struct {
	ID     string      `json:"id,omitempty"`
	Name   string      `json:"name"`
	Size   int64       `json:"size,omitempty"`
	PeakMB int         `json:"peakMB,omitempty"`
	Commit string      `json:"commit"`
	Steps  []BuildStep `json:"steps"`
}

const (
	maxStepLines = 200
	maxSource    = 2 << 30
)

func (m *Module) imageBuild(c *core.Ctx, in ImageBuildIn) (job core.JobInfo, err error) {
	if err := m.usable(in.Engine); err != nil {
		return job, err
	}
	if in.MemoryMB != 0 && (in.MemoryMB < 128 || in.MemoryMB > 1<<20) || in.Minutes < 0 || in.Minutes > 240 {
		return job, fault.Invalid("memoryMB", "Choose at least 128 MB of memory, and at most 240 minutes.")
	}
	p, err := m.placeOf(c, in.Project)
	if err != nil {
		return job, err
	}
	to := cmp.Or(in.Commit, "HEAD")
	l, err := core.Call[release.Commits](c, c.WorkerOf(p.Account), release.OpCommits, release.CommitsIn{Dir: p.Dir, To: to, Limit: 1})
	if err != nil {
		return job, err
	}
	in.Commit = l.Commit
	secrets := map[string]string{}
	if len(in.Secrets) > 0 {
		s, err := m.store()
		if err != nil {
			return job, err
		}
		h, err := s.Hand(c, in.Project, standard, buildProgram)
		if err != nil {
			return job, err
		}
		for _, n := range in.Secrets {
			v, ok := "", false
			if h != nil {
				v, ok = h.Env[n]
			}
			if !ok {
				return job, fault.New(422, "CTR-SECRET", "The secret "+n+" is not meant for builds.", "Assign it to the whole project, or to the part "+buildProgram+", in Secrets.").With("name", n).With("field", "secrets")
			}
			secrets[n] = v
		}
	}
	c.Note("project", p.Name)
	c.Note("commit", in.Commit)
	c.Note("secrets", in.Secrets) // names
	return m.job(c, core.JobSpec{Kind: "images.build", Title: "Build " + in.Name, Object: in.Object(), CanStop: true, StopEffect: "Nothing is changed. Finished steps are used again next time.", Heavy: true, Locks: []string{"image:" + in.Engine + "/" + in.Name}}, func(j *core.Job, note core.Data) (any, error) {
		begin := time.Now()
		out, err := m.build(j, in, p, secrets)
		note["durationMs"] = time.Since(begin).Milliseconds()
		if err != nil {
			return out, err
		}
		note["image"], note["size"] = out.ID, out.Size
		j.EmitFor("image.built", core.Object{Kind: "image", ID: out.ID, Name: in.Name, Project: in.Project}, core.Data{"image": in.Name, "commit": out.Commit, "durationMs": time.Since(begin).Milliseconds(), "size": out.Size})
		return out, nil
	})
}

// packed brings the files of the commit into a file without a name, because
// the engine has to know their size before.
func (m *Module) packed(j *core.Job, p prj.ReleasePlace, commit string) (f *os.File, n int64, err error) {
	dir := filepath.Join(m.k.Dirs.Core(), "builds")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, 0, err
	}
	if f, err = os.CreateTemp(dir, "source-"); err != nil {
		return nil, 0, err
	}
	defer func() {
		if err != nil {
			f.Close()
		}
	}()
	if err = os.Remove(f.Name()); err != nil {
		return nil, 0, err
	}
	call, err := core.Open(j.Ctx, j.WorkerOf(p.Account), release.OpSource, release.SourceIn{Dir: p.Dir, Commit: commit})
	if err != nil {
		return nil, 0, err
	}
	defer call.Close()
	if n, err = io.Copy(f, io.LimitReader(call.Reader(), maxSource+1)); err != nil {
		return nil, 0, err
	}
	if n > maxSource {
		err = fault.New(413, "CTR-BUILD-SOURCE", "The project is larger than 2 GB, so it is not handed to the builder.", "Keep large files out of the repository.")
		return nil, 0, err
	}
	if _, err = call.Result(); err != nil {
		return nil, 0, err
	}
	_, err = f.Seek(0, io.SeekStart)
	return f, n, err
}

func (m *Module) build(j *core.Job, in ImageBuildIn, p prj.ReleasePlace, secrets map[string]string) (out ImageBuilt, err error) {
	out = ImageBuilt{Name: in.Name, Commit: in.Commit, Steps: []BuildStep{}}
	j.Step("Collecting the files")
	f, n, err := m.packed(j, p, in.Commit)
	if err != nil {
		return out, err
	}
	defer f.Close()
	logins, err := m.allLogins(j.Ctx, in.Project)
	if err != nil {
		return out, err
	}
	wish := api.BuildIn{Engine: in.Engine, Name: in.Name, Dir: in.Dir, File: in.File, Target: in.Target, Args: in.args, Secrets: secrets, Logins: logins, Fresh: in.Fresh, Anyway: in.Anyway,
		MemoryMB: cmp.Or(in.MemoryMB, m.halfMemory()), LimitSec: cmp.Or(in.Minutes, 30) * 60, Size: n,
		Labels: map[string]string{api.LabelProject: in.Project, "org.opencontainers.image.revision": in.Commit}}
	call, err := core.Open(j.Ctx, j.Broker(), api.OpImageMake, wish)
	if err != nil {
		return out, err
	}
	defer call.Close()
	ended := func(err error) error { // the reason of the other side says more than a broken pipe
		if _, e := call.Result(); e != nil {
			return e
		}
		return err
	}
	if _, err := io.Copy(struct{ io.Writer }{call}, f); err != nil {
		return out, ended(err)
	}
	if err := call.CloseSend(); err != nil {
		return out, ended(err)
	}
	step := func(id string) *BuildStep {
		if i := slices.IndexFunc(out.Steps, func(s BuildStep) bool { return s.ID == id }); i >= 0 {
			return &out.Steps[i]
		}
		out.Steps = append(out.Steps, BuildStep{ID: id, Lines: []release.Line{}})
		return &out.Steps[len(out.Steps)-1]
	}
	for {
		msg, err := call.Recv()
		if errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return out, err
		}
		var x release.News
		if err := json.Unmarshal(msg.Message, &x); err != nil {
			return out, err
		}
		if x.Begin != "" {
			step(x.Begin)
		}
		for _, l := range x.Lines {
			s := step(l.Step)
			if s.Title == "" { // the first line says what the step does
				s.Title = l.Text
				j.Step(l.Text)
				j.Logf("%s", l.Text)
				continue
			}
			if s.Lines = append(s.Lines, l); len(s.Lines) > maxStepLines {
				s.Lines, s.Cut = s.Lines[1:], true
			}
			j.Logf("  %s", l.Text)
		}
		if x.End != nil {
			s := step(x.End.Step)
			s.Ms, s.Code, s.Why = x.End.Ms, x.End.Code, x.End.Reason
		}
		if x.Built != nil {
			out.ID, out.Size, out.PeakMB = x.Built.Image, x.Built.Bytes, x.Built.PeakMB
		}
	}
	if out.ID == "" {
		return out, errors.New("the broker named no image")
	}
	return out, nil
}

// halfMemory is the limit of a build that nobody has chosen: half of the
// server (CTR-13).
func (m *Module) halfMemory() int {
	if t := m.total(); t > 0 {
		return int(max(t>>21, 256))
	}
	return 1024
}

func (m *Module) allLogins(c *core.Ctx, project string) (out []api.Login, err error) {
	l, err := m.registries(c)
	if err != nil {
		return nil, err
	}
	for _, r := range l {
		if r.Project != "" && r.Project != project || slices.ContainsFunc(out, func(x api.Login) bool { return x.Registry == r.Address }) {
			continue
		}
		x, err := m.accessFor(c, project, r.Address+"/x")
		if err != nil {
			return nil, err
		}
		if x != nil {
			out = append(out, *x)
		}
	}
	return out, nil
}

// exec1 is one statement in a transaction of its own.
func (m *Module) exec1(c *core.Ctx, q string, args ...any) error {
	return m.k.Tx(c, func(tx *sql.Tx) error {
		_, err := tx.Exec(q, args...)
		return err
	})
}

// several is a sentence for "n of m".
func several(bad, all int, what string) string { return fmt.Sprintf("%d of %d %s", bad, all, what) }
