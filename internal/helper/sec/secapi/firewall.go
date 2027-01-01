// Package secapi holds the forms in which Core asks the Privileged Helper
// about the firewall, the SSH server, its keys and blocked addresses.
package secapi

import (
	"net/netip"
	"time"

	"github.com/nova-desktop/nova/internal/helper/sec/fw"
)

const (
	OpFirewall     = "sec.firewall.read"
	OpFirewallPlan = "sec.firewall.plan"
	OpFirewallSet  = "sec.firewall.set"
	OpFirewallTidy = "sec.firewall.tidy"

	// WhatFirewall and WhatSSH name the changes of this module at the safety
	// timer.
	WhatFirewall = "security.firewall"
	WhatSSH      = "security.ssh"
)

// Managers of a firewall.
const (
	ByNobody    = "none"      // no rule closes anything
	ByNova      = "nova"      // only NOVA's own table closes
	ByUfw       = "ufw"       // the usual tool of Ubuntu and Debian
	ByFirewalld = "firewalld" // the usual tool of Fedora and Red Hat
	ByRules     = "rules"     // rules of another tool, which NOVA does not change
)

// Door is one door as the whole server has it.
type Door struct {
	Proto     string       `json:"proto"`
	Port      int          `json:"port"`
	Program   string       `json:"program"`
	Unit      string       `json:"unit"`
	Account   string       `json:"account"`
	Addresses []netip.Addr `json:"addresses"`
	// Listens is false for a door that only a rule names.
	Listens bool `json:"listens"`
	// Container: the engine leads this door into a container, past the input
	// rules of ufw and others.
	Container bool `json:"container"`
	// Inside: it answers only to the server itself.
	Inside bool     `json:"inside"`
	Reach  fw.Reach `json:"reach"`
	// Wish is what NOVA's table says, if it names this door.
	Wish *fw.Door `json:"wish,omitempty"`
	// Before is the effect of all other rules without NOVA's table.
	Before fw.Reach `json:"before"`
}

// Firewall is the present state.
type Firewall struct {
	Manager string `json:"manager"`
	// Name is what people call a foreign tool, if it is known.
	Name string `json:"name"`
	// Usable is false if the program nft is missing, which writes NOVA's table.
	Usable bool   `json:"usable"`
	Own    fw.Own `json:"own"`
	// Loaded: NOVA's table is in the kernel as it should be.
	Loaded bool   `json:"loaded"`
	Doors  []Door `json:"doors"`
	// Rest is what happens to a door that nobody has named.
	Rest fw.Reach `json:"rest"`
	// Unread rules contain a part that NOVA does not understand.
	Unread int   `json:"unread"`
	Cut    bool  `json:"cut"`
	SSH    []int `json:"ssh"` // the ports of the SSH server
	// Peers are the addresses of the SSH connections that are open now.
	Peers []netip.Addr `json:"peers"`
	Cards []fw.Link    `json:"cards"`
}

// DoorKey names a door.
type DoorKey struct {
	Proto string `json:"proto"`
	Port  int    `json:"port"`
}

// Change is a wish for the firewall. Fields that are left out stay as they are.
type Change struct {
	Basis *bool     `json:"basis,omitempty"`
	Set   []fw.Door `json:"set,omitempty"`
	// Forget removes what NOVA says about a door.
	Forget []DoorKey `json:"forget,omitempty"`
	// Whole replaces everything of NOVA, to go back to an earlier state.
	Whole *fw.Own `json:"whole,omitempty"`
	// Mine are addresses from which the person uses NOVA through Web.
	Mine []netip.Addr `json:"mine,omitempty"`
	Web  []int        `json:"web,omitempty"`
	// Minutes until the old state returns.
	Minutes int `json:"minutes,omitempty"`
}

// Lost is an address that would not get in any more.
type Lost struct {
	Address netip.Addr `json:"address"`
	Port    int        `json:"port"`
}

// Plan says beforehand what a change does.
type Plan struct {
	// Lost are own addresses that would be shut out. While there are any, the
	// change is refused.
	Lost []Lost `json:"lost"`
	// Blocked: another tool closes this door and NOVA may not change it.
	Blocked []DoorKey `json:"blocked"`
	// Closes are doors that the internet reaches now and not afterwards.
	Closes []DoorKey `json:"closes"`
	// Opens are doors that the internet reaches only afterwards.
	Opens []DoorKey `json:"opens"`
	// Tool says in which tool rules are added besides; empty if in none.
	Tool   string `json:"tool"`
	Before fw.Own `json:"before"`
	After  fw.Own `json:"after"`
}

// Waiting is a change that the safety timer takes back.
type Waiting struct {
	ID    string    `json:"id"`
	Until time.Time `json:"until"`
	Plan  Plan      `json:"plan"`
}

// Tidied is what the regular look after the table has done.
type Tidied struct {
	Ended  []DoorKey `json:"ended"`  // their time was over
	Loaded bool      `json:"loaded"` // the table was missing and was loaded again
}
