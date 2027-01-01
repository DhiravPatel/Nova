// Package ins knows whether the server has an owner, how it is reached and how
// a newcomer gets to a first result.
package ins

import (
	"context"
	"errors"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/iam"
	"github.com/nova-desktop/nova/internal/modules/prm"
)

type Module struct {
	k     *core.Kernel
	iam   *iam.Module
	apps  pendingApps
	find  *finder
	roads *roads
}

// prm registers later than this module, so it is looked up when it is needed.
func (m *Module) prm() (*prm.Module, error) {
	p, ok := core.Use[*prm.Module](m.k, "prm")
	if !ok {
		return nil, errors.New("the PRM module is missing")
	}
	return p, nil
}

// Register adds the module to Core.
func Register(k *core.Kernel) error {
	i, ok := core.Use[*iam.Module](k, "iam")
	if !ok {
		return errors.New("the IAM module comes first")
	}
	if err := k.Migrate("INS", steps); err != nil {
		return err
	}
	m := &Module{k: k, iam: i}
	k.Provide("ins", m)
	k.EventsNeed("INS", "server.settings")
	m.registerHello()
	m.registerClaim()
	m.registerConsole()
	m.registerConnection()
	// Where people reach this server by SSH, as far as it is known.
	k.Provide("ins.address", m.address)
	m.registerWelcome()
	if err := m.registerFound(); err != nil {
		return err
	}
	if err := m.registerProfile(); err != nil {
		return err
	}
	registerDev(m)
	k.OnStart(func(ctx context.Context) error {
		m.expire(ctx)
		k.Every(sweepEvery, m.expire)
		return nil
	})
	return nil
}
