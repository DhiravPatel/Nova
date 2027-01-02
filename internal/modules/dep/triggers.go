package dep

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/prj"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/release/hook"
)

// Releases after a push (DEP-03). A message of the host only shortens the time
// until the next look: what is released is always fetched with the server's
// own access, and only from the chosen branch or tags of the repository itself.

const (
	// again as the last commit means that the newest one counts as new.
	again = "-"
	// A host sends no message in some cases, so NOVA also asks now and then.
	askAnyway = 15 * time.Minute
	// Checks of the host begin a little after the push.
	checksBegin = 45 * time.Second
	checksMost  = 3 * time.Hour
	tagsMost    = 2000
)

// asking is when a trigger looks next.
type asking struct {
	next   time.Time
	busy   bool
	fails  int
	commit string // whose checks are awaited
	since  time.Time
}

type TriggerIn struct {
	App     string  `json:"app"`
	Env     string  `json:"env"`
	Trigger Trigger `json:"trigger"`
}

func (in TriggerIn) Object() core.Object { return core.Object{Kind: "app", ID: in.App, Env: in.Env} }

type TriggerOut struct {
	App     *AppView `json:"app"`
	Address string   `json:"address,omitempty"`
	Secret  string   `json:"secret,omitempty"`
}

type PauseIn struct {
	App    string `json:"app"`
	Env    string `json:"env"`
	Paused *bool  `json:"paused,omitempty"`
	Frozen *bool  `json:"frozen,omitempty"`
}

func (in PauseIn) Object() core.Object { return core.Object{Kind: "app", ID: in.App, Env: in.Env} }

type HostSetIn struct {
	App    string `json:"app"`
	User   string `json:"user,omitempty"`
	Secret string `json:"secret"`
}

func (in HostSetIn) Object() core.Object { return core.Object{Kind: "app", ID: in.App} }

type TestOut struct {
	Host    release.HostOut `json:"host"`
	Asks    bool            `json:"asks"`
	Reached string          `json:"reached,omitempty"`
}

func (m *Module) triggerActions() {
	k := m.k
	core.Handle(k, core.Action{Name: "apps.triggers.set", Feature: "DEP-03", Permission: "apps.manage", Secret: true, Timeout: time.Minute}, m.setTrigger)
	core.Handle(k, core.Action{Name: "apps.triggers.pause", Feature: "DEP-03", Permission: "apps.manage", Fresh: core.No}, func(c *core.Ctx, in PauseIn) (*AppView, error) {
		if _, err := m.mine(c, "apps.manage", in.App, in.Env); err != nil {
			return nil, err
		}
		a, err := m.editEnv(c, in.App, in.Env, func(e *Env) error {
			if in.Paused != nil {
				if e.Trigger == nil {
					return fault.New(409, "DEP-NO-TRIGGER", "There are no automatic releases here.", "Set them up first.")
				}
				e.Trigger.Paused = *in.Paused
				c.Note("paused", *in.Paused)
			}
			if in.Frozen != nil {
				if e.Frozen = nil; *in.Frozen {
					e.Frozen = &Frozen{Since: core.Now(), Why: "person"}
				}
				c.Note("frozen", *in.Frozen)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		m.askSoon(in.App, in.Env)
		return m.show(c, a), nil
	})
	core.Handle(k, core.Action{Name: "apps.triggers.test", Feature: "DEP-03", Permission: "apps.manage", Fresh: core.No, Quiet: true, Timeout: time.Minute}, func(c *core.Ctx, in EnvIn) (out TestOut, err error) {
		a, err := m.mine(c, "apps.manage", in.App, in.Env)
		if err != nil {
			return out, err
		}
		at, err := m.placeFor(a.Project)
		if err != nil {
			return out, err
		}
		t := a.env(in.Env).Trigger
		out.Asks = t == nil || t.How == "ask"
		if t != nil {
			out.Reached = t.SeenAt
		}
		acc := m.access(c, a)
		if acc == nil {
			// Without an own access the question is whether asking works.
			_, err = core.Call[release.Refs](c, c.WorkerOf(at.Account), release.OpRefs, release.RefsIn{Dir: at.Dir, Host: true, Access: m.opener(c, a)})
			return out, err
		}
		out.Host, err = core.Call[release.HostOut](c, c.WorkerOf(at.Account), release.OpHost, release.HostIn{Dir: at.Dir, Access: *acc, Do: "test"})
		return out, err
	})
	core.Handle(k, core.Action{Name: "apps.host.set", Feature: "DEP-03", Permission: "apps.manage", Timeout: time.Minute}, m.setHost)
	core.Handle(k, core.Action{Name: hook.Action, Feature: "DEP-03", Permission: core.Public, Risk: core.View, Fresh: core.No, Finish: true}, m.message)
}

// ---- access to the host ----------------------------------------------------------------

// access is what was entered for the host of an application, or nil: then git
// uses what the account has.
func (m *Module) access(ctx context.Context, a *App) *release.Access {
	if a.Host == nil || a.HostKept == "" {
		return nil
	}
	s, err := m.secrets()
	if err != nil {
		return nil
	}
	v, err := s.Kept(ctx, a.HostKept)
	if err != nil {
		m.k.Log.Warn("the access to a code host cannot be used", "app", a.Name, "err", err)
		return nil
	}
	return &release.Access{User: a.Host.User, Secret: v, For: a.Host.Name}
}

// opener is the access for reading commits: what was entered, or the deploy
// key of the project (GIT-02). A key opens the repository and nothing else of
// the host, so questions about checks need what was entered.
func (m *Module) opener(ctx context.Context, a *App) *release.Access {
	if acc := m.access(ctx, a); acc != nil {
		return acc
	}
	if g, ok := core.Use[interface {
		Opener(ctx context.Context, project string) (host, key string, ok bool)
	}](m.k, "git"); ok {
		if host, key, ok := g.Opener(ctx, a.Project); ok {
			return &release.Access{Key: key, For: host}
		}
	}
	return nil
}

func hostOf(remote string) string {
	if u, err := url.Parse(remote); err == nil && u.Host != "" {
		return strings.ToLower(u.Host)
	}
	// git@host:path
	if h, _, ok := strings.Cut(remote, ":"); ok && !strings.Contains(h, "/") {
		if _, x, ok := strings.Cut(h, "@"); ok {
			h = x
		}
		return strings.ToLower(h)
	}
	return ""
}

func (m *Module) setHost(c *core.Ctx, in HostSetIn) (*AppView, error) {
	a, err := m.mine(c, "apps.manage", in.App, "")
	if err != nil {
		return nil, err
	}
	s, err := m.secrets()
	if err != nil {
		return nil, err
	}
	if in.Secret == "" { // take the access away
		old := a.HostKept
		if a, err = m.edit(c, a.ID, func(a *App) error { a.Host, a.HostKept = nil, ""; return nil }); err != nil {
			return nil, err
		}
		if old != "" {
			err = s.Drop(c, old)
		}
		return m.show(c, a), err
	}
	if len(in.User) > 200 || len(in.Secret) > 4096 || strings.ContainsAny(in.User+in.Secret, "\r\n\x00") {
		return nil, fault.Invalid("secret", "Enter the token of the code host.")
	}
	at, err := m.placeFor(a.Project)
	if err != nil {
		return nil, err
	}
	l, err := core.Call[release.Look](c, c.WorkerOf(at.Account), release.OpLook, release.LookIn{Dir: at.Dir})
	if err != nil {
		return nil, err
	}
	host := hostOf(l.Remote)
	if host == "" {
		return nil, fault.New(409, "DEP-NO-HOST", "This project is not connected with a code host.", "Connect the repository under Source control first.")
	}
	out, err := core.Call[release.HostOut](c, c.WorkerOf(at.Account), release.OpHost, release.HostIn{Dir: at.Dir, Access: release.Access{User: in.User, Secret: in.Secret, For: host}, Do: "test"})
	if err != nil {
		return nil, err
	}
	kept, err := s.Keep(c, c.Person.ID, a.HostKept, "CODE_HOST_"+strings.ToUpper(a.ID[:8]), "Access of “"+a.Name+"” to "+host, in.Secret)
	if err != nil {
		return nil, err
	}
	a, err = m.edit(c, a.ID, func(a *App) error {
		a.Host, a.HostKept = &Host{Kind: out.Kind, Name: host, User: in.User, Kept: kept}, kept
		return nil
	})
	if err != nil {
		return nil, err
	}
	c.Note("host", host)
	return m.show(c, a), nil
}

// report tells the host how a release ended.
func (m *Module) report(ctx context.Context, r *Run, state, text string) {
	a := m.get(r.App)
	if a == nil {
		return
	}
	c := m.k.System(ctx, "releases.report", "DEP-03")
	acc := m.access(c, a)
	if acc == nil {
		return
	}
	at, err := m.placeFor(a.Project)
	if err != nil {
		return
	}
	limit, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	if _, err := core.Call[release.HostOut](c.With(limit), c.WorkerOf(at.Account), release.OpHost, release.HostIn{Dir: at.Dir, Access: *acc, Do: "report", Commit: r.Commit(), State: state, Text: text, Env: r.Env}); err != nil {
		m.k.Log.Info("the code host did not take a report", "app", a.Name, "err", err)
	}
}

// ---- setting up ------------------------------------------------------------------------------

func newSecret() string {
	b := make([]byte, 30)
	_, _ = rand.Read(b)
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
}

// hookAddress is where the host can reach this server: at NOVA's own address,
// if it is public, or at one of the application's.
func (m *Module) hookAddress(c *core.Ctx, a *App, env, id string) string {
	if c.Meta.Public && c.Meta.TLS && c.Meta.Origin != "" {
		return c.Meta.Origin + "/hook/" + id
	}
	if d, ok := m.entrance(); ok {
		for _, e := range []string{env, ""} {
			for _, x := range d.AddressesOf(a.ID, e) {
				if x.State == "works" && len(x.Names) > 0 {
					return "https://" + x.Names[0] + "/.well-known/nova-hook/" + id
				}
			}
		}
	}
	return ""
}

func (m *Module) setTrigger(c *core.Ctx, in TriggerIn) (out TriggerOut, err error) {
	a, err := m.mine(c, "apps.manage", in.App, in.Env)
	if err != nil {
		return out, err
	}
	at, err := m.trusted(c, a)
	if err != nil {
		return out, err
	}
	if a.Plan.Method == release.Image {
		return out, fault.New(409, "DEP-NO-COMMITS", "This application is made from an image, so no push can start a release.", "Choose another way of building.")
	}
	h := hook.Trigger{When: in.Trigger.When, Branch: in.Trigger.Branch, Tags: in.Trigger.Tags, Paths: in.Trigger.Paths, How: in.Trigger.How}
	if err := h.Check(); err != nil {
		return out, err
	}
	acc := m.access(c, a)
	if h.When == hook.OnChecks && acc == nil {
		return out, fault.New(409, "DEP-HOST-ACCESS", "NOVA cannot ask the code host for the results of its checks yet.", "Enter an access token of the host first, or release after every push.")
	}
	// Everything that is there now is old; only what comes next is released.
	refs, err := core.Call[release.Refs](c, c.WorkerOf(at.Account), release.OpRefs, release.RefsIn{Dir: at.Dir, Host: true, Access: m.opener(c, a)})
	if err != nil {
		return out, err
	}
	e := *a.env(in.Env)
	t := Trigger{When: h.When, Branch: h.Branch, Tags: h.Tags, Paths: h.Paths, How: h.How, Refusals: []Refusal{}}
	if t.When == hook.OnTag {
		t.Branch = ""
		t.Known = tagsOf(refs.Refs, t.Tags)
	} else {
		t.Tags = ""
		i := slices.IndexFunc(refs.Refs, func(r release.Ref) bool { return !r.Tag && r.Name == t.Branch })
		if i < 0 {
			return out, fault.New(404, "DEP-NO-BRANCH", "The code host has no branch “"+t.Branch+"”.", "Choose one of its branches.")
		}
		t.Last = refs.Refs[i].Commit
	}
	if l, err := core.Call[release.Look](c, c.WorkerOf(at.Account), release.OpLook, release.LookIn{Dir: at.Dir}); err == nil {
		t.Remote = l.Remote
	}
	if err := m.dropHook(c, a, &e); err != nil {
		m.k.Log.Info("the former message address stayed at the code host", "err", err)
	}
	if t.How == "message" {
		s, err := m.secrets()
		if err != nil {
			return out, err
		}
		id, secret := core.NewID(), newSecret()
		address := m.hookAddress(c, a, in.Env, id)
		if address == "" {
			t.How = "ask"
			t.Problem = fault.Spec("DEP-03-E1")
		} else {
			if t.Kept, err = s.Keep(c, c.Person.ID, "", "PUSH_MESSAGES_"+strings.ToUpper(id[:8]), "Signature of messages for “"+a.Name+"”", secret); err != nil {
				return out, err
			}
			t.Hook = id
			if acc != nil {
				x, err := core.Call[release.HostOut](c, c.WorkerOf(at.Account), release.OpHost, release.HostIn{Dir: at.Dir, Access: *acc, Do: "message-add", Target: address, Secret: secret})
				if err != nil {
					// Asking still works, so the person gets releases and the reason.
					if t.Problem = fault.From(err); s.Drop(c, t.Kept) == nil {
						t.Kept, t.Hook = "", ""
					}
					t.How = "ask"
				}
				t.AtHost = x.ID
			}
			if t.AtHost == "" && t.How == "message" {
				out.Address, out.Secret = address, secret // for entering it by hand
			}
		}
	}
	a, err = m.editEnv(c, a.ID, in.Env, func(e *Env) error { e.Trigger = &t; return nil })
	if err != nil {
		return out, err
	}
	c.Note("when", t.When)
	c.Note("branch", t.Branch)
	c.Note("tags", t.Tags)
	c.Note("how", t.How)
	c.EmitFor("environment.changed", m.object(a, in.Env), core.Data{"app": a.Name, "env": in.Env, "change": "trigger"})
	out.App = m.show(c, a)
	return out, nil
}

// dropHook takes a message address away here and at the host.
func (m *Module) dropHook(c *core.Ctx, a *App, e *Env) error {
	t := e.Trigger
	if t == nil || t.Hook == "" {
		return nil
	}
	var err error
	if t.AtHost != "" {
		if acc := m.access(c, a); acc != nil {
			var at prj.ReleasePlace
			if at, err = m.placeFor(a.Project); err == nil {
				_, err = core.Call[release.HostOut](c, c.WorkerOf(at.Account), release.OpHost, release.HostIn{Dir: at.Dir, Access: *acc, Do: "message-remove", ID: t.AtHost})
			}
		}
	}
	if s, serr := m.secrets(); serr == nil && t.Kept != "" {
		err = errors.Join(err, s.Drop(c, t.Kept))
	}
	return err
}

func tagsOf(l []release.Ref, pattern string) []string {
	out := []string{}
	for _, r := range l {
		if ok, err := path.Match(or(pattern, "*"), r.Name); r.Tag && ok && err == nil {
			out = append(out, r.Name)
		}
	}
	return out
}

// ---- a message arrives ----------------------------------------------------------------------------

// message is public. It answers the same to everybody and only ever leads to a
// look at the repository.
func (m *Module) message(c *core.Ctx, in hook.In) (struct{}, error) {
	if err := in.Check(); err != nil {
		return struct{}{}, err
	}
	var a *App
	var e Env
	for _, x := range m.list(nil) {
		for _, y := range x.Envs {
			if y.Gone == "" && y.Trigger != nil && y.Trigger.Hook == in.ID {
				a, e = x, y
			}
		}
	}
	if a == nil {
		return struct{}{}, nil
	}
	s, err := m.secrets()
	if err != nil {
		return struct{}{}, err
	}
	secret, err := s.Kept(c, e.Trigger.Kept)
	if err != nil {
		return struct{}{}, err
	}
	if !hook.Verify(secret, in.Headers, in.Body) {
		m.refuse(c, a, e, "signature")
		return struct{}{}, nil
	}
	p, err := hook.Read(in.Headers, in.Body)
	seen := func() {
		if _, err := m.editEnv(c, a.ID, e.Name, func(e *Env) error {
			if e.Trigger != nil {
				e.Trigger.SeenAt = core.Now()
			}
			return nil
		}); err != nil {
			m.k.Log.Warn("a message of a code host was not noted", "err", err)
		}
	}
	if err != nil {
		if errors.Is(err, hook.ErrOther) {
			seen()
		}
		return struct{}{}, nil
	}
	if e.Trigger.Remote != "" && !hook.SameRepository(e.Trigger.Remote, p) {
		m.refuse(c, a, e, "repository")
		return struct{}{}, nil
	}
	t := e.Trigger
	v := hook.Matches(hook.Trigger{When: t.When, Branch: t.Branch, Tags: t.Tags, Paths: t.Paths}, p)
	if v.OK {
		// The look begins at once and beside the writing of the records.
		m.askSoon(a.ID, e.Name)
		m.k.Go(m.askHosts)
	}
	seen()
	return struct{}{}, nil
}

func (m *Module) refuse(c *core.Ctx, a *App, e Env, why string) {
	many := false
	_, err := m.editEnv(c, a.ID, e.Name, func(e *Env) error {
		t := e.Trigger
		if t == nil {
			return nil
		}
		t.Refused++
		t.Refusals = append([]Refusal{{core.Now(), why}}, t.Refusals...)
		t.Refusals = t.Refusals[:min(len(t.Refusals), 10)]
		// Ten within an hour is somebody who tries.
		many = len(t.Refusals) == 10 && m.now().Sub(core.ParseTime(t.Refusals[9].At)) < time.Hour && t.Refused%10 == 0
		return nil
	})
	if err != nil {
		m.k.Log.Warn("a refused message was not noted", "err", err)
	}
	if many {
		_ = m.k.Audit.System(context.WithoutCancel(c), "releases.hook", "DEP-03", m.object(a, e.Name), core.Data{"refused": 10, "why": why, "ip": c.Meta.IP.String()})
		if x, ok := m.alerts(); ok {
			x.Raise(alertRule, m.object(a, e.Name), 0, "Ten messages with a wrong signature arrived for the automatic releases within an hour.")
		}
	}
}

// ---- looking at the host ------------------------------------------------------------------------------

func (m *Module) askSoon(app, env string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t := m.turns[placeKey(app, env)]; t != nil {
		t.next = time.Time{}
	}
}

func (m *Module) askHosts(ctx context.Context) {
	now := m.now()
	for _, a := range m.list(nil) {
		for _, e := range a.Envs {
			t := e.Trigger
			if e.Gone != "" || t == nil || t.Paused || e.Frozen != nil || e.Stopped != "" || m.running(a.ID, e.Name) != nil {
				continue
			}
			k := placeKey(a.ID, e.Name)
			m.mu.Lock()
			q := m.turns[k]
			if q == nil {
				q = &asking{}
				m.turns[k] = q
			}
			due := !q.busy && !now.Before(q.next)
			if due {
				q.busy = true
				q.next = now.Add(24 * time.Hour) // until the look says otherwise; a message may set it to now
			}
			m.mu.Unlock()
			if !due {
				continue
			}
			m.k.Go(func(ctx context.Context) {
				ctx, stop := context.WithTimeout(ctx, 3*time.Minute)
				defer stop()
				next, err := m.askOne(ctx, a, e, q)
				m.mu.Lock()
				if err != nil {
					q.fails++
					var until time.Time
					if s, ok := fault.From(err).Data["until"].(string); ok {
						until = core.ParseTime(s)
					}
					next = hook.Next(m.now(), q.fails, until)
				} else {
					q.fails = 0
				}
				if !q.next.IsZero() { // no message came meanwhile
					q.next = next
				}
				q.busy = false
				fails := q.fails
				m.mu.Unlock()
				m.problem(ctx, a.ID, e, err, fails)
			})
		}
	}
}

// problem shows why asking does not work, after it failed more than once.
func (m *Module) problem(ctx context.Context, app string, e Env, err error, fails int) {
	had := e.Trigger.Problem
	var f *fault.Fault
	if err != nil {
		if f = fault.From(err); fails < 2 || had != nil && had.Code == f.Code {
			return
		}
	} else if had == nil || had.Code == "DEP-03-E1" {
		return // why messages do not work stays true
	}
	if _, err := m.editEnv(ctx, app, e.Name, func(e *Env) error {
		if e.Trigger != nil {
			e.Trigger.Problem = f
		}
		return nil
	}); err != nil {
		m.k.Log.Warn("a problem with a code host was not noted", "err", err)
	}
}

// askOne looks once and starts a release if something new is there. It returns
// the time of the next look.
func (m *Module) askOne(ctx context.Context, a *App, e Env, q *asking) (next time.Time, err error) {
	t := e.Trigger
	c := m.k.System(ctx, "releases.trigger", "DEP-03")
	next = m.now().Add(time.Minute)
	if t.How == "message" {
		next = m.now().Add(askAnyway)
	}
	at, err := m.trusted(c, a)
	if err != nil {
		return next, err
	}
	w, acc := c.WorkerOf(at.Account), m.access(c, a)
	refs, err := core.Call[release.Refs](c, w, release.OpRefs, release.RefsIn{Dir: at.Dir, Host: true, Access: m.opener(c, a)})
	if err != nil {
		return next, err
	}
	if t.When == hook.OnTag {
		return next, m.newTag(c, a, e, at, acc, refs.Refs)
	}
	i := slices.IndexFunc(refs.Refs, func(r release.Ref) bool { return !r.Tag && r.Name == t.Branch })
	if i < 0 {
		return next, fault.New(404, "DEP-NO-BRANCH", "The code host has no branch “"+t.Branch+"” any more.", "Choose another branch for automatic releases.")
	}
	if refs.Refs[i].Commit == t.Last {
		return next, nil
	}
	got, err := core.Call[release.Commits](c, w, release.OpFetch, release.FetchIn{Dir: at.Dir, Ref: t.Branch, Offer: true, Access: m.opener(c, a)})
	if err != nil {
		return next, err
	}
	last := t.Last
	if last == again {
		last = ""
	}
	l, err := core.Call[release.Commits](c, w, release.OpCommits, release.CommitsIn{Dir: at.Dir, From: last, To: got.Commit, Paths: t.Paths, Limit: 200})
	if err != nil {
		return next, err
	}
	pick := hook.Newest(last, l)
	if pick.Commit == "" { // only commits that ask for no release, or other folders
		return next, m.seenUpTo(ctx, a.ID, e.Name, got.Commit)
	}
	if t.When == hook.OnChecks {
		wait, err := m.awaitChecks(c, at, acc, pick.Commit, q)
		if err != nil {
			return next, err
		}
		switch wait {
		case "wait":
			return m.now().Add(20 * time.Second), nil
		case "failure":
			if _, err := m.editEnv(ctx, a.ID, e.Name, func(e *Env) error {
				if e.Trigger != nil {
					e.Trigger.Last = pick.Commit
					e.Trigger.Problem = fault.New(409, "DEP-CHECKS-FAILED", "The checks of the code host failed for the newest commit, so it was not released.", "Repair it and push again.").With("commit", pick.Commit)
				}
				return nil
			}); err != nil {
				return next, err
			}
			return next, nil
		}
	}
	// It counts as tried from now on, so that a failing release is not
	// repeated every minute.
	if err := m.seenUpTo(ctx, a.ID, e.Name, pick.Commit); err != nil {
		return next, err
	}
	return next, m.pushed(c, a, e, Version{"commit", pick.Commit}, t.Branch, "push", pick.Skipped)
}

func (m *Module) awaitChecks(c *core.Ctx, at prj.ReleasePlace, acc *release.Access, commit string, q *asking) (string, error) {
	if q.commit != commit {
		q.commit, q.since = commit, m.now()
	}
	if acc == nil {
		return "", fault.New(409, "DEP-HOST-ACCESS", "NOVA cannot ask the code host for the results of its checks any more.", "Enter an access token of the host again.")
	}
	h, err := core.Call[release.HostOut](c, c.WorkerOf(at.Account), release.OpHost, release.HostIn{Dir: at.Dir, Access: *acc, Do: "checks", Commit: commit})
	if err != nil {
		return "", err
	}
	waited := m.now().Sub(q.since)
	switch h.Checks {
	case "success":
		return "go", nil
	case "failure":
		return "failure", nil
	case "pending":
		if waited > checksMost {
			return "failure", nil
		}
		return "wait", nil
	}
	if waited < checksBegin { // none yet
		return "wait", nil
	}
	return "go", nil
}

func (m *Module) seenUpTo(ctx context.Context, app, env, commit string) error {
	_, err := m.editEnv(ctx, app, env, func(e *Env) error {
		if e.Trigger != nil {
			if e.Trigger.Last = commit; e.Trigger.Problem != nil && e.Trigger.Problem.Code == "DEP-CHECKS-FAILED" {
				e.Trigger.Problem = nil
			}
		}
		return nil
	})
	return err
}

// newTag releases the newest of the tags that were not there at the last look.
func (m *Module) newTag(c *core.Ctx, a *App, e Env, at prj.ReleasePlace, acc *release.Access, refs []release.Ref) error {
	all := tagsOf(refs, e.Trigger.Tags)
	fresh := slices.DeleteFunc(slices.Clone(all), func(t string) bool { return slices.Contains(e.Trigger.Known, t) })
	if len(fresh) == 0 && e.Trigger.Last != again {
		return nil
	}
	if e.Trigger.Last == again && len(fresh) == 0 && len(e.Trigger.Known) > 0 {
		fresh = e.Trigger.Known[len(e.Trigger.Known)-1:] // the one that a restart cut off
	}
	var tag, commit string
	var best time.Time
	for _, t := range fresh[max(0, len(fresh)-20):] {
		got, err := core.Call[release.Commits](c, c.WorkerOf(at.Account), release.OpFetch, release.FetchIn{Dir: at.Dir, Ref: t, Tag: true, Offer: true, Access: m.opener(c, a)})
		if err != nil {
			return err
		}
		l, err := core.Call[release.Commits](c, c.WorkerOf(at.Account), release.OpCommits, release.CommitsIn{Dir: at.Dir, To: got.Commit, Limit: 1})
		if err != nil {
			return err
		}
		if len(l.Commits) > 0 && (tag == "" || !l.Commits[0].At.Before(best)) {
			tag, commit, best = t, got.Commit, l.Commits[0].At
		}
	}
	if _, err := m.editEnv(c, a.ID, e.Name, func(e *Env) error {
		if e.Trigger != nil {
			known := slices.DeleteFunc(all, func(t string) bool { return t == tag })
			if tag != "" {
				known = append(known, tag)
			}
			e.Trigger.Known, e.Trigger.Last = known[max(0, len(known)-tagsMost):], commit
		}
		return nil
	}); err != nil || tag == "" {
		return err
	}
	return m.pushed(c, a, e, Version{"tag", tag}, tag, "tag", nil)
}

// pushed starts a release that nobody pressed a button for.
func (m *Module) pushed(c *core.Ctx, a *App, e Env, v Version, ref, origin string, skipped []release.CommitInfo) error {
	c.EmitFor("deployment.triggered", m.object(a, e.Name), core.Data{"app": a.Name, "env": e.Name, "label": e.Label, "commit": v.Value, "ref": ref, "origin": origin})
	_ = m.k.Audit.System(c, "releases.trigger", "DEP-03", m.object(a, e.Name), core.Data{"origin": origin, "ref": ref, "version": v.Value, "skipped": len(skipped)})
	w := wanted{Version: v, Ref: ref, Today: true}
	if v.Kind == "commit" {
		w.Commit = v.Value
	}
	_, err := m.begin(c, a, e.Name, asked{kind: kindRelease, origin: origin, want: w, skipped: skipped})
	if f := fault.From(err); err != nil && f.Code == "DEP-04-E1" {
		// Somebody was quicker. Afterwards the newest state counts again.
		_, err = m.editEnv(c, a.ID, e.Name, func(e *Env) error {
			if e.Trigger != nil {
				e.Trigger.Last = again
			}
			return nil
		})
	}
	return err
}
