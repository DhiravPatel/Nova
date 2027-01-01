package svc

import (
	"context"
	"testing"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/helper/safety"
	"github.com/nova-desktop/nova/internal/ops"
)

// Changes of the firewall and of SSH wait at the same timer. The Security
// Center shows and announces them, so this module must not do it as well.
func TestForeignChangesAreLeftAlone(t *testing.T) {
	var m *Module
	k := coretest.New(t, func(k *core.Kernel) (err error) { m, err = register(k); return err })
	ops.Handle(k.Helper, "safety.list", func(*ops.Call, struct{}) ([]safety.Change, error) {
		return []safety.Change{{ID: "a", What: "security.firewall", State: safety.Returned, Reason: "timer"}, {ID: "b", What: "service.restart", Object: "ssh.service", State: safety.Returned, Reason: "timer"}}, nil
	})
	m.askChanges(context.Background())
	if len(m.changes) != 1 || m.changes[0].ID != "b" {
		t.Errorf("%+v", m.changes)
	}
	var n int
	if err := k.DB().QueryRow(`SELECT count(*) FROM svc_told`).Scan(&n); err != nil || n != 1 {
		t.Error(n, err)
	}
}
