package dep

import (
	"context"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/worker/dep/host"
)

func (m *Module) registerHost(r *ops.Registry) {
	ops.Handle(r, release.OpHost, func(c *ops.Call, in release.HostIn) (release.HostOut, error) { return m.CodeHost(c, in) })
}

// CodeHost speaks with the host of the repository in the folder and with no
// other. Who may write the settings of the repository decides which one that
// is, so Core has to remember for which host the access data were entered.
func (m *Module) CodeHost(ctx context.Context, in release.HostIn) (release.HostOut, error) {
	r, err := m.open(ctx, in.Dir)
	if err != nil {
		return release.HostOut{}, err
	}
	_, at := m.Git.Host(ctx, r)
	if at == nil {
		return release.HostOut{}, fault.New(409, "DEP-NO-HOST", "This repository is not connected to a code host.", "Connect it in the application Source Control.")
	}
	if err := access(&in.Access).Bound(*at); err != nil {
		return release.HostOut{}, err
	}
	return host.Do(ctx, at.URL, in)
}
