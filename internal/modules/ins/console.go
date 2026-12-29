package ins

import (
	"database/sql"
	"net/netip"
	"time"

	"github.com/nova-desktop/nova/internal/accounts"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/iam"
)

// CodeIn comes from `nova claim-code`.
type CodeIn struct {
	Account string `json:"account"` // who called it with sudo
	Address string `json:"address"` // of this server, as the SSH session shows it
	SSHPort int    `json:"sshPort"`
}

type CodeOut struct {
	Code      string `json:"code"`
	ExpiresAt string `json:"expiresAt"`
	Server    string `json:"server"`
	Kind      string `json:"kind"`
}

// StatusOut is for `nova status`.
type StatusOut struct {
	Server    string   `json:"server"`
	Version   string   `json:"version"`
	State     string   `json:"state"`
	CodeUntil string   `json:"codeUntil"`
	Owners    []string `json:"owners"` // user names
}

// RecoverIn comes from `nova recover`. It is the only way back that needs no
// other person, and it exists only for root on the machine itself.
type RecoverIn struct {
	CodeIn
	Server    string `json:"server"` // typed by the person
	Person    string `json:"person"`
	Ownership bool   `json:"ownership"`
	SignOut   bool   `json:"signOut"`
	Reason    string `json:"reason"`
}

func (i RecoverIn) Object() core.Object { return core.Object{Kind: "server", Name: i.Server} }

type RecoverOut struct {
	CodeOut
	Person   string   `json:"person"`
	Affected []string `json:"affected"`
}

func (m *Module) registerConsole() {
	core.Handle(m.k, core.Action{Name: "ins.claim-code", Feature: "INS-05", Permission: core.Local, Risk: core.Critical}, m.claimCode)
	core.Handle(m.k, core.Action{Name: "ins.status", Feature: "INS-12", Permission: core.Local, Risk: core.View}, func(c *core.Ctx, _ struct{}) (out StatusOut, err error) {
		cl, err := m.load(c, m.k.DB())
		if err != nil {
			return out, err
		}
		s := m.iam.Server(core.Meta{})
		out = StatusOut{Server: s.Name, Version: s.Version, State: cl.State, Owners: []string{}}
		if cl.Code != nil && !cl.late() {
			out.CodeUntil = core.FormatTime(cl.Expires)
		}
		list, err := m.iam.Owners(c)
		for _, o := range list {
			out.Owners = append(out.Owners, o.Login)
		}
		return out, err
	})
	core.Handle(m.k, core.Action{Name: "iam.recover", Feature: "IAM-10", Permission: core.Local, Timeout: time.Minute}, m.recover)
}

// tidy keeps only what looks right. These facts help the person and decide
// nothing.
func (i *CodeIn) tidy() {
	if !accounts.ValidName(i.Account) || i.Account == "root" {
		i.Account = ""
	}
	if a, err := netip.ParseAddr(i.Address); err != nil || a.IsLoopback() {
		i.Address = ""
	}
	if i.SSHPort < 1 || i.SSHPort > 65535 {
		i.SSHPort = 22
	}
}

func (m *Module) seen(tx *sql.Tx, i CodeIn) error {
	if i.Address == "" {
		return nil
	}
	_, err := tx.Exec(`INSERT INTO ins_connection VALUES (1, ?, ?) ON CONFLICT DO UPDATE SET address = excluded.address, ssh_port = excluded.ssh_port`, i.Address, i.SSHPort)
	return err
}

func (m *Module) claimCode(c *core.Ctx, in CodeIn) (out CodeOut, err error) {
	in.tidy()
	c.Note("account", in.Account)
	var until time.Time
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		cl, err := m.load(c, tx)
		if err != nil {
			return err
		}
		if err := m.seen(tx, in); err != nil {
			return err
		}
		switch cl.State {
		case "claimed":
			return errOwned
		case "reset-requested":
			out.Kind = "reset"
			out.Code, until, err = issue(tx, cl.State, cl.Account, cl.Person, cl.Ownership)
		default:
			out.Kind = "claim"
			out.Code, until, err = issue(tx, "code-issued", in.Account, "", false)
		}
		return err
	})
	out.ExpiresAt, out.Server = core.FormatTime(until), m.iam.Server(core.Meta{}).Name
	return out, err
}

func (m *Module) recover(c *core.Ctx, in RecoverIn) (out RecoverOut, err error) {
	in.tidy()
	c.Note("account", in.Account)
	name := m.iam.Server(core.Meta{}).Name
	if in.Server != name {
		return out, fault.Spec("IAM-10-E2")
	}
	who, err := m.iam.PickOwner(c, in.Person)
	if err != nil {
		return out, err
	}
	var until time.Time
	out.Affected, err = m.iam.ResetOwner(c, who, iam.Reset{Person: in.Person, Ownership: in.Ownership, SignOut: in.SignOut}, func(tx *sql.Tx) error {
		if err := m.seen(tx, in.CodeIn); err != nil {
			return err
		}
		out.Code, until, err = issue(tx, "reset-requested", in.Account, who.ID, in.Ownership)
		return err
	})
	if err != nil {
		return out, err
	}
	out.Kind, out.ExpiresAt, out.Server, out.Person = "reset", core.FormatTime(until), name, who.Login
	c.Note("affected", out.Affected)
	c.Note("ownership", in.Ownership)
	// The log of a service is the system's log.
	m.k.Log.Warn("SIGN-IN METHODS RESET ON THE CONSOLE", "account", in.Account, "affected", out.Affected, "ownership", in.Ownership)
	m.iam.Announce(out.Affected, in.Reason, in.Account)
	return out, nil
}
