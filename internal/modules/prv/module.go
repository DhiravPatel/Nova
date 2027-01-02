// Package prv is the PRV module of Core: what listens, who may see it in the
// browser, and help when two programs want the same port.
//
// Previews are foreign code. Core decides about every one of them; the gate
// (internal/preview) only carries out. Private previews are not stored: after a
// restart of Core all of them are closed. Shared ones stay until their end.
package prv

import (
	"context"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/diag"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
	"github.com/nova-desktop/nova/internal/modules/sec"
)

// Projects may be provided by PRJ as "prj.ports". Only plain types are used,
// so that no module has to import another.
type Projects interface {
	// PortOf names the project that uses or has reserved a port.
	PortOf(port int) (project, name string, ok bool)
	// MaySee tells whether a person has access to a project.
	MaySee(person *core.Person, project string) bool
}

// PortSetter may be implemented by the same value: it remembers another port
// for a project (PRV-06).
type PortSetter interface {
	SetPort(c *core.Ctx, project string, from, to int) error
}

type Module struct {
	k     *core.Kernel
	now   func() time.Time
	table func() ([]ports.Listener, error) // replaced in tests
	gate  int                              // port of the Preview Gate

	mu      sync.Mutex
	grants  map[string]*grant   // by digest
	passes  map[string]*pass    // by ID
	tokens  map[string]*pass    // by digest
	proven  map[string]*borderT // by session: the border was tested in this browser
	tests   map[string]*borderT // by ID, while a test runs
	off     *offState           // previews are switched off
	seen    map[string]time.Time
	settled bool     // the first list was seen, so later ports are new
	world   exposure // ports that the internet reaches
	shares  sharing
}

// GatePort is where the Preview Gate listens.
func GatePort() int { return diag.PreviewPort() }

// Register adds the module to Core.
func Register(k *core.Kernel) error {
	_, err := register(k)
	return err
}

func register(k *core.Kernel) (*Module, error) {
	m := &Module{k: k, now: time.Now, table: ports.Table, gate: GatePort(),
		grants: map[string]*grant{}, passes: map[string]*pass{}, tokens: map[string]*pass{},
		proven: map[string]*borderT{}, tests: map[string]*borderT{}, seen: map[string]time.Time{}}
	if err := k.Migrate("PRV", steps); err != nil {
		return nil, err
	}
	k.EventsNeed("PRV", "ports.read")
	m.registerList()
	m.registerOpen()
	m.registerBorder()
	m.registerConflict()
	if err := m.registerExposed(); err != nil {
		return nil, err
	}
	if err := m.registerShares(); err != nil {
		return nil, err
	}
	k.OnSessionEnd(m.sessionEnded)
	k.OnStart(m.loadOff)
	k.Every(time.Minute, func(context.Context) { m.sweep() })
	k.Provide("prv", m)
	k.Provide("prv.shared", func() []sec.Shared {
		out := []sec.Shared{}
		for _, s := range m.Shared() {
			out = append(out, sec.Shared{Port: s.Port, Kind: s.Kind, Audience: s.Audience, May: s.May, Password: s.Password, By: s.By, Until: s.Until})
		}
		return out
	})
	return m, nil
}

// reserved tells whether a port belongs to NOVA itself or to the control of a
// container engine. These are never shown (PRV-R3).
func (m *Module) reserved(port int) string {
	switch port {
	case diag.Port(), m.gate:
		return "nova"
	case 2375, 2376, 2377, 4243:
		return "engine"
	}
	return ""
}
