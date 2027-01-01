package iam

import (
	"context"
	"database/sql"
	"errors"
	"net/netip"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

// limits of a session by the way it reaches the server.
func (m *Module) limits(mode string, stay bool) (idle, absolute time.Duration) {
	i, a := "iam.idle-limit-in-a-tunnel", "iam.absolute-limit-in-a-tunnel"
	if mode == "public" {
		i, a = "iam.idle-limit-on-a-public-address", "iam.absolute-limit-on-a-public-address"
	}
	idle = time.Duration(m.k.Settings.Int(i)) * time.Minute
	absolute = time.Duration(m.k.Settings.Int(a)) * time.Hour
	if stay || idle > absolute {
		idle = absolute
	}
	return idle, absolute
}

type row struct {
	id, state, mode, must             string
	stay                              bool
	created, seen                     time.Time
	confirmedAt, confirmedUntil       time.Time
	confirmedFor, confirmedBy, confIP string
	once                              bool
}

func (m *Module) over(r *row, now time.Time) (reason string) {
	idle, absolute := m.limits(r.mode, r.stay)
	switch {
	case now.Sub(r.created) >= absolute:
		return "limit"
	case now.Sub(r.seen) >= idle:
		return "idle"
	}
	return ""
}

// weak marks a check with the password alone, for people without anything
// stronger. It only opens the way to a stronger method.
const weak = "password"

// covers binds a check to the class of the action it was made for: a critical
// action needs a check that named exactly this action.
func (r *row) covers(a core.Action) bool {
	if r.confirmedBy == weak && a.Risk > core.Change {
		return false
	}
	return a.Risk < core.Critical || r.confirmedFor == a.Name
}

// Authenticate implements core.Identities. It reads one row and writes at most
// once a minute.
func (m *Module) Authenticate(ctx context.Context, token string, meta core.Meta) (*core.Session, *core.Person, error) {
	if token == "" || len(token) > 100 {
		return nil, nil, fault.SignedOut()
	}
	var r row
	var created, seen, cAt, cUntil string
	h := digest(token)
	p, err := scanPersonIn(m.k.DB().QueryRowContext(ctx, `SELECT `+personColumns+`,
	    s.id, s.state, s.mode, s.must, s.stay, s.created_at, s.seen_at, s.confirmed_at, s.confirmed_until, s.confirmed_for, s.confirmed_by, s.confirmed_ip, s.confirmed_once
	  FROM iam_session s JOIN iam_identity i ON i.id = s.person WHERE s.token = ?`, h),
		&r.id, &r.id, &r.state, &r.mode, &r.must, &r.stay, &created, &seen, &cAt, &cUntil, &r.confirmedFor, &r.confirmedBy, &r.confIP, &r.once)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, fault.SignedOut()
	}
	if err != nil {
		return nil, nil, err
	}
	r.created, r.seen, r.confirmedAt, r.confirmedUntil = core.ParseTime(created), core.ParseTime(seen), core.ParseTime(cAt), core.ParseTime(cUntil)
	now := m.now()
	if r.state != "active" || p.State != "active" || m.over(&r, now) != "" {
		return nil, nil, fault.SignedOut() // sweep closes it
	}
	if r.mode == "tunnel" && Public(meta) {
		// A reference from the tunnel has nothing to do on an open address.
		return nil, nil, fault.SignedOut()
	}
	if now.Sub(r.seen) >= time.Minute {
		if _, err := m.k.Records.Exec(ctx, `UPDATE iam_session SET seen_at = ? WHERE id = ? AND state = 'active'`, core.FormatTime(now), r.id); err != nil {
			m.k.Log.Warn("last activity could not be stored", "err", err)
		}
	}
	s := &core.Session{ID: r.id, PersonID: p.ID, ConfirmedUntil: r.confirmedUntil, Once: r.once, Confirms: r.covers}
	// A check from the future means that the clock was set back; one from
	// another network means that the reference has travelled.
	if now.Before(r.confirmedAt.Add(-time.Second)) || r.confIP != network(meta.IP).String() || !now.Before(r.confirmedUntil) {
		s.ConfirmedUntil = time.Time{}
	}
	if r.must != "" {
		// Nothing is permitted until the person has done it.
		q := p.Person
		q.Roles, q.Grants = nil, []core.Grant{}
		return s, &q, nil
	}
	return s, &p.Person, nil
}

// UseConfirmation implements core.Identities.
func (m *Module) UseConfirmation(ctx context.Context, session string) error {
	_, err := m.k.Records.Exec(ctx, `UPDATE iam_session SET confirmed_until = '', confirmed_for = '', confirmed_once = 0 WHERE id = ?`, session)
	return err
}

type opening struct {
	method string // passkey, password, app, recovery, claim, console, development
	stay   bool
	must   string
}

// open creates a session with a fresh reference. Nothing from before the
// sign-in is used again, and an older session of the same browser ends.
func (m *Module) open(c *core.Ctx, p *core.Person, o opening) error {
	token, id := newToken(), core.NewID()
	now := m.now()
	md, device := mode(c.Meta), deviceName(c.Meta.Agent)
	old := ""
	err := m.k.Tx(c, func(tx *sql.Tx) error {
		if t := c.Token(); t != "" {
			err := tx.QueryRow(`SELECT id FROM iam_session WHERE token = ? AND state <> 'ended'`, digest(t)).Scan(&old)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if old != "" {
				if err := endRow(tx, old, "replaced", "", now); err != nil {
					return err
				}
			}
		}
		_, err := tx.Exec(`INSERT INTO iam_session (id,token,person,state,method,device,ip,mode,stay,must,created_at,seen_at) VALUES (?,?,?,'active',?,?,?,?,?,?,?,?)`,
			id, digest(token), p.ID, o.method, device, ipText(c.Meta.IP), md, o.stay, o.must, core.FormatTime(now), core.FormatTime(now))
		return err
	})
	if err != nil {
		return err
	}
	if old != "" {
		m.k.EndSession(old)
	}
	var age time.Duration // empty: until the browser is closed
	if o.stay {
		_, age = m.limits(md, true)
	}
	c.SetSession(token, age)
	m.remember(c, p, device)
	c.Person = p
	m.tell(p, "session.started", core.Object{Kind: "session", ID: id, Name: device}, core.Data{"person": p.ID, "name": p.Name, "method": o.method, "device": device, "mode": md, "ip": ipText(c.Meta.IP)})
	return nil
}

func ipText(ip netip.Addr) string {
	if !ip.IsValid() {
		return ""
	}
	return ip.Unmap().String()
}

func endRow(tx *sql.Tx, id, reason, by string, now time.Time) error {
	_, err := tx.Exec(`UPDATE iam_session SET state = 'ended', token = NULL, confirmed_until = '', ended_at = ?, reason = ?, ended_by = ? WHERE id = ? AND state <> 'ended'`,
		core.FormatTime(now), reason, by, id)
	return err
}

type ending struct {
	person, except, only string // one of them narrows the choice
	reason, by, byName   string
}

// end closes sessions in the records first and then their channels. It returns
// how many it ended.
func (m *Module) end(ctx context.Context, e ending) (int, error) {
	type gone struct{ id, device, person string }
	var list []gone
	err := m.k.Tx(ctx, func(tx *sql.Tx) error {
		list = nil
		rows, err := tx.Query(`SELECT id, device, person FROM iam_session WHERE state <> 'ended' AND (? = '' OR person = ?) AND id <> ? AND (? = '' OR id = ?)`,
			e.person, e.person, e.except, e.only, e.only)
		if err != nil {
			return err
		}
		for rows.Next() {
			var g gone
			if err := rows.Scan(&g.id, &g.device, &g.person); err != nil {
				rows.Close()
				return err
			}
			list = append(list, g)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for _, g := range list {
			if err := endRow(tx, g.id, e.reason, e.by, m.now()); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	for _, g := range list {
		m.ended(ctx, g.id, g.device, g.person, e.reason, e.byName)
	}
	return len(list), nil
}

func (m *Module) ended(ctx context.Context, id, device, person, reason, by string) {
	m.k.EndSession(id)
	p, _ := m.Person(ctx, person)
	m.tell(p, "session.ended", core.Object{Kind: "session", ID: id, Name: device}, core.Data{"person": person, "reason": reason, "by": by})
}

// EndAll ends every session of a person, for other modules.
func (m *Module) EndAll(ctx context.Context, person, reason, by string) (int, error) {
	if person == "" {
		return 0, errors.New("iam: no person named")
	}
	return m.end(ctx, ending{person: person, reason: reason, byName: by})
}

// sweep ends sessions whose limits have passed, so that their channels close
// although nobody asks, and removes what is no longer needed.
func (m *Module) sweep(ctx context.Context) {
	now := m.now()
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id, mode, stay, created_at, seen_at FROM iam_session WHERE state <> 'ended'`)
	if err != nil {
		m.k.Log.Warn("sessions could not be checked", "err", err)
		return
	}
	over := map[string]string{}
	for rows.Next() {
		var r row
		var created, seen string
		if err := rows.Scan(&r.id, &r.mode, &r.stay, &created, &seen); err != nil {
			break
		}
		r.created, r.seen = core.ParseTime(created), core.ParseTime(seen)
		if why := m.over(&r, now); why != "" {
			over[r.id] = why
		}
	}
	rows.Close()
	for id, why := range over {
		if _, err := m.end(ctx, ending{only: id, reason: why}); err != nil {
			m.k.Log.Warn("a session could not be ended", "err", err)
		}
	}
	for _, x := range []struct {
		q   string
		age time.Duration
	}{
		{`DELETE FROM iam_session WHERE state = 'ended' AND ended_at < ?`, 30 * 24 * time.Hour},
		{`DELETE FROM iam_totp WHERE active = 0 AND created_at < ?`, 10 * time.Minute},
		{`DELETE FROM iam_block WHERE until < ?`, 0},
		{`DELETE FROM iam_device WHERE used_at < ?`, 400 * 24 * time.Hour},
	} {
		limit := core.FormatTime(now.Add(-x.age))
		// Looking first keeps the disk quiet: this runs all day.
		var n int
		if m.k.DB().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1`+x.q[len("DELETE"):]+`)`, limit).Scan(&n) != nil || n == 0 {
			continue
		}
		if _, err := m.k.Records.Exec(ctx, x.q, limit); err != nil {
			m.k.Log.Warn("old sign-in records could not be removed", "err", err)
		}
	}
}

const devicesKept = 20

// remember marks this browser as known for the person.
func (m *Module) remember(c *core.Ctx, p *core.Person, name string) {
	now := core.FormatTime(m.now())
	if t := c.Meta.Device; t != "" {
		r, err := m.k.Records.Exec(c, `UPDATE iam_device SET used_at = ?, name = ? WHERE token = ? AND person = ?`, now, name, digest(t), p.ID)
		if err == nil {
			if n, _ := r.RowsAffected(); n == 1 {
				return
			}
		}
	}
	token := newToken()
	err := m.k.Tx(c, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO iam_device (token,id,person,name,used_at) VALUES (?,?,?,?,?)`, digest(token), core.NewID(), p.ID, name, now); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM iam_device WHERE person = ? AND token NOT IN (SELECT token FROM iam_device WHERE person = ? ORDER BY used_at DESC, rowid DESC LIMIT ?)`, p.ID, p.ID, devicesKept)
		return err
	})
	if err != nil {
		m.k.Log.Warn("the browser could not be remembered", "err", err)
		return
	}
	c.SetDevice(token)
}

// deviceOf returns the identity of the browser's mark if it belongs to the
// person.
func (m *Module) deviceOf(ctx context.Context, token, person string) string {
	var id string
	_ = m.k.DB().QueryRowContext(ctx, `SELECT id FROM iam_device WHERE token = ? AND person = ?`, digest(token), person).Scan(&id)
	return id
}
