// Package sec holds actions of the closed list of the Privileged Helper
// (chapter 3.5 of the specification) for the Security Center:
//
//   - Read the firewall's rules; apply a set of firewall rules, checked and
//     with the safety timer.
//   - Block or release an address; never the person's own or private ones.
//   - Apply a group of protective settings, from a fixed list with a way back:
//     the settings of the SSH server.
//   - Write the allowed SSH keys of an account: NOVA's own marked section only.
//   - Read the system's sign-in records; read the accounts and the rules for
//     raising rights.
//
// Two people have to examine every change. Nothing that Core says is believed:
// every value is checked again against what exists on the server.
package sec

import (
	"path/filepath"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/safety"
	"github.com/nova-desktop/nova/internal/helper/sec/secapi"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/paths"
)

type helper struct {
	*system
	keep *safety.Keeper
	dir  string // NOVA's own folder for the rules

	// settle is how long the SSH server is looked at after a change.
	settle time.Duration

	mu sync.Mutex // one change at a time
}

// Register adds the operations.
func Register(r *ops.Registry) {
	(&helper{system: here(), keep: safety.Here(), dir: filepath.Join(paths.FromEnv().State, "helper", "firewall"), settle: 700 * time.Millisecond}).register(r)
}

// handle adds one operation, which refuses where there is no Linux.
func handle[In, Out any](h *helper, r *ops.Registry, name string, fn func(*ops.Call, In) (Out, error)) {
	ops.Handle(r, name, func(c *ops.Call, in In) (out Out, err error) {
		if h.system == nil {
			return out, fault.Unsupported("Protecting the server")
		}
		return fn(c, in)
	})
}

func (h *helper) register(r *ops.Registry) {
	handle(h, r, secapi.OpFirewall, h.firewall)
	handle(h, r, secapi.OpFirewallPlan, h.firewallPlan)
	handle(h, r, secapi.OpFirewallSet, h.firewallSet)
	handle(h, r, secapi.OpFirewallTidy, h.firewallTidy)
	handle(h, r, secapi.OpBlock, h.block)
	handle(h, r, secapi.OpSSH, h.ssh)
	handle(h, r, secapi.OpSSHPlan, h.sshPlan)
	handle(h, r, secapi.OpSSHSet, h.sshSet)
	handle(h, r, secapi.OpKeys, h.keys)
	handle(h, r, secapi.OpKeyAdd, h.keyAdd)
	handle(h, r, secapi.OpKeyDrop, h.keyDrop)
	handle(h, r, secapi.OpRefuse, h.refuse)
	handle(h, r, secapi.OpAttempts, h.attempts)
	handle(h, r, secapi.OpAccounts, h.accounts)
	handle(h, r, secapi.OpSignins, h.signins)
	handle(h, r, secapi.OpGaps, h.gaps)
	handle(h, r, secapi.OpIdentity, h.identity)
	handle(h, r, secapi.OpIdentitySet, h.identitySet)
}
