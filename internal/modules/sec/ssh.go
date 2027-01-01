package sec

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/sec/secapi"
)

// ChoiceIn is a wish for the SSH server (SEC-04).
type ChoiceIn struct {
	Passwords string         `json:"passwords"`
	Root      string         `json:"root"`
	Methods   string         `json:"methods"`
	Except    []string       `json:"except"`
	RootFrom  []netip.Prefix `json:"rootFrom"`
	Minutes   int            `json:"minutes,omitempty"`
}

func (ChoiceIn) Object() core.Object { return sshObject }

func (in ChoiceIn) check() error {
	switch {
	case in.Passwords != "allow" && in.Passwords != "refuse":
		return fault.Invalid("passwords", "Choose to allow or to refuse passwords.")
	case !slices.Contains([]string{"refuse", "key", "allow"}, in.Root):
		return fault.Invalid("root", "Choose refuse, only with a key, or allow.")
	case in.Methods != "compatible" && in.Methods != "modern":
		return fault.Invalid("methods", "Choose compatible or modern methods.")
	case len(in.Except) > 50:
		return fault.Invalid("except", "These are too many accounts.")
	case len(in.RootFrom) > 50:
		return fault.Invalid("rootFrom", "These are too many networks.")
	case in.Minutes < 0 || in.Minutes > 10:
		return fault.Invalid("minutes", "Choose a time from 1 to 10 minutes.")
	}
	return networks("rootFrom", in.RootFrom)
}

func (m *Module) choice(in ChoiceIn) secapi.SSHSet {
	return secapi.SSHSet{Minutes: m.minutes(in.Minutes), Choice: secapi.Choice{Passwords: in.Passwords, Root: in.Root, Methods: in.Methods,
		Except: append([]string{}, in.Except...), RootFrom: append([]netip.Prefix{}, in.RootFrom...)}}
}

func (m *Module) registerSSH() {
	core.Handle(m.k, core.Action{Name: "security.ssh.get", Feature: "SEC-04", Permission: "security.read", Risk: core.View}, func(c *core.Ctx, _ empty) (secapi.SSH, error) {
		s, err := core.Call[secapi.SSH](c, c.Helper(), secapi.OpSSH, struct{}{})
		if err == nil {
			m.noteUses(c, s.Uses)
		}
		return s, err
	})
	core.Handle(m.k, core.Action{Name: "security.ssh.plan", Feature: "SEC-04", Risk: core.View}, func(c *core.Ctx, in ChoiceIn) (secapi.SSHPlan, error) {
		if err := in.check(); err != nil {
			return secapi.SSHPlan{}, err
		}
		return core.Call[secapi.SSHPlan](c, c.Helper(), secapi.OpSSHPlan, m.choice(in))
	})
	core.Handle(m.k, core.Action{Name: "security.ssh.set", Feature: "SEC-04", Timeout: 2 * time.Minute}, func(c *core.Ctx, in ChoiceIn) (Waiting, error) {
		if err := in.check(); err != nil {
			return Waiting{}, err
		}
		w := m.choice(in)
		c.Note("after", w.Choice)
		x, err := core.Call[secapi.SSHWaiting](c, c.Helper(), secapi.OpSSHSet, w)
		if err != nil {
			m.askChanges(context.WithoutCancel(c))
			return Waiting{}, err
		}
		return m.sshBegun(c, x, "")
	})
}

// sshBegun notes a change of the SSH server that waits for its confirmation.
func (m *Module) sshBegun(c *core.Ctx, x secapi.SSHWaiting, reason string) (Waiting, error) {
	c.Note("before", x.Plan.Before)
	c.Note("after", x.Plan.After)
	c.Note("change", x.ID)
	if err := m.keep(c, x.ID, kindSSH, reason, x.Plan.Before, x.Plan.After); err != nil {
		_, back := core.Call[struct{}](c, c.Helper(), "safety.return", map[string]string{"id": x.ID})
		return Waiting{}, errors.Join(err, back)
	}
	m.askChanges(context.WithoutCancel(c))
	m.announce(c, x.ID, kindSSH, false)
	return Waiting{ID: x.ID, Kind: kindSSH, Began: core.FormatTime(m.now()), Until: core.FormatTime(x.Until), State: "waiting", Trouble: []string{}, until: x.Until}.at(m.now()), nil
}

// noteUses keeps sign-ins longer than the system's own records.
func (m *Module) noteUses(ctx context.Context, l []secapi.Use) {
	for _, u := range l {
		// The same sign-ins are read more than once: count and first only grow.
		_, err := m.k.Records.Exec(ctx, `INSERT INTO sec_use VALUES (?,?,?,?,?,?,?) ON CONFLICT DO UPDATE SET
			count = max(count, excluded.count), first = min(first, excluded.first), last = max(last, excluded.last)`,
			u.Account, u.Method, u.Fingerprint, u.From.Unmap().String(), u.Count, core.FormatTime(u.First), core.FormatTime(u.Last))
		if err != nil {
			m.k.Log.Warn("sign-ins over SSH were not noted", "err", err)
			return
		}
	}
}

// uses are the sign-ins with keys since NOVA notes them.
func (m *Module) uses(ctx context.Context) ([]secapi.Use, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT account, method, fingerprint, origin, count, first, last FROM sec_use WHERE fingerprint <> '' ORDER BY last DESC LIMIT 5000`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []secapi.Use{}
	for rows.Next() {
		var u secapi.Use
		var from, first, last string
		if err := rows.Scan(&u.Account, &u.Method, &u.Fingerprint, &from, &u.Count, &first, &last); err != nil {
			return nil, err
		}
		u.From, _ = netip.ParseAddr(from)
		u.First, u.Last = core.ParseTime(first), core.ParseTime(last)
		out = append(out, u)
	}
	return out, rows.Err()
}
