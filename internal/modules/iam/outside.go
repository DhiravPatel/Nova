package iam

import (
	"context"
	"net/netip"
	"time"

	"github.com/nova-desktop/nova/internal/core"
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

// SessionBegan is when a session was opened. Who changes a door of the server
// proves with a session that began afterwards that the way still exists
// (CLD-03).
func (m *Module) SessionBegan(ctx context.Context, id string) (time.Time, error) {
	var at string
	if err := m.k.DB().QueryRowContext(ctx, `SELECT created_at FROM iam_session WHERE id = ?`, id).Scan(&at); err != nil {
		return time.Time{}, err
	}
	return core.ParseTime(at), nil
}

// SignIn is a session of NOVA as the page about all sign-ins shows it
// (SEC-07). It has nothing that could open the session.
type SignIn struct {
	Ref    string `json:"-"` // the number of the session, which opens nothing
	Person string `json:"person"`
	Name   string `json:"name"`
	Method string `json:"method"`
	Device string `json:"device"`
	From   string `json:"from"`
	Tunnel bool   `json:"tunnel"`
	At     string `json:"at"`
	Ended  string `json:"ended,omitempty"`
}

// SignIns lists the sessions that began after a time, newest first.
func (m *Module) SignIns(ctx context.Context, since time.Time, limit int) ([]SignIn, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT s.id, s.person, coalesce(i.name, ''), s.method, s.device, s.ip, s.mode = 'tunnel', s.created_at, s.ended_at
		FROM iam_session s LEFT JOIN iam_identity i ON i.id = s.person WHERE s.created_at >= ? ORDER BY s.created_at DESC LIMIT ?`, core.FormatTime(since), limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []SignIn{}
	for rows.Next() {
		var s SignIn
		if err := rows.Scan(&s.Ref, &s.Person, &s.Name, &s.Method, &s.Device, &s.From, &s.Tunnel, &s.At, &s.Ended); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
