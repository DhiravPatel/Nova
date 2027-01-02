package cld

import (
	"context"
	"os"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/cld/cloud"
	"github.com/nova-desktop/nova/internal/modules/dsk"
)

// tryEvery is how often somebody should try the way in.
const tryEvery = 182 * 24 * time.Hour

// Needs of a way.
const (
	needPassword = "password" // an account with full control and a password
	needAgent    = "agent"    // the provider's program for sessions on this server
	needIdentity = "identity" // the machine's own identity at the provider
	needSwitch   = "switch"   // a setting of the account at the provider
)

// Way is one way to the machine when its network is gone. The interface has
// the steps under its id.
type Way struct {
	ID string `json:"id"`
	// Network: it still needs the network of the server itself.
	Network bool   `json:"network"`
	Needs   []Need `json:"needs"`
	// Ready: yes, no, or unknown if something cannot be seen from here.
	Ready string `json:"ready"`
}

type Need struct {
	ID string `json:"id"`
	// Met: yes, no or unknown.
	Met string `json:"met"`
}

var ways = map[string][]Way{
	cloud.AWS:     {{ID: "aws-serial", Needs: []Need{{ID: needPassword}, {ID: needSwitch}}}, {ID: "aws-session", Network: true, Needs: []Need{{ID: needAgent}, {ID: needIdentity}}}, {ID: "aws-disk"}},
	cloud.Google:  {{ID: "google-serial", Needs: []Need{{ID: needPassword}, {ID: needSwitch}}}, {ID: "google-disk"}},
	cloud.Azure:   {{ID: "azure-serial", Needs: []Need{{ID: needPassword}, {ID: needSwitch}}}, {ID: "azure-disk"}},
	cloud.Hetzner: {{ID: "hetzner-console", Needs: []Need{{ID: needPassword}}}, {ID: "hetzner-rescue"}},
	cloud.Ocean:   {{ID: "ocean-console", Needs: []Need{{ID: needPassword}}}, {ID: "ocean-rescue"}},
	"":            {{ID: "other-console", Needs: []Need{{ID: needPassword}}}, {ID: "other-disk"}},
}

// Rescue is the page and the sheet for printing (CLD-10). It holds no secret.
type Rescue struct {
	Provider string   `json:"provider"`
	Name     string   `json:"name"`
	Server   string   `json:"server"` // as the people of this server call it
	ID       string   `json:"id"`
	Region   string   `json:"region"`
	Place    string   `json:"place"`
	Public   []string `json:"public"`
	Ways     []Way    `json:"ways"`
	// Problem is CLD-10-E1: the console would ask for a password.
	Problem *fault.Fault `json:"problem,omitempty"`
	// Accounts that could sign in at the console. Only for people who may see
	// the accounts of the server.
	Accounts []string `json:"accounts"`
	// Unread: why it is not known whether an account has a password.
	Unread *fault.Fault `json:"unread,omitempty"`
	Tried  *Tried       `json:"tried,omitempty"`
	Due    bool         `json:"due"` // half a year without a try
}

type Tried struct {
	At     string `json:"at"`
	Name   string `json:"name"`
	Worked bool   `json:"worked"`
}

type rescueIn struct {
	// Way is the provider; empty for the one that was detected.
	Way string `json:"way,omitempty"`
}

type triedIn struct {
	Worked bool `json:"worked"`
}

// console is asked who could sign in at a console with a password.
type console interface {
	ConsoleAccounts(c *core.Ctx) ([]string, error)
}

func yes(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// agents are the places of Amazon's program for sessions.
var agents = []string{"/usr/bin/amazon-ssm-agent", "/snap/amazon-ssm-agent/current/amazon-ssm-agent"}

func (m *Module) rescue() {
	core.Handle(m.k, core.Action{Name: "cloud.rescue.get", Feature: "CLD-10"}, m.wayIn)
	core.Handle(m.k, core.Action{Name: "cloud.rescue.tried", Feature: "CLD-10", Permission: "server.settings", Risk: core.Change}, func(c *core.Ctx, in triedIn) (empty, error) {
		f, _ := m.Facts()
		c.Note("worked", in.Worked)
		_, err := m.k.Records.Exec(c, `INSERT INTO cld_tried VALUES (?,?,?,?) ON CONFLICT DO NOTHING`, core.FormatTime(m.now()), f.Provider, c.Person.Name, in.Worked)
		return empty{}, err
	})
}

func (m *Module) wayIn(c *core.Ctx, in rescueIn) (Rescue, error) {
	f, _ := m.Facts()
	p := f.Provider
	if in.Way != "" {
		if in.Way != "other" && ways[in.Way] == nil {
			return Rescue{}, fault.Invalid("way", "Choose a provider of the list.")
		}
		if p = in.Way; p == "other" {
			p = ""
		}
	}
	out := Rescue{Provider: p, Name: names[p], Ways: []Way{}, Public: []string{}, Accounts: []string{}}
	out.Server, _ = os.Hostname()
	if p == f.Provider {
		out.ID, out.Region, out.Place = f.ID, f.Region, placeOf(p, f.Region)
		for _, a := range f.Self.Public {
			out.Public = append(out.Public, a.String())
		}
	}
	word := "unknown"
	if s, ok := core.Use[console](m.k, "sec"); ok {
		l, err := s.ConsoleAccounts(c)
		if err != nil {
			out.Unread = fault.From(err)
		} else {
			word = yes(len(l) > 0)
			if c.MayAll("security.read") {
				out.Accounts = append(out.Accounts, l...)
			}
		}
	}
	here := p == f.Provider
	for _, w := range ways[p] {
		w.Needs, w.Ready = append([]Need{}, w.Needs...), "yes"
		for i := range w.Needs {
			n := &w.Needs[i]
			n.Met = "unknown"
			switch n.ID {
			case needPassword:
				n.Met = word
			case needAgent:
				if here {
					n.Met = yes(slices.ContainsFunc(agents, func(a string) bool { _, err := os.Stat(a); return err == nil }))
				}
			case needIdentity:
				if here && f.Self.RoleKnown {
					n.Met = yes(f.Self.Role != "")
				}
			}
			if n.Met == "no" {
				w.Ready = "no"
			} else if n.Met == "unknown" && w.Ready == "yes" {
				w.Ready = "unknown"
			}
		}
		out.Ways = append(out.Ways, w)
	}
	if word == "no" {
		out.Problem = fault.Spec("CLD-10-E1").WithStatus(200)
	}
	var t Tried
	if m.k.DB().QueryRowContext(c, `SELECT at, name, worked FROM cld_tried ORDER BY at DESC LIMIT 1`).Scan(&t.At, &t.Name, &t.Worked) == nil {
		out.Tried = &t
	}
	out.Due = out.Tried == nil || m.old(t.At)
	return out, nil
}

func (m *Module) old(at string) bool {
	t, err := time.Parse(time.RFC3339Nano, at)
	return err != nil || m.now().Sub(t) > tryEvery
}

// remind asks every half year whether the way in was tried.
func (m *Module) remind(ctx context.Context) {
	if _, ok := m.Service(); !ok {
		return
	}
	var at string
	_ = m.k.DB().QueryRowContext(ctx, `SELECT at FROM cld_tried ORDER BY at DESC LIMIT 1`).Scan(&at)
	asked := m.state(ctx, "asked")
	if asked == "" && at == "" {
		// The first question comes after half a year, not on the first day.
		_ = m.setState(ctx, "asked", core.FormatTime(m.now()))
		return
	}
	if max(at, asked) != "" && !m.old(max(at, asked)) {
		return
	}
	d, ok := core.Use[*dsk.Desk](m.k, "desk")
	if !ok {
		return
	}
	err := d.TellAll(ctx, dsk.Note{Cause: "cld.rescue", Need: "server.settings", Severity: "notice", Kind: dsk.KindNews, Module: "CLD", Title: "Try the way in for emergencies",
		Body: "Nobody has tried for half a year whether this server can be reached without its network. It takes five minutes.", Object: server})
	if err != nil {
		m.k.Log.Warn("the reminder about the way in was not told", "err", err)
		return
	}
	_ = m.setState(ctx, "asked", core.FormatTime(m.now()))
}
