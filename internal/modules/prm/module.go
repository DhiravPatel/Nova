// Package prm links people to Linux accounts and says which accounts have
// full control of the server.
package prm

import (
	"context"
	"errors"
	"os/user"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/accounts"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/prm/prmapi"
	"github.com/nova-desktop/nova/internal/modules/iam"
)

// Module is what other modules of Core may use: core.Use[*prm.Module](k, "prm").
type Module struct {
	k   *core.Kernel
	iam *iam.Module
	sys accounts.Reader
	now func() time.Time

	accept sync.Mutex // one invitation at a time
	apps   pendingApps
}

const (
	setLife = "prm.invitation-life"
	setRole = "prm.standard-role"
	setLong = "prm.longest-raised-rights"
	setWhy  = "prm.reason-for-raised-rights"
	setAsk  = "prm.requests-between-people"

	slow = 2 * time.Minute
)

type Account struct {
	Name        string   `json:"name"`
	FullName    string   `json:"fullName"`
	Home        string   `json:"home"`
	Shell       string   `json:"shell"`
	FullControl []string `json:"fullControl"`
	UsedBy      string   `json:"usedBy"`
	Groups      []string `json:"groups"` // the further ones
}

type LinkIn struct {
	Person  string `json:"person"`
	Name    string `json:"name"` // of the person, as the question shows it
	Account string `json:"account"`
}

func (i LinkIn) Object() core.Object {
	return core.Object{Kind: "person", ID: i.Person, Name: i.Name}
}

type LinkOut struct {
	Account     string   `json:"account"`
	Previous    string   `json:"previous"` // for the way back
	FullControl []string `json:"fullControl"`
}

// Register adds the module to Core.
func Register(k *core.Kernel) error {
	_, err := register(k, accounts.Here())
	return err
}

func register(k *core.Kernel, sys accounts.Reader) (*Module, error) {
	i, ok := core.Use[*iam.Module](k, "iam")
	if !ok {
		return nil, errors.New("the IAM module comes first")
	}
	m := &Module{k: k, iam: i, sys: sys, now: time.Now}
	err := errors.Join(
		k.Migrate("PRM", steps),
		k.Setting(core.SettingDef{Key: setLife, Kind: core.Int, Default: 72, Min: 1, Max: 336, Unit: "h"}),
		k.Setting(core.SettingDef{Key: setRole, Kind: core.Choice, Default: "Developer", Options: []string{"Developer", "Operator", "Viewer", "Guest"}}),
		k.Setting(core.SettingDef{Key: setLong, Kind: core.Int, Default: 60, Min: 5, Max: 120, Unit: "min"}),
		k.Setting(core.SettingDef{Key: setWhy, Kind: core.Choice, Default: "production", Options: []string{"never", "production", "always"}}),
		k.Setting(core.SettingDef{Key: setAsk, Kind: core.Bool, Default: true}),
	)
	if err != nil {
		return nil, err
	}
	k.Provide("prm", m)
	k.Reaches(reach)
	m.locate()
	k.EventsNeed("PRM", "people.manage")
	m.registerPeople()
	m.registerInvites()
	m.registerRequests()
	m.registerRaise()
	m.registerLeave()
	m.registerOwnership()
	k.OnStart(func(ctx context.Context) error {
		if err := m.upgrade(ctx); err != nil {
			return err
		}
		k.Go(m.sweep)
		k.Every(sweepEvery, m.sweep)
		return nil
	})
	// Groups and rules can change outside of NOVA. Every sign-in looks again.
	k.On("session.started", func(ctx context.Context, e core.Event) {
		id, _ := e.Data["person"].(string)
		p, err := m.iam.Person(ctx, id)
		if err != nil || p.Account == "" {
			return
		}
		a, err := m.Check(k.System(ctx, "account.check", "PRM-02"), p.Account)
		if err != nil {
			k.Log.Warn("the Linux account of a person could not be checked", "account", p.Account, "err", err)
			return
		}
		if err := m.iam.SetFullControl(ctx, p.ID, p.Account, a.FullControl); err != nil {
			k.Log.Warn("the rights of an account could not be stored", "err", err)
		}
	})
	return m, nil
}

func (m *Module) registerPeople() {
	k := m.k
	look := func(name, feature string) core.Action {
		return core.Action{Name: name, Feature: feature, Risk: core.View, Fresh: core.No}
	}
	own := func(name, feature string) core.Action {
		a := look(name, feature)
		a.Permission = core.SignedIn
		return a
	}
	core.Handle(k, look("prm.people.list", "PRM-02"), func(c *core.Ctx, _ struct{}) ([]Person, error) { return m.people(c) })
	core.Handle(k, look("prm.accounts.list", "PRM-02"), func(c *core.Ctx, _ struct{}) ([]Account, error) { return m.List(c) })
	core.Handle(k, own("prm.person.get", "PRM-03"), m.get)
	core.Handle(k, own("prm.roles.list", "PRM-03"), m.roles)
	core.Handle(k, look("prm.scopes.list", "PRM-05"), m.scopes)
	core.Handle(k, look("prm.access.look", "PRM-03"), m.look)
	core.Handle(k, own("prm.why", "PRM-10"), m.why)
	core.Handle(k, core.Action{Name: "prm.access.give", Feature: "PRM-03"}, m.give)
	core.Handle(k, core.Action{Name: "prm.access.end", Feature: "PRM-03"}, m.endOne)
	core.Handle(k, core.Action{Name: "prm.access.scope", Feature: "PRM-05"}, m.rescope)
	core.Handle(k, core.Action{Name: "prm.access.keep", Feature: "PRM-05"}, m.keep)
	core.Handle(k, core.Action{Name: "prm.access.until", Feature: "PRM-06"}, m.reuntil)
	core.Handle(k, core.Action{Name: "prm.account.link", Feature: "PRM-02"}, m.link)
	core.Handle(k, core.Action{Name: "prm.account.groups", Feature: "PRM-02"}, m.groups)
}

// own is the present user in development, where nothing else can work.
func (m *Module) own() (Account, error) {
	u, err := user.Current()
	if err != nil {
		return Account{}, err
	}
	uid, _ := strconv.Atoi(u.Uid)
	gid, _ := strconv.Atoi(u.Gid)
	full := m.sys.FullControl(accounts.Account{Name: u.Username, UID: uid, GID: gid})
	return Account{Name: u.Username, FullName: u.Name, Home: u.HomeDir, FullControl: append([]string{}, full...)}, nil
}

// List returns the accounts that a person may use. Root and system accounts
// are not listed.
func (m *Module) List(ctx context.Context) ([]Account, error) {
	var out []Account
	if m.k.Dirs.Dev && m.sys == accounts.Here() {
		a, err := m.own()
		if err != nil {
			return nil, err
		}
		a.Groups = []string{}
		out = append(out, a)
	} else {
		all, err := m.sys.People()
		if err != nil {
			return nil, err
		}
		for _, a := range all {
			groups, err := m.sys.Groups(a)
			if err != nil {
				return nil, err
			}
			out = append(out, Account{Name: a.Name, Groups: slices.DeleteFunc(append([]string{}, groups...), func(g string) bool { return g == a.Name }), FullName: a.Full, Home: a.Home, Shell: a.Shell, FullControl: append([]string{}, m.sys.FullControl(a)...)})
		}
	}
	for i := range out {
		var err error
		if out[i].UsedBy, err = m.iam.AccountUser(ctx, m.k.DB(), out[i].Name, ""); err != nil {
			return nil, err
		}
	}
	return append([]Account{}, out...), nil
}

// Started is the answer of the helper to core.OpStartWorker.
type Started struct {
	FullControl []string `json:"fullControl"`
}

// Check looks an account up, refuses what no person may use and collects the
// signs of full control. The helper looks a second time with its own eyes,
// also into the rules for raising rights that only root can read, and starts
// the way to the person's worker.
func (m *Module) Check(c *core.Ctx, name string) (Account, error) {
	var a Account
	if m.k.Dirs.Dev && m.sys == accounts.Here() {
		var err error
		if a, err = m.own(); err != nil {
			return a, err
		}
		if a.Name != name {
			return a, fault.Invalid("account", "In development only the present account can be used.")
		}
	} else {
		x, why, err := m.sys.Usable(name)
		if err != nil {
			return a, err
		}
		if err := Refuse(why); err != nil {
			return a, err
		}
		a = Account{Name: x.Name, FullName: x.Full, Home: x.Home, Shell: x.Shell, FullControl: append([]string{}, m.sys.FullControl(x)...)}
	}
	ctx, cancel := context.WithTimeout(c.Context, 10*time.Second)
	defer cancel()
	s := m.k.System(ctx, c.Action.Name, "PRM-02")
	r, err := core.Call[Started](s, s.Helper(), core.OpStartWorker, core.StartWorker{Account: name})
	if err != nil {
		f := fault.From(err)
		if f.Status == 409 || f.Status == 422 {
			return a, f
		}
		// Without the helper the groups still tell most of the truth. The
		// next sign-in looks again.
		m.k.Log.Warn("the helper did not check the account", "account", name, "err", err)
		return a, nil
	}
	for _, w := range r.FullControl {
		if !slices.Contains(a.FullControl, w) {
			a.FullControl = append(a.FullControl, w)
		}
	}
	return a, nil
}

// Refuse turns the reason into the words of the specification.
func Refuse(why accounts.Why) error {
	switch why {
	case accounts.Fine:
		return nil
	case accounts.Root, accounts.System:
		return fault.Spec("PRM-02-E2").With("field", "account")
	case accounts.NoShell:
		return fault.Invalid("account", "This account cannot open a shell, so a person cannot work with it.")
	}
	return fault.Invalid("account", "This account does not exist on the server.")
}

func (m *Module) link(c *core.Ctx, in LinkIn) (out LinkOut, err error) {
	p, err := m.iam.Person(c, in.Person)
	if err != nil {
		return out, err
	}
	if p.Name != in.Name || p.State == "removed" {
		return out, fault.NotFound()
	}
	if p.State == "suspended" {
		return out, fault.New(409, "PRM-IS-SUSPENDED", "This person is suspended.", "Let the person return first.")
	}
	a, err := m.Check(c, in.Account)
	if err != nil {
		return out, err
	}
	c.Note("account", a.Name)
	c.Note("fullControl", a.FullControl)
	if len(a.FullControl) > 0 && !slices.Contains(p.Roles, "Owner") && !slices.Contains(p.Roles, "Administrator") {
		return out, fault.Spec("PRM-02-E1").With("field", "account")
	}
	old, err := m.iam.LinkAccount(c, p.ID, a.Name, a.FullControl)
	if err != nil {
		return out, err
	}
	// Somebody who left had this account. Now it is needed again.
	if err := m.unlock(c, a.Name); err != nil {
		return out, err
	}
	c.Note("previous", old)
	c.Emit("person.account-linked", core.Data{"person": p.ID, "account": a.Name, "previous": old, "fullControl": len(a.FullControl) > 0})
	m.k.Recheck(c, p.ID)
	return LinkOut{Account: a.Name, Previous: old, FullControl: a.FullControl}, nil
}

type GroupsIn struct {
	Person string   `json:"person"`
	Name   string   `json:"name"`
	Groups []string `json:"groups"`
}

func (i GroupsIn) Object() core.Object { return person(i.Person, i.Name) }

// groups sets the further groups of a Linux account. Some of them make it root,
// which only administrators may be.
func (m *Module) groups(c *core.Ctx, in GroupsIn) (out prmapi.Groups, err error) {
	p, err := m.other(c, in.Person, in.Name)
	if err != nil {
		return out, err
	}
	if p.Account == "" || p.State != "active" {
		return out, fault.New(409, "PRM-NO-ACCOUNT", "This person has no Linux account that can be changed.", "Link one first.")
	}
	c.Note("account", p.Account)
	strong := slices.Contains(p.Roles, "Owner") || slices.Contains(p.Roles, "Administrator")
	out, err = core.Call[prmapi.Groups](c, c.Helper(), prmapi.OpGroups, prmapi.GroupsIn{Account: p.Account, Groups: append([]string{}, in.Groups...), Strong: strong})
	if err != nil {
		if f := fault.From(err); f.Code == "PRM-GROUP-STRONG" {
			return out, fault.Spec("PRM-02-E1").WithStatus(409).With("field", "groups")
		}
		return out, err
	}
	c.Note("groups", out.Groups)
	c.Note("fullControl", out.FullControl)
	if err := m.iam.SetFullControl(c, p.ID, p.Account, out.FullControl); err != nil {
		return out, err
	}
	c.Emit("person.account-linked", core.Data{"person": p.ID, "account": p.Account, "previous": p.Account, "fullControl": len(out.FullControl) > 0})
	m.k.Recheck(c, p.ID)
	return out, nil
}
