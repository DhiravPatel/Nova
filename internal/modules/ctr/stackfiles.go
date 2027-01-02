package ctr

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/compose"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/prj"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/worker/edt"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// What a stack takes from the folder of its project (CTR-21): its own files,
// those that they name (env_file, secrets, configs), and images that are built
// from it. Everything is read by the worker of the account of the project, and
// nothing outside of the folder, also not through a link.

const (
	besideMax  = 256 << 10 // of one file, as in a secret of the engine
	besideMost = 50
	stackTag   = "nova-stack/" // images that were built for a stack
)

var composeName = regexp.MustCompile(`^(?:docker-)?compose(?:\.[a-zA-Z0-9_-]{1,40})?\.ya?ml$`)

// fileName is the form of the name of a file of a stack, which is never a path.
var fileName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,99}$`)

type folders interface {
	Get(id string) (prj.ReleasePlace, bool)
}

// homeOf is the folder of a project, if the module of projects knows it.
func (m *Module) homeOf(project string) (prj.ReleasePlace, bool) {
	w, ok := core.Use[folders](m.k, "prj.releases")
	if !ok || project == "" {
		return prj.ReleasePlace{}, false
	}
	return w.Get(project)
}

// subfolder checks a folder below that of a project; "" is the project itself.
func subfolder(s string) (string, error) {
	if s == "" {
		return "", nil
	}
	if c := path.Clean(s); c != s || path.IsAbs(s) || s == ".." || strings.HasPrefix(s, "../") || strings.ContainsRune(s, 0) || len(s) > 1000 {
		return "", fault.Invalid("folder", "Write a folder below that of the project, such as deploy.")
	}
	if s == "." {
		return "", nil
	}
	return s, nil
}

// inProject is the real path of something in a project. Links that lead out of
// it are refused, because whoever may write there would reach other files.
func (m *Module) inProject(c *core.Ctx, p prj.ReleasePlace, rel string) (safefs.Name, error) {
	real := func(n safefs.Name) (safefs.Name, error) {
		r, err := core.Call[filapi.Real](c, c.WorkerOf(p.Account), "fil.real", filapi.PathIn{Path: n})
		return r.Path, err
	}
	top, err := real(p.Dir)
	if err != nil {
		return "", err
	}
	at, err := real(p.Dir.Join(safefs.Name(rel)))
	if err != nil {
		return "", err
	}
	if at != top && !strings.HasPrefix(string(at), strings.TrimSuffix(string(top), "/")+"/") {
		return "", fault.New(403, "CTR-OUTSIDE", "“"+rel+"” leads out of the folder of the project.", "Put the file itself into the project instead of a link.").With("file", rel)
	}
	return at, nil
}

func (m *Module) readFile(c *core.Ctx, p prj.ReleasePlace, rel string, limit int64) (edt.File, error) {
	at, err := m.inProject(c, p, rel)
	if err != nil {
		return edt.File{}, err
	}
	f, err := core.Call[edt.File](c, c.WorkerOf(p.Account), "edit.open", edt.OpenIn{Path: at, Limit: limit})
	if err != nil {
		return f, err
	}
	if f.Text == nil {
		return f, fault.New(413, "CTR-FILE-LARGE", "“"+rel+"” is too large for a stack.", "Put large files into a volume.").With("file", rel)
	}
	return f, nil
}

// readBeside reads what the files of a stack ask for. What is not there stays
// out: the reader of the files says so with the line that names it.
func (m *Module) readBeside(c *core.Ctx, p prj.ReleasePlace, in *compose.Input, l []compose.Beside) error {
	if len(l) > besideMost {
		return fault.Invalid("files", "A stack can use up to 50 files beside it.")
	}
	in.Beside = map[string]string{}
	for _, x := range l {
		f, err := m.readFile(c, p, x.Path, besideMax)
		if f := fault.From(err); err != nil && f.Status == 404 {
			continue
		} else if err != nil {
			return f.With("file", x.Path)
		}
		in.Beside[x.Path] = *f.Text
	}
	return nil
}

// ---- The files of the project -------------------------------------------------------

type StackFilesIn struct {
	Project string `json:"project"`
}

func (i StackFilesIn) Object() core.Object {
	return core.Object{Kind: "project", ID: i.Project, Project: i.Project}
}

// StackFolder is a folder of the project with Compose files: the one that
// Compose would take first, and then its override.
type StackFolder struct {
	Folder string         `json:"folder"`
	Files  []compose.File `json:"files"`
	// More are others in this folder, by name.
	More []string `json:"more"`
}

type stackFilesOut struct {
	Folders []StackFolder `json:"folders"`
	// Repository: the project is under version control.
	Repository bool `json:"repository"`
	// Writable: the files of a stack can be written into the project.
	Writable bool `json:"writable"`
}

func (m *Module) stackFiles(c *core.Ctx, in StackFilesIn) (out stackFilesOut, err error) {
	out.Folders = []StackFolder{}
	if err := m.mayUse(c, "stacks.manage", in.Project); err != nil {
		return out, err
	}
	p, ok := m.homeOf(in.Project)
	if !ok {
		return out, nil
	}
	out.Writable = !p.ReadOnly
	l, err := core.Call[edt.FilesOut](c, c.WorkerOf(p.Account), "edit.files", edt.FilesIn{Path: p.Dir})
	if err != nil {
		return out, err
	}
	found := map[string][]string{}
	for _, n := range l.Files {
		if dir, name := path.Split(string(n)); composeName.MatchString(name) && n.Display() == string(n) {
			dir = strings.TrimSuffix(dir, "/")
			found[dir] = append(found[dir], name)
		}
	}
	dirs := []string{}
	for d := range found {
		dirs = append(dirs, d)
	}
	slices.SortFunc(dirs, func(a, b string) int {
		return cmp.Or(cmp.Compare(strings.Count(a, "/"), strings.Count(b, "/")), cmp.Compare(a, b))
	})
	for _, d := range dirs[:min(len(dirs), 20)] {
		x := StackFolder{Folder: d, Files: []compose.File{}, More: []string{}}
		use := usual(found[d])
		for _, n := range found[d] {
			if !slices.Contains(use, n) {
				x.More = append(x.More, n)
			}
		}
		slices.Sort(x.More)
		for _, n := range use {
			f, err := m.readFile(c, p, path.Join(d, n), compose.MaxText)
			if err != nil {
				x.Files = nil
				break // it cannot be read, so it is not offered
			}
			x.Files = append(x.Files, compose.File{Name: n, Text: *f.Text})
		}
		if len(x.Files) > 0 {
			out.Folders = append(out.Folders, x)
		}
	}
	_, err = m.commitOf(c, p)
	out.Repository = err == nil
	return out, nil
}

// usual are the files that Compose takes without being told.
func usual(l []string) (out []string) {
	for _, group := range [][]string{{"compose.yaml", "compose.yml", "docker-compose.yml", "docker-compose.yaml"}, {"compose.override.yaml", "compose.override.yml", "docker-compose.override.yml", "docker-compose.override.yaml"}} {
		if i := slices.IndexFunc(group, func(n string) bool { return slices.Contains(l, n) }); i >= 0 {
			out = append(out, group[i])
		} else if len(out) == 0 {
			return l[:1] // a name such as compose.prod.yaml alone
		}
	}
	return out
}

func (m *Module) commitOf(c *core.Ctx, p prj.ReleasePlace) (string, error) {
	l, err := core.Call[release.Commits](c, c.WorkerOf(p.Account), release.OpCommits, release.CommitsIn{Dir: p.Dir, To: "HEAD", Limit: 1})
	return l.Commit, err
}

// writeFiles puts the texts that were carried out into the project, so that the
// file on the disk is the truth. What has the same content stays untouched.
func (m *Module) writeFiles(c *core.Ctx, spec StackSpec) (written []string, err error) {
	written = []string{}
	p, ok := m.homeOf(spec.Project)
	if !ok || p.ReadOnly {
		return written, fault.New(409, "CTR-NO-FOLDER", "The files could not be written into the project.", "NOVA keeps them with the stack.")
	}
	for _, f := range spec.Files {
		rel := path.Join(spec.Folder, f.Name)
		at, err := m.inProject(c, p, rel)
		if err != nil {
			return written, err
		}
		base, form := "", edt.Form{Encoding: edt.UTF8, LineEnds: "lf"}
		old, err := core.Call[edt.File](c, c.WorkerOf(p.Account), "edit.open", edt.OpenIn{Path: at, Limit: compose.MaxText})
		switch {
		case err == nil && old.Text != nil && *old.Text == f.Text:
			continue
		case err == nil:
			base, form = old.Version, old.Form
		case fault.From(err).Status != 404:
			return written, err
		}
		call, err := core.Open(c, c.WorkerOf(p.Account), "edit.save", edt.SaveIn{Path: at, Base: base, Form: form, Size: int64(len(f.Text)), Limit: compose.MaxText})
		if err != nil {
			return written, err
		}
		if _, err = call.Write([]byte(f.Text)); err == nil {
			err = call.CloseSend()
		}
		if _, e := call.Recv(); e != nil {
			err = e // the reason of the other side says more
		}
		call.Close()
		if err != nil {
			return written, err
		}
		written = append(written, rel)
	}
	return written, nil
}

// ---- Images that are built with a stack -----------------------------------------------

// builtName is the name of an image of a part. It changes with everything that
// goes into the image, so the same state is never built twice.
func builtName(stack, service, commit string, b *compose.Build) string {
	h := sha256.New()
	x, _ := json.Marshal(b)
	fmt.Fprintf(h, "%s %s", commit, x)
	return stackTag + stack + "-" + strings.ToLower(service) + ":" + hex.EncodeToString(h.Sum(nil))[:12]
}

// toBuild finds the images of parts that are built. Those that exist already
// are entered into the wish; the names of the others are returned.
func (m *Module) toBuild(c *core.Ctx, w *stackWish) (commit string, missing map[string]string, err error) {
	missing = map[string]string{}
	var l []compose.Service
	for _, x := range w.read.Stack.Services {
		if x.Build != nil && w.images[x.Name] == "" {
			l = append(l, x)
		}
	}
	if len(l) == 0 {
		return "", missing, nil
	}
	p, ok := m.homeOf(w.spec.Project)
	if !ok {
		return "", nil, fault.New(422, "CTR-NO-FOLDER", "The image of “"+l[0].Name+"” is built from a project, and this stack has none.", "Choose the project, or name a finished image in the file.").With("service", l[0].Name)
	}
	if !sees(c, "images.build", core.Object{Kind: "project", ID: w.spec.Project, Project: w.spec.Project}) {
		return "", nil, fault.Forbidden("images.build")
	}
	if commit, err = m.commitOf(c, p); err != nil {
		return "", nil, fault.New(422, "CTR-NO-COMMIT", "The image of “"+l[0].Name+"” is built from the last commit, and this project has none.", "Put the project under version control and commit its files.").With("service", l[0].Name).WithDetail(fault.From(err).Message)
	}
	have, err := core.Call[api.ImagesOut](c, c.Broker(), api.OpImages, api.ImagesIn{Engine: w.spec.Engine})
	if err != nil {
		return "", nil, err
	}
	if w.images == nil {
		w.images = map[string]string{}
	}
	for _, x := range l {
		name := builtName(w.spec.Name, x.Name, commit, x.Build)
		i := slices.IndexFunc(have.Images, func(y api.Image) bool {
			return slices.ContainsFunc(y.Names, func(n string) bool {
				return strings.TrimPrefix(strings.TrimPrefix(n, "docker.io/"), "localhost/") == name
			})
		})
		if i >= 0 {
			w.images[x.Name] = have.Images[i].ID
		} else {
			missing[x.Name] = name
		}
	}
	return commit, missing, nil
}

// buildParts builds what is missing, one after the other, before anything that
// runs is touched.
func (m *Module) buildParts(j *core.Job, w *stackWish) error {
	commit, missing, err := m.toBuild(j.Ctx, w)
	if err != nil || len(missing) == 0 {
		return err
	}
	p, _ := m.homeOf(w.spec.Project)
	for _, x := range w.read.Stack.Services {
		name := missing[x.Name]
		if name == "" {
			continue
		}
		j.Step("Building the image of " + x.Name)
		dir := x.Build.Context
		if dir == "." {
			dir = ""
		}
		out, err := m.build(j, ImageBuildIn{Engine: w.spec.Engine, Project: w.spec.Project, Name: name, Commit: commit, Dir: dir, File: x.Build.File, Target: x.Build.Target, args: x.Build.Args}, p, nil)
		if err != nil {
			f := fault.From(err).With("service", x.Name).With("steps", lastSteps(out.Steps))
			f.Message = "The image of “" + x.Name + "” could not be built. " + f.Message
			return f
		}
		w.images[x.Name] = out.ID
	}
	return nil
}

// lastSteps are the lines that explain a failure.
func lastSteps(l []BuildStep) []BuildStep {
	return slices.Clone(l[max(0, len(l)-2):])
}
