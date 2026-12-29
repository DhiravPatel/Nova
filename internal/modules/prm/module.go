// Package prm links people to Linux accounts and says which accounts have
// full control of the server.
package prm

import (
	"context"
	"errors"
	"os/user"
	"slices"
	"strconv"
	"time"

	"github.com/nova-desktop/nova/internal/accounts"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/iam"
)

// Module is what other modules of Core may use: core.Use[*prm.Module](k, "prm").
type Module struct {
	k   *core.Kernel
	iam *iam.Module
	sys accounts.Reader
}

type Account struct {
	Name        string   `json:"name"`
	FullName    string   `json:"fullName"`
	Home        string   `json:"home"`
	Shell       string   `json:"shell"`
	FullControl []string `json:"fullControl"`
	UsedBy      string   `json:"usedBy"`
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
	m := &Module{k: k, iam: i, sys: sys}
	k.Provide("prm", m)
	k.EventsNeed("PRM", "people.manage")
	list := core.Action{Feature: "PRM-02", Risk: core.View}
	list.Name = "prm.people.list"
	core.Handle(k, list, func(c *core.Ctx, _ struct{}) ([]iam.PersonInfo, error) { return m.iam.People(c) })
	list.Name = "prm.accounts.list"
	core.Handle(k, list, func(c *core.Ctx, _ struct{}) ([]Account, error) { return m.List(c) })
	core.Handle(k, core.Action{Name: "prm.account.link", Feature: "PRM-02"}, m.link)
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
		out = append(out, a)
	} else {
		all, err := m.sys.People()
		if err != nil {
			return nil, err
		}
		for _, a := range all {
			out = append(out, Account{Name: a.Name, FullName: a.Full, Home: a.Home, Shell: a.Shell, FullControl: append([]string{}, m.sys.FullControl(a)...)})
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
	c.Note("previous", old)
	c.Emit("person.account-linked", core.Data{"person": p.ID, "account": a.Name, "previous": old, "fullControl": len(a.FullControl) > 0})
	m.k.Recheck(c, p.ID)
	return LinkOut{Account: a.Name, Previous: old, FullControl: a.FullControl}, nil
}
