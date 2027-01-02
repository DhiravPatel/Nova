package sec

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/prm/prmapi"
	"github.com/nova-desktop/nova/internal/helper/sec/secapi"
)

// Accounts and administrator rights (SEC-12). The helper reads and evaluates;
// Core names the people, says what is unusual and closes accounts with the
// actions that People uses too.

const (
	unusedAfter = 90 * 24 * time.Hour
	stateFull   = "full-control"

	accountLocked = "locked"
	accountGroup  = "group"
)

// Account is a Linux account with what NOVA knows about it.
type Account struct {
	secapi.Account
	// People use this account in NOVA.
	People []Somebody `json:"people"`
	// Seen is the last sign-in that NOVA knows of; empty if there is none.
	Seen string `json:"seen"`
	// Marks: what is unusual, by the names of the checks.
	Marks []string `json:"marks"`
	// Fixed says why it cannot be locked here: root, service, nova, me or last.
	Fixed string `json:"fixed,omitempty"`
}

type Accounts struct {
	Accounts     []Account     `json:"accounts"`
	Rules        []secapi.Rule `json:"rules"`
	RulesProblem string        `json:"rulesProblem,omitempty"`
	Files        []string      `json:"files"`
	// Problem is SEC-12-E1: a rule uses names that do not exist.
	Problem *fault.Fault `json:"problem,omitempty"`
	Changes []Closed     `json:"changes"`
	// Since is when NOVA began to note sign-ins. Nothing is called unused
	// before three months have passed.
	Since string `json:"since"`
}

// Closed is a change of an account that can be taken back.
type Closed struct {
	ID      string `json:"id"`
	At      string `json:"at"`
	Account string `json:"account"`
	What    string `json:"what"` // locked or group
	Group   string `json:"group,omitempty"`
	By      string `json:"by"`
}

type accountsIn struct {
	// Show: people, services or all.
	Show string `json:"show"`
}

type accountIn struct {
	Account string `json:"account"`
	Group   string `json:"group,omitempty"`
}

func (in accountIn) Object() core.Object {
	return core.Object{Kind: "account", ID: in.Account, Name: in.Account}
}

type backIn struct {
	ID      string `json:"id"`
	Account string `json:"account"`
}

func (in backIn) Object() core.Object { return accountIn{Account: in.Account}.Object() }

type accountDone struct {
	ID string `json:"id"`
	// Running programs of the account go on.
	Running int `json:"running"`
}

// locks is asked whether People keeps an account closed (PRM-09).
type locks interface {
	HoldsLock(ctx context.Context, account string) (bool, error)
}

func strong(a secapi.Account) bool { return len(a.Strong) > 0 }

// opened tells whether an account lets somebody in by itself.
func opened(a secapi.Account) bool { return a.Login && !a.Ended }

func (m *Module) readAccounts(c *core.Ctx) (secapi.Accounts, error) {
	return core.Call[secapi.Accounts](c, c.Helper(), secapi.OpAccounts, struct{}{})
}

// lastSeen gives the last sign-in of every account.
func (m *Module) lastSeen(ctx context.Context) (map[string]string, error) {
	out := map[string]string{}
	rows, err := m.k.DB().QueryContext(ctx, `SELECT account, max(last) FROM (SELECT account, last FROM sec_use UNION ALL SELECT account, last FROM sec_visit WHERE account <> '' AND failed = 0) GROUP BY account`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var a, t string
		if err := rows.Scan(&a, &t); err != nil {
			return nil, err
		}
		out[a] = t
	}
	return out, rows.Err()
}

func (m *Module) accounts(c *core.Ctx, in accountsIn) (out Accounts, err error) {
	if in.Show == "" {
		in.Show = "people"
	}
	if !slices.Contains([]string{"people", "services", "all"}, in.Show) {
		return out, fault.Invalid("show", "Choose accounts for people, services or all.")
	}
	all, seen, since, err := m.judged(c)
	if err != nil {
		return out, err
	}
	out = Accounts{Accounts: []Account{}, Rules: append([]secapi.Rule{}, all.Rules...), RulesProblem: all.RulesProblem, Files: append([]string{}, all.Files...), Since: since}
	people := map[string][]Somebody{}
	for _, p := range m.somebodies(c) {
		if p.Account != "" {
			people[p.Account] = append(people[p.Account], p)
		}
	}
	admins := 0
	for _, a := range all.Accounts {
		if strong(a) && !a.Ended {
			admins++
		}
	}
	for _, a := range all.Accounts {
		x := Account{Account: a, People: append([]Somebody{}, people[a.Name]...), Seen: seen[a.Name], Marks: []string{}}
		for _, f := range m.marksOf(a, x.People, x.Seen, since) {
			x.Marks = append(x.Marks, f.Check)
		}
		// The checks have something to say about it even if it is hidden.
		service := a.Kind == secapi.KindService || a.Kind == secapi.KindNova
		if in.Show == "people" && service && len(x.Marks) == 0 || in.Show == "services" && !service {
			continue
		}
		switch {
		case a.Kind == secapi.KindRoot:
			x.Fixed = "root"
		case service:
			x.Fixed = a.Kind
		case c.Person != nil && c.Person.Account == a.Name:
			x.Fixed = "me"
		case strong(a) && !a.Ended && admins == 1:
			x.Fixed = "last"
		}
		out.Accounts = append(out.Accounts, x)
	}
	if slices.ContainsFunc(all.Rules, func(r secapi.Rule) bool { return r.Missing }) {
		out.Problem = fault.Spec("SEC-12-E1")
	}
	out.Changes, err = m.closed(c, "")
	return out, err
}

// judged reads the accounts with what is needed to judge them.
func (m *Module) judged(c *core.Ctx) (all secapi.Accounts, seen map[string]string, since string, err error) {
	if all, err = m.readAccounts(c); err != nil {
		return all, nil, "", err
	}
	if seen, err = m.lastSeen(c); err != nil {
		return all, nil, "", err
	}
	return all, seen, m.state(c, stateVisits), nil
}

func (m *Module) closed(ctx context.Context, id string) ([]Closed, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id, at, account, what, grp, by_name FROM sec_account WHERE back = '' AND (? = '' OR id = ?) ORDER BY at DESC LIMIT 200`, id, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Closed{}
	for rows.Next() {
		var x Closed
		if err := rows.Scan(&x.ID, &x.At, &x.Account, &x.What, &x.Group, &x.By); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// one finds an account that may be changed here.
func (m *Module) one(c *core.Ctx, name string) (secapi.Account, error) {
	all, err := m.readAccounts(c)
	if err != nil {
		return secapi.Account{}, err
	}
	i := slices.IndexFunc(all.Accounts, func(a secapi.Account) bool { return a.Name == name })
	if i < 0 {
		return secapi.Account{}, fault.NotFound()
	}
	a := all.Accounts[i]
	if a.Kind != secapi.KindPerson {
		return a, fault.New(409, "SEC-ACCOUNT-SYSTEM", "NOVA only changes accounts for people, and never root or an account of the system.", "Read below the account how you can limit it yourself.")
	}
	if c.Person != nil && c.Person.Account == name {
		return a, fault.New(409, "SEC-ACCOUNT-OWN", "This is the account that you use yourself.", "Have another administrator do it.")
	}
	return a, nil
}

func (m *Module) keepChange(c *core.Ctx, account, what, group, groups string, until int) (string, error) {
	id := core.NewID()
	_, by := personOf(c)
	_, err := m.k.Records.Exec(context.WithoutCancel(c), `INSERT INTO sec_account VALUES (?,?,?,?,?,?,?,?,'')`, id, core.FormatTime(m.now()), account, what, group, groups, until, by)
	return id, err
}

func (m *Module) accountChanged(c *core.Ctx, account, change string) {
	c.Note("account", account)
	c.Note("change", change)
	c.EmitFor("account.changed", accountIn{Account: account}.Object(), core.Data{"account": account, "change": change})
	m.noteFull(c)
}

func (m *Module) lockAccount(c *core.Ctx, in accountIn) (out accountDone, err error) {
	a, err := m.one(c, in.Account)
	if err != nil {
		return out, err
	}
	if a.Ended {
		return out, fault.New(409, "SEC-ACCOUNT-ENDED", "This account lets nobody in already.", "Nothing has to be done.")
	}
	r, err := core.Call[prmapi.Locked](c, c.Helper(), prmapi.OpLock, prmapi.LockIn{Account: in.Account})
	if err != nil {
		return out, err
	}
	if !r.Locked {
		return out, fault.New(409, "SEC-ACCOUNT-ENDED", "This account lets nobody in already.", "Nothing has to be done.")
	}
	out.Running = a.Running
	if out.ID, err = m.keepChange(c, in.Account, accountLocked, "", "", r.Until); err != nil {
		return out, err
	}
	m.accountChanged(c, in.Account, "locked")
	return out, nil
}

func (m *Module) leaveGroup(c *core.Ctx, in accountIn) (out accountDone, err error) {
	a, err := m.one(c, in.Account)
	if err != nil {
		return out, err
	}
	if !slices.Contains(a.Groups, in.Group) {
		return out, fault.Invalid("group", "The account is not in this group.")
	}
	if strings.HasPrefix(in.Group, "nova") {
		return out, fault.Invalid("group", "This group belongs to NOVA itself.")
	}
	want := slices.DeleteFunc(slices.Clone(a.Groups), func(g string) bool { return g == in.Group })
	r, err := core.Call[prmapi.Groups](c, c.Helper(), prmapi.OpGroups, prmapi.GroupsIn{Account: in.Account, Groups: want})
	if err != nil {
		return out, err
	}
	if slices.Contains(r.Groups, in.Group) {
		return out, fault.New(409, "SEC-GROUP-STAYS", "The account is still in this group.", "It is the main group of the account. Change that on the command line.")
	}
	c.Note("group", in.Group)
	out.Running = a.Running
	if out.ID, err = m.keepChange(c, in.Account, accountGroup, in.Group, "", 0); err != nil {
		return out, err
	}
	m.accountChanged(c, in.Account, "left-group")
	return out, nil
}

func (m *Module) accountBack(c *core.Ctx, in backIn) (empty, error) {
	l, err := m.closed(c, in.ID)
	if err != nil {
		return empty{}, err
	}
	if len(l) != 1 || l[0].Account != in.Account {
		return empty{}, fault.NotFound()
	}
	x := l[0]
	change := "opened"
	if x.What == accountLocked {
		if p, ok := core.Use[locks](m.k, "prm"); ok {
			if held, err := p.HoldsLock(c, x.Account); err != nil || held {
				if err == nil {
					err = fault.New(409, "SEC-ACCOUNT-PEOPLE", "The account is closed because its person may not use NOVA at the moment.", "Open it again in People.")
				}
				return empty{}, err
			}
		}
		var until int
		if err := m.k.DB().QueryRowContext(c, `SELECT until FROM sec_account WHERE id = ?`, x.ID).Scan(&until); err != nil {
			return empty{}, err
		}
		if _, err := core.Call[prmapi.Locked](c, c.Helper(), prmapi.OpUnlock, prmapi.UnlockIn{Account: x.Account, Until: until}); err != nil {
			return empty{}, err
		}
	} else {
		a, err := m.one(c, x.Account)
		if err != nil {
			return empty{}, err
		}
		change = "joined-group"
		c.Note("group", x.Group)
		if !slices.Contains(a.Groups, x.Group) {
			// The person has confirmed this critical action with the name.
			if _, err := core.Call[prmapi.Groups](c, c.Helper(), prmapi.OpGroups, prmapi.GroupsIn{Account: x.Account, Groups: append(slices.Clone(a.Groups), x.Group), Strong: true}); err != nil {
				return empty{}, err
			}
		}
	}
	if _, err := m.k.Records.Exec(context.WithoutCancel(c), `UPDATE sec_account SET back = ? WHERE id = ?`, core.FormatTime(m.now()), x.ID); err != nil {
		return empty{}, err
	}
	m.accountChanged(c, x.Account, change)
	return empty{}, nil
}

// ConsoleAccounts are the accounts with full control that could sign in at
// the console of the provider, which asks for a password (CLD-10).
func (m *Module) ConsoleAccounts(c *core.Ctx) ([]string, error) {
	l, err := m.readAccounts(c)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, a := range l.Accounts {
		if a.Password == "unknown" {
			return nil, fault.New(503, "SEC-PASSWORDS-UNREAD", "It is not known which accounts have a password.", "Try again in a moment.")
		}
		if a.Password == "set" && opened(a) && strong(a) {
			out = append(out, a.Name)
		}
	}
	return out, nil
}

// marksOf says what is unusual about one account.
func (m *Module) marksOf(a secapi.Account, people []Somebody, seen, since string) (out []Finding) {
	say := func(name, severity string, d core.Data) {
		if d == nil {
			d = core.Data{}
		}
		d["account"] = a.Name
		out = append(out, Finding{Check: name, Severity: severity, Object: accountIn{Account: a.Name}.Object(), Section: "accounts", Data: d})
	}
	if a.Password == "empty" && !a.Ended {
		say("account-empty-password", Critical, nil)
	}
	if a.UID == 0 && a.Kind != secapi.KindRoot {
		say("second-root", High, nil)
	}
	if a.Kind == secapi.KindService && opened(a) && (a.Password == "set" || a.Password == "empty") {
		say("service-with-shell", Medium, core.Data{"shell": a.Shell})
	}
	if a.Kind != secapi.KindPerson || !opened(a) {
		return out
	}
	if strong(a) && len(people) == 0 {
		say("admin-without-person", Low, core.Data{"ways": a.Strong, "standard": a.Standard})
	}
	// Nothing is called unused before NOVA has watched long enough.
	now := m.now()
	if t := core.ParseTime(since); since != "" && now.Sub(t) >= unusedAfter && a.Running == 0 && (seen == "" || now.Sub(core.ParseTime(seen)) >= unusedAfter) {
		s := Low
		if strong(a) {
			s = Medium
		}
		say("account-unused", s, core.Data{"seen": seen})
	}
	return out
}

func (m *Module) checkAccounts(c *core.Ctx) ([]Finding, error) {
	all, seen, since, err := m.judged(c)
	if err != nil {
		return nil, err
	}
	people := map[string][]Somebody{}
	for _, p := range m.somebodies(c) {
		people[p.Account] = append(people[p.Account], p)
	}
	var out []Finding
	for _, a := range all.Accounts {
		out = append(out, m.marksOf(a, people[a.Name], seen[a.Name], since)...)
	}
	return out, nil
}

func (m *Module) checkRules(c *core.Ctx) ([]Finding, error) {
	all, err := m.readAccounts(c)
	if err != nil {
		return nil, err
	}
	if all.RulesProblem != "" {
		return nil, fault.New(503, "SEC-RULES-UNREAD", "The rules for raising rights could not be read.", "Look at the accounts.").WithDetail(all.RulesProblem)
	}
	var out []Finding
	for _, r := range all.Rules {
		o := core.Object{Kind: "sudo-rule", ID: r.Kind + ":" + r.Name, Name: r.Name}
		if r.Kind == "user" || r.Kind == "group" {
			o.Kind = "account"
			if r.Kind == "group" {
				o.Kind = "group"
			}
			o.ID = r.Name
		}
		say := func(name, severity string) {
			cmd := []string{}
			for _, x := range r.Commands {
				if x.Root != "" && !x.Except {
					cmd = append(cmd, x.Text)
				}
			}
			out = append(out, Finding{Check: name, Severity: severity, Object: o, Section: "accounts", Data: core.Data{"name": r.Name, "kind": r.Kind, "commands": cmd, "files": r.Files, "accounts": r.Accounts}})
		}
		switch {
		case r.Missing:
			say("sudo-dangling", Low)
		case r.Root && !r.All && len(r.Accounts) > 0:
			say("sudo-hidden-root", Medium)
		case r.All && r.Free && len(r.Accounts) > 0:
			say("sudo-free", Low)
		}
	}
	return out, nil
}

// noteFull announces when somebody has got or lost full control of the
// server, whoever did it.
func (m *Module) noteFull(ctx context.Context) {
	c, cancel := m.system(ctx, "security.accounts.list", "SEC-12")
	defer cancel()
	l, err := m.readAccounts(c)
	if err != nil || l.RulesProblem != "" {
		return // what cannot be read has not changed
	}
	now := []string{}
	for _, a := range l.Accounts {
		if strong(a) && !a.Ended {
			now = append(now, a.Name)
		}
	}
	slices.Sort(now)
	m.mu.Lock()
	defer m.mu.Unlock()
	was := m.state(c, stateFull)
	b, _ := json.Marshal(now)
	if was == string(b) {
		return
	}
	if err := m.setState(c, stateFull, string(b)); err != nil {
		m.k.Log.Warn("the accounts with full control were not noted", "err", err)
		return
	}
	var before []string
	if was == "" || json.Unmarshal([]byte(was), &before) != nil {
		return // the first look
	}
	tell := func(name, change string) {
		m.k.Emit("account.changed", accountIn{Account: name}.Object(), core.Data{"account": name, "change": change})
	}
	for _, n := range now {
		if !slices.Contains(before, n) {
			tell(n, "got-full-control")
		}
	}
	for _, n := range before {
		if !slices.Contains(now, n) {
			tell(n, "lost-full-control")
		}
	}
}

func (m *Module) registerAccounts() {
	core.Handle(m.k, core.Action{Name: "security.accounts.list", Feature: "SEC-12", Risk: core.View}, m.accounts)
	core.Handle(m.k, core.Action{Name: "security.accounts.lock", Feature: "SEC-12"}, m.lockAccount)
	core.Handle(m.k, core.Action{Name: "security.accounts.group-remove", Feature: "SEC-12"}, m.leaveGroup)
	core.Handle(m.k, core.Action{Name: "security.accounts.back", Feature: "SEC-12"}, m.accountBack)
	m.AddCheck(Check{Name: "accounts", Feature: "SEC-12", Run: m.checkAccounts})
	m.AddCheck(Check{Name: "sudo", Feature: "SEC-12", Run: m.checkRules})
}

// none tells whether a question to the records found nothing.
func none(err error) bool { return errors.Is(err, sql.ErrNoRows) }
