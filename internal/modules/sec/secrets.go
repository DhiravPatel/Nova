package sec

import (
	"context"
	"encoding/json"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dom"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/redact"
	worker "github.com/nova-desktop/nova/internal/worker/sec"
)

// Exposed secrets (SEC-10). The search runs in the session worker, with the
// rights of one account: it sees what this account may see, and says how much
// it could not. Places and kinds are kept, values never.

const (
	stateSearch = "secrets-search"
	stateWeekly = "secrets-weekly"
	searchEvery = 7 * 24 * time.Hour

	whoInternet = "internet"
	whoWeb      = "web" // the web server hands it out, and the firewall keeps the internet away
	whoAccounts = "accounts"
	whoGroup    = "group"

	findOpen   = "open"
	findClosed = "closed"
)

// Find is one file with something that others can read.
type Find struct {
	ID      string       `json:"id"`
	Path    string       `json:"path"`
	Place   string       `json:"place"` // the folder that was searched
	Project *core.Object `json:"project,omitempty"`
	Kinds   []string     `json:"kinds"`
	Line    int          `json:"line"`
	Who     string       `json:"who"`
	Group   string       `json:"group"`
	URL     string       `json:"url"`
	Example bool         `json:"example"`
	// Asked: the web server of this machine was asked.
	Asked   bool   `json:"asked"`
	Account string `json:"account"` // whose rights the search had
	First   string `json:"first"`
	Last    string `json:"last"`
	// State: open or closed. Closed: the rights of others were taken away.
	State    string `json:"state"`
	ClosedAt string `json:"closedAt"`
	ByNova   bool   `json:"byNova"` // at once, without a question
	// Still: the web server handed the file out all the same.
	Still bool `json:"still"`
	// Blocked is the address at which the proxy refuses the path of the file.
	Blocked string `json:"blocked,omitempty"`
	// Blocks: the person can have the path refused, or opened again.
	Blocks bool `json:"blocks,omitempty"`
	// Mine: it was found with the account of the person who looks.
	Mine bool `json:"mine"`
	// Other: the file belongs to another account, so this one cannot change
	// its rights.
	Other    bool   `json:"other,omitempty"`
	Harmless *aside `json:"harmless,omitempty"`
}

type search struct {
	At     string   `json:"at"`
	Where  []string `json:"where"`
	By     string   `json:"by"`
	Files  int      `json:"files"`
	Fine   int      `json:"fine"`
	Unread int      `json:"unread"`
	Large  int      `json:"large"`
	Cut    bool     `json:"cut"`
}

type Finds struct {
	Finds []Find `json:"finds"`
	// Last is the last search that somebody began, Weekly the last of NOVA.
	Last   *search `json:"last,omitempty"`
	Weekly *search `json:"weekly,omitempty"`
	// Problem is SEC-10-E1.
	Problem *fault.Fault `json:"problem,omitempty"`
}

var places = []string{"projects", "web", "home", "settings"}

type whereIn struct {
	Where []string `json:"where"`
}

// projects is what the search needs from PRJ.
type projects interface {
	All() []core.Object
	Folder(project string) string
	Account(project string) string
	Of(path string) (core.Object, bool)
}

// paths closes single paths of an address (DOM).
type paths interface {
	Block(c *core.Ctx, key, address string) (string, error)
	Unblock(c *core.Ctx, key string) error
	Blocked() map[string]string
}

// public: somebody outside of this server can fetch it now.
func (f Find) public() bool {
	return f.Who == whoInternet && f.Blocked == "" && (f.State == findOpen || f.Still)
}

// refuse has the path refused at the proxy. Only what the web server of this
// machine really handed out is worth it. It is no failure if NOVA has no say
// over the address; the file then stays as it is.
func (m *Module) refuse(c *core.Ctx, f *Find) error {
	d, ok := core.Use[paths](m.k, "dom.paths")
	if !ok || f.URL == "" || !f.Asked {
		return nil
	}
	at, err := d.Block(c, f.ID, f.URL)
	if err != nil || at == "" {
		return err
	}
	f.Blocked = at
	c.Note("blocked", at)
	return nil
}

type fingerprints interface {
	PrintsOf(ctx context.Context, project string) (redact.Prints, error)
}

var nameForm = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,252}[a-z0-9])?$`)

// roots collects the folders to search. only limits the projects to those of
// one account.
func (m *Module) roots(ctx context.Context, where []string, only string) []worker.Root {
	out := []worker.Root{}
	add := func(r worker.Root) {
		if r.Names == nil {
			r.Names = []string{}
		}
		r.Names = slices.DeleteFunc(r.Names, func(n string) bool { return !nameForm.MatchString(n) })
		r.Names = r.Names[:min(len(r.Names), 50)]
		if r.Dir != "" && (!filepath.IsAbs(r.Dir) || filepath.Clean(r.Dir) != r.Dir || r.Dir == "/") {
			return
		}
		if i := slices.IndexFunc(out, func(x worker.Root) bool { return x.Dir == r.Dir }); i >= 0 {
			out[i].Names = append(out[i].Names, r.Names...)
			return
		}
		out = append(out, r)
	}
	d, hasDom := core.Use[*dom.Module](m.k, "dom")
	if slices.Contains(where, "web") {
		if hasDom {
			for _, f := range d.Folders() {
				add(worker.Root{Dir: f.Folder, Kind: worker.RootWeb, Names: f.Names})
			}
		}
		for _, f := range []string{"/var/www", "/srv", "/usr/share/nginx/html"} {
			add(worker.Root{Dir: f, Kind: worker.RootWeb})
		}
	}
	if p, ok := core.Use[projects](m.k, "prj.where"); ok && slices.Contains(where, "projects") {
		prints, _ := core.Use[fingerprints](m.k, "scr")
		for _, o := range p.All() {
			if only != "" && p.Account(o.ID) != only {
				continue
			}
			r := worker.Root{Dir: p.Folder(o.ID), Kind: worker.RootProject}
			if r.Dir == "" {
				continue
			}
			if hasDom {
				for _, a := range d.Addresses(o.ID) {
					r.Names = append(r.Names, a.Names...)
				}
			}
			if prints != nil {
				if x, err := prints.PrintsOf(ctx, o.ID); err == nil {
					r.Prints = &x
				} else {
					m.k.Log.Warn("the search for secrets does not know the stored ones of a project", "project", o.ID, "err", err)
				}
			}
			add(r)
		}
	}
	if slices.Contains(where, "home") {
		add(worker.Root{Kind: worker.RootHome})
	}
	if slices.Contains(where, "settings") {
		add(worker.Root{Dir: "/etc", Kind: worker.RootSettings})
	}
	return out
}

// webOpen tells whether the internet gets to the web server of this machine.
func (m *Module) webOpen(c *core.Ctx) bool {
	f, err := m.recent(c, 10*time.Minute)
	if err != nil {
		return true // not known: the worse is assumed
	}
	open, seen := false, false
	for _, d := range f.Doors {
		if d.Proto == "tcp" && (d.Port == 80 || d.Port == 443) && d.Listens {
			seen = true
			open = open || !d.Inside && world(d.Reach) != "no"
		}
	}
	return open || !seen
}

// look searches with the rights of one account and keeps the finds.
func (m *Module) searchAs(c *core.Ctx, part core.Part, account string, where []string, only string, step func(int, int)) (s search, err error) {
	roots := m.roots(c, where, only)
	s = search{At: core.FormatTime(m.now()), Where: where}
	open := m.webOpen(c)
	const atOnce = 20
	for i := 0; i < len(roots); i += atOnce {
		step(i, len(roots))
		l := roots[i:min(len(roots), i+atOnce)]
		r, err := core.Call[worker.Scan](c, part, worker.OpScan, worker.ScanIn{Roots: l})
		if err != nil {
			return s, err
		}
		s.Files, s.Fine, s.Unread, s.Large, s.Cut = s.Files+r.Files, s.Fine+r.Fine, s.Unread+r.Unread, s.Large+r.Large, s.Cut || r.Cut
		if err := m.keepFinds(c, part, account, l, r, open, s.At); err != nil {
			return s, err
		}
	}
	return s, nil
}

func (m *Module) keepFinds(c *core.Ctx, part core.Part, account string, roots []worker.Root, r worker.Scan, open bool, now string) error {
	p, hasProjects := core.Use[projects](m.k, "prj.where")
	harmless, err := m.harmless(c)
	if err != nil {
		return err
	}
	for _, x := range r.Found {
		f := Find{ID: x.Mark, Path: x.Path, Place: x.Root, Kinds: x.Kinds, Line: x.Line, Who: x.Who, Group: x.Group, URL: x.URL, Example: x.Example, Asked: x.Asked, Other: !x.Mine, Account: account, First: now, Last: now, State: findOpen}
		if f.Who == whoInternet && !open {
			f.Who = whoWeb
		}
		project := ""
		if hasProjects {
			if o, ok := p.Of(x.Path); ok {
				project, f.Project = o.ID, &core.Object{Kind: "project", ID: o.ID, Name: o.Name}
			}
		}
		var state string
		err := m.k.DB().QueryRowContext(c, `SELECT state FROM sec_find WHERE id = ? AND account = ?`, f.ID, account).Scan(&state)
		if err != nil && !none(err) {
			return err
		}
		isNew := err != nil || state == findClosed // somebody has opened it again
		kinds, _ := json.Marshal(f.Kinds)
		if _, err := m.k.Records.Exec(c, `INSERT INTO sec_find (id,account,path,place,project,kinds,line,who,grp,url,example,asked,first,last,state,mode,closed_at,by_nova,still,other) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,'open','','',0,0,?)
			ON CONFLICT DO UPDATE SET place = excluded.place, project = excluded.project, line = excluded.line, who = excluded.who, grp = excluded.grp, url = excluded.url, asked = excluded.asked, last = excluded.last, state = 'open', mode = '', closed_at = '', by_nova = 0, still = 0, other = excluded.other`,
			f.ID, account, f.Path, f.Place, project, string(kinds), f.Line, f.Who, f.Group, f.URL, f.Example, f.Asked, now, now, f.Other); err != nil {
			return err
		}
		if harmless[f.ID] != nil {
			continue
		}
		// What everybody on the internet can fetch and no page needs is closed
		// at once; the questions come afterwards.
		if f.Who == whoInternet && x.Quiet && !f.Example {
			if x.Mine {
				if err := m.shutFind(c, part, &f, true); err != nil {
					m.k.Log.Warn("a file that anybody can download could not be closed", "err", err)
				}
			}
			// The file of another account, or one that the web server reads all
			// the same: NOVA has the path refused, whoever began the search.
			if f.State == findOpen || f.Still {
				if err := m.refuse(m.k.System(c, "security.secrets.scan", "SEC-10"), &f); err != nil {
					m.k.Log.Warn("the path of a file that anybody can download could not be closed", "err", err)
				}
			}
		}
		if !isNew || f.Example {
			continue
		}
		m.k.Emit("secret.exposed", findObject(f), core.Data{"place": f.Path, "kind": f.Kinds, "who": f.Who, "closed": !f.public()})
		if err := c.Record("done", core.Data{"place": f.Path, "kinds": f.Kinds, "who": f.Who, "closed": f.State == findClosed, "still": f.Still, "blocked": f.Blocked}); err != nil {
			return err
		}
		if f.Who == whoInternet {
			m.tellFind(c, f)
		}
	}
	// What was not found again in a folder that was searched is over.
	if r.Cut {
		return nil
	}
	for _, x := range roots {
		if x.Dir != "" {
			if _, err := m.k.Records.Exec(c, `DELETE FROM sec_find WHERE account = ? AND place = ? AND last < ? AND state = 'open'`, account, x.Dir, now); err != nil {
				return err
			}
		}
	}
	return nil
}

func findObject(f Find) core.Object {
	o := core.Object{Kind: "file", ID: f.Path, Name: filepath.Base(f.Path)}
	if f.Project != nil {
		o.Project = f.Project.ID
	}
	return o
}

func exposedText(f Find) string {
	s := `This file can be downloaded by anyone: "` + filepath.Base(f.Path) + `"`
	if f.Project != nil {
		return s + ` of "` + f.Project.Name + `".`
	}
	return s + ` in "` + filepath.Dir(f.Path) + `".`
}

func (m *Module) tellFind(ctx context.Context, f Find) {
	d, ok := core.Use[*dsk.Desk](m.k, "desk")
	if !ok {
		return
	}
	body := "It is still open. Close it under “Exposed secrets”, then change the secrets in it."
	switch {
	case f.Blocked != "":
		body = "NOVA has the path refused at “" + f.Blocked + "”. Move the file out of the web folder and change the secrets in it now, because nobody knows who has fetched them."
	case f.State == findClosed && !f.Still:
		body = "NOVA has taken the rights of others away. Change the secrets in it now, because nobody knows who has fetched them."
	case f.Still:
		body = "NOVA has taken the rights of others away, and the web server hands it out all the same. Move the file out of the web folder and change the secrets in it."
	}
	if err := d.TellAll(ctx, dsk.Note{Cause: "sec.find:" + f.ID, Need: "security.scan", Severity: "critical", Kind: dsk.KindNews, Module: "SEC", Title: exposedText(f), Body: body, Object: findObject(f)}); err != nil {
		m.k.Log.Warn("nobody was told about an exposed secret", "err", err)
	}
}

// shutFind takes the rights of others from a file.
func (m *Module) shutFind(c *core.Ctx, part core.Part, f *Find, byNova bool) error {
	r, err := core.Call[worker.RightsOut](c, part, worker.OpScanRights, worker.RightsIn{Path: f.Path, URL: f.URL})
	if err != nil {
		return err
	}
	f.State, f.Still, f.ByNova, f.ClosedAt = findClosed, r.Still, byNova, core.FormatTime(m.now())
	_, err = m.k.Records.Exec(context.WithoutCancel(c), `UPDATE sec_find SET state = 'closed', mode = ?, closed_at = ?, by_nova = ?, still = ? WHERE id = ? AND account = ?`, r.Before, f.ClosedAt, byNova, r.Still, f.ID, f.Account)
	return err
}

func (m *Module) harmless(ctx context.Context) (map[string]*aside, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT key, until, reason, by_name, at FROM sec_aside WHERE kind = 'secret' AND until > ?`, core.FormatTime(m.now()))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]*aside{}
	for rows.Next() {
		var k string
		a := new(aside)
		if err := rows.Scan(&k, &a.Until, &a.Reason, &a.By, &a.At); err != nil {
			return nil, err
		}
		out[k] = a
	}
	return out, rows.Err()
}

func (m *Module) findList(ctx context.Context) ([]Find, error) {
	harmless, err := m.harmless(ctx)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	if p, ok := core.Use[projects](m.k, "prj.where"); ok {
		for _, o := range p.All() {
			names[o.ID] = o.Name
		}
	}
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id, account, path, place, project, kinds, line, who, grp, url, example, asked, first, last, state, closed_at, by_nova, still, other FROM sec_find
		ORDER BY CASE who WHEN 'internet' THEN 0 WHEN 'web' THEN 1 WHEN 'accounts' THEN 2 ELSE 3 END, path LIMIT 2000`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	blocked := map[string]string{}
	if d, ok := core.Use[paths](m.k, "dom.paths"); ok {
		blocked = d.Blocked()
	}
	out := []Find{}
	for rows.Next() {
		var f Find
		var project, kinds string
		if err := rows.Scan(&f.ID, &f.Account, &f.Path, &f.Place, &project, &kinds, &f.Line, &f.Who, &f.Group, &f.URL, &f.Example, &f.Asked, &f.First, &f.Last, &f.State, &f.ClosedAt, &f.ByNova, &f.Still, &f.Other); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(kinds), &f.Kinds); err != nil {
			return nil, err
		}
		if n := names[project]; n != "" {
			f.Project = &core.Object{Kind: "project", ID: project, Name: n}
		}
		f.Harmless, f.Blocked = harmless[f.ID], blocked[f.ID]
		// The same file can be found by several accounts.
		if slices.ContainsFunc(out, func(x Find) bool { return x.ID == f.ID && x.State == f.State }) {
			continue
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (m *Module) secrets(c *core.Ctx, _ empty) (out Finds, err error) {
	if out.Finds, err = m.findList(c); err != nil {
		return out, err
	}
	_, blocks := core.Use[paths](m.k, "dom.paths")
	blocks = blocks && c.MayAll("domains.manage")
	for i := range out.Finds {
		f := &out.Finds[i]
		f.Mine = c.Person != nil && c.Person.Account == f.Account && f.Account != ""
		f.Blocks = blocks && (f.Blocked != "" || f.Asked && f.URL != "")
		if out.Problem == nil && f.public() && f.Harmless == nil && !f.Example {
			out.Problem = fault.Spec("SEC-10-E1").With("id", f.ID)
			out.Problem.Message = exposedText(*f)
		}
	}
	for k, x := range map[string]**search{stateSearch: &out.Last, stateWeekly: &out.Weekly} {
		if s := m.state(c, k); s != "" {
			if err := json.Unmarshal([]byte(s), x); err != nil {
				return out, err
			}
		}
	}
	return out, nil
}

type findIn struct {
	ID string `json:"id"`
}

// own gives a find that the account of the person may change.
func (m *Module) ownFind(c *core.Ctx, id, state string) (Find, error) {
	l, err := m.findList(c)
	if err != nil {
		return Find{}, err
	}
	i := slices.IndexFunc(l, func(f Find) bool { return f.ID == id && f.State == state })
	if i < 0 {
		return Find{}, fault.NotFound()
	}
	if c.Person == nil || c.Person.Account != l[i].Account {
		return l[i], fault.New(403, "SEC-NOT-YOUR-FILE", "This file cannot be changed with your account.", "Ask its owner, or correct the rights in Files.").With("account", l[i].Account)
	}
	c.Note("place", l[i].Path)
	c.Note("kinds", l[i].Kinds)
	return l[i], nil
}

// gateFind gives a find whose path the person may have refused. That changes an
// address, so it needs the right for that as well.
func (m *Module) gateFind(c *core.Ctx, id string) (Find, paths, error) {
	d, ok := core.Use[paths](m.k, "dom.paths")
	if !ok {
		return Find{}, nil, fault.Unavailable("Domains")
	}
	if !c.MayAll("domains.manage") {
		return Find{}, nil, fault.Forbidden("domains.manage")
	}
	l, err := m.findList(c)
	if err != nil {
		return Find{}, nil, err
	}
	i := slices.IndexFunc(l, func(f Find) bool { return f.ID == id })
	if i < 0 {
		return Find{}, nil, fault.NotFound()
	}
	c.Note("place", l[i].Path)
	return l[i], d, nil
}

func (m *Module) keepSearch(ctx context.Context, key string, s search) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return m.setState(ctx, key, string(b))
}

// weekly searches the projects with the accounts that they belong to.
func (m *Module) weekly(ctx context.Context) {
	p, ok := core.Use[projects](m.k, "prj.where")
	if !ok {
		return
	}
	var last search
	if s := m.state(ctx, stateWeekly); s != "" {
		_ = json.Unmarshal([]byte(s), &last)
	}
	if m.now().Sub(core.ParseTime(last.At)) < searchEvery {
		return
	}
	accounts := []string{}
	for _, o := range p.All() {
		if a := p.Account(o.ID); a != "" && !slices.Contains(accounts, a) {
			accounts = append(accounts, a)
		}
	}
	all := search{At: core.FormatTime(m.now()), Where: []string{"projects", "web"}, By: "NOVA"}
	// The next try is in a week, also if this one fails.
	if err := m.keepSearch(ctx, stateWeekly, all); err != nil {
		return
	}
	for _, a := range accounts {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
		c := m.k.System(ctx, "security.secrets.scan", "SEC-10")
		s, err := m.searchAs(c, c.WorkerOf(a), a, all.Where, a, func(int, int) {})
		cancel()
		if err != nil {
			m.k.Log.Warn("the weekly search for secrets failed", "account", a, "err", err)
			all.Cut = true
			continue
		}
		all.Files, all.Fine, all.Unread, all.Large, all.Cut = all.Files+s.Files, all.Fine+s.Fine, all.Unread+s.Unread, all.Large+s.Large, all.Cut || s.Cut
	}
	if err := m.keepSearch(ctx, stateWeekly, all); err != nil {
		m.k.Log.Warn("the weekly search for secrets was not noted", "err", err)
	}
}

func (m *Module) checkSecrets(c *core.Ctx) ([]Finding, error) {
	out := []Finding{}
	l, err := m.findList(c)
	if err != nil {
		return nil, err
	}
	last, week := m.state(c, stateSearch), m.state(c, stateWeekly)
	if last == "" && week == "" {
		return nil, fault.New(503, "SEC-NOT-SEARCHED", "Nobody has searched for exposed secrets yet.", "Start the search under “Exposed secrets”.")
	}
	for _, f := range l {
		if f.Harmless != nil || f.Example {
			continue
		}
		x := Finding{Check: "secret-readable", Severity: Low, Object: findObject(f), Section: "secrets", Data: core.Data{"id": f.ID, "path": f.Path, "kinds": f.Kinds, "who": f.Who, "group": f.Group}}
		x.Object.Kind, x.Object.ID = "secret-find", f.ID
		switch {
		case f.public():
			x.Check, x.Severity = "secret-public", Critical
		case f.Who == whoInternet:
			x.Check, x.Severity = "secret-was-public", High
		case f.State == findClosed:
			continue
		case f.Who == whoWeb:
			x.Severity = High
		case f.Who == whoAccounts:
			x.Severity = Medium
		}
		out = append(out, x)
	}
	return out, nil
}

func (m *Module) registerSecrets() {
	core.Handle(m.k, core.Action{Name: "security.secrets.get", Feature: "SEC-10"}, m.secrets)
	// It can close a file at once, so it is a change.
	core.Handle(m.k, core.Action{Name: "security.secrets.scan", Feature: "SEC-10", Risk: core.Change}, func(c *core.Ctx, in whereIn) (core.JobInfo, error) {
		if len(in.Where) == 0 {
			in.Where = []string{"projects", "web"}
		}
		if slices.ContainsFunc(in.Where, func(s string) bool { return !slices.Contains(places, s) }) {
			return core.JobInfo{}, fault.Invalid("where", "Choose projects, web folders, home folders or settings.")
		}
		if c.Person.Account == "" {
			return core.JobInfo{}, fault.New(409, "SEC-NO-ACCOUNT", "The search needs a Linux account, and your person has none.", "Link an account in People.")
		}
		c.Note("where", in.Where)
		account := c.Person.Account
		j, err := m.k.Jobs.Start(c, core.JobSpec{Kind: "security.secrets", Title: "Search for exposed secrets", Object: core.Object{Kind: "secrets-search", ID: "secrets", Name: "Exposed secrets"}, CanStop: true, StopEffect: "What was found so far stays in the list.", Locks: []string{"sec-secrets"}, Heavy: true}, func(j *core.Job) (any, error) {
			j.Step("Searching in " + strings.Join(in.Where, ", "))
			s, err := m.searchAs(j.Ctx, j.Worker(), account, in.Where, "", func(n, all int) { j.Progress(int64(n), int64(all), "folders") })
			if err != nil {
				return nil, err
			}
			_, s.By = personOf(j.Ctx)
			return s, m.keepSearch(context.WithoutCancel(j), stateSearch, s)
		})
		if err != nil {
			return core.JobInfo{}, err
		}
		return j, nil
	})
	core.Handle(m.k, core.Action{Name: "security.secrets.close", Feature: "SEC-10", Risk: core.Change}, func(c *core.Ctx, in findIn) (Find, error) {
		f, err := m.ownFind(c, in.ID, findOpen)
		if err != nil {
			return f, err
		}
		err = m.shutFind(c, c.Worker(), &f, false)
		f.Mine = true
		return f, err
	})
	core.Handle(m.k, core.Action{Name: "security.secrets.back", Feature: "SEC-10", Risk: core.Change}, func(c *core.Ctx, in findIn) (empty, error) {
		f, err := m.ownFind(c, in.ID, findClosed)
		if err != nil {
			return empty{}, err
		}
		var mode string
		if err := m.k.DB().QueryRowContext(c, `SELECT mode FROM sec_find WHERE id = ? AND account = ?`, f.ID, f.Account).Scan(&mode); err != nil || mode == "" {
			return empty{}, fault.NotFound()
		}
		if _, err := core.Call[worker.RightsOut](c, c.Worker(), worker.OpScanRights, worker.RightsIn{Path: f.Path, Mode: mode}); err != nil {
			return empty{}, err
		}
		_, err = m.k.Records.Exec(context.WithoutCancel(c), `UPDATE sec_find SET state = 'open', mode = '', closed_at = '', by_nova = 0, still = 0 WHERE id = ? AND account = ?`, f.ID, f.Account)
		return empty{}, err
	})
	// The rights of the file stay; the address does not hand it out any more.
	core.Handle(m.k, core.Action{Name: "security.secrets.block", Feature: "SEC-10", Risk: core.Change}, func(c *core.Ctx, in findIn) (Find, error) {
		f, _, err := m.gateFind(c, in.ID)
		if err != nil {
			return f, err
		}
		if err := m.refuse(c, &f); err != nil {
			return f, err
		}
		if f.Blocked == "" {
			return f, fault.New(409, "SEC-NOT-OUR-ADDRESS", "NOVA cannot refuse this path.", "Its address does not belong to NOVA, or a route for exactly this path exists already. Take the rights of others away, or move the file out of the web folder.")
		}
		return f, nil
	})
	core.Handle(m.k, core.Action{Name: "security.secrets.unblock", Feature: "SEC-10", Risk: core.Change}, func(c *core.Ctx, in findIn) (empty, error) {
		f, d, err := m.gateFind(c, in.ID)
		if err != nil {
			return empty{}, err
		}
		return empty{}, d.Unblock(c, f.ID)
	})
	core.Handle(m.k, core.Action{Name: "security.secrets.harmless", Feature: "SEC-10", Risk: core.Change}, func(c *core.Ctx, in asideIn) (empty, error) {
		l, err := m.findList(c)
		if err != nil {
			return empty{}, err
		}
		i := slices.IndexFunc(l, func(f Find) bool { return f.ID == in.Key })
		if i < 0 {
			return empty{}, fault.NotFound()
		}
		c.Note("place", l[i].Path)
		c.Note("kinds", l[i].Kinds)
		return empty{}, m.putAside(c, "secret", in.Key, in.Until, in.Reason)
	})
	core.Handle(m.k, core.Action{Name: "security.secrets.harmless-off", Feature: "SEC-10", Risk: core.Change}, func(c *core.Ctx, in asideIn) (empty, error) {
		return empty{}, m.takeUp(c, "secret", in.Key)
	})
	m.AddCheck(Check{Name: "secrets", Feature: "SEC-10", Run: m.checkSecrets})
}
