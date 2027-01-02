package sec

import (
	"context"
	"encoding/json"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/sec/secapi"
	"github.com/nova-desktop/nova/internal/modules/cld/cloud"
)

// The identity of the machine at its provider (SEC-17). The helper keeps a
// small table in the kernel; Core keeps the choice and loads the table again
// after a restart of the server.

const stateIdentity = "identity"

// Who may ask the identity service.
const (
	allowNobody = "nobody"
	allowChosen = "chosen"
	allowAll    = "all" // everybody, and NOVA notes who does
)

// cloudLink is what this section needs from the link to the provider.
type cloudLink interface {
	Self() (cloud.Self, bool)
	Service() (provider string, ok bool)
	Newer(c *core.Ctx) error
}

type identityChoice struct {
	Allow      string   `json:"allow"`
	Accounts   []string `json:"accounts"`
	Containers bool     `json:"containers"`
	At         string   `json:"at"`
	By         string   `json:"by"`
}

func (x identityChoice) set() secapi.IdentitySet {
	s := secapi.IdentitySet{Mode: secapi.IdentityWatch, Accounts: []string{}}
	if x.Allow == allowNobody || x.Allow == allowChosen {
		s.Mode = secapi.IdentityGuard
	}
	if x.Allow == allowChosen {
		s.Accounts, s.Containers = append(s.Accounts, x.Accounts...), x.Containers
	}
	return s
}

// Asker has asked the identity service since NOVA watches it.
type Asker struct {
	// Account, or the inner address of a container.
	Account string `json:"account,omitempty"`
	Address string `json:"address,omitempty"`
	Since   string `json:"since"`
	// Service: it belongs to the system or NOVA and always gets through.
	Always  bool `json:"always"`
	Allowed bool `json:"allowed"`
}

type Identity struct {
	Provider string `json:"provider"`
	// State: elsewhere (no such provider), none (nothing to protect), unknown
	// (the provider has not told) or there.
	State string `json:"state"`
	Role  string `json:"role"`
	// Wide are rights that are far too large for one machine.
	Wide    []string `json:"wide"`
	Older   string   `json:"older"`
	Secrets []string `json:"secrets"` // kinds of secrets in the start-up data
	Usable  bool     `json:"usable"`
	// Active: the table is in the kernel as it was chosen.
	Active   bool            `json:"active"`
	Choice   *identityChoice `json:"choice,omitempty"`
	Askers   []Asker         `json:"askers"`
	Accounts []string        `json:"accounts"` // that could be chosen
}

type identityIn struct {
	Allow      string   `json:"allow"`
	Accounts   []string `json:"accounts"`
	Containers bool     `json:"containers"`
	// Known are askers that shall be shut out all the same.
	Known  []string `json:"known"`
	Reason string   `json:"reason"`
}

var identityObject = core.Object{Kind: "cloud-identity", ID: "identity", Name: "identity"}

func (identityIn) Object() core.Object { return identityObject }

type newerIn struct{}

func (newerIn) Object() core.Object { return identityObject }

func (m *Module) identityChoice(ctx context.Context) *identityChoice {
	s := m.state(ctx, stateIdentity)
	if s == "" {
		return nil
	}
	x := new(identityChoice)
	if json.Unmarshal([]byte(s), x) != nil {
		return nil
	}
	return x
}

// wide are the scopes of Google that stand for everything.
func wide(l []string) []string {
	out := []string{}
	for _, s := range l {
		if strings.HasSuffix(s, "/auth/cloud-platform") || strings.HasSuffix(s, "/auth/compute") {
			out = append(out, s)
		}
	}
	return out
}

func (m *Module) identitySelf() (out Identity) {
	out = Identity{State: "elsewhere", Older: "unknown", Wide: []string{}, Secrets: []string{}, Askers: []Asker{}, Accounts: []string{}}
	l, ok := core.Use[cloudLink](m.k, "cld")
	if !ok {
		return out
	}
	p, ok := l.Service()
	if !ok {
		return out
	}
	out.Provider, out.State = p, "unknown"
	s, ok := l.Self()
	if !ok {
		return out
	}
	out.Role, out.Older, out.Wide, out.Secrets = s.Role, s.Older, wide(s.Scopes), append(out.Secrets, s.Secrets...)
	switch {
	case s.Role != "" || len(s.Secrets) > 0:
		out.State = "there"
	case s.RoleKnown:
		out.State = "none"
	}
	return out
}

// noteAskers keeps who has asked, because the table forgets with the server.
func (m *Module) noteAskers(ctx context.Context, x secapi.Identity) error {
	l := slices.Clone(x.Seen)
	for _, a := range x.Inner {
		l = append(l, a.String())
	}
	for _, n := range l {
		if _, err := m.k.Records.Exec(ctx, `INSERT INTO sec_asker VALUES (?,?) ON CONFLICT DO NOTHING`, n, core.FormatTime(m.now())); err != nil {
			return err
		}
	}
	return nil
}

func (m *Module) askers(ctx context.Context, x *identityChoice) ([]Asker, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT who, since FROM sec_asker ORDER BY who LIMIT 500`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Asker{}
	for rows.Next() {
		var a Asker
		if err := rows.Scan(&a.Account, &a.Since); err != nil {
			return nil, err
		}
		open := x == nil || x.Allow == allowAll
		if _, err := netip.ParseAddr(a.Account); err == nil {
			a.Address, a.Account = a.Account, ""
			a.Allowed = open || x.Allow == allowChosen && x.Containers
		} else {
			a.Always = a.Account == "root" || a.Account == "nova-sender"
			a.Allowed = a.Always || open || x.Allow == allowChosen && slices.Contains(x.Accounts, a.Account)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (m *Module) identity(c *core.Ctx, _ empty) (out Identity, err error) {
	out = m.identitySelf()
	now, err := core.Call[secapi.Identity](c, c.Helper(), secapi.OpIdentity, struct{}{})
	if err != nil {
		return out, err
	}
	out.Usable, out.Choice = now.Usable, m.identityChoice(c)
	out.Active = out.Choice != nil && now.Present
	if err := m.noteAskers(c, now); err != nil {
		return out, err
	}
	if out.Askers, err = m.askers(c, out.Choice); err != nil {
		return out, err
	}
	l, err := m.readAccounts(c)
	if err != nil {
		return out, err
	}
	for _, a := range l.Accounts {
		if a.UID != 0 && a.Name != "nova-sender" {
			out.Accounts = append(out.Accounts, a.Name)
		}
	}
	return out, nil
}

func (m *Module) setIdentity(c *core.Ctx, in identityIn) (empty, error) {
	if !slices.Contains([]string{allowNobody, allowChosen, allowAll}, in.Allow) {
		return empty{}, fault.Invalid("allow", "Choose nobody, chosen services or all.")
	}
	if in.Allow == allowChosen && len(in.Accounts) == 0 && !in.Containers {
		return empty{}, fault.Invalid("accounts", "Choose at least one service, or nobody.")
	}
	if in.Allow != allowChosen && (len(in.Accounts) > 0 || in.Containers) {
		return empty{}, fault.Invalid("accounts", "Services can only be named with “chosen services”.")
	}
	if err := noteText("reason", in.Reason); err != nil {
		return empty{}, err
	}
	self := m.identitySelf()
	switch self.State {
	case "elsewhere":
		return empty{}, fault.New(409, "SEC-NO-IDENTITY-SERVICE", "This server does not run at a provider with an identity service that NOVA knows.", "There is nothing to protect.")
	case "none":
		return empty{}, fault.New(409, "SEC-NO-IDENTITY", "This machine has no identity at the provider.", "There is nothing to protect.")
	}
	now, err := core.Call[secapi.Identity](c, c.Helper(), secapi.OpIdentity, struct{}{})
	if err != nil {
		return empty{}, err
	}
	if err := m.noteAskers(c, now); err != nil {
		return empty{}, err
	}
	_, by := personOf(c)
	x := identityChoice{Allow: in.Allow, Accounts: append([]string{}, in.Accounts...), Containers: in.Containers, At: core.FormatTime(m.now()), By: by}
	l, err := m.askers(c, &x)
	if err != nil {
		return empty{}, err
	}
	for _, a := range l {
		if n := a.Account + a.Address; !a.Allowed && !slices.Contains(in.Known, n) {
			f := fault.Spec("SEC-17-E1").With("who", n).With("container", a.Address != "")
			f.Message = `"` + n + `" uses the cloud identity.`
			if a.Address != "" {
				f.Message = "A container with the address " + n + " uses the cloud identity."
			}
			return empty{}, f
		}
	}
	if _, err := core.Call[secapi.Identity](c, c.Helper(), secapi.OpIdentitySet, x.set()); err != nil {
		return empty{}, err
	}
	b, err := json.Marshal(x)
	if err != nil {
		return empty{}, err
	}
	c.Note("allow", in.Allow)
	c.Note("accounts", x.Accounts)
	c.Note("containers", in.Containers)
	c.Note("reason", strings.TrimSpace(in.Reason))
	return empty{}, m.setState(context.WithoutCancel(c), stateIdentity, string(b))
}

// guardIdentity loads the table again if the kernel has lost it, and notes
// who has asked.
func (m *Module) guardIdentity(ctx context.Context) {
	x := m.identityChoice(ctx)
	if x == nil {
		return
	}
	c, cancel := m.system(ctx, "security.identity.set", "SEC-17")
	defer cancel()
	now, err := core.Call[secapi.Identity](c, c.Helper(), secapi.OpIdentity, struct{}{})
	if err == nil {
		err = m.noteAskers(c, now)
	}
	if err == nil && now.Usable && !now.Present {
		in := x.set()
		if in.Mode == secapi.IdentityGuard {
			// An account that was removed since then must not keep the table away.
			var l secapi.Accounts
			if l, err = m.readAccounts(c); err == nil {
				in.Accounts = slices.DeleteFunc(in.Accounts, func(n string) bool {
					return !slices.ContainsFunc(l.Accounts, func(a secapi.Account) bool { return a.Name == n })
				})
			}
		}
		if err == nil {
			_, err = core.Call[secapi.Identity](c, c.Helper(), secapi.OpIdentitySet, in)
		}
	}
	if err != nil {
		m.k.Log.Warn("the guard of the cloud identity was not examined", "err", err)
	}
}

func (m *Module) checkIdentity(c *core.Ctx) (out []Finding, err error) {
	x := m.identitySelf()
	say := func(name, severity string, d core.Data) {
		out = append(out, Finding{Check: name, Severity: severity, Object: identityObject, Section: "identity", Data: d})
	}
	switch x.State {
	case "elsewhere", "none":
		return nil, nil
	case "unknown":
		return nil, fault.New(503, "SEC-IDENTITY-UNKNOWN", "The provider has not told whether this machine has an identity.", "Look at the page of the cloud.")
	}
	if len(x.Secrets) > 0 {
		say("startup-secrets", High, core.Data{"kinds": x.Secrets})
	}
	if x.Role == "" {
		return out, nil
	}
	if x.Older == "yes" {
		say("identity-older", High, core.Data{"role": x.Role})
	}
	if len(x.Wide) > 0 {
		say("identity-wide", Medium, core.Data{"role": x.Role, "scopes": x.Wide})
	}
	now, err := core.Call[secapi.Identity](c, c.Helper(), secapi.OpIdentity, struct{}{})
	if err != nil {
		return nil, err
	}
	if ch := m.identityChoice(c); !now.Present || ch == nil || ch.Allow == allowAll {
		say("identity-open", Medium, core.Data{"role": x.Role})
	}
	return out, nil
}

func (m *Module) registerIdentity() {
	core.Handle(m.k, core.Action{Name: "security.identity.get", Feature: "SEC-17", Permission: "security.read", Risk: core.View}, m.identity)
	core.Handle(m.k, core.Action{Name: "security.identity.set", Feature: "SEC-17", Timeout: time.Minute}, m.setIdentity)
	core.Handle(m.k, core.Action{Name: "security.identity.newer", Feature: "SEC-17", Timeout: time.Minute}, func(c *core.Ctx, _ newerIn) (empty, error) {
		l, ok := core.Use[cloudLink](m.k, "cld")
		if !ok {
			return empty{}, fault.Unavailable("The cloud link")
		}
		return empty{}, l.Newer(c)
	})
	m.AddCheck(Check{Name: "identity", Feature: "SEC-17", Run: m.checkIdentity})
}
