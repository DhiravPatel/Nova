package svc

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	helper "github.com/nova-desktop/nova/internal/helper/svc"
	"github.com/nova-desktop/nova/internal/modules/prj"
	"github.com/nova-desktop/nova/internal/modules/svc/unitfile"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	worker "github.com/nova-desktop/nova/internal/worker/svc"
)

// projects is what PRJ offers as "prj.releases".
type projects interface {
	Get(id string) (prj.ReleasePlace, bool)
	Sees(person *core.Person, id string) bool
	Hand(ctx context.Context, project, env string, programs []string, then *prj.Settings) (*unit.Hand, prj.Settings, []string, error)
}

// Source is a program that somebody wants to keep running.
type Source struct {
	Command string `json:"command"` // as one writes it
	Dir     string `json:"dir,omitempty"`
	// Vars are written here. From takes variables of a program that runs.
	Vars map[string]string `json:"vars,omitempty"`
	From *worker.Take      `json:"from,omitempty"`
	// Project gives its folder; with Env also its values and secrets.
	Project string `json:"project,omitempty"`
	Env     string `json:"env,omitempty"`
}

// CreateIn asks for a service.
type CreateIn struct {
	Source
	Name    string `json:"name"`
	Title   string `json:"title"`
	Kind    string `json:"kind"` // person, new, and with more rights system and root
	Account string `json:"account,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Restart string `json:"restart"`
	Protect string `json:"protect"`
	// Again: also if the same command is a service already.
	Again bool `json:"again,omitempty"`
}

func (in CreateIn) Object() core.Object {
	return core.Object{Kind: "service", ID: helper.Mark + in.Name + ".service", Name: in.Name, Project: in.Project}
}

// detaches are switches that keep known programs in the foreground.
var detaches = map[string]string{
	"nginx": `nginx -g "daemon off;"`, "redis-server": "redis-server --daemonize no", "valkey-server": "valkey-server --daemonize no", "apache2": "apache2 -D FOREGROUND", "apache2ctl": "apache2ctl -D FOREGROUND", "httpd": "httpd -D FOREGROUND",
	"pm2": "pm2-runtime instead of pm2", "gunicorn": "gunicorn without --daemon", "uwsgi": "uwsgi without --daemonize", "celery": "celery worker instead of celery multi", "mongod": "mongod without --fork", "memcached": "memcached without -d",
	"haproxy": "haproxy -W -db", "lighttpd": "lighttpd -D", "caddy": "caddy run instead of caddy start", "php-fpm": "php-fpm -F", "supervisord": "supervisord -n", "sshd": "sshd -D", "crond": "crond -f", "cron": "cron -f", "dockerd": "dockerd without &", "varnishd": "varnishd -F",
	"squid": "squid -N", "stunnel": "foreground = yes in the settings of stunnel", "unicorn": "unicorn without -D", "puma": "puma without --daemon", "screen": "the program itself, without screen", "tmux": "the program itself, without tmux", "nohup": "the program itself, without nohup", "daphne": "daphne without &", "forever": "node instead of forever start",
}

func detached(command []string) *fault.Fault {
	f := fault.Spec("SVC-05-E2")
	f.Next = "Look in its manual for a switch such as “foreground” or “no daemon”, and leave out “&” at the end."
	for _, w := range command {
		for _, x := range strings.Fields(strings.NewReplacer(";", " ", "&", " ").Replace(w)) {
			n := path.Base(x)
			if strings.HasPrefix(n, "php-fpm") {
				n = "php-fpm"
			}
			if s := detaches[n]; s != "" {
				f.Next = "Use this: " + s
				return f.With("switch", s)
			}
		}
	}
	return f
}

// resolve turns a source into the words of systemd and its variables. Values
// stay in Core and are never shown.
func (m *Module) resolve(c *core.Ctx, in *Source) (w worker.Words, env map[string]string, left []string, err error) {
	env, left = map[string]string{}, []string{}
	line := worker.Line{Text: in.Command, Dir: in.Dir}
	if in.Project != "" {
		p, ok := core.Use[projects](m.k, "prj.releases")
		if !ok || !p.Sees(c.Person, in.Project) {
			return w, nil, left, fault.NotFound()
		}
		x, ok := p.Get(in.Project)
		if !ok {
			return w, nil, left, fault.NotFound()
		}
		if in.Dir == "" {
			in.Dir = string(x.Dir)
			line.Dir = in.Dir
		}
		if in.Env != "" {
			h, now, _, err := p.Hand(c, in.Project, in.Env, nil, nil)
			if err != nil {
				return w, nil, left, err
			}
			if len(now.Secrets) > 0 && !c.MayAt("secrets.use", core.Object{Kind: "secret", Project: in.Project, Env: in.Env}) {
				return w, nil, left, fault.New(403, "SVC-SECRETS", "This project uses secrets for "+in.Env+", and you may not use these.", "Ask for the right, or leave the values of the project out.").With("permission", "secrets.use")
			}
			for n, v := range h.Env {
				env[n] = v
			}
			for n := range h.Files { // a service has no place for them
				left = append(left, n)
			}
			slices.Sort(left)
		}
	}
	if in.From != nil && len(in.From.Vars) > 0 {
		t, err := core.Call[worker.Taken](c, c.Worker(), "svc.program", *in.From)
		if err != nil {
			return w, nil, left, err
		}
		for n, v := range t.Env {
			env[n] = v
		}
	}
	for n, v := range in.Vars {
		env[n] = v
	}
	if in.From != nil && in.Command == "" {
		return w, nil, left, fault.Invalid("command", "Write the command that starts the program.")
	}
	w, err = core.Call[worker.Words](c, c.Worker(), "svc.words", line)
	return w, env, left, err
}

// Exists is a service that starts the same program with the same words.
type Exists struct {
	Unit  string `json:"unit"`
	Name  string `json:"name"`
	State string `json:"state"`
}

func (m *Module) same(c *core.Ctx, command []string) *Exists {
	l, err := m.present(c)
	if err != nil {
		return nil
	}
	for _, u := range l.units {
		if u.File == "" || u.GroupOf() == units.System || !c.MayAt("services.read", m.object(u)) {
			continue
		}
		var files []unitfile.File
		for _, p := range append([]string{u.File}, u.DropIns...) {
			if b, err := os.ReadFile(p); err == nil {
				files = append(files, unitfile.File{Path: p, Text: string(b)})
			}
		}
		for _, v := range unitfile.Values(unitfile.Merge(files), "Service", "ExecStart") {
			w, _ := unitfile.Words(strings.TrimLeft(v, "-@:+!|"))
			for i := range w { // as they are written by NOVA
				w[i] = strings.NewReplacer("%%", "%", "$$", "$").Replace(w[i])
			}
			if slices.Equal(w, command) {
				return &Exists{u.Name, short(u.Name), l.state(u)}
			}
		}
	}
	return nil
}

// Trial is the result of ten seconds.
type Trial struct {
	worker.Tried
	Command []string `json:"command"`
	Shell   bool     `json:"shell"`
	// Problem is SVC-05-E1, E2, or that it is no permanent program.
	Problem *fault.Fault `json:"problem,omitempty"`
	Cause   *Cause       `json:"cause,omitempty"`
	Exists  *Exists      `json:"exists,omitempty"`
	Without []string     `json:"without"` // secrets of the project that are files
	Suggest Suggest      `json:"suggest"`
}

type Suggest struct {
	Name string `json:"name"`
	Dir  string `json:"dir"`
}

var generic = []string{"node", "python", "python3", "ruby", "perl", "php", "java", "sh", "bash", "env", "npm", "npx", "yarn", "pnpm", "bun", "deno", "uv", "poetry", "bundle", "go", "start", "run", "exec", "main", "index", "app", "server"}

// named makes a name from the program, or from the folder if the program is
// called like many others.
func named(command []string, dir string) string {
	words := command
	if len(command) == 3 && command[1] == "-c" {
		words = strings.Fields(command[2])
	}
	tidy := func(s string) string {
		s = strings.TrimSuffix(path.Base(s), path.Ext(s))
		var b strings.Builder
		for _, r := range strings.ToLower(s) {
			if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
				b.WriteRune(r)
			} else if b.Len() > 0 && !strings.HasSuffix(b.String(), "-") {
				b.WriteByte('-')
			}
		}
		s = b.String()
		return strings.Trim(s[:min(len(s), 40)], "-")
	}
	for _, w := range words {
		if strings.HasPrefix(w, "-") {
			continue
		}
		if n := tidy(w); n != "" && !slices.Contains(generic, strings.TrimRight(n, "0123456789-")) && !slices.Contains(generic, n) {
			return n
		}
	}
	if n := tidy(dir); n != "" {
		return n
	}
	return "program"
}

func (m *Module) try(c *core.Ctx, in Source) (core.JobInfo, error) {
	var none core.JobInfo
	if err := m.mayCreate(c, in.Project); err != nil {
		return none, err
	}
	w, env, left, err := m.resolve(c, &in)
	if err != nil {
		return none, err
	}
	c.Note("program", w.Command[0])
	o := core.Object{Kind: "service", ID: "trial", Name: named(w.Command, in.Dir), Project: in.Project}
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "services.try", Title: "Trying " + o.Name, Object: o, CanStop: true, StopEffect: "The program is ended."}, func(j *core.Job) (any, error) {
		j.Step("Running the program for ten seconds")
		t, err := core.Call[worker.Tried](j.Ctx, j.Worker(), "svc.try", worker.Trial{ID: core.NewID(), Title: o.Name, Command: w.Command, Dir: in.Dir, Env: env})
		if err != nil {
			return nil, err
		}
		out := Trial{Tried: t, Command: w.Command, Shell: w.Shell, Exists: m.same(j.Ctx, w.Command), Without: left, Suggest: Suggest{o.Name, in.Dir}}
		switch {
		case t.Left:
			out.Problem = detached(w.Command)
		case t.Alive:
		case t.Why != "" || t.Code != 0:
			out.Problem = fault.Spec("SVC-05-E1")
			x := diagnose(&units.Unit{ExitCode: t.Code}, append([]string{t.Why}, t.Lines...))
			out.Problem.Next = x.Next
			if x.ID != "unknown" {
				out.Cause = &x
			}
		default:
			out.Problem = fault.New(409, "SVC-NOT-PERMANENT", "The program ended after "+seconds(time.Duration(t.Ms)*time.Millisecond)+" without an error.", "It does its work once. Let a schedule run it instead, or add what keeps it running.")
		}
		return out, nil
	})
}

// mayCreate: without a project the service belongs to the whole server.
func (m *Module) mayCreate(c *core.Ctx, project string) error {
	if project == "" && !c.MayAll("services.create") || project != "" && !c.MayAt("services.create", core.Object{Kind: "service", Project: project}) {
		return fault.Forbidden("services.create")
	}
	return nil
}

func (m *Module) create(c *core.Ctx, in CreateIn, kinds ...string) (core.JobInfo, error) {
	var none core.JobInfo
	if !slices.Contains(kinds, in.Kind) {
		f := fault.Invalid("kind", "Choose your own account or a new one.")
		if in.Kind == helper.SystemAccount || in.Kind == helper.RootAccount {
			f = fault.New(403, "SVC-ACCOUNT", "A service with the account of an application or with full rights needs the right to edit services.", "Choose your own account or a new one, or ask an administrator.").With("permission", "services.edit")
		}
		return none, f
	}
	if err := m.mayCreate(c, in.Project); err != nil {
		return none, err
	}
	switch in.Kind {
	case helper.OwnAccount:
		if in.Account != "" && in.Account != c.Person.Account {
			return none, fault.Invalid("account", "This is not your account.")
		}
		in.Account = c.Person.Account
	case helper.NewAccount:
		in.Account = ""
	}
	w, env, _, err := m.resolve(c, &in.Source)
	if err != nil {
		return none, err
	}
	if x := m.same(c, w.Command); x != nil && !in.Again {
		return none, fault.New(409, "SVC-SAME", "This program is a service already: "+x.Name+".", "Look at it, or create a second one.").With("unit", x.Unit)
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = in.Name
	}
	of := ""
	if in.Project != "" {
		if p, ok := core.Use[projects](m.k, "prj.releases"); ok {
			x, _ := p.Get(in.Project)
			of = x.Name
		}
	}
	names := []string{}
	for n := range env {
		names = append(names, n)
	}
	slices.Sort(names)
	c.Note("program", w.Command[0])
	c.Note("account", map[bool]string{true: in.Account, false: in.Kind}[in.Account != ""])
	c.Note("protection", in.Protect)
	c.Note("restart", in.Restart)
	c.Note("variables", names)
	c.Note("reason", in.Reason)
	c.Note("dir", in.Dir)
	order := helper.Create{Name: in.Name, Title: title, Command: w.Command, Dir: in.Dir, Kind: in.Kind, Account: in.Account, Reason: in.Reason, Restart: in.Restart, Protect: in.Protect, Env: env,
		Attempts: m.k.Settings.Int(setAttempts), By: c.Person.Name, Project: of}
	o := in.Object()
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "services.create", Title: "Creating the service " + in.Name, Object: o, Locks: []string{"service:" + o.ID}}, func(j *core.Job) (any, error) {
		defer m.hold()()
		m.first(j)
		began := time.Now()
		j.Step("Writing the service and starting it")
		// Before it exists, so that nobody sees it without its project.
		e := Entry{Unit: o.ID, Project: in.Project, Person: j.Person.ID, At: core.Now()}
		made, err := core.Call[helper.Created](j.Ctx, j.Helper(), "svc.create", order)
		if err != nil {
			return nil, err
		}
		if err := m.enter(context.WithoutCancel(j.Ctx), e); err != nil {
			return nil, errors.Join(err, m.takeAway(j.Ctx, o.ID))
		}
		j.Step("Watching whether it keeps running")
		if err := m.stays(j, made.Unit, began, in.Restart); err != nil {
			// Nothing is left behind; the entries stay in the form.
			return nil, errors.Join(err, m.takeAway(j.Ctx, o.ID))
		}
		m.note(made.Unit, "started", "asked", nameOf(j.Person))
		j.EmitFor("service.created", o, core.Data{"unit": made.Unit, "program": w.Command[0], "project": in.Project, "account": in.Account, "protection": in.Protect})
		return made, nil
	})
}

func (m *Module) takeAway(c *core.Ctx, unit string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c), 2*time.Minute)
	defer cancel()
	if _, err := core.Call[struct{}](c.With(ctx), c.Helper(), "svc.remove", helper.Named{Unit: unit}); err != nil {
		return err
	}
	return m.drop(ctx, unit)
}

func (m *Module) drop(ctx context.Context, unit string) error {
	if _, err := m.k.Records.Exec(ctx, `DELETE FROM svc_entry WHERE unit=?`, unit); err != nil {
		return err
	}
	m.mu.Lock()
	delete(m.entries, unit)
	delete(m.seen, unit)
	m.mu.Unlock()
	_, err := m.k.Records.Exec(ctx, `DELETE FROM svc_seen WHERE unit=?`, unit)
	return err
}

// settles is how long a new service has to run. The trial has looked before.
var settles = 8 * time.Second

func (m *Module) stays(j *core.Job, unit string, asked time.Time, restart string) error {
	b, err := m.open(j)
	if err != nil {
		return err
	}
	defer b.Close()
	t := time.NewTicker(300 * time.Millisecond)
	defer t.Stop()
	for since := time.Now(); ; {
		u, err := b.Get(j, unit, false)
		if err != nil {
			return units.Silent(err)
		}
		switch {
		case u.Active == "failed" || u.Sub == "auto-restart" || u.Restarts > 0:
			f := m.broken(u, asked, "start")
			if x := diagnose(u, m.lastLines(j.Ctx, u, 30)); x.ID != "unknown" {
				f.Next = x.Text + " " + x.Next
			}
			return f.With("removed", true)
		case u.Active == "inactive" && restart != "always":
			return fault.New(409, "SVC-NOT-PERMANENT", "The program ended without an error.", "It does its work once. Let a schedule run it instead, or add what keeps it running.")
		case u.Active == "active" && time.Since(since) >= settles:
			return nil
		}
		j.Progress(int64(min(time.Since(since), settles)/time.Second), int64(settles/time.Second), "seconds")
		if time.Since(since) > time.Minute {
			return m.broken(u, asked, "start")
		}
		select {
		case <-j.Done():
			return j.Err()
		case <-t.C:
		}
	}
}

// Running is a program that the person has started in a terminal.
type Running struct {
	worker.Program
	Text string `json:"text"` // as it can be written into the form
}

func (m *Module) registerCreate() {
	in := func(name string) core.Action {
		return core.Action{Name: name, Feature: "SVC-05", Timeout: time.Minute}
	}
	see := in("services.programs")
	see.Risk = core.View
	core.Handle(m.k, see, func(c *core.Ctx, _ struct{}) ([]Running, error) {
		out := []Running{}
		l, err := core.Call[[]worker.Program](c, c.Worker(), "svc.programs", struct{}{})
		if err != nil {
			return out, err
		}
		hide := m.hide()
		for _, p := range l {
			if len(p.Command) == 0 {
				continue
			}
			words := slices.Clone(p.Command)
			if !strings.Contains(words[0], "/") || !filepath.IsAbs(words[0]) {
				words[0] = p.Path
			}
			for i, w := range words {
				words[i] = quote(w)
			}
			r := Running{p, hide.Text(strings.Join(words, " "))}
			r.Command = []string{} // the line says it, with secrets hidden
			out = append(out, r)
		}
		return out, nil
	})
	core.Handle(m.k, in("services.try"), m.try)
	core.Handle(m.k, in("services.create"), func(c *core.Ctx, in CreateIn) (core.JobInfo, error) {
		return m.create(c, in, helper.OwnAccount, helper.NewAccount)
	})
	as := in("services.create-as")
	as.Permission, as.Risk, as.Fresh = "services.edit", core.Critical, core.Yes
	core.Handle(m.k, as, func(c *core.Ctx, in CreateIn) (core.JobInfo, error) {
		return m.create(c, in, helper.SystemAccount, helper.RootAccount)
	})
	gone := in("services.remove")
	gone.Risk, gone.Timeout = core.Disrupt, 3*time.Minute
	core.Handle(m.k, gone, func(c *core.Ctx, in unitNamed) (struct{}, error) {
		var none struct{}
		u, _, err := m.find(c, in.Unit)
		if err != nil {
			return none, err
		}
		m.mu.Lock()
		e, known := m.entries[u.Name]
		m.mu.Unlock()
		if !(known && e.Person == c.Person.ID) && !c.MayAt("services.edit", m.object(u)) {
			return none, fault.New(403, "SVC-NOT-YOURS", "Somebody else has created this service.", "Ask that person, or an administrator.").With("permission", "services.edit")
		}
		c.Note("unit", u.Name)
		c.Note("program", strings.Join(u.Programs, ", "))
		m.plan(u.Name, c.Person.Name, "stop")
		return none, m.takeAway(c, u.Name)
	})
}

type unitNamed struct {
	Unit string `json:"unit"`
}

func (in unitNamed) Object() core.Object {
	return core.Object{Kind: "service", ID: in.Unit, Name: short(in.Unit)}
}

// quote writes a word so that it is read as the same one.
func quote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\n\"'\\|&;<>()$`*?~{}#") {
		return s
	}
	if !strings.Contains(s, "'") {
		return "'" + s + "'"
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "$", `\$`, "`", "\\`").Replace(s) + `"`
}
