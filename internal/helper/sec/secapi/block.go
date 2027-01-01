package secapi

import "net/netip"

const OpBlock = "sec.block"

// Blocked is one origin with the seconds that are left.
type Blocked struct {
	Net     netip.Prefix `json:"net"` // one address, or the /64 of the newer family
	Seconds int          `json:"seconds"`
}

// Block changes NOVA's table of blocked origins.
type Block struct {
	// Whole replaces the table with Add, for example after a start of the server.
	Whole   bool           `json:"whole,omitempty"`
	Add     []Blocked      `json:"add,omitempty"`
	Release []netip.Prefix `json:"release,omitempty"`
	// Never are networks that must not be blocked. The helper adds private
	// networks, its own addresses and open SSH connections by itself.
	Never []netip.Prefix `json:"never,omitempty"`
	// Slow limits new connections to these doors for everybody who is not
	// known, for some seconds: the answer to an attack from thousands of
	// addresses. Known are left out of the limit.
	Slow  []int          `json:"slow,omitempty"`
	For   int            `json:"for,omitempty"`
	Known []netip.Prefix `json:"known,omitempty"`
}

// Doorman is another tool that blocks attackers already.
type Doorman struct {
	Name string       `json:"name"`
	List []netip.Addr `json:"list"`
}

// Blocks is the state afterwards.
type Blocks struct {
	// Usable is false without the program nft.
	Usable bool `json:"usable"`
	// Present: the table was there before; if not, everything has to be set again.
	Present bool `json:"present"`
	Count   int  `json:"count"`
	// Left were not blocked, because they belong to protected networks.
	Left    []netip.Prefix `json:"left"`
	Doormen []Doorman      `json:"doormen"`
}
