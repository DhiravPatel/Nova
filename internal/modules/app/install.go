package app

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/app/shelf"
	"github.com/nova-desktop/nova/internal/modules/ctr"
	"github.com/nova-desktop/nova/internal/modules/scr"
)

var nameRule = regexp.MustCompile(`^[a-z][a-z0-9-]{0,38}[a-z0-9]$`)

// InstallIn is the answer to the questions before an installation.
type InstallIn struct {
	Entry   string `json:"entry"`
	Version string `json:"version"` // that the person saw
	Name    string `json:"name"`    // of the application here, and of its stack
	// Project is an existing one; empty for a new one.
	Project string `json:"project,omitempty"`
	// Address is a name for later; empty: private.
	Address string `json:"address,omitempty"`
	// Anyway goes on although memory or space are short.
	Anyway bool `json:"anyway,omitempty"`
}

func (in InstallIn) Object() core.Object {
	return core.Object{Kind: kind, Name: in.Name, Project: in.Project}
}

// InstallOut names the application; the job does the rest.
type InstallOut struct {
	App string       `json:"app"`
	Job core.JobInfo `json:"job"`
}

// Done is the result of the job.
type Done struct {
	App  string `json:"app"`
	Name string `json:"name"`
	// Backup: none, covered.
	Backup string `json:"backup,omitempty"`
	// Notes are what did not work although the application runs.
	Notes []string `json:"notes"`
}

func wants(e *shelf.Entry) *fault.Fault {
	text := map[string]string{
		"engine": "full access to the container engine", "server": "rights over the whole server", "files": "folders of the server",
		"devices": "devices of the server", "network": "the network of the server",
	}
	l := []string{}
	for _, w := range e.Wants {
		l = append(l, text[w])
	}
	f := fault.Spec("APP-02-E2").WithStatus(403).With("wants", e.Wants)
	f.Message = "This application wants " + strings.Join(l, " and ") + "."
	f.Next = "The App store does not give such rights. An administrator can decide in Containers, where the risk is named, with the file of this application."
	return f
}

func refusedFile(err error) error {
	var p *shelf.Problem
	if !errors.As(err, &p) {
		return err
	}
	if p.Right != "" {
		f := fault.Spec("APP-02-E2").WithStatus(403).With("wants", []string{p.Right}).With("service", p.Service)
		f.Message = p.Error()
		f.Next = "The App store does not give such rights. An administrator can decide in Containers, where the risk is named."
		return f
	}
	return fault.New(422, "APP-FILE", p.Error(), "Change this place in the file.").With("line", p.Line).With("service", p.Service)
}

func (m *Module) install(c *core.Ctx, in InstallIn) (out InstallOut, err error) {
	e, _, err := m.entry(c, in.Entry)
	if err != nil {
		return out, err
	}
	c.Note("entry", e.ID)
	c.Note("version", in.Version)
	c.Note("project", in.Project)
	c.Note("address", in.Address)
	if len(e.Wants) > 0 {
		return out, wants(e)
	}
	v := e.Versions[0]
	if in.Version != v.Version {
		return out, fault.New(409, "APP-NEWER", "The list has another version now: "+v.Version+".", "Look at it, then install that one.")
	}
	stack, err := e.Look(v.Compose)
	if err != nil {
		return out, refusedFile(err)
	}
	if !nameRule.MatchString(in.Name) || strings.HasPrefix(in.Name, "nova") {
		return out, fault.Invalid("name", "Use small letters, digits and dashes, up to 40, and begin with a letter.")
	}
	if in.Project != "" && m.projectName(in.Project) == "" {
		return out, fault.NotFound()
	}
	for _, s := range m.reasons(e, shelf.Memory(stack), m.room()) {
		if s.What == "processor" {
			return out, fault.New(409, "APP-PROCESSOR", "This application does not exist for the processor of this server.", "Choose another one.")
		}
		if !in.Anyway {
			word := map[string]string{"memory": "memory", "space": "space on the disk"}[s.What]
			return out, fault.New(409, "APP-ROOM", "There is not enough "+word+" for this application: it needs "+size(s.Need)+", and "+size(s.Have)+" are free.",
				"Make room first, or install it anyway.").With("what", s.What).With("need", s.Need).With("have", s.Have)
		}
	}
	x, err := m.ctr()
	if err != nil {
		return out, err
	}
	engines := x.AppEngines()
	if len(engines) == 0 {
		return out, fault.New(409, "APP-ENGINE", "There is no container engine that NOVA can use.", "Connect Docker or Podman in Containers first.")
	}
	r := &record{ID: core.NewID(), Entry: *e, Name: in.Name, Engine: engines[0], Stack: in.Name, Project: in.Project, Made: in.Project == "", Version: v.Version, State: installing,
		Base: v.Compose, File: v.Compose, Volumes: map[string]string{}, Wish: in.Address, Opened: e.Account.Kind == shelf.Generated, Follow: m.follow(), Skipped: []string{}, Copies: []Copy{},
		At: core.Now(), By: c.Person.Name, Person: c.Person.ID}
	r.Entry.Versions = []shelf.Version{}
	for _, v := range stack.Volumes {
		r.Volumes[v.Key] = r.Stack + "_" + v.Key
	}
	l, err := m.all(c)
	if err != nil {
		return out, err
	}
	taken := slices.ContainsFunc(l, func(o *record) bool { return o.Name == in.Name || o.Stack == in.Name })
	if !taken {
		if taken, err = x.AppTaken(c, r.Engine, r.Stack); err != nil {
			return out, err
		}
	}
	if taken {
		return out, fault.New(409, "APP-NAME", "Something on this server already has the name “"+in.Name+"”.", "Choose another name. Two of the same application can run beside each other.").With("field", "name")
	}
	if r.Port = m.port(l, x); r.Port == 0 {
		return out, fault.New(409, "APP-PORTS", "No port is free for this application.", "Remove applications that nobody needs.")
	}
	if err := m.save(c, r); err != nil {
		return out, err
	}
	c.Target = r.object()
	token := c.Token()
	out.App = r.ID
	out.Job, err = m.k.Jobs.Start(c, core.JobSpec{Kind: "store.install", Title: "Install “" + r.Name + "”", Object: r.object(), CanStop: true, StopEffect: "Everything that was made for it is removed again.", Locks: r.locks()},
		func(j *core.Job) (any, error) { return m.installRun(j, r, token) })
	if err != nil {
		_ = m.forget(c, r)
	}
	return out, err
}

// port finds one on this server that nobody listens on or has reserved.
func (m *Module) port(l []*record, x *ctr.Module) int {
	used, held := m.ports(), x.AppPorts()
	p, _ := core.Use[interface {
		PortOf(port int) (project, name string, ok bool)
	}](m.k, "prj.ports")
	for n := 18100; n < 19100; n++ {
		if used[n] || held[n] || slices.ContainsFunc(l, func(r *record) bool { return r.Port == n && r.State != kept }) {
			continue
		}
		if p != nil {
			if _, _, ok := p.PortOf(n); ok {
				continue
			}
		}
		return n
	}
	return 0
}

const letters = "abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"

// secret has only letters and digits, because it stands in addresses such as
// postgres://user:secret@db.
func secret(n int) string {
	out, b := []byte{}, make([]byte, n)
	for len(out) < n {
		_, _ = rand.Read(b)
		for _, x := range b {
			if int(x) < 256/len(letters)*len(letters) && len(out) < n {
				out = append(out, letters[int(x)%len(letters)])
			}
		}
	}
	return string(out)
}

// hoard keeps the generated values of an application, also for the time when
// only its data are left.
func (m *Module) hoard(ctx context.Context, r *record) (map[string]string, error) {
	out := map[string]string{}
	if r.Hoard == "" {
		return out, nil
	}
	s, err := m.scr()
	if err != nil {
		return nil, err
	}
	v, err := s.Kept(ctx, r.Hoard)
	if err != nil {
		return nil, err
	}
	return out, json.Unmarshal([]byte(v), &out)
}

func (m *Module) makeSecrets(c *core.Ctx, r *record, list []shelf.Secret) error {
	if len(list) == 0 {
		return nil
	}
	have, err := m.hoard(c, r)
	if err != nil {
		return err
	}
	changed := false
	for _, s := range list {
		if have[s.Name] == "" {
			have[s.Name], changed = secret(s.Length), true
		}
	}
	if !changed {
		return nil
	}
	s, err := m.scr()
	if err != nil {
		return err
	}
	raw, _ := json.Marshal(have)
	r.Hoard, err = s.Keep(context.WithoutCancel(c), r.By, r.Hoard, "APP_"+strings.ToUpper(strings.ReplaceAll(r.Stack, "-", "_")), "Generated values of the application "+r.Name, string(raw))
	if err != nil {
		return err
	}
	return m.save(c, r)
}

// show puts the password of the first account into the secrets of the
// project, where people look for it.
func (m *Module) show(c *core.Ctx, r *record) error {
	if r.Entry.Account.Kind != shelf.Generated || r.Shown != "" {
		return nil
	}
	have, err := m.hoard(c, r)
	if err != nil {
		return err
	}
	s, err := m.scr()
	if err != nil {
		return err
	}
	out, err := s.Store(c, scr.StoreIn{ValueIn: scr.ValueIn{Value: have[r.Entry.Account.Secret]}, Project: r.Project, Envs: []string{stackEnv},
		Name: strings.ToUpper(strings.ReplaceAll(r.Stack, "-", "_")) + "_FIRST_PASSWORD", Kind: "password", Note: "First sign-in of the application " + r.Name + ". NOVA does not notice when it is changed there."})
	if err != nil {
		return err
	}
	if len(out.Secrets) > 0 {
		r.Shown = out.Secrets[0].ID
	}
	return m.save(c, r)
}

func (r *record) values() map[string]string {
	url, host := r.url()
	return map[string]string{"NOVA_URL": url, "NOVA_HOST": host}
}

// apply carries out the present files of a record and waits until every part
// works. all makes every container anew.
func (m *Module) apply(j *core.Job, r *record, all bool) error {
	x, err := m.ctr()
	if err != nil {
		return err
	}
	if _, err := r.Entry.Look(r.File); err != nil {
		return refusedFile(err) // never without this check, whoever calls
	}
	hidden, err := m.hoard(j, r)
	if err != nil {
		return err
	}
	base, err := x.AppVersion(j, r.Engine, r.Stack)
	if err != nil {
		return err
	}
	_, err = x.StackApply(j, ctr.StackSpec{Engine: r.Engine, Name: r.Stack, Project: r.Project, Env: stackEnv, Title: r.Name, Files: r.files(), Values: r.values(), Secrets: hidden, Owner: owner, Base: base},
		ctr.StackHow{All: all, Orphans: true, ByHand: true})
	if ferr := x.AppFresh(j.Ctx, r.Engine); ferr != nil { // what comes next works with these containers
		m.k.Log.Info("the containers were not read again", "app", r.Name, "err", ferr)
	}
	return quiet(err, hidden)
}

// quiet takes the generated values out of what parts have said: some programs
// write their password into the log.
func quiet(err error, hidden map[string]string) error {
	f := fault.From(err)
	if err == nil || f.Code != "CTR-21-E3" {
		return err
	}
	raw, e := json.Marshal(f.Data)
	if e != nil {
		return err
	}
	text := string(raw)
	for _, v := range hidden {
		text = strings.ReplaceAll(text, v, "•••")
	}
	data := map[string]any{}
	if json.Unmarshal([]byte(text), &data) != nil {
		return err
	}
	out := fault.Spec("CTR-21-E3").WithStatus(f.Status)
	out.Message, out.Next, out.Data = f.Message, f.Next, data
	return out
}

func lame(err error) bool { return err != nil && fault.From(err).Code == "CTR-21-E3" }

func notReady(r *record, err error) *fault.Fault {
	f := fault.Spec("APP-02-E1").WithStatus(422).With("app", r.ID).With("parts", fault.From(err).Data["parts"])
	return f
}

func (m *Module) installRun(j *core.Job, r *record, token string) (out Done, err error) {
	ok := false
	defer func() {
		if ok {
			return
		}
		j.Step("Removing what was made")
		left, derr := m.undo(j.Ctx, r, token)
		if derr != nil {
			// It stays in the list, so that removing can be tried again.
			m.k.Log.Warn("a failed installation left something", "app", r.Name, "err", derr)
			r.State, r.Problem = unready, fault.From(derr)
			_ = m.save(j, r)
		}
		_ = j.Record("undone", core.Data{"left": left, "why": fault.From(err).Code})
	}()
	if r.Project == "" {
		j.Step("Making the project")
		p, err := m.prj()
		if err != nil {
			return out, err
		}
		o, err := p.ForApp(j.Ctx, r.Name, "# "+r.Name+"\n\nThis project belongs to the application "+r.Entry.Name+" from the App store of NOVA.\nIts address, its secrets and its backups are kept together here. Its files lie in volumes of the container engine.\n")
		if err != nil {
			return out, err
		}
		r.Project = o.ID
		if err := m.save(j, r); err != nil {
			return out, err
		}
	}
	j.Step("Making passwords")
	if err := m.makeSecrets(j.Ctx, r, r.Entry.Secrets); err != nil {
		return out, err
	}
	if err := m.show(j.Ctx, r); err != nil {
		return out, err
	}
	err = m.apply(j, r, false)
	if j.Err() != nil {
		return out, j.Err()
	}
	if lame(err) {
		// The person decides: the log is there, and removing is offered.
		ok = true
		f := notReady(r, err)
		r.State, r.Problem = unready, f
		if serr := m.save(j, r); serr != nil {
			return out, serr
		}
		return out, f
	}
	if err != nil {
		return out, err
	}
	ok = true
	r.State, r.Problem = ready, nil
	if err := m.save(j, r); err != nil {
		return out, err
	}
	return m.finished(j, r), nil
}

// finished is the last step, after which the application counts as installed.
func (m *Module) finished(j *core.Job, r *record) Done {
	out := Done{App: r.ID, Name: r.Name, Notes: []string{}}
	j.EmitFor("app.installed", r.object(), core.Data{"application": r.Entry.Name, "entry": r.Entry.ID, "version": r.Version, "project": r.Project})
	if r.Wish != "" && r.Opened && r.Entry.Account.Kind == shelf.Generated {
		j.Step("Connecting the address")
		if err := m.connect(j, r, r.Wish); err != nil {
			j.Logf("The address was not connected: %s", fault.From(err).Message)
			out.Notes = append(out.Notes, "address")
		}
	}
	if len(r.Volumes) > 0 {
		out.Backup = m.covered(j, r.Project)
	}
	return out
}

func (m *Module) covered(ctx context.Context, project string) string {
	if b, ok := m.bkp(); ok {
		if _, _, yes, err := b.Last(ctx, project); err == nil && yes {
			return "covered"
		}
	}
	return "none"
}

// undo removes everything that an installation has made: nothing else can
// belong to it, because the name was free before.
func (m *Module) undo(c *core.Ctx, r *record, token string) (left []string, err error) {
	c = c.With(context.WithoutCancel(c))
	left = []string{}
	if err := m.dropStack(c, r); err != nil {
		return left, err
	}
	if r.Address != "" {
		if d, derr := m.dom(); derr == nil {
			if err := d.EndForApp(c, r.Address); err != nil {
				return left, err
			}
		}
	}
	if err := m.dropSecrets(c, r, true, true); err != nil {
		return left, err
	}
	if r.Made && r.Project != "" {
		p, err := m.prj()
		if err != nil {
			return left, err
		}
		folder, err := p.EndForApp(c, r.Project, token)
		if err != nil {
			return left, err
		}
		if folder != "" {
			left = append(left, folder)
		}
	}
	return left, m.forget(c, r)
}

// dropStack removes containers, networks and every volume of the record, also
// those of unfinished changes.
func (m *Module) dropStack(c *core.Ctx, r *record) error {
	x, err := m.ctr()
	if err != nil {
		return err
	}
	// StackRemove wants a job for its notes only.
	if _, err := x.StackRemove(&core.Job{Ctx: c}, r.Engine, r.Stack, nil); err != nil && fault.From(err).Status != 404 {
		return err
	}
	return x.AppDrop(c, r.Engine, r.everyVolume()...)
}

func (r *record) everyVolume() []string {
	out := slices.Clone(r.New)
	for _, v := range r.Volumes {
		out = append(out, v)
	}
	for _, x := range r.Copies {
		for _, v := range x.Volumes {
			out = append(out, v)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func (m *Module) dropSecrets(c *core.Ctx, r *record, shown, all bool) error {
	s, err := m.scr()
	if err != nil {
		return err
	}
	if shown && r.Shown != "" {
		if err := s.Drop(c, r.Shown); err != nil && fault.From(err).Status != 404 {
			return err
		}
		r.Shown = ""
	}
	if all && r.Hoard != "" {
		if err := s.Drop(c, r.Hoard); err != nil && fault.From(err).Status != 404 {
			return err
		}
		r.Hoard = ""
	}
	return nil
}

// ---- after the installation ----------------------------------------------------

// connect gives the application an address. Programs that want to know it are
// started again with it.
func (m *Module) connect(j *core.Job, r *record, name string) error {
	d, err := m.dom()
	if err != nil {
		return err
	}
	x, err := m.ctr()
	if err != nil {
		return err
	}
	web := ""
	for _, p := range x.AppParts(r.Engine, r.Stack) {
		if p.Service == r.Entry.Web.Service {
			web = p.Name
		}
	}
	if web == "" {
		return fault.New(409, "APP-STOPPED", "“"+r.Name+"” does not run.", "Start it first.")
	}
	a, err := d.ForApp(j.Ctx, name, web, r.Entry.Web.Port, r.Project)
	if err != nil {
		return err
	}
	r.Address, r.Host, r.Wish = a.ID, a.Name, ""
	if err := m.save(j, r); err != nil {
		return err
	}
	if !strings.Contains(r.File, "NOVA_") {
		return nil
	}
	j.Step("Telling the application its address")
	return m.settle(j, r)
}

// settle applies a change of the address, and keeps it if a part fails: the
// person sees that, and can start the application again.
func (m *Module) settle(j *core.Job, r *record) error {
	err := m.apply(j, r, false)
	if !lame(err) {
		return err
	}
	r.State, r.Problem = unready, notReady(r, err)
	if serr := m.save(j, r); serr != nil {
		return serr
	}
	return r.Problem
}

type PublishIn struct {
	App     string `json:"app"`
	Name    string `json:"name"`
	Address string `json:"address"`
}

func (in PublishIn) Object() core.Object { return NamedIn{in.App, in.Name}.Object() }

func (m *Module) publish(c *core.Ctx, in PublishIn) (core.JobInfo, error) {
	r, err := m.named(c, NamedIn{in.App, in.Name}, ready)
	if err != nil {
		return core.JobInfo{}, err
	}
	if !r.Opened {
		return core.JobInfo{}, fault.New(409, "APP-FIRST", "The first account is not there yet. Whoever comes first would become its administrator.", "Open it privately, make your account, and say that it is done.")
	}
	if r.Address != "" {
		return core.JobInfo{}, fault.New(409, "APP-ADDRESS", "“"+r.Name+"” already has the address "+r.Host+".", "Make it private first, or connect a second address in Domains.")
	}
	if strings.TrimSpace(in.Address) == "" {
		return core.JobInfo{}, fault.Invalid("address", "Enter a name such as notes.example.org.")
	}
	c.Note("address", in.Address)
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "store.publish", Title: "Connect “" + r.Name + "” with an address", Object: r.object(), Locks: r.locks()}, func(j *core.Job) (any, error) {
		r, err := m.get(j, r.ID)
		if err != nil {
			return nil, err
		}
		return Done{App: r.ID, Name: r.Name, Notes: []string{}}, m.connect(j, r, in.Address)
	})
}

func (m *Module) private(c *core.Ctx, in NamedIn) (core.JobInfo, error) {
	r, err := m.named(c, in, ready, unready)
	if err != nil {
		return core.JobInfo{}, err
	}
	if r.Address == "" {
		return core.JobInfo{}, fault.New(409, "APP-PRIVATE", "“"+r.Name+"” has no address from here.", "Domains shows all addresses.")
	}
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "store.private", Title: "Make “" + r.Name + "” private", Object: r.object(), Locks: r.locks()}, func(j *core.Job) (any, error) {
		r, err := m.get(j, r.ID)
		if err != nil {
			return nil, err
		}
		d, err := m.dom()
		if err != nil {
			return nil, err
		}
		if err := d.EndForApp(j.Ctx, r.Address); err != nil {
			return nil, err
		}
		r.Address, r.Host = "", ""
		if err := m.save(j, r); err != nil {
			return nil, err
		}
		out := Done{App: r.ID, Name: r.Name, Notes: []string{}}
		if strings.Contains(r.File, "NOVA_") {
			return out, m.settle(j, r)
		}
		return out, nil
	})
}

// again tries an installation that did not become ready once more, or starts
// one again whose state is unclear.
func (m *Module) again(c *core.Ctx, in AppIn) (core.JobInfo, error) {
	r, err := m.seen(c, in.App, "store.install", unready)
	if err != nil {
		return core.JobInfo{}, err
	}
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "store.retry", Title: "Start “" + r.Name + "” again", Object: r.object(), CanStop: true, StopEffect: "It stays as it is now.", Locks: r.locks()}, func(j *core.Job) (any, error) {
		r, err := m.get(j, r.ID)
		if err != nil {
			return nil, err
		}
		if err := m.makeSecrets(j.Ctx, r, r.Entry.Secrets); err != nil {
			return nil, err
		}
		err = m.apply(j, r, true)
		if lame(err) {
			r.Problem = notReady(r, err)
			if serr := m.save(j, r); serr != nil {
				return nil, serr
			}
			return nil, r.Problem
		}
		if err != nil {
			return nil, err
		}
		r.State, r.Problem = ready, nil
		if err := m.save(j, r); err != nil {
			return nil, err
		}
		return m.finished(j, r), nil
	})
}

// discard is the way back from an installation that did not become ready.
func (m *Module) discard(c *core.Ctx, in NamedIn) (core.JobInfo, error) {
	r, err := m.named(c, in, unready)
	if err != nil {
		return core.JobInfo{}, err
	}
	token := c.Token()
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "store.discard", Title: "Remove everything of “" + r.Name + "”", Object: r.object(), Locks: r.locks()}, func(j *core.Job) (any, error) {
		r, err := m.get(j, r.ID)
		if err != nil {
			return nil, err
		}
		left, err := m.undo(j.Ctx, r, token)
		return Removed{Name: r.Name, Gone: []string{"program", "data", "secrets"}, Stayed: stayed("folder", left)}, err
	})
}

func (m *Module) opened(c *core.Ctx, in AppIn) (struct{}, error) {
	r, err := m.seen(c, in.App, "store.install", ready)
	if err != nil {
		return struct{}{}, err
	}
	r.Opened = true
	return struct{}{}, m.save(c, r)
}

func (m *Module) installActions() {
	k := m.k
	core.Handle(k, core.Action{Name: "store.install", Feature: "APP-02", Timeout: time.Minute}, m.install)
	core.Handle(k, core.Action{Name: "store.retry", Feature: "APP-02", Risk: core.Change, Fresh: core.No}, m.again)
	core.Handle(k, core.Action{Name: "store.discard", Feature: "APP-02", Risk: core.Destroy}, m.discard)
	core.Handle(k, core.Action{Name: "store.setup.done", Feature: "APP-02", Risk: core.Change, Fresh: core.No}, m.opened)
	core.Handle(k, core.Action{Name: "store.publish", Feature: "APP-02", Risk: core.Disrupt, Fresh: core.No}, m.publish)
	core.Handle(k, core.Action{Name: "store.private", Feature: "APP-02", Risk: core.Disrupt, Fresh: core.No}, m.private)
	core.Handle(k, core.Action{Name: "store.installed", Feature: "APP-03", Permission: "store.browse", Risk: core.View}, m.installed)
	core.Handle(k, core.Action{Name: "store.get", Feature: "APP-03", Permission: "store.browse", Risk: core.View}, m.detail)
}
