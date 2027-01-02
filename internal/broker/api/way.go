package api

import "github.com/nova-desktop/nova/internal/modules/net/chain"

// OpNetworkWay tests a connection as a container sees it (NET-02).
const OpNetworkWay = "networks.way"

type NetWayIn struct {
	From Ref      `json:"from"`
	Test chain.In `json:"test"`
}

type NetWayOut struct {
	// Shared: the container uses the network of the server, so there is nothing
	// to compare and nothing was tried.
	Shared bool `json:"shared"`
	// Networks are those of the container. Without one it reaches nobody.
	Networks []string  `json:"networks"`
	Inner    bool      `json:"inner"` // all of them are closed to the outside
	Names    []string  `json:"names"` // name servers that were chosen for it
	Result   chain.Out `json:"result"`
}

// Place is a container from which a connection can be tested. Containers offers
// them to the network module.
type Place struct {
	Ref
	Project string `json:"project,omitempty"`
}
