// Package cloud speaks with the two places outside of the server that the
// cloud link needs (CLD): the description service of the machine, and the
// interface of a provider for its firewall. It runs in the sender, because
// Core has no contact with the network.
//
// The description service also hands out keys for the cloud account. This
// package asks it for a closed list of paths, none of which holds a key, and
// Core cannot name another one. Access data come with one question, stay in
// memory for it and are part of no answer, error or record. What a provider
// answers is foreign text: it is limited, checked and never repeated in full.
package cloud

import "net/netip"

// Operations of the sender.
const (
	OpSelf   = "cloud.self"
	OpWall   = "cloud.wall"
	OpChange = "cloud.wall.change"
	OpOwn    = "cloud.wall.own"
	OpNewer  = "cloud.identity.newer"
)

// Providers.
const (
	AWS     = "aws"
	Google  = "google"
	Azure   = "azure"
	Hetzner = "hetzner"
	Ocean   = "digitalocean"
)

// SelfIn names the provider as the hardware calls it. Nothing else can be
// asked for.
type SelfIn struct {
	Provider string `json:"provider"`
}

// Self is what the machine learns about itself.
type Self struct {
	Provider string `json:"provider"`
	ID       string `json:"id"`
	Kind     string `json:"kind"` // empty if the provider does not tell
	Region   string `json:"region"`
	Zone     string `json:"zone"`
	// Public addresses as the provider sees them; the cards may not know them.
	Public  []netip.Addr `json:"public"`
	Private []netip.Addr `json:"private"`
	// Groups are names of rule groups of the provider, where it tells them.
	Groups []string `json:"groups"`
	// Disks that the description names: how the provider calls them.
	Disks int `json:"disks"`
	// Role is the name of the identity of the machine, never a key of it.
	// RoleKnown is false if the provider did not tell.
	Role      string   `json:"role"`
	RoleKnown bool     `json:"roleKnown"`
	Scopes    []string `json:"scopes"` // what this identity may do, where it is told
	// Older: the form of the question without a preceding step still works.
	// yes, no, or unknown for providers without such a step.
	Older string `json:"older"`
	// Startup: the machine has start-up data, and Secrets are the kinds of
	// secrets in them. The data themselves never leave this process.
	// StartupKnown is false if they could not be read.
	Startup      bool     `json:"startup"`
	StartupKnown bool     `json:"startupKnown"`
	Secrets      []string `json:"secrets"`
}

// Access opens one provider for one question. It is never logged.
type Access struct {
	Provider string `json:"provider"`
	Token    string `json:"token,omitempty"`  // Hetzner, DigitalOcean
	Key      string `json:"key,omitempty"`    // Amazon: the public half
	Secret   string `json:"secret,omitempty"` // Amazon
	Region   string `json:"region,omitempty"`
	Server   string `json:"server"` // the number of this machine
}

// Rule lets something in. Providers of this list only know rules that open.
type Rule struct {
	Proto string `json:"proto"` // tcp, udp, icmp, other, all
	From  int    `json:"from"`  // first and last port; 0 and 0 for protocols without
	To    int    `json:"to"`
	// Sources are networks; Others are sources that are no network, such as
	// another group or a label.
	Sources []netip.Prefix `json:"sources"`
	Others  []string       `json:"others"`
	Note    string         `json:"note"`
}

// Group is one firewall or group of rules at the provider.
type Group struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Machines are the other machines that use it; -1 if not known.
	Machines int    `json:"machines"`
	Rules    []Rule `json:"rules"`
}

// Wall is the outer firewall of this machine.
type Wall struct {
	Groups []Group `json:"groups"`
	// None: no group belongs to the machine. Open says what that means.
	Open bool `json:"open"`
	// Layers are further guards on the way that NOVA does not change.
	Layers []string `json:"layers"`
	// Unseen are layers that could not be read with these rights.
	Unseen []string `json:"unseen"`
	// Mark changes with every rule, so that nobody overwrites what another
	// person did at the provider meanwhile.
	Mark string `json:"mark"`
}

// ChangeIn adds and removes sources of one door in one group.
type ChangeIn struct {
	Access Access `json:"access"`
	Group  string `json:"group"`
	Mark   string `json:"mark"`
	// Rules is the whole new list of the group.
	Rules []Rule `json:"rules"`
}

// OwnIn gives this machine a group of its own with the rules of Group.
type OwnIn struct {
	Access Access `json:"access"`
	Group  string `json:"group"`
	Mark   string `json:"mark"`
	Name   string `json:"name"`
}

type None struct{}
