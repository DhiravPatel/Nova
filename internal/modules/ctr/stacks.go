package ctr

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/compose"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/prj"
	"github.com/nova-desktop/nova/internal/modules/scr"
)

// Stacks (CTR-21, CTR-22). Core reads the files and keeps what was carried
// out; the broker compares it with what runs, asks the guard and does it. Three
// states meet here: the text of now, the last version, and the running
// containers (by their seals).
//
// StackApply and StackRemove are the way for other modules, such as the App
// Store: docs/v1/ctr-images.md.

const keepVersions = 50 // CTR-22, way back

var stackSteps = `
CREATE TABLE ctr_stack (id TEXT PRIMARY KEY, engine TEXT NOT NULL, name TEXT NOT NULL, project TEXT NOT NULL, env TEXT NOT NULL, title TEXT NOT NULL, owner TEXT NOT NULL, folder TEXT NOT NULL,
  secret TEXT NOT NULL, version INTEGER NOT NULL, seals TEXT NOT NULL, at TEXT NOT NULL, person TEXT NOT NULL, UNIQUE (engine, name)) STRICT;
CREATE TABLE ctr_stack_version (stack TEXT NOT NULL REFERENCES ctr_stack(id) ON DELETE CASCADE, n INTEGER NOT NULL, files TEXT NOT NULL, profiles TEXT NOT NULL, plain TEXT NOT NULL, print TEXT NOT NULL,
  images TEXT NOT NULL, result TEXT NOT NULL, at TEXT NOT NULL, person TEXT NOT NULL, PRIMARY KEY (stack, n)) STRICT;
`

// StackSpec is a whole stack as somebody wishes it.
type StackSpec struct {
	Engine string `json:"engine"`
	Name   string `json:"name"`
	// Project is the identity of the project; empty for one of the server.
	Project string `json:"project,omitempty"`
	// Env chooses the values that the project has; development if empty.
	Env   string         `json:"env,omitempty"`
	Title string         `json:"title,omitempty"`
	Files []compose.File `json:"files"`
	// Folder is where the files lie below that of the project. Paths in them
	// begin there.
	Folder string `json:"folder,omitempty"`
	// Profiles are the optional parts of the files that run too.
	Profiles []string `json:"profiles,omitempty"`
	// Values are for the variables of the files. Secrets are kept encrypted,
	// and never shown or written down. What is left out stays as it was.
	Values  map[string]string `json:"values,omitempty"`
	Secrets map[string]string `json:"secrets,omitempty"`
	// Owner is the module that looks after the stack, such as "apps". People
	// cannot change its file then.
	Owner string `json:"-"`
	// Base is the version that the person saw, 0 for a new stack (CTR-22-E1).
	Base int `json:"base"`
}

func (s StackSpec) Object() core.Object {
	return core.Object{Kind: "stack", ID: s.Engine + "/" + s.Name, Name: s.Name, Project: s.Project}
}

// StackHow is how a wish is carried out.
type StackHow struct {
	All     bool `json:"all,omitempty"`
	Orphans bool `json:"orphans,omitempty"`
	Pull    bool `json:"pull,omitempty"`
	// Adopt: NOVA may take over what another program started.
	Adopt bool `json:"adopt,omitempty"`
	// ByHand: changes that somebody made beside NOVA may be undone (CTR-22-E2).
	ByHand bool `json:"byHand,omitempty"`
	// Reason of an administrator, and the mark of what they have seen.
	Reason string `json:"reason,omitempty"`
	Mark   string `json:"mark,omitempty"`
	// From applies an earlier version again, with its images.
	From int `json:"from,omitempty"`
	// Write puts the files into the project after they were carried out.
	Write bool `json:"write,omitempty"`
}

type StackIn struct {
	StackSpec
	StackHow
}

// StackChecked is what a file means before anything happens.
type StackChecked struct {
	Name      string             `json:"name"`
	Issues    []compose.Issue    `json:"issues"`
	Variables []compose.Variable `json:"variables"`
	Profiles  []string           `json:"profiles"`
	Services  []string           `json:"services"`
	Plan      *api.StackPlan     `json:"plan,omitempty"`
	Print     string             `json:"print"`
}

type StackResult struct {
	ID      string         `json:"id"`
	Version int            `json:"version"`
	Parts   []api.PartDone `json:"parts"`
	// Written are the files that were written into the project, and Repository
	// tells that they wait for a commit there (CTR-22).
	Written    []string `json:"written"`
	Repository bool     `json:"repository,omitempty"`
}

type stackRow struct {
	ID, Engine, Name, Project, Env, Title, Owner, Folder, secret, At, Person string
	Version                                                                  int
	seals                                                                    map[string]string
}

// hoard is what the secret store keeps for a stack, in one piece.
type hoard struct {
	Key     string            `json:"key"`
	Secrets map[string]string `json:"secrets"`
}

func (m *Module) registerStacks(read func(name, feature string) core.Action) {
	k := m.k
	look := func(name, feature string) core.Action {
		return core.Action{Name: name, Feature: feature, Permission: "stacks.manage", Risk: core.View, Fresh: core.No, Timeout: time.Minute}
	}
	core.Handle(k, read("stacks.list", "CTR-21"), m.stackList)
	core.Handle(k, look("stacks.get", "CTR-22"), m.stackGet)
	core.Handle(k, look("stacks.check", "CTR-21"), m.stackCheck)
	core.Handle(k, look("stacks.files", "CTR-21"), m.stackFiles)
	core.Handle(k, core.Action{Name: "stacks.apply", Feature: "CTR-21", Secret: true}, func(c *core.Ctx, in StackIn) (core.JobInfo, error) { return m.stackStart(c, in, false) })
	// Full control over the server, seen and confirmed by an administrator.
	core.Handle(k, core.Action{Name: "stacks.apply.risky", Feature: "CTR-21", Permission: "engine.manage", Risk: core.Critical, Fresh: core.Yes, Secret: true}, func(c *core.Ctx, in StackIn) (core.JobInfo, error) { return m.stackStart(c, in, true) })
	core.Handle(k, core.Action{Name: "stacks.remove", Feature: "CTR-21"}, m.stackDrop)
}

func (m *Module) store() (*scr.Module, error) {
	s, ok := core.Use[*scr.Module](m.k, "scr")
	if !ok {
		return nil, fault.Unavailable("Secrets")
	}
	return s, nil
}

func (m *Module) stackRows(ctx context.Context, where string, args ...any) (out []stackRow, err error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id,engine,name,project,env,title,owner,folder,secret,version,seals,at,person FROM ctr_stack `+where+` ORDER BY name`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var r stackRow
		var seals string
		if err := rows.Scan(&r.ID, &r.Engine, &r.Name, &r.Project, &r.Env, &r.Title, &r.Owner, &r.Folder, &r.secret, &r.Version, &seals, &r.At, &r.Person); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(seals), &r.seals); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// stackRow is nil if NOVA has not carried out a stack of this name.
func (m *Module) stackRow(ctx context.Context, engine, name string) (*stackRow, error) {
	l, err := m.stackRows(ctx, `WHERE engine=? AND name=?`, engine, name)
	if err != nil || len(l) == 0 {
		return nil, err
	}
	return &l[0], nil
}

func (r *stackRow) object() core.Object {
	return core.Object{Kind: "stack", ID: r.Engine + "/" + r.Name, Name: r.Name, Project: r.Project}
}

func (m *Module) hoard(ctx context.Context, r *stackRow) (h hoard, err error) {
	h.Secrets = map[string]string{}
	if r == nil || r.secret == "" {
		h.Key = rand.Text()
		return h, nil
	}
	s, err := m.store()
	if err != nil {
		return h, err
	}
	v, err := s.Kept(ctx, r.secret)
	if err != nil {
		return h, err
	}
	err = json.Unmarshal([]byte(v), &h)
	return h, err
}

// StackVersion is one that was carried out.
type StackVersion struct {
	N        int               `json:"n"`
	Files    []compose.File    `json:"files,omitempty"`
	Profiles []string          `json:"profiles"`
	Values   map[string]string `json:"values"`
	Print    string            `json:"print"`
	Images   map[string]string `json:"-"`
	Result   map[string]string `json:"result"` // service -> state
	At       string            `json:"at"`
	By       string            `json:"by"`
}

func (m *Module) stackVersions(ctx context.Context, id string, n int) (out []StackVersion, err error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT n,files,profiles,plain,print,images,result,at,person FROM ctr_stack_version WHERE stack=? AND (?=0 OR n=?) ORDER BY n DESC`, id, n, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var v StackVersion
		var files, profiles, plain, images, result string
		if err := rows.Scan(&v.N, &files, &profiles, &plain, &v.Print, &images, &result, &v.At, &v.By); err != nil {
			return nil, err
		}
		if err := errors.Join(json.Unmarshal([]byte(files), &v.Files), json.Unmarshal([]byte(profiles), &v.Profiles), json.Unmarshal([]byte(plain), &v.Values), json.Unmarshal([]byte(images), &v.Images), json.Unmarshal([]byte(result), &v.Result)); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// ---- Looking ----------------------------------------------------------------------

type StackView struct {
	Engine  string `json:"engine"`
	Name    string `json:"name"`
	Title   string `json:"title,omitempty"`
	Project string `json:"project,omitempty"`
	Owner   string `json:"owner,omitempty"`
	// Version is 0 for a stack that NOVA only sees.
	Version int    `json:"version"`
	At      string `json:"at,omitempty"`
	By      string `json:"by,omitempty"`
	// Folder and Files are where another program found them. For a stack of
	// NOVA, Folder lies below that of the project.
	Folder   string   `json:"folder,omitempty"`
	Files    []string `json:"files"`
	Services []string `json:"services"`
	Running  int      `json:"running"`
	All      int      `json:"all"`
}

type stacksOut struct {
	Stacks []StackView `json:"stacks"`
}

func (m *Module) kinds() (out []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k := range m.engines {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// belongs finds the project of something that lies in a folder.
func (m *Module) belongs(folder string) string {
	if w, ok := core.Use[where](m.k, "prj.where"); ok && folder != "" {
		if p, ok := w.Of(folder); ok {
			return p.Project
		}
	}
	return ""
}

// sees tells whether the person may do this here. Work of NOVA itself may.
func sees(c *core.Ctx, permission string, o core.Object) bool {
	return c.Person == nil || c.MayAt(permission, o)
}

func (m *Module) stackList(c *core.Ctx, _ struct{}) (stacksOut, error) {
	out := stacksOut{Stacks: []StackView{}}
	rows, err := m.stackRows(c, "")
	if err != nil {
		return out, err
	}
	add := func(v StackView) {
		if sees(c, "containers.read", core.Object{Kind: "stack", ID: v.Engine + "/" + v.Name, Name: v.Name, Project: v.Project}) {
			out.Stacks = append(out.Stacks, v)
		}
	}
	seen := map[string]bool{}
	for _, kind := range m.kinds() {
		l, err := core.Call[[]api.StackSeen](c, c.Broker(), api.OpStacks, api.StacksIn{Engine: kind})
		if err != nil {
			return out, err
		}
		for _, x := range l {
			v := StackView{Engine: kind, Name: x.Name, Folder: x.Folder, Files: x.Files, Services: x.Services, Running: x.Running, All: x.All, Project: m.belongs(x.Folder)}
			if i := slices.IndexFunc(rows, func(r stackRow) bool { return r.Engine == kind && r.Name == x.Name }); i >= 0 {
				v.take(&rows[i])
				seen[rows[i].ID] = true
			}
			add(v)
		}
	}
	for i := range rows { // without a container at the moment
		if !seen[rows[i].ID] {
			v := StackView{Files: []string{}, Services: []string{}}
			v.take(&rows[i])
			add(v)
		}
	}
	slices.SortFunc(out.Stacks, func(a, b StackView) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func (v *StackView) take(r *stackRow) {
	v.Engine, v.Name, v.Title, v.Project, v.Owner, v.Version, v.At, v.By, v.Folder = r.Engine, r.Name, r.Title, r.Project, r.Owner, r.Version, r.At, r.Person, r.Folder
}

type StackRef struct {
	Engine  string `json:"engine"`
	Name    string `json:"name"`
	Version int    `json:"version,omitempty"` // the last one if 0
}

func (r StackRef) Object() core.Object {
	return core.Object{Kind: "stack", ID: r.Engine + "/" + r.Name, Name: r.Name}
}

type StackDetail struct {
	StackView
	Env string `json:"env,omitempty"`
	// Current has the texts of the version that was asked for.
	Current  StackVersion   `json:"current"`
	Versions []StackVersion `json:"versions"` // without texts
	// Secrets are the names of those that are stored.
	Secrets []string `json:"secrets"`
}

func (m *Module) stackGet(c *core.Ctx, in StackRef) (out StackDetail, err error) {
	r, err := m.stackRow(c, in.Engine, in.Name)
	if err != nil {
		return out, err
	}
	if r == nil || !sees(c, "stacks.manage", r.object()) {
		return out, fault.NotFound()
	}
	out.Files, out.Services, out.Secrets, out.Env = []string{}, []string{}, []string{}, r.Env
	out.take(r)
	if out.Versions, err = m.stackVersions(c, r.ID, 0); err != nil {
		return out, err
	}
	i := slices.IndexFunc(out.Versions, func(v StackVersion) bool { return v.N == cmp.Or(in.Version, r.Version) })
	if i < 0 {
		return out, fault.NotFound()
	}
	out.Current = out.Versions[i]
	for i := range out.Versions {
		out.Versions[i].Files = nil
	}
	h, err := m.hoard(c, r)
	for n := range h.Secrets {
		out.Secrets = append(out.Secrets, n)
	}
	slices.Sort(out.Secrets)
	return out, err
}

// ---- Understanding a wish ------------------------------------------------------------

// stackWish is a wish with everything that it needs.
type stackWish struct {
	spec   StackSpec
	row    *stackRow
	hoard  hoard
	plain  map[string]string // values that are stored in the open
	read   compose.Result
	images map[string]string // of an earlier version
}

// unknown values of variables would end in a container that starts and does
// not work, so they stop a wish (CTR-21-E2).
func (w *stackWish) fault() error {
	for _, i := range w.read.Issues {
		if i.Hint {
			continue
		}
		f := fault.Spec("CTR-21-E1").WithStatus(422).With("issues", w.read.Issues)
		f.Message = i.Message
		if i.Line > 0 {
			f.Message = fmt.Sprintf("Line %d: %s", i.Line, i.Message)
		}
		if i.Next != "" {
			f.Next = i.Next
		}
		return f
	}
	if l := w.read.Missing(); len(l) > 0 {
		f := fault.Spec("CTR-21-E2").WithStatus(422).With("variables", l)
		f.Message = "“" + l[0].Name + "” is empty."
		f.Next = "Enter a value, or let NOVA make one."
		return f
	}
	if w.read.Stack == nil {
		return fault.Spec("CTR-21-E1").WithStatus(422)
	}
	return nil
}

// understand reads a wish. Nothing is changed by it.
func (m *Module) understand(c *core.Ctx, spec StackSpec, how StackHow) (w *stackWish, err error) {
	if err := m.usable(spec.Engine); err != nil {
		return nil, err
	}
	if !compose.NameRule.MatchString(spec.Name) || strings.HasPrefix(spec.Name, "nova-") {
		return nil, fault.Invalid("name", "Use small letters, digits, dashes and underscores. Names that begin with “nova-” belong to NOVA.")
	}
	if spec.Project != "" && m.projectNames()[spec.Project] == "" {
		return nil, fault.NotFound()
	}
	if spec.Folder, err = subfolder(spec.Folder); err != nil {
		return nil, err
	}
	w = &stackWish{spec: spec}
	if w.row, err = m.stackRow(c, spec.Engine, spec.Name); err != nil {
		return nil, err
	}
	if r := w.row; r != nil {
		// A stack stays in its project: somebody could take it over otherwise.
		if r.Project != spec.Project || !sees(c, "stacks.manage", r.object()) {
			return nil, fault.New(409, "CTR-STACK-NAME", "Another stack has this name.", "Choose another name.").With("name", spec.Name)
		}
		if r.Owner != spec.Owner {
			return nil, fault.New(409, "CTR-STACK-OWNER", "This stack is looked after by another part of NOVA.", "Change it there.").With("owner", r.Owner)
		}
	}
	if w.hoard, err = m.hoard(c, w.row); err != nil {
		return nil, err
	}
	w.plain = map[string]string{}
	if w.row != nil {
		n := cmp.Or(how.From, w.row.Version)
		l, err := m.stackVersions(c, w.row.ID, n)
		if err != nil {
			return nil, err
		}
		if len(l) == 0 {
			return nil, fault.NotFound()
		}
		w.plain = l[0].Values
		if how.From > 0 {
			w.spec.Files, w.spec.Profiles, w.images = l[0].Files, l[0].Profiles, l[0].Images
		}
	}
	if len(w.spec.Files) == 0 || len(w.spec.Files) > compose.MaxFiles {
		return nil, fault.Invalid("files", "A stack has 1 to 10 files.")
	}
	for i, f := range w.spec.Files {
		if !fileName.MatchString(f.Name) || slices.ContainsFunc(w.spec.Files[:i], func(x compose.File) bool { return x.Name == f.Name }) {
			return nil, fault.Invalid("files", "Each file needs a name of its own, such as compose.yaml.")
		}
	}
	for k, v := range spec.Values {
		w.plain[k] = v
		delete(w.hoard.Secrets, k)
	}
	for k, v := range spec.Secrets {
		w.hoard.Secrets[k] = v
		delete(w.plain, k)
	}
	in := compose.Input{Name: spec.Name, Files: w.spec.Files, Profiles: w.spec.Profiles, Values: map[string]string{}, Secrets: map[string]bool{}, Private: true}
	home, atHome := m.homeOf(spec.Project)
	if atHome {
		in.Dir, in.Sub = string(home.Dir), spec.Folder
	}
	if err := m.projectValues(c, spec, &in); err != nil {
		return nil, err
	}
	for k, v := range w.plain {
		in.Values[k] = v
		delete(in.Secrets, k)
	}
	for k, v := range w.hoard.Secrets {
		in.Values[k], in.Secrets[k] = v, true
	}
	w.read = compose.Read(in)
	if atHome && len(w.read.Beside) > 0 {
		if err := m.readBeside(c, home, &in, w.read.Beside); err != nil {
			return nil, err
		}
		w.read = compose.Read(in)
	}
	return w, nil
}

type settings interface {
	Now(ctx context.Context, project, env string, programs []string) (prj.Settings, error)
}

// projectValues are the variables that the project has for this environment.
func (m *Module) projectValues(c *core.Ctx, spec StackSpec, in *compose.Input) error {
	if spec.Project == "" {
		return nil
	}
	env := cmp.Or(spec.Env, "development")
	if p, ok := core.Use[settings](m.k, "prj.releases"); ok {
		now, err := p.Now(c, spec.Project, env, []string{spec.Name})
		if err != nil {
			return err
		}
		maps.Copy(in.Values, now.Values)
	}
	s, ok := core.Use[*scr.Module](m.k, "scr")
	if !ok {
		return nil
	}
	h, err := s.Hand(c, spec.Project, env, spec.Name)
	if err != nil || h == nil {
		return err
	}
	for n, v := range h.Env {
		in.Values[n], in.Secrets[n] = v, true
	}
	return nil
}

// order is the wish in the words of the broker.
func (m *Module) order(c *core.Ctx, w *stackWish, how StackHow, critical bool) api.StackIn {
	in := api.StackIn{Engine: w.spec.Engine, Stack: *w.read.Stack, Owner: w.spec.Project, Key: w.hoard.Key, Known: w.row != nil || how.Adopt, All: how.All, Orphans: how.Orphans, Pull: how.Pull,
		Images: w.images, Rules: m.facts(c), Who: m.who(c, how.Reason, critical), Mark: how.Mark}
	if w.row != nil {
		in.Seals = w.row.seals
	}
	return in
}

func (m *Module) stackCheck(c *core.Ctx, in StackIn) (out StackChecked, err error) {
	if !sees(c, "stacks.manage", in.Object()) {
		return out, fault.NotFound()
	}
	w, err := m.understand(c, in.StackSpec, in.StackHow)
	if err != nil {
		return out, err
	}
	out = StackChecked{Name: w.spec.Name, Issues: w.read.Issues, Variables: w.read.Variables, Profiles: w.read.Profiles, Services: w.read.Services, Print: compose.Fingerprint(w.spec.Files)}
	if w.fault() != nil {
		return out, nil //nolint:nilerr // the issues say it
	}
	if _, _, err := m.toBuild(c, w); err != nil {
		return out, err
	}
	p, err := core.Call[api.StackPlan](c, c.Broker(), api.OpStackPlan, m.order(c, w, in.StackHow, false))
	if err != nil {
		return out, err
	}
	out.Plan = &p
	return out, nil
}

// ---- Carrying out ----------------------------------------------------------------------

func (m *Module) stackStart(c *core.Ctx, in StackIn, critical bool) (none core.JobInfo, err error) {
	if !sees(c, "stacks.manage", in.Object()) {
		return none, fault.NotFound()
	}
	if in.Reason != "" {
		if in.Reason, err = reasonOf(in.Reason); err != nil {
			return none, err
		}
		c.Note("reason", in.Reason)
	}
	w, err := m.understand(c, in.StackSpec, in.StackHow)
	if err != nil {
		return none, err
	}
	if err := m.stackReady(c, w, in.StackHow, critical); err != nil {
		return none, err
	}
	c.Note("print", compose.Fingerprint(w.spec.Files))
	title := "Start the stack " + in.Name
	if w.row != nil {
		title = "Update the stack " + in.Name
	}
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "stacks.apply", Title: title, Object: in.Object(), CanStop: true, StopEffect: "Parts that were done stay as they are. The others keep their former state.", Locks: []string{"stack:" + in.Engine + "/" + in.Name}},
		func(j *core.Job) (any, error) { return m.stackRun(j, in.StackSpec, in.StackHow, critical) })
}

// stackReady says no before a job begins, with everything that a person has
// to decide.
func (m *Module) stackReady(c *core.Ctx, w *stackWish, how StackHow, critical bool) error {
	if err := w.fault(); err != nil {
		return err
	}
	version := 0
	if w.row != nil {
		version = w.row.Version
	}
	if w.spec.Base != version {
		f := fault.Spec("CTR-22-E1").With("version", version)
		if w.row != nil {
			f = f.With("by", w.row.Person).With("at", w.row.At)
			f.Message = w.row.Person + " changed this stack " + ago(time.Since(core.ParseTime(w.row.At))) + " ago."
		}
		f.Next = "Compare both versions, and apply yours again."
		return f
	}
	if _, _, err := m.toBuild(c, w); err != nil {
		return err
	}
	p, err := core.Call[api.StackPlan](c, c.Broker(), api.OpStackPlan, m.order(c, w, how, critical))
	if err != nil {
		return err
	}
	for _, x := range p.Parts {
		if x.ByHand && !how.ByHand {
			f := fault.Spec("CTR-22-E2").With("service", x.Service).With("plan", p)
			f.Message = "“" + x.Service + "” was changed by hand and differs from the file."
			f.Next = "Decide whether the file is right, or take the change over into it."
			return f
		}
	}
	return nil
}

// StackApply creates or changes a stack inside of a job of another module. It
// waits until all parts run. With CTR-21-E3 the stack exists, and some parts
// of it do not work.
func (m *Module) StackApply(j *core.Job, spec StackSpec, how StackHow) (StackResult, error) {
	w, err := m.understand(j.Ctx, spec, how)
	if err != nil {
		return StackResult{}, err
	}
	if err := m.stackReady(j.Ctx, w, how, false); err != nil {
		return StackResult{}, err
	}
	return m.stackRun(j, spec, how, false)
}

func (m *Module) stackRun(j *core.Job, spec StackSpec, how StackHow, critical bool) (out StackResult, err error) {
	c := j.Ctx
	w, err := m.understand(c, spec, how) // once more: the lock is ours now
	if err != nil {
		return out, err
	}
	if err := w.fault(); err != nil {
		return out, err
	}
	if err := m.buildParts(j, w); err != nil {
		return out, err
	}
	order := m.order(c, w, how, critical)
	if order.Logins, err = m.loginsFor(c, spec.Project, w.read.Stack); err != nil {
		return out, err
	}
	call, err := core.Open(c, c.Broker(), api.OpStackApply, order)
	if err != nil {
		return out, err
	}
	defer call.Close()
	var done *api.StackDone
	for done == nil {
		msg, err := call.Recv()
		if errors.Is(err, io.EOF) {
			return out, errors.New("the broker ended without a result")
		} else if err != nil {
			return out, err
		}
		var n api.StackNews
		if err := json.Unmarshal(msg.Message, &n); err != nil {
			return out, err
		}
		if done = n.Over; done != nil {
			break
		}
		if n.Total > 0 {
			j.Progress(n.Done, n.Total, "bytes")
			continue
		}
		j.Step(n.Service + ": " + n.Step)
		j.Logf("%s: %s", n.Service, n.Step)
	}
	out.Parts, out.Written = done.Parts, []string{}
	if out.ID, out.Version, err = m.stackKeep(c, w, done); err != nil {
		return out, err
	}
	states, bad, good := map[string]string{}, "", 0
	for _, p := range done.Parts {
		if states[p.Service] = p.State; slices.Contains([]string{"healthy", "running", "finished", "removed"}, p.State) {
			if p.State != "removed" {
				good++
			}
		} else if bad == "" || p.Code != "" && states[bad] == "waiting" {
			bad = p.Service
		}
	}
	if how.Write {
		if out.Written, err = m.writeFiles(c, w.spec); err != nil {
			// The stack runs as it was wished, and its text is kept.
			m.k.Log.Info("the files of a stack were not written into its project", "stack", spec.Name, "err", fault.From(err).Code)
			j.Logf("The files were not written into the project: %s", fault.From(err).Message)
		}
		if p, ok := m.homeOf(spec.Project); ok && len(out.Written) > 0 {
			_, err := m.commitOf(c, p)
			out.Repository = err == nil
			c.Note("written", out.Written)
		}
	}
	c.Note("version", out.Version)
	c.Note("parts", states)
	o := core.Object{Kind: "stack", ID: spec.Engine + "/" + spec.Name, Name: spec.Name, Project: spec.Project}
	c.EmitFor("stack.deployed", o, core.Data{"stack": spec.Name, "changes": states, "result": map[bool]string{true: "done", false: "partly"}[bad == ""]})
	if w.row != nil {
		c.EmitFor("stack.changed", o, core.Data{"stack": spec.Name, "version": out.Version, "parts": states})
	}
	if bad != "" {
		f := fault.Spec("CTR-21-E3").WithStatus(422).With("parts", done.Parts).With("service", bad).With("version", out.Version)
		f.Message = fmt.Sprintf("%d of %d parts are running. “%s” stopped with an error.", good, len(w.read.Stack.Services), bad)
		f.Next = "Read its last lines, or go back to the earlier version."
		return out, f
	}
	return out, nil
}

// stackKeep remembers what was carried out.
func (m *Module) stackKeep(c *core.Ctx, w *stackWish, done *api.StackDone) (id string, n int, err error) {
	s, err := m.store()
	if err != nil {
		return "", 0, err
	}
	ctx := context.WithoutCancel(c)
	who := "NOVA"
	if c.Person != nil {
		who = c.Person.Name
	}
	raw, _ := json.Marshal(w.hoard)
	secret := ""
	if w.row != nil {
		id, n, secret = w.row.ID, w.row.Version, w.row.secret
	} else {
		id = core.NewID()
	}
	if secret, err = s.Keep(ctx, who, secret, "STACK_"+strings.ToUpper(strings.ReplaceAll(w.spec.Name, "-", "_")), "Values of the stack "+w.spec.Name, string(raw)); err != nil {
		return "", 0, err
	}
	n++
	seals, images, result := map[string]string{}, map[string]string{}, map[string]string{}
	if w.row != nil {
		seals = w.row.seals
	}
	for _, p := range done.Parts {
		if result[p.Service] = p.State; p.State == "removed" {
			delete(seals, p.Service)
			continue
		}
		if p.Seal != "" {
			seals[p.Service] = p.Seal
		}
		if p.ImageID != "" {
			images[p.Service] = p.ImageID
		}
	}
	text := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	profiles := w.spec.Profiles
	if profiles == nil {
		profiles = []string{}
	}
	return id, n, m.k.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO ctr_stack VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET env=excluded.env,title=excluded.title,folder=excluded.folder,secret=excluded.secret,version=excluded.version,seals=excluded.seals,at=excluded.at,person=excluded.person`,
			id, w.spec.Engine, w.spec.Name, w.spec.Project, w.spec.Env, w.spec.Title, w.spec.Owner, w.spec.Folder, secret, n, text(seals), core.Now(), who); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO ctr_stack_version VALUES (?,?,?,?,?,?,?,?,?,?)`, id, n, text(w.spec.Files), text(profiles), text(w.plain), compose.Fingerprint(w.spec.Files), text(images), text(result), core.Now(), who); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM ctr_stack_version WHERE stack=? AND n<=?`, id, n-keepVersions)
		return err
	})
}

// ---- Removing ----------------------------------------------------------------------------

// stackDrop removes the containers and networks. Volumes stay and are listed:
// they go one by one, each with its own confirmation (CTR-18).
func (m *Module) stackDrop(c *core.Ctx, in StackRef) (none core.JobInfo, err error) {
	if err := m.usable(in.Engine); err != nil {
		return none, err
	}
	r, err := m.stackRow(c, in.Engine, in.Name)
	if err != nil {
		return none, err
	}
	o := in.Object()
	if r != nil {
		o = r.object()
		if r.Owner != "" {
			return none, fault.New(409, "CTR-STACK-OWNER", "This stack is looked after by another part of NOVA.", "Remove it there.").With("owner", r.Owner)
		}
	} else {
		l, err := core.Call[[]api.StackSeen](c, c.Broker(), api.OpStacks, api.StacksIn{Engine: in.Engine})
		if err != nil {
			return none, err
		}
		i := slices.IndexFunc(l, func(x api.StackSeen) bool { return x.Name == in.Name })
		if i < 0 {
			return none, fault.NotFound()
		}
		o.Project = m.belongs(l[i].Folder)
	}
	if !sees(c, "stacks.manage", o) {
		return none, fault.NotFound()
	}
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "stacks.remove", Title: "Remove the stack " + in.Name, Object: o, Locks: []string{"stack:" + in.Engine + "/" + in.Name}}, func(j *core.Job) (any, error) {
		return m.StackRemove(j, in.Engine, in.Name, nil)
	})
}

// StackRemove removes a stack inside of a job. Volumes go only if they are
// named; the others are in Kept.
func (m *Module) StackRemove(j *core.Job, engine, name string, volumes []string) (api.StackRemoved, error) {
	out, err := core.Call[api.StackRemoved](j.Ctx, j.Broker(), api.OpStackRemove, api.StackRemoveIn{Engine: engine, Name: name, Volumes: volumes})
	if err != nil {
		return out, err
	}
	j.Note("kept", out.Kept)
	if len(out.Failed) > 0 {
		f := fault.New(502, "CTR-STACK-LEFT", "Some parts of the stack could not be removed.", "Look at the reasons, and try again.").With("failed", out.Failed).With("kept", out.Kept)
		return out, f
	}
	r, err := m.stackRow(j, engine, name)
	if err != nil || r == nil {
		return out, err
	}
	if s, err := m.store(); err == nil && r.secret != "" {
		if err := s.Drop(j, r.secret); err != nil {
			return out, err
		}
	}
	return out, m.k.Tx(context.WithoutCancel(j), func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM ctr_stack WHERE id=?`, r.ID)
		return err
	})
}
