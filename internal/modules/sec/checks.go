package sec

import (
	"context"
	"strconv"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/sec/fw"
	"github.com/nova-desktop/nova/internal/helper/sec/secapi"
	"github.com/nova-desktop/nova/internal/modules/alr"
)

// Severities of a finding.
const (
	Critical = "critical"
	High     = "high"
	Medium   = "medium"
	Low      = "low"
)

// Finding is one open point (SEC-R2: with a severity, and with an explanation
// and a next step, which the interface has under the name of the check).
type Finding struct {
	Check    string      `json:"check"`
	Severity string      `json:"severity"`
	Object   core.Object `json:"object"`
	// Data fills the sentence, for example the port and the program.
	Data core.Data `json:"data"`
	// Section of the app in which it is solved: firewall, outside, ssh, keys,
	// blocks or one of a later feature.
	Section string `json:"section"`
}

// Check looks at one thing. An error means “not known”, which the score must
// show as such and never as good.
type Check struct {
	Name    string // for example door-open
	Feature string // for example SEC-02
	Run     func(c *core.Ctx) ([]Finding, error)
}

// Checked is the answer of one check.
type Checked struct {
	Name     string    `json:"name"`
	Feature  string    `json:"feature"`
	Known    bool      `json:"known"`
	Why      string    `json:"why,omitempty"` // why it is not known
	Findings []Finding `json:"findings"`
}

// AddCheck registers a check. Call it during the registration of the module.
func (m *Module) AddCheck(x Check) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.checks = append(m.checks, x)
}

// Checks runs all checks one after the other. The security score (SEC-01)
// collects them.
func (m *Module) Checks(ctx context.Context) []Checked {
	m.mu.Lock()
	l := append([]Check{}, m.checks...)
	m.mu.Unlock()
	out := []Checked{}
	for _, x := range l {
		c, cancel := m.system(ctx, "security.checks", x.Feature)
		f, err := x.Run(c)
		cancel()
		r := Checked{Name: x.Name, Feature: x.Feature, Known: err == nil, Findings: f}
		if err != nil {
			r.Why = fault.From(err).Message
		}
		if r.Findings == nil || err != nil {
			r.Findings = []Finding{}
		}
		out = append(out, r)
	}
	return out
}

func itoa(n int) string { return strconv.Itoa(n) }

func (m *Module) ownChecks() {
	wall := func(name string, fn func(f secapi.Firewall) []Finding) {
		m.AddCheck(Check{Name: name, Feature: "SEC-02", Run: func(c *core.Ctx) ([]Finding, error) {
			f, err := m.recent(c, time.Minute)
			if err != nil {
				return nil, err
			}
			return fn(f), nil
		}})
	}
	wall("door-open", func(f secapi.Firewall) (out []Finding) {
		for _, d := range m.exposed(f) {
			out = append(out, Finding{Check: "door-open", Severity: Critical, Object: doorObject(d.Proto, d.Port), Section: "firewall",
				Data: core.Data{"port": d.Port, "program": d.Program, "kind": d.Kind.ID, "container": d.Container}})
		}
		return out
	})
	wall("firewall-basis", func(f secapi.Firewall) []Finding {
		if f.Rest.Who != fw.Everyone {
			return nil
		}
		return []Finding{{Check: "firewall-basis", Severity: Medium, Object: wallObject, Section: "firewall", Data: core.Data{"manager": f.Manager, "usable": f.Usable}}}
	})
	wall("firewall-unread", func(f secapi.Firewall) []Finding {
		if f.Unread == 0 {
			return nil
		}
		return []Finding{{Check: "firewall-unread", Severity: Low, Object: wallObject, Section: "firewall", Data: core.Data{"rules": f.Unread}}}
	})
	m.AddCheck(Check{Name: "outside", Feature: "SEC-03", Run: func(c *core.Ctx) (out []Finding, err error) {
		t := m.lastTrial(c)
		if t == nil || t.Result == nil {
			return nil, fault.New(409, "SEC-NOT-LOOKED", "Nobody has looked at this server from outside yet.", "Do it in the section “From outside”.")
		}
		for _, d := range t.Result.Doors {
			if d.Verdict == unexpected {
				out = append(out, Finding{Check: "outside", Severity: High, Object: doorObject("tcp", d.Port), Section: "outside", Data: core.Data{"port": d.Port, "address": d.Address, "program": d.Program, "at": t.Result.At}})
			}
		}
		return out, nil
	}})
	m.AddCheck(Check{Name: "ssh", Feature: "SEC-04", Run: func(c *core.Ctx) ([]Finding, error) {
		s, err := core.Call[secapi.SSH](c, c.Helper(), secapi.OpSSH, struct{}{})
		if err != nil || !s.Present {
			return nil, err
		}
		var out []Finding
		say := func(name, severity string, d core.Data) {
			out = append(out, Finding{Check: name, Severity: severity, Object: sshObject, Section: "ssh", Data: d})
		}
		if s.Passwords == "allow" {
			say("ssh-passwords", High, core.Data{})
		}
		if s.Root == "allow" {
			say("ssh-root", High, core.Data{})
		} else if s.Root == "key" {
			say("ssh-root-key", Low, core.Data{})
		}
		if s.Methods != "modern" {
			say("ssh-methods", Low, core.Data{})
		}
		return out, nil
	}})
	m.AddCheck(Check{Name: "keys", Feature: "SEC-05", Run: func(c *core.Ctx) ([]Finding, error) {
		l, err := core.Call[secapi.Keys](c, c.Helper(), secapi.OpKeys, struct{}{})
		if err != nil {
			return nil, err
		}
		var out []Finding
		for _, k := range l.Keys {
			if k.Refused {
				continue
			}
			say := func(name, severity string) {
				accounts := []string{}
				for _, p := range k.Places {
					accounts = append(accounts, p.Account)
				}
				out = append(out, Finding{Check: name, Severity: severity, Object: core.Object{Kind: "ssh-key", ID: k.Fingerprint, Name: k.Fingerprint}, Section: "keys",
					Data: core.Data{"accounts": accounts, "kind": k.Kind, "bits": k.Bits}})
			}
			var owner string
			var gone bool
			_ = m.k.DB().QueryRowContext(c, `SELECT owner, gone FROM sec_key WHERE fingerprint = ?`, k.Fingerprint).Scan(&owner, &gone)
			switch {
			case gone:
				say("key-of-removed-person", High)
			case owner == "":
				say("key-without-owner", Medium)
			}
			if k.Weak {
				say("key-weak", Medium)
			}
		}
		return out, nil
	}})
	m.AddCheck(Check{Name: "blocks", Feature: "SEC-06", Run: func(*core.Ctx) ([]Finding, error) {
		g := &m.guard
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.watching.SSH || len(g.doormen) > 0 {
			return nil, nil
		}
		return []Finding{{Check: "blocks-off", Severity: Low, Object: core.Object{Kind: "sign-in", ID: "sign-in"}, Section: "blocks", Data: core.Data{}}}, nil
	}})
}

// exposed are databases and tools for management that the internet reaches.
func (m *Module) exposed(f secapi.Firewall) (out []Door) {
	for _, d := range m.view(f, nil).Doors {
		if d.Danger {
			out = append(out, d)
		}
	}
	return out
}

// openDoors answers the alerts from the last look. A door that somebody has
// opened for everyone in NOVA on purpose, or has marked as meant to be open, is
// in the list of open points, but it wakes nobody.
func (m *Module) openDoors(context.Context) ([]alr.Condition, error) {
	m.mu.Lock()
	f, at := m.wall, m.wallAt
	m.mu.Unlock()
	if f == nil || m.now().Sub(at) > 15*time.Minute {
		return nil, fault.New(503, "SEC-NOT-LOOKED", "The doors are not known at the moment.", "Look at the firewall in the Security Center.")
	}
	out := []alr.Condition{}
	for _, d := range m.exposed(*f) {
		if d.Meant || d.Wish != nil && d.Wish.Now(m.now()).Who == fw.Everyone {
			continue
		}
		name := d.Program
		if name == "" {
			name = "A program"
		}
		o := doorObject(d.Proto, d.Port)
		out = append(out, alr.Condition{Rule: ruleDoor, Object: o, Value: float64(d.Port), Since: at, Detail: name + " answers on port " + itoa(d.Port) + " and can be reached by everyone."})
	}
	return out, nil
}
