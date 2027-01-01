package iam

import (
	"context"
	"net/netip"

	"github.com/nova-desktop/nova/internal/fault"
)

// For the gate in front of addresses (DOM-08), whose visitors have no session
// of NOVA in their browser at that address.

// Live tells whether a session still exists and has not passed its limits. A
// locked screen does not close the other pages of the person.
func (m *Module) Live(ctx context.Context, session string) bool {
	var r row
	var created, seen string
	var born, active int64
	err := m.k.DB().QueryRowContext(ctx, `SELECT person, mode, stay, created_at, seen_at, born, active, display FROM iam_session WHERE id = ? AND (state = 'active' OR state = 'locked' AND locked_why <> 'checks')`, session).
		Scan(&r.person, &r.mode, &r.stay, &created, &seen, &born, &active, &r.display)
	if err != nil {
		return false
	}
	r.times(born, active, created, seen)
	p, err := m.Person(ctx, r.person)
	if err != nil {
		return false
	}
	r.roles = p.Roles
	return m.over(&r, m.steady()) == ""
}

// Digest makes the slow digest of a password that other people will type.
func (m *Module) Digest(ctx context.Context, password string) (string, error) {
	return m.hash.make(ctx, password)
}

// Guess compares a password with its digest under the same pauses and blocks
// as a sign-in. what names the lock, for example "gate:" and an address, and
// must be one of few that exist. failures counts the wrong attempts in a row
// from this network.
func (m *Module) Guess(ctx context.Context, what string, ip netip.Addr, stored, password string) (ok bool, failures int, err error) {
	if !ip.IsValid() {
		return false, 0, fault.Invalid("address", "The address of the visitor is missing.")
	}
	w := who{login: what, person: what, net: network(ip), public: true}
	if left := m.blocked(ctx, w.net); left > 0 {
		return false, 0, blockedFor(left)
	}
	a, wait := m.guard.begin(w)
	if a == nil {
		return false, 0, waiting(wait)
	}
	defer a.release()
	if ok, err = m.hash.check(ctx, stored, password); err != nil {
		return false, 0, err
	}
	if ok {
		a.succeeded()
		return true, 0, nil
	}
	v := a.failed()
	if v.block {
		m.block(ctx, w.net, v.targets, v.failures)
	}
	return false, v.failures, nil
}
