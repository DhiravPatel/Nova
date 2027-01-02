package secapi

import "net/netip"

const (
	// OpIdentity reads, and OpIdentitySet writes, the small table that guards
	// the identity service of the provider (SEC-17).
	OpIdentity    = "sec.identity.read"
	OpIdentitySet = "sec.identity.set"

	IdentityTable = "nova_cloud"
)

// Modes of the guard.
const (
	IdentityOff   = "off"   // no table
	IdentityWatch = "watch" // everybody gets through, and it is noted who asks
	IdentityGuard = "guard" // only the chosen accounts get through
)

type IdentitySet struct {
	Mode string `json:"mode"`
	// Accounts may ask. root and NOVA's own sender always may.
	Accounts   []string `json:"accounts"`
	Containers bool     `json:"containers"`
}

type Identity struct {
	Usable  bool `json:"usable"`  // the program nft is there
	Present bool `json:"present"` // the table is in the kernel
	// Seen are the accounts and the inner addresses of containers that have
	// asked since the table exists.
	Seen  []string     `json:"seen"`
	Inner []netip.Addr `json:"inner"`
}
