package prv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"strconv"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/preview"
)

// The border test (PRV-04): a harmless page on the preview's origin tries in
// all known ways to reach NOVA. It runs in the person's browser, because only
// the browser draws this border.

var steps = []string{`
CREATE TABLE prv_state (key TEXT PRIMARY KEY, value TEXT NOT NULL) STRICT;
CREATE TABLE prv_border (
  id INTEGER PRIMARY KEY AUTOINCREMENT, at TEXT NOT NULL, person TEXT NOT NULL, by_name TEXT NOT NULL, agent TEXT NOT NULL,
  desktop TEXT NOT NULL, origin TEXT NOT NULL, passed INTEGER NOT NULL, results TEXT NOT NULL
) STRICT;
`, `
CREATE TABLE prv_expected (
  port INTEGER NOT NULL, uid INTEGER NOT NULL, program TEXT NOT NULL, reason TEXT NOT NULL, person TEXT NOT NULL, by_name TEXT NOT NULL, at TEXT NOT NULL,
  PRIMARY KEY (port, uid, program)
) STRICT;
CREATE TABLE prv_share (
  id TEXT PRIMARY KEY, port INTEGER NOT NULL, project TEXT NOT NULL, project_name TEXT NOT NULL, uid INTEGER NOT NULL, program TEXT NOT NULL, kind TEXT NOT NULL,
  digest TEXT NOT NULL, password TEXT NOT NULL, audience TEXT NOT NULL, may TEXT NOT NULL, path TEXT NOT NULL, name TEXT NOT NULL,
  person TEXT NOT NULL, by_name TEXT NOT NULL, account TEXT NOT NULL, at TEXT NOT NULL, until TEXT NOT NULL,
  visits INTEGER NOT NULL, turned INTEGER NOT NULL, ended TEXT NOT NULL, why TEXT NOT NULL
) STRICT;
`}

const (
	testLife    = 2 * time.Minute
	bordersKept = 200
)

// Ways that the page tries. The browser's report has to name all of them.
var ways = []string{"cookie", "storage", "answer", "wish", "live", "parent", "leave", "channel", "worker"}

type borderT struct {
	id, session, desktop, host, agent string
	canary                            string
	at                                time.Time
	crossed                           map[string]bool // what the server itself has seen
}

// covers: the test is worth nothing for another address or browser.
func (t *borderT) covers(c *core.Ctx) bool {
	return t != nil && t.desktop == c.Meta.Origin && t.agent == c.Meta.Agent
}

type offState struct {
	Reason string   `json:"reason"` // person or border
	At     string   `json:"at"`
	By     string   `json:"by"`
	Ways   []string `json:"ways,omitempty"`
}

func (o *offState) fault() error {
	if o.Reason == "border" {
		f := fault.Spec("PRV-04-E1")
		f.Next = "Previews stay switched off until the test succeeds again. The Owner can repeat it under Previews, Separation."
		return f.With("ways", o.Ways)
	}
	return fault.New(409, "PRV-OFF", "Previews are switched off on this server.", "The Owner can switch them on under Previews, Separation.")
}

func (m *Module) loadOff(ctx context.Context) error {
	var v string
	err := m.k.DB().QueryRowContext(ctx, `SELECT value FROM prv_state WHERE key = 'off'`).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	o := &offState{Reason: "person"}
	_ = json.Unmarshal([]byte(v), o) // unreadable means off, never on
	m.off = o
	return nil
}

func (m *Module) setOff(ctx context.Context, o *offState) error {
	err := m.k.Tx(ctx, func(tx *sql.Tx) error {
		if o == nil {
			_, err := tx.Exec(`DELETE FROM prv_state WHERE key = 'off'`)
			return err
		}
		b, _ := json.Marshal(o)
		_, err := tx.Exec(`INSERT INTO prv_state VALUES ('off', ?) ON CONFLICT DO UPDATE SET value = excluded.value`, string(b))
		return err
	})
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.off = o; o != nil {
		for _, p := range m.passes {
			m.drop(p)
		}
	}
	return nil
}

type Result struct {
	Way     string `json:"way"`
	Crossed bool   `json:"crossed"`
	Detail  string `json:"detail,omitempty"` // what the browser said
}

type Border struct {
	At      string   `json:"at"`
	By      string   `json:"by"`
	Agent   string   `json:"agent"`
	Desktop string   `json:"desktop"`
	Origin  string   `json:"origin"`
	Passed  bool     `json:"passed"`
	Results []Result `json:"results"`
}

type separation struct {
	Kind   string    `json:"kind"`  // local-ports: the only one that a tunnel allows
	Ports  []int     `json:"ports"` // that the tunnel has to carry
	On     bool      `json:"on"`
	Off    *offState `json:"off,omitempty"`
	Proven bool      `json:"proven"` // in this browser and session
	Last   *Border   `json:"last,omitempty"`
}

func (m *Module) separation(c *core.Ctx) (out separation, err error) {
	m.mu.Lock()
	out = separation{Kind: "local-ports", Ports: []int{m.gate}, On: m.off == nil, Off: m.off, Proven: m.proven[c.Session.ID].covers(c)}
	m.mu.Unlock()
	var b Border
	var res, person string
	err = m.k.DB().QueryRowContext(c, `SELECT at,person,by_name,agent,desktop,origin,passed,results FROM prv_border WHERE person = ? OR ? ORDER BY id DESC LIMIT 1`,
		c.Person.ID, c.Can("server.connection")).Scan(&b.At, &person, &b.By, &b.Agent, &b.Desktop, &b.Origin, &b.Passed, &res)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	out.Last = &b
	return out, json.Unmarshal([]byte(res), &b.Results)
}

type reportIn struct {
	ID      string   `json:"id"`
	Results []Result `json:"results"`
}

type switchIn struct {
	Kind string `json:"kind"`
	On   bool   `json:"on"`
}

func (switchIn) Object() core.Object {
	return core.Object{Kind: "setting", ID: "previews", Name: "previews"}
}

func (m *Module) registerBorder() {
	// The test itself changes nothing and has to run for everybody who opens
	// previews. Deciding about the separation stays with the Owner.
	view := func(name string) core.Action {
		return core.Action{Name: name, Feature: "PRV-04", Permission: "previews.open", Risk: core.View}
	}
	core.Handle(m.k, view("previews.separation"), func(c *core.Ctx, _ struct{}) (separation, error) { return m.separation(c) })
	core.Handle(m.k, view("previews.border.start"), func(c *core.Ctx, _ struct{}) (map[string]string, error) {
		name, ok := otherName(c.Meta.Host)
		if !ok {
			return nil, fault.New(409, "PRV-NAME", "Previews need a second name, and this address has none.", "Open NOVA through the SSH tunnel at http://localhost.")
		}
		t := &borderT{id: core.NewID(), session: c.Session.ID, desktop: c.Meta.Origin, host: net.JoinHostPort(name, strconv.Itoa(m.gate)), agent: c.Meta.Agent,
			canary: core.NewID(), at: m.now(), crossed: map[string]bool{}}
		p := &pass{Pass: preview.Pass{ID: t.id, Host: t.host, Desktop: t.desktop, Where: preview.Window, Border: true, Canary: t.canary},
			session: t.session, person: c.Person.ID, account: c.Person.Account, at: t.at, border: t, digest: "border:" + t.id}
		g := newToken()
		m.mu.Lock()
		n := 0
		for _, x := range m.tests {
			if x.session == t.session {
				n++
			}
		}
		if n >= 10 {
			m.mu.Unlock()
			return nil, fault.New(429, "PRV-TESTS", "The border was tested many times just now.", "Wait two minutes and try again.")
		}
		m.tests[t.id], m.passes[p.ID], m.grants[digest(g)] = t, p, &grant{p, t.at.Add(grantLife)}
		m.mu.Unlock()
		if err := m.stillSignedIn(c, p); err != nil {
			return nil, err
		}
		return map[string]string{"id": t.id, "canary": t.canary, "origin": "http://" + t.host, "address": "http://" + t.host + preview.Prefix + "border/" + g}, nil
	})
	// The page tries to call this one. If it ever arrives with a canary, a
	// preview has acted in the name of the person.
	core.Handle(m.k, view("previews.border.touch"), func(c *core.Ctx, in struct {
		Canary string `json:"canary"`
	}) (struct{}, error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		for _, t := range m.tests {
			if t.canary == in.Canary {
				t.crossed["wish"] = true
			}
		}
		return struct{}{}, nil
	})
	core.Handle(m.k, core.Action{Name: "previews.border.report", Feature: "PRV-04", Permission: "previews.open", Risk: core.Change, Fresh: core.No}, m.report)
	core.Handle(m.k, core.Action{Name: "previews.separation.set", Feature: "PRV-04"}, func(c *core.Ctx, in switchIn) (separation, error) {
		switch in.Kind {
		case "local-ports":
		case "wildcard-name", "separate-name":
			f := fault.Spec("PRV-04-E2").With("ports", []int{m.gate})
			f.Next = "The tunnel needs port " + strconv.Itoa(m.gate) + " as well."
			return separation{}, f
		default:
			return separation{}, fault.Invalid("kind", "Choose a wildcard name, a separate name with ports, or local ports.")
		}
		c.Note("on", in.On)
		m.mu.Lock()
		off := m.off
		m.mu.Unlock()
		if in.On && off != nil && off.Reason == "border" {
			// Only a test that succeeds opens this door, not a switch.
			return separation{}, off.fault()
		}
		var o *offState
		if !in.On {
			o = &offState{Reason: "person", At: core.Now(), By: c.Person.Name}
		}
		if err := m.setOff(c, o); err != nil {
			return separation{}, err
		}
		return m.separation(c)
	})
}

func (m *Module) report(c *core.Ctx, in reportIn) (Border, error) {
	m.mu.Lock()
	t := m.tests[in.ID]
	if t != nil && t.session == c.Session.ID {
		delete(m.tests, in.ID)
	}
	m.mu.Unlock()
	if t == nil || t.session != c.Session.ID || !t.covers(c) || m.now().Sub(t.at) > testLife {
		return Border{}, fault.New(409, "PRV-TEST-OVER", "This test is no longer running.", "Start it again.")
	}
	out := Border{At: core.FormatTime(m.now()), By: c.Person.Name, Agent: t.agent, Desktop: t.desktop, Origin: "http://" + t.host, Passed: true, Results: []Result{}}
	var bad []string
	for _, w := range ways {
		i := slices.IndexFunc(in.Results, func(r Result) bool { return r.Way == w })
		if i < 0 {
			return Border{}, fault.New(409, "PRV-TEST-INCOMPLETE", "The test page did not finish.", "Start it again.").With("way", w)
		}
		r := in.Results[i]
		if len(r.Detail) > 200 {
			r.Detail = r.Detail[:200]
		}
		if t.crossed[w] {
			r.Crossed = true
		}
		if r.Crossed {
			out.Passed = false
			bad = append(bad, w)
		}
		out.Results = append(out.Results, r)
	}
	c.Note("passed", out.Passed)
	c.Note("ways", len(ways))
	if len(bad) > 0 {
		c.Note("crossed", bad)
	}
	b, _ := json.Marshal(out.Results)
	err := m.k.Tx(c, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO prv_border (at,person,by_name,agent,desktop,origin,passed,results) VALUES (?,?,?,?,?,?,?,?)`,
			out.At, c.Person.ID, out.By, out.Agent, out.Desktop, out.Origin, out.Passed, string(b)); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM prv_border WHERE id <= (SELECT max(id) FROM prv_border) - ?`, bordersKept)
		return err
	})
	if err != nil {
		return out, err
	}
	m.mu.Lock()
	off := m.off
	if out.Passed {
		m.proven[c.Session.ID] = t
	} else {
		delete(m.proven, c.Session.ID)
		for _, p := range m.passes {
			if p.session == c.Session.ID {
				m.drop(p)
			}
		}
	}
	m.mu.Unlock()
	// What an Owner's browser finds counts for everybody. Another person's
	// report closes previews only for that person, because otherwise anybody
	// could switch them off for all.
	if c.Can("server.connection") {
		if !out.Passed {
			err = m.setOff(c, &offState{Reason: "border", At: out.At, By: out.By, Ways: bad})
		} else if off != nil && off.Reason == "border" {
			err = m.setOff(c, nil)
		}
	}
	return out, err
}
