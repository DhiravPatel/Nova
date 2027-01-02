package broker

import (
	"encoding/json"
	"slices"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/looker"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/net/chain"
	"github.com/nova-desktop/nova/internal/ops"
)

// networkWay tests a connection from beside a container, which sees another
// world than the server: other name servers and other ways (NET-02-T03). Like
// networkTest it installs nothing. Which targets are permitted is decided by the
// package chain, once the name was resolved there.
func (b *broker) networkWay(c *ops.Call, in api.NetWayIn) (out api.NetWayOut, err error) {
	out.Networks, out.Names = []string{}, []string{}
	out.Result = chain.Out{Host: in.Test.Host, Port: in.Test.Port, Links: []chain.Link{}, Servers: []chain.Said{}, Addresses: []chain.Tried{}}
	if err := in.Test.Check(); err != nil {
		return out, err
	}
	e, err := b.writable(c, in.From.Engine)
	if err != nil {
		return out, err
	}
	x, raw, err := e.same(c, in.From)
	if err != nil {
		return out, err
	}
	if x.State.Status != "running" {
		return out, fault.New(409, "CTR-NOT-RUNNING", "“"+x.Name+"” is not running, so nothing can be tried from there.", "Start it first.").With("container", x.Name)
	}
	if raw2mode(raw) == "host" {
		out.Shared = true
		return out, nil
	}
	var h struct{ HostConfig struct{ DNS []string } }
	_ = json.Unmarshal(raw, &h)
	out.Names = append(out.Names, h.HostConfig.DNS...)
	inner := 0
	rows, _ := e.networkRows(c)
	for n := range x.NetworkSettings.Networks {
		out.Networks = append(out.Networks, n)
		if slices.ContainsFunc(rows, func(r networkRow) bool { return r.Name == n && r.Internal }) {
			inner++
		}
	}
	slices.Sort(out.Networks)
	out.Inner = inner > 0 && inner == len(out.Networks)
	id, err := e.tool(c, "", "container:"+x.ID, nil)
	if err != nil {
		return out, e.plainly(err)
	}
	defer func() { _ = e.endTool(c, id) }()
	o, err := e.work(c, id, "way", looker.In{Test: &in.Test}, nil, nil)
	if err != nil {
		return out, e.plainly(err)
	}
	if o.Error == "denied" {
		return out, fault.New(422, "NET-TARGET", "This target may not be tested.", "Choose another target.")
	}
	if err := fileFault(o); err != nil {
		return out, err
	}
	if o.Way != nil {
		out.Result = *o.Way
	}
	return out, nil
}
