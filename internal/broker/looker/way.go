package looker

import (
	"context"
	"errors"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/net/chain"
)

// way tests a connection with the network and the name servers of a container
// (NET-02). The rules for targets are those of the package chain.
func way(ctx context.Context, in *chain.In) Out {
	if in == nil {
		return Out{Error: "path"}
	}
	t := chain.Tester{Servers: chain.NameServers, Bare: true}
	o, err := t.Test(ctx, *in)
	var f *fault.Fault
	if errors.As(err, &f) {
		return Out{Error: "denied"}
	}
	return Out{Way: &o}
}
