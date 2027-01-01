package iam

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
)

// A passkey only works for the address it was made for. When NOVA gets another
// address, people register again while the old one still works (IAM-16).
//
// The module that changes the address drives it:
//
//	StartMove   the new address answers, the old one still does
//	Moving      who is missing
//	FinishMove  the old addresses are about to close
//	StopMove    the change was given up
//
// The state is kept in the records, so a restart in between changes nothing.

const (
	linkLife = 24 * time.Hour
	oldKeys  = 7 * 24 * time.Hour
)

// MoveIn starts a move.
type MoveIn struct {
	Origin string   // of the new address: https://nova.example.com
	Old    []string // names of the addresses that may close, without ports
	Ask    string   // next (if empty): at the next sign-in; now: everybody is told at once
	By     string   // who changes the address
}

// Resident is a person and how they stand.
type Resident struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// State: ready has a way in at the new address, invited has an open link,
	// waiting needs one.
	State string `json:"state"`
	// Until is the end of the open link.
	Until string `json:"until,omitempty"`
	// Told is true if a message could be sent to the person.
	Told bool `json:"told,omitempty"`
}

// MoveState is the progress for the Owner.
type MoveState struct {
	ID     string `json:"id"`
	Host   string `json:"host"`
	Origin string `json:"origin"`
	// Passkeys is false if the new address is a bare number: then people set
	// up a password and an authenticator app.
	Passkeys bool       `json:"passkeys"`
	Ask      string     `json:"ask"`
	By       string     `json:"by"`
	At       string     `json:"at"`
	People   []Resident `json:"people"`
	Missing  int        `json:"missing"`
	// Late is the sentence of IAM-16-E1 while somebody is missing.
	Late *fault.Fault `json:"late,omitempty"`

	old []string
}

// MoveAsk is what a person sees after the sign-in at the old address.
type MoveAsk struct {
	Host     string `json:"host"`
	Passkeys bool   `json:"passkeys"`
}

// MoveLink is a personal link. It is shown once.
type MoveLink struct {
	URL   string `json:"url"`
	Until string `json:"until"`
	Name  string `json:"name"`
}

type moveLinkIn struct {
	Token string `json:"token"`
}

type MoveLook struct {
	Name     string `json:"name"`
	Login    string `json:"login"`
	Server   Server `json:"server"`
	Host     string `json:"host"`
	Passkeys bool   `json:"passkeys"`
	Until    string `json:"until"`
	// Password is true if the person has one that stays as it is.
	Password bool `json:"password"`
	Shortest int  `json:"shortest"`
}

type moveBegun struct {
	Flow    string                                       `json:"flow,omitempty"`
	Passkey *protocol.PublicKeyCredentialCreationOptions `json:"passkey,omitempty"`
	App     *AppSetup                                    `json:"app,omitempty"`
}

type moveDone struct {
	Token    string          `json:"token"`
	Flow     string          `json:"flow,omitempty"`
	Name     string          `json:"name,omitempty"`
	Passkey  json.RawMessage `json:"passkey,omitempty"`
	Code     string          `json:"code,omitempty"`
	Password string          `json:"password,omitempty"`
	Repeat   string          `json:"repeat,omitempty"`
}

var (
	errMoveLink = fault.Spec("IAM-16-E2").WithStatus(410)
	errNoMove   = fault.New(409, "IAM-NO-MOVE", "NOVA is not moving to another address.", "Passkeys work at the address where they were made.")
)

func (m *Module) registerMove() {
	// Who leads people sees the progress and hands out links.
	core.Handle(m.k, core.Action{Name: "iam.move.get", Feature: "IAM-16", Permission: manage, Risk: core.View}, func(c *core.Ctx, _ empty) (out struct {
		Move *MoveState `json:"move"`
	}, err error) {
		out.Move, err = m.Moving(c)
		return out, err
	})
	core.Handle(m.k, core.Action{Name: "iam.move.invite", Feature: "IAM-16", Permission: manage, Risk: core.Change, Fresh: core.Yes, Secret: true, Programs: core.No}, m.inviteMove)
	core.Handle(m.k, core.Action{Name: "iam.move.mine", Feature: "IAM-16", Permission: core.SignedIn, Risk: core.Change, Fresh: core.Yes, Secret: true, Programs: core.No}, func(c *core.Ctx, _ empty) (MoveLink, error) {
		return m.moveLink(c, c.Person)
	})
	pub := func(name string) core.Action {
		return core.Action{Name: name, Feature: "IAM-16", Permission: core.Public, Risk: core.View, Finish: true}
	}
	core.Handle(m.k, pub("iam.move.look"), m.lookMove)
	core.Handle(m.k, pub("iam.move.begin"), m.beginMove)
	core.Handle(m.k, pub("iam.move.finish"), m.finishMove)
}

// StartMove begins a move, or changes the address of the one that is open.
func (m *Module) StartMove(ctx context.Context, in MoveIn) (*MoveState, error) {
	u, err := url.Parse(in.Origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.Path != "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fault.Invalid("address", "Enter the new address as https:// and a name.")
	}
	if in.Ask == "" {
		in.Ask = "next"
	}
	if in.Ask != "next" && in.Ask != "now" {
		return nil, fault.Invalid("ask", "Ask people now, or at their next sign-in.")
	}
	host := strings.ToLower(u.Hostname())
	old := []string{}
	for _, h := range in.Old {
		if h = strings.ToLower(h); h != "" && h != host && !slices.Contains(old, h) {
			old = append(old, h)
		}
	}
	b, _ := json.Marshal(old)
	now := core.FormatTime(m.now())
	err = m.k.Tx(ctx, func(tx *sql.Tx) error {
		var id, before string
		err := tx.QueryRow(`SELECT id, host FROM iam_move WHERE state = 'open'`).Scan(&id, &before)
		if err != nil && !errNoRows(err) {
			return err
		}
		if err == nil && before == host {
			_, err = tx.Exec(`UPDATE iam_move SET origin = ?, old = ?, ask = ? WHERE id = ?`, in.Origin, string(b), in.Ask, id)
			return err
		}
		if err == nil {
			if _, err := tx.Exec(`UPDATE iam_move SET state = 'stopped', ended_at = ? WHERE id = ?`, now, id); err != nil {
				return err
			}
		}
		_, err = tx.Exec(`INSERT INTO iam_move (id,host,origin,old,ask,state,by_name,at) VALUES (?,?,?,?,?,'open',?,?)`, core.NewID(), host, in.Origin, string(b), in.Ask, in.By, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	s, err := m.Moving(ctx)
	if err != nil || s == nil {
		return s, err
	}
	m.tellMove(ctx, s)
	return s, nil
}

// tellMove asks the people who would be locked out. The message leads to the
// old address and has no power: a personal link could be read by everybody who
// sees the channel (ALR-R4).
func (m *Module) tellMove(ctx context.Context, s *MoveState) {
	d, desk := core.Use[*dsk.Desk](m.k, "desk")
	for i := range s.People {
		r := &s.People[i]
		if r.State == "ready" {
			continue
		}
		title, body := "NOVA gets a new address", "From now on NOVA is at "+s.Host+". Your passkey does not work there. Sign in at the old address once and follow the page to register for the new one."
		if desk {
			if err := d.Tell(ctx, r.ID, dsk.Note{Cause: "iam.move", Severity: dsk.Warning, Kind: dsk.KindNews, Module: "IAM", Title: title, Body: body}); err != nil {
				m.k.Log.Warn("somebody could not be told about the new address", "err", err)
			}
		}
		if c := m.courier(); c != nil && s.Ask == "now" {
			ids, err := c.Personal(ctx, r.ID, title, body, "warning")
			if err != nil {
				m.k.Log.Warn("a message about the new address could not be sent", "err", err)
			}
			r.Told = len(ids) > 0
		}
	}
}

// Moving returns the open move with everybody it concerns, or nil.
func (m *Module) Moving(ctx context.Context) (*MoveState, error) {
	var s MoveState
	var old string
	err := m.k.DB().QueryRowContext(ctx, `SELECT id, host, origin, old, ask, by_name, at FROM iam_move WHERE state = 'open'`).Scan(&s.ID, &s.Host, &s.Origin, &old, &s.Ask, &s.By, &s.At)
	if errNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(old), &s.old); err != nil {
		return nil, err
	}
	s.Passkeys = named(s.Host)
	rows, err := m.k.DB().QueryContext(ctx, `SELECT i.id, i.name, `+residentColumns+`,
	    coalesce((SELECT until FROM iam_move_link l WHERE l.person = i.id AND l.move = ?1 AND l.state = 'open' AND l.until > ?3), '')
	  FROM iam_identity i WHERE i.state = 'active' ORDER BY i.name, i.id`, s.ID, s.Host, core.FormatTime(m.now()))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	s.People = []Resident{}
	for rows.Next() {
		var r Resident
		var keys, here int
		var app bool
		if err := rows.Scan(&r.ID, &r.Name, &keys, &here, &app, &r.Until); err != nil {
			return nil, err
		}
		if keys == 0 && here == 0 {
			continue // no passkey, so nothing changes for this person
		}
		switch {
		case here > 0 || app:
			r.State, r.Until = "ready", ""
		case r.Until != "":
			r.State = "invited"
		default:
			r.State = "waiting"
		}
		if r.State != "ready" {
			s.Missing++
		}
		s.People = append(s.People, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if s.Missing > 0 {
		s.Late = lateMove(s.Missing)
	}
	return &s, nil
}

// residentColumns count the passkeys of other addresses and of the new one, and
// tell whether the password together with a code works anywhere. ?2 is the host.
const residentColumns = `(SELECT count(*) FROM iam_passkey WHERE person = i.id AND blocked = 0 AND host <> ?2),
  (SELECT count(*) FROM iam_passkey WHERE person = i.id AND blocked = 0 AND host = ?2),
  EXISTS(SELECT 1 FROM iam_totp WHERE person = i.id AND active = 1) AND EXISTS(SELECT 1 FROM iam_password WHERE person = i.id AND blocked = 0)`

func named(host string) bool {
	if _, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		return false
	}
	return protocol.ValidateRPID(host) == nil
}

func lateMove(n int) *fault.Fault {
	f := *fault.Spec("IAM-16-E1").WithStatus(409).With("missing", n)
	word := fmt.Sprint(n)
	if n < len(numbersInWords) {
		word = numbersInWords[n]
	}
	f.Message = strings.Replace(f.Message, "Two", word, 1)
	if n == 1 {
		f.Message = "One person has not registered on the new address yet."
	}
	return &f
}

// FinishMove makes the new address final. closed are the names that stop
// working; their passkeys are kept for another seven days. While somebody is
// missing it refuses with IAM-16-E1, unless anyway is set.
func (m *Module) FinishMove(ctx context.Context, closed []string, anyway bool) error {
	s, err := m.Moving(ctx)
	if err != nil {
		return err
	}
	if s == nil {
		return errNoMove
	}
	if s.Missing > 0 && !anyway {
		return lateMove(s.Missing)
	}
	if closed == nil {
		closed = []string{}
	}
	b, _ := json.Marshal(closed)
	now := m.now()
	_, err = m.k.Records.Exec(ctx, `UPDATE iam_move SET state = 'final', ended_at = ?, closed = ?, until = ? WHERE id = ?`, core.FormatTime(now), string(b), core.FormatTime(now.Add(oldKeys)), s.ID)
	if d, ok := core.Use[*dsk.Desk](m.k, "desk"); ok && err == nil {
		_ = d.Settle(ctx, "iam.move", s.By)
	}
	return err
}

// StopMove gives the move up. Nothing was taken away, and what people have
// registered at the new address does no harm.
func (m *Module) StopMove(ctx context.Context) error {
	_, err := m.k.Records.Exec(ctx, `UPDATE iam_move SET state = 'stopped', ended_at = ? WHERE state = 'open'`, core.FormatTime(m.now()))
	if d, ok := core.Use[*dsk.Desk](m.k, "desk"); ok && err == nil {
		_ = d.Settle(ctx, "iam.move", "")
	}
	return err
}

// moveAsk tells whether the person should register at the new address now.
func (m *Module) moveAsk(c *core.Ctx, person string) *MoveAsk {
	var host string
	var keys, here int
	var app bool
	err := m.k.DB().QueryRowContext(c, `SELECT v.host, `+strings.ReplaceAll(residentColumns, "?2", "v.host")+` FROM iam_move v, iam_identity i WHERE v.state = 'open' AND i.id = ?`, person).Scan(&host, &keys, &here, &app)
	if err != nil {
		if !errNoRows(err) {
			m.k.Log.Warn("the move to another address could not be read", "err", err)
		}
		return nil
	}
	if keys == 0 || here > 0 || app || HostOf(c.Meta) == host {
		return nil
	}
	return &MoveAsk{Host: host, Passkeys: named(host)}
}

func (m *Module) inviteMove(c *core.Ctx, in struct {
	Person string `json:"person"`
}) (MoveLink, error) {
	p, err := m.whose(c, in.Person, false)
	if err != nil {
		return MoveLink{}, err
	}
	if rank(p) < rank(c.Person) {
		// Whoever has the link becomes that person.
		return MoveLink{}, fault.New(403, "IAM-MORE-RIGHTS", p.Name+" has more rights than you, so you cannot create a link for them.", "Ask an Owner.")
	}
	return m.moveLink(c, p)
}

// moveLink makes a personal link. An older one of the same person stops
// working. An Owner can also make one after the switch is final, for people
// who did not register in time.
func (m *Module) moveLink(c *core.Ctx, p *core.Person) (out MoveLink, err error) {
	if p.State != "active" {
		return out, fault.NotFound()
	}
	var id, host, origin string
	err = m.k.DB().QueryRowContext(c, `SELECT id, host, origin FROM iam_move WHERE state IN ('open','final') ORDER BY state = 'open' DESC, ended_at DESC LIMIT 1`).Scan(&id, &host, &origin)
	if errNoRows(err) {
		return out, errNoMove
	}
	if err != nil {
		return out, err
	}
	token := newToken()
	now := m.now()
	out = MoveLink{URL: origin + "/#/move/" + token, Until: core.FormatTime(now.Add(linkLife)), Name: p.Name}
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE iam_move_link SET state = 'replaced' WHERE move = ? AND person = ? AND state = 'open'`, id, p.ID); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO iam_move_link (id,move,person,token,by_name,at,until) VALUES (?,?,?,?,?,?,?)`, core.NewID(), id, p.ID, digest(token), c.Person.Name, core.FormatTime(now), out.Until)
		return err
	})
	if err != nil {
		return MoveLink{}, err
	}
	c.Note("person", p.Name)
	c.Note("host", host)
	if p.ID != c.Person.ID {
		// A link opens the account, so its person hears of it.
		m.tell(p, "identity.factor-changed", personObject(p), core.Data{"factor": "link", "name": host, "change": "created", "by": c.Person.Name})
		if d, ok := core.Use[*dsk.Desk](m.k, "desk"); ok {
			_ = d.Tell(c, p.ID, dsk.Note{Cause: "iam.move-link", Severity: dsk.Warning, Kind: dsk.KindNews, Module: "IAM", Title: "A link for your account was created",
				Body: c.Person.Name + " created a personal link with which you can register at " + host + ". It works once, for 24 hours."})
		}
	}
	return out, nil
}

type moving struct {
	link, host, until string
	p                 *person
}

// movingBy opens a link. One answer for every link that does not work.
func (m *Module) movingBy(c *core.Ctx, token string) (v moving, err error) {
	if !Safe(c.Meta) {
		return v, errUnsafe
	}
	if len(token) != 43 {
		return v, errMoveLink
	}
	var person string
	err = m.k.DB().QueryRowContext(c, `SELECT l.id, l.person, l.until, v.host FROM iam_move_link l JOIN iam_move v ON v.id = l.move WHERE l.token = ? AND l.state = 'open' AND v.state IN ('open','final')`, digest(token)).
		Scan(&v.link, &person, &v.until, &v.host)
	if errNoRows(err) || err == nil && !m.now().Before(core.ParseTime(v.until)) {
		return v, errMoveLink
	}
	if err != nil {
		return v, err
	}
	if HostOf(c.Meta) != v.host {
		return v, fault.New(409, "IAM-OTHER-ADDRESS", "This link belongs to another address of NOVA.", "Open it exactly as you received it.")
	}
	if v.p, err = m.person(c, m.k.DB(), "i.id = ?", person); err != nil {
		return v, err
	}
	if v.p.State != "active" {
		return v, errMoveLink
	}
	return v, nil
}

func (m *Module) lookMove(c *core.Ctx, in moveLinkIn) (out MoveLook, err error) {
	v, err := m.movingBy(c, in.Token)
	if err != nil {
		return out, err
	}
	h, err := m.passwordHash(c, v.p.ID)
	return MoveLook{Name: v.p.Name, Login: v.p.login, Server: m.Server(c.Meta), Host: v.host, Passkeys: PasskeysPossible(c.Meta), Until: v.until, Password: h != "", Shortest: m.k.Settings.Int("iam.shortest-password")}, err
}

// moveSecret is the secret of the authenticator app that belongs to a link. It
// follows from the link, so that nothing has to be stored for strangers.
func (m *Module) moveSecret(token string) []byte {
	h := sha256.Sum256(m.keys.proof([]byte(token), "move-app"))
	return h[:totpSecret]
}

func (m *Module) beginMove(c *core.Ctx, in moveLinkIn) (out moveBegun, err error) {
	v, err := m.movingBy(c, in.Token)
	if err != nil {
		return out, err
	}
	if PasskeysPossible(c.Meta) {
		have, err := m.keysOf(c, v.p.ID, v.host)
		if err != nil {
			return out, err
		}
		out.Flow, out.Passkey, err = m.BeginKey(c, "move "+v.link, v.p.login, v.p.Name, v.p.handle, have)
		return out, err
	}
	s, err := m.appSetup(c.Meta, v.p.login, m.moveSecret(in.Token))
	out.App = &s
	return out, err
}

func (m *Module) finishMove(c *core.Ctx, in moveDone) (out SignInOut, err error) {
	v, err := m.movingBy(c, in.Token)
	if err != nil {
		return out, err
	}
	p := v.p
	method, added := "passkey", ""
	var store func(tx *sql.Tx) error
	if PasskeysPossible(c.Meta) {
		name, err := shortName("name", in.Name, deviceName(c.Meta.Agent))
		if err != nil {
			return out, err
		}
		k, err := m.FinishKey(c, "move "+v.link, in.Flow, name, in.Passkey)
		if err != nil {
			return out, err
		}
		added, store = name, func(tx *sql.Tx) error { return m.storeKey(tx, p.ID, k) }
	} else {
		method, added = "app", "Authenticator"
		secret := m.moveSecret(in.Token)
		defer clear(secret)
		step, err := m.CheckNewApp(secret, in.Code)
		if err != nil {
			return out, err
		}
		old, err := m.passwordHash(c, p.ID)
		if err != nil {
			return out, err
		}
		hash := ""
		if in.Password != "" || old == "" {
			if in.Password != in.Repeat {
				return out, fault.Spec("IAM-11-E2").With("field", "repeat")
			}
			if err := m.CheckPassword(in.Password, m.Server(c.Meta).Name, p.login, p.Name, p.Account); err != nil {
				return out, err
			}
			if hash, err = m.hash.make(c, in.Password); err != nil {
				return out, err
			}
		}
		store = func(tx *sql.Tx) error {
			now, id := core.FormatTime(m.now()), core.NewID()
			if _, err := tx.Exec(`INSERT INTO iam_totp (id,person,name,secret,active,created_at) VALUES (?,?,?,?,1,?)`, id, p.ID, added, m.box.Seal(secret, id, p.ID), now); err != nil {
				return err
			}
			if _, err := burnStep(tx, id, step); err != nil || hash == "" {
				return err
			}
			_, err := tx.Exec(`INSERT INTO iam_password (person,hash,changed_at) VALUES (?,?,?) ON CONFLICT DO UPDATE SET hash = excluded.hash, changed_at = excluded.changed_at, blocked = 0`, p.ID, hash, now)
			return err
		}
	}
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		r, err := tx.Exec(`UPDATE iam_move_link SET state = 'used' WHERE id = ? AND state = 'open'`, v.link)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n != 1 {
			return errMoveLink
		}
		return store(tx)
	})
	if err != nil {
		return out, err
	}
	m.record(c, p, "done", core.Data{"factor": method, "name": added, "change": "added", "host": v.host})
	m.factorChanged(&p.Person, method, added, "added")
	_, err = m.open(c, &p.Person, opening{method: method})
	if err != nil {
		return out, err
	}
	return SignInOut{Done: true}, nil
}

// sweepMove removes the passkeys of closed addresses seven days after the
// switch. Somebody's last way in stays, useless as it may be: it is what the
// account page shows when they ask why they cannot sign in.
func (m *Module) sweepMove(ctx context.Context) {
	var id, closed string
	err := m.k.DB().QueryRowContext(ctx, `SELECT id, closed FROM iam_move WHERE state = 'final' AND until <> '' AND until <= ? LIMIT 1`, core.FormatTime(m.now())).Scan(&id, &closed)
	if errNoRows(err) {
		return
	}
	type gone struct{ id, name, host, person string }
	var list []gone
	if err == nil {
		err = m.k.Tx(ctx, func(tx *sql.Tx) error {
			list = nil
			rows, err := tx.Query(`DELETE FROM iam_passkey WHERE host IN (SELECT value FROM json_each(?1)) AND (
			    EXISTS(SELECT 1 FROM iam_passkey k WHERE k.person = iam_passkey.person AND k.blocked = 0 AND k.host NOT IN (SELECT value FROM json_each(?1)))
			    OR EXISTS(SELECT 1 FROM iam_totp t WHERE t.person = iam_passkey.person AND t.active = 1) AND EXISTS(SELECT 1 FROM iam_password w WHERE w.person = iam_passkey.person AND w.blocked = 0))
			  RETURNING id, name, host, person`, closed)
			if err != nil {
				return err
			}
			for rows.Next() {
				var g gone
				if err := rows.Scan(&g.id, &g.name, &g.host, &g.person); err != nil {
					rows.Close()
					return err
				}
				list = append(list, g)
			}
			if err := errors.Join(rows.Err(), rows.Close()); err != nil {
				return err
			}
			_, err = tx.Exec(`UPDATE iam_move SET until = '' WHERE id = ?`, id)
			return err
		})
	}
	if err != nil {
		m.k.Log.Warn("passkeys of a closed address could not be removed", "err", err)
		return
	}
	for _, g := range list {
		p, err := m.Person(ctx, g.person)
		if err != nil {
			continue
		}
		if err := m.k.Audit.System(ctx, "iam.passkey.expired", "IAM-16", personObject(p), core.Data{"name": g.name, "host": g.host}); err != nil {
			m.k.Log.Error("the removal of a passkey could not be recorded", "err", err)
		}
		m.factorChanged(p, "passkey", g.name, "removed")
	}
}
