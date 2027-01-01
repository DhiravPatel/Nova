package sec

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/safety"
	"github.com/nova-desktop/nova/internal/helper/sec/fw"
	"github.com/nova-desktop/nova/internal/helper/sec/secapi"
)

// Waiting is a change that takes itself back unless somebody confirms it from
// a new connection (SEC-R1).
type Waiting struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"` // firewall or ssh
	Began string `json:"began"`
	Until string `json:"until"`
	// Left are seconds by the server's clock.
	Left    int      `json:"left"`
	State   string   `json:"state"`
	Reason  string   `json:"reason,omitempty"` // timer, start, person, failed
	Proof   string   `json:"proof,omitempty"`
	Settled string   `json:"settled,omitempty"`
	Trouble []string `json:"trouble"`

	until time.Time
}

const (
	kindFirewall = "firewall"
	kindSSH      = "ssh"
)

var (
	wallObject = core.Object{Kind: "firewall", ID: "firewall", Name: "firewall"}
	sshObject  = core.Object{Kind: "ssh", ID: "ssh", Name: "SSH"}
)

func kindOf(what string) string {
	switch what {
	case secapi.WhatFirewall:
		return kindFirewall
	case secapi.WhatSSH:
		return kindSSH
	}
	return ""
}

func objectOf(kind string) core.Object {
	if kind == kindSSH {
		return sshObject
	}
	return wallObject
}

func (m *Module) shown(c safety.Change) Waiting {
	w := Waiting{ID: c.ID, Kind: kindOf(c.What), Began: core.FormatTime(c.Began), Until: core.FormatTime(c.Until), State: c.State, Reason: c.Reason,
		Proof: c.Proof, Trouble: append([]string{}, c.Outcome...), until: c.Until}
	if !c.Settled.IsZero() {
		w.Settled = core.FormatTime(c.Settled)
	}
	return w.at(m.now())
}

func (w Waiting) at(now time.Time) Waiting {
	if w.Left = 0; w.State == safety.Waiting {
		w.Left = max(0, int(w.until.Sub(now)/time.Second))
	}
	return w
}

func (m *Module) waiting() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.ContainsFunc(m.changes, func(w Waiting) bool { return w.State == safety.Waiting })
}

// askChanges reads what waits or is over, and announces what was taken back by
// itself, once for each.
func (m *Module) askChanges(ctx context.Context) {
	m.asking.Lock()
	defer m.asking.Unlock()
	c, cancel := m.system(ctx, "security.changes", "SEC-02")
	defer cancel()
	l, err := core.Call[[]safety.Change](c, c.Helper(), "safety.list", struct{}{})
	if err != nil {
		m.k.Log.Debug("the waiting changes are not known", "err", err)
		return
	}
	out := []Waiting{}
	for _, x := range l {
		kind := kindOf(x.What)
		if kind == "" {
			continue
		}
		if len(out) < 20 {
			out = append(out, m.shown(x))
		}
		if x.State == safety.Waiting {
			continue
		}
		res, err := m.k.Records.Exec(c, `UPDATE sec_change SET state = ? WHERE id = ? AND state = 'waiting'`, x.State, x.ID)
		if err != nil {
			m.k.Log.Error("the end of a change was not noted", "err", err)
			continue
		}
		if n, _ := res.RowsAffected(); n == 0 || x.State == safety.Confirmed {
			continue
		}
		m.forgetLook()
		m.announce(c, x.ID, kind, true)
		if x.By != "" || x.Reason == "person" {
			continue // the action of the person is in the audit log
		}
		feature := "SEC-02"
		if kind == kindSSH {
			feature = "SEC-04"
		}
		s := m.k.System(c, "security.reverted", feature)
		s.Target = objectOf(kind)
		d := core.Data{"change": x.What, "reason": x.Reason, "state": x.State, "began": core.FormatTime(x.Began)}
		if err := s.Record("done", d); err != nil {
			m.k.Log.Error("a return of the safety timer is not in the audit log", "err", err)
		}
		m.k.Emit("protection.reverted", s.Target, d)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.changes = out
}

// keep notes a change before the browser knows of it.
func (m *Module) keep(c *core.Ctx, id, kind, reason string, before, after any) error {
	a, err := json.Marshal(before)
	if err != nil {
		return err
	}
	b, err := json.Marshal(after)
	if err != nil {
		return err
	}
	person, name := personOf(c)
	_, err = m.k.Records.Exec(context.WithoutCancel(c), `INSERT INTO sec_change (id,kind,at,person,name,reason,before,after,state) VALUES (?,?,?,?,?,?,?,?,'waiting')`,
		id, kind, core.FormatTime(m.now()), person, name, reason, string(a), string(b))
	return err
}

// announce tells the other modules what has changed. back: the state from
// before counts again.
func (m *Module) announce(c *core.Ctx, id, kind string, back bool) {
	var a, b, reason string
	if m.k.DB().QueryRowContext(c, `SELECT before, after, reason FROM sec_change WHERE id = ?`, id).Scan(&a, &b, &reason) != nil {
		return
	}
	if back {
		a, b, reason = b, a, "taken back"
	}
	if kind == kindSSH {
		var x, y secapi.Choice
		if json.Unmarshal([]byte(a), &x) == nil && json.Unmarshal([]byte(b), &y) == nil {
			c.EmitFor("ssh.settings-changed", sshObject, core.Data{"changed": changedWords(x, y), "passwords": y.Passwords, "root": y.Root, "methods": y.Methods, "reason": reason})
		}
		return
	}
	var x, y fw.Own
	if json.Unmarshal([]byte(a), &x) != nil || json.Unmarshal([]byte(b), &y) != nil {
		return
	}
	for _, d := range differences(x, y) {
		d["reason"] = reason
		c.EmitFor("firewall.changed", wallObject, d)
	}
}

// differences lists the doors about which two states say something else.
func differences(x, y fw.Own) (out []core.Data) {
	find := func(o fw.Own, k secapi.DoorKey) *fw.Door {
		for _, d := range o.Doors {
			if (secapi.DoorKey{Proto: d.Proto, Port: d.Port}) == k {
				return &d
			}
		}
		return nil
	}
	if x.Basis != y.Basis {
		who := "others"
		if y.Basis {
			who = fw.Private
		}
		out = append(out, core.Data{"door": "all others", "who": who, "from": []string{}})
	}
	seen := map[secapi.DoorKey]bool{}
	for _, d := range slices.Concat(x.Doors, y.Doors) {
		k := secapi.DoorKey{Proto: d.Proto, Port: d.Port}
		if seen[k] {
			continue
		}
		seen[k] = true
		a, b := find(x, k), find(y, k)
		if a != nil && b != nil && a.Who == b.Who && slices.Equal(a.From, b.From) && (a.Until == nil) == (b.Until == nil) && (a.Until == nil || a.Until.Equal(*b.Until)) {
			continue
		}
		e := core.Data{"door": doorName(k), "port": k.Port, "proto": k.Proto, "who": "others", "from": []string{}}
		if b != nil {
			e["who"], e["from"] = b.Who, texts(b.From)
		}
		out = append(out, e)
	}
	return out
}

func texts[T interface{ String() string }](l []T) []string {
	out := make([]string, 0, len(l))
	for _, x := range l {
		out = append(out, x.String())
	}
	return out
}

type changeIn struct {
	ID string `json:"id"`
}

type Changes struct {
	Changes []Waiting `json:"changes"`
	// Minutes that a new change waits, if nothing else is chosen.
	Minutes int `json:"minutes"`
}

func (m *Module) registerChanges() {
	core.Handle(m.k, core.Action{Name: "security.changes", Feature: "SEC-02", Permission: "security.read", Risk: core.View}, func(c *core.Ctx, _ empty) (Changes, error) {
		if !m.waiting() {
			m.askChanges(c)
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		out := Changes{Changes: []Waiting{}, Minutes: m.minutes(0)}
		for _, w := range m.changes {
			out.Changes = append(out.Changes, w.at(m.now()))
		}
		return out, nil
	})
	settle := func(name, op string) {
		// Neither needs a fresh identity: one keeps what was decided with it, the
		// other gives back the state from before.
		core.Handle(m.k, core.Action{Name: name, Feature: "SEC-02", Permission: "security.read", Risk: core.Change, Fresh: core.No, Timeout: 2 * time.Minute}, func(c *core.Ctx, in changeIn) (Waiting, error) {
			kind := m.kindOfChange(c, in.ID)
			if kind == "" {
				return Waiting{}, fault.NotFound()
			}
			need := "security.firewall"
			if kind == kindSSH {
				// A key that was refused waits in the same way.
				need = "security.ssh"
				if !c.MayAll(need) && c.MayAll("security.keys") {
					need = "security.keys"
				}
			}
			if !c.MayAll(need) {
				return Waiting{}, fault.Forbidden(need)
			}
			c.Note("change", in.ID)
			c.Note("kind", kind)
			x, err := core.Call[safety.Change](c, c.Helper(), op, map[string]string{"id": in.ID})
			m.askChanges(context.WithoutCancel(c))
			if err != nil {
				return Waiting{}, err
			}
			c.Note("proof", x.Proof)
			return m.shown(x), nil
		})
	}
	settle("security.confirm", "safety.confirm")
	settle("security.take-back", "safety.return")
}

func (m *Module) kindOfChange(c *core.Ctx, id string) string {
	var kind string
	_ = m.k.DB().QueryRowContext(c, `SELECT kind FROM sec_change WHERE id = ?`, id).Scan(&kind)
	return kind
}

func changedWords(x, y secapi.Choice) []string {
	out := []string{}
	for _, p := range [][3]string{{"passwords", x.Passwords, y.Passwords}, {"root", x.Root, y.Root}, {"methods", x.Methods, y.Methods},
		{"exceptions", strings.Join(x.Except, ","), strings.Join(y.Except, ",")}, {"rootFrom", strings.Join(texts(x.RootFrom), ","), strings.Join(texts(y.RootFrom), ",")}} {
		if p[1] != p[2] {
			out = append(out, p[0])
		}
	}
	return out
}
