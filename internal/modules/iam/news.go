package iam

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/netip"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
)

// Notices about new devices (IAM-15). They are only worth something if they
// are rare, and if a frightened person has to do one thing only.

const (
	newsWhen  = "iam.new-device-notices"
	newsKept  = 90 * 24 * time.Hour
	newsLate  = time.Hour // after this the Owner hears that a notice did not arrive
	suggested = 3         // confirmed notices before a passkey is suggested
)

// courier is what the alerts module offers.
type courier interface {
	Personal(ctx context.Context, person, title, note, severity string) ([]string, error)
	Arrived(ctx context.Context, ids []string) (bool, error)
}

// News is one sign-in from a device that was not known.
type News struct {
	ID     string `json:"id"`
	Device string `json:"device"`
	IP     string `json:"ip"`
	Mode   string `json:"mode"`
	Method string `json:"method"`
	At     string `json:"at"`
	// Strong is true if the kind of browser or the network was new as well.
	Strong bool   `json:"strong"`
	State  string `json:"state"` // open, mine, other
	Sent   string `json:"sent"`  // nowhere, waiting, sent, failed
	// Here is true for the browser that asks.
	Here bool `json:"here"`
	// Active is true while the session still exists.
	Active bool `json:"active"`

	session, factor string
}

type Device struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	UsedAt string `json:"usedAt"`
	Here   bool   `json:"here"`
}

type DevicesOut struct {
	News    []News   `json:"news"`
	Devices []Device `json:"devices"`
	// Channel is false if nobody can be told outside of NOVA; then Missing
	// has the sentence of IAM-15-E1.
	Channel bool         `json:"channel"`
	Missing *fault.Fault `json:"missing,omitempty"`
	When    string       `json:"when"` // device, device-and-place
	// Suggest is true if a passkey would save this person the notices.
	Suggest bool `json:"suggest"`
}

type OtherOut struct {
	Ended int `json:"ended"`
	// Blocked names what no longer works: passkey, password, app, recovery.
	Blocked []string `json:"blocked"`
	// Must is "password" if the person has no other way in any more and sets
	// a new password now.
	Must string `json:"must,omitempty"`
}

func (m *Module) registerNews() {
	own := func(name string, r core.Risk) core.Action {
		return core.Action{Name: name, Feature: "IAM-15", Permission: core.SignedIn, Risk: r, Programs: core.No}
	}
	core.Handle(m.k, own("iam.devices.list", core.View), m.devices)
	core.Handle(m.k, own("iam.devices.forget", core.Change), m.forgetOwn)
	core.Handle(m.k, own("iam.devices.mine", core.Change), m.newsMine)
	// It blocks a way to sign in (IAM-R6).
	other := own("iam.devices.other", core.Change)
	other.Fresh = core.Yes
	core.Handle(m.k, other, m.newsOther)
}

// area is a network wide enough to stand for a place. NOVA does not ask any
// service where an address is, and it has no map of them: a neighbouring
// network of the same provider counts as the same place.
func area(ip netip.Addr) string {
	ip = ip.Unmap().WithZone("")
	if !ip.IsValid() || ip.IsLoopback() {
		return "tunnel"
	}
	n := 16
	if ip.Is6() {
		n = 32
	}
	p, err := ip.Prefix(n)
	if err != nil {
		return "?"
	}
	return p.String()
}

// family is the browser without the system: "Firefox".
func family(device string) string {
	f, _, _ := strings.Cut(device, ",")
	return f
}

// unusual tells whether a sign-in deserves a notice, before the browser is
// remembered. The first sign-in of a person is none.
func (m *Module) unusual(ctx context.Context, p *core.Person, meta core.Meta) (notice, strong bool, err error) {
	if meta.Device != "" && m.deviceOf(ctx, meta.Device, p.ID) != "" {
		return false, false, nil
	}
	var any, browser, place bool
	err = m.k.DB().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM iam_place WHERE person = ?1) OR EXISTS(SELECT 1 FROM iam_device WHERE person = ?1),
	  EXISTS(SELECT 1 FROM iam_place WHERE person = ?1 AND browser = ?2), EXISTS(SELECT 1 FROM iam_place WHERE person = ?1 AND area = ?3)`,
		p.ID, family(deviceName(meta.Agent)), area(meta.IP)).Scan(&any, &browser, &place)
	if err != nil || !any {
		return false, false, err
	}
	if place && m.choice(p.ID, newsWhen) == "device-and-place" {
		return false, false, nil
	}
	return true, !browser || !place, nil
}

// choice reads a setting that each person has for themselves.
func (m *Module) choice(person, key string) string {
	v, _ := m.k.Settings.Get(person, key)
	s, _ := v.(string)
	return s
}

// seenAt remembers the kind of browser and the network of a sign-in.
func (m *Module) seenAt(ctx context.Context, person string, meta core.Meta) {
	if _, err := m.k.Records.Exec(ctx, `INSERT INTO iam_place (person,browser,area,at) VALUES (?,?,?,?) ON CONFLICT DO UPDATE SET at = excluded.at`,
		person, family(deviceName(meta.Agent)), area(meta.IP), core.FormatTime(m.now())); err != nil {
		m.k.Log.Warn("the place of a sign-in could not be stored", "err", err)
	}
}

func (m *Module) courier() courier { c, _ := core.Use[courier](m.k, "alerts"); return c }

// announce stores and sends the notice. A failure never stops the sign-in.
func (m *Module) announce(ctx context.Context, p *core.Person, n News) {
	ctx = context.WithoutCancel(ctx)
	n.ID, n.At, n.State, n.Sent = core.NewID(), core.FormatTime(m.now()), "open", "nowhere"
	way := "over the internet, from " + n.IP
	if n.Mode == "tunnel" {
		way = "through the SSH tunnel"
	}
	title := "New sign-in to your NOVA account"
	body := n.Device + ", " + way + ", on " + m.now().UTC().Format("2 January 2006, 15:04") + " UTC."
	severity := dsk.Info
	if n.Strong {
		severity = dsk.Warning
	}
	ids := []string{}
	if c := m.courier(); c != nil {
		l, err := c.Personal(ctx, p.ID, title, body+" Was this not you? Open NOVA, sign in, and say so under Account, Devices.", "warning")
		if err != nil {
			m.k.Log.Error("the notice about a new device could not be sent", "err", err)
		}
		if ids = append(ids, l...); len(ids) > 0 {
			n.Sent = "waiting"
		}
	}
	b, _ := json.Marshal(ids)
	if _, err := m.k.Records.Exec(ctx, `INSERT INTO iam_news (id,person,session,method,factor,device,ip,mode,strong,at,sent,messages) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		n.ID, p.ID, n.session, n.Method, n.factor, n.Device, n.IP, n.Mode, n.Strong, n.At, n.Sent, string(b)); err != nil {
		m.k.Log.Error("the notice about a new device could not be stored", "err", err)
		return
	}
	if d, ok := core.Use[*dsk.Desk](m.k, "desk"); ok {
		if n.Sent == "nowhere" {
			body += " " + fault.Spec("IAM-15-E1").Message
		}
		err := d.Tell(ctx, p.ID, dsk.Note{Cause: newsCause(n.ID), Severity: severity, Kind: dsk.KindNews, Module: "IAM", Title: title, Body: body,
			Object:  core.Object{Kind: "session", ID: n.session, Name: n.Device},
			Actions: []dsk.NoteAction{{Label: "This was me", Action: "iam.devices.mine", Input: idIn{n.ID}}, {Label: "This was not me", Action: "iam.devices.other", Input: idIn{n.ID}}}})
		if err != nil {
			m.k.Log.Error("the notice about a new device is missing in the notification centre", "err", err)
		}
	}
	m.tell(p, "session.new-device", core.Object{Kind: "session", ID: n.session, Name: n.Device}, core.Data{"person": p.ID, "name": p.Name, "device": n.Device, "place": n.IP, "mode": n.Mode, "strong": n.Strong, "answer": ""})
}

func newsCause(id string) string { return "iam.news:" + id }

func (m *Module) newsOf(ctx context.Context, where string, args ...any) ([]News, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT n.id, n.device, n.ip, n.mode, n.method, n.at, n.strong, n.state, n.sent, n.session, n.factor,
	  EXISTS(SELECT 1 FROM iam_session s WHERE s.id = n.session AND s.state <> 'ended') FROM iam_news n WHERE `+where+` ORDER BY n.at DESC, n.id LIMIT 50`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []News{}
	for rows.Next() {
		var n News
		if err := rows.Scan(&n.ID, &n.Device, &n.IP, &n.Mode, &n.Method, &n.At, &n.Strong, &n.State, &n.Sent, &n.session, &n.factor, &n.Active); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (m *Module) devices(c *core.Ctx, _ empty) (out DevicesOut, err error) {
	if out.News, err = m.newsOf(c, `n.person = ?`, c.Person.ID); err != nil {
		return out, err
	}
	mine := 0
	for i := range out.News {
		out.News[i].Here = out.News[i].session == c.Session.ID
		if out.News[i].State == "mine" {
			mine++
		}
	}
	out.Devices = []Device{}
	here := m.deviceOf(c, c.Meta.Device, c.Person.ID)
	rows, err := m.k.DB().QueryContext(c, `SELECT id, name, used_at FROM iam_device WHERE person = ? ORDER BY used_at DESC, id`, c.Person.ID)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var d Device
		if err := rows.Scan(&d.ID, &d.Name, &d.UsedAt); err != nil {
			rows.Close()
			return out, err
		}
		d.Here = d.ID == here
		out.Devices = append(out.Devices, d)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return out, err
	}
	var channels int
	// The table belongs to the alerts. Without them there is no channel.
	if c2, ok := core.Use[interface {
		ChannelsOf(ctx context.Context, person string) (int, error)
	}](m.k, "alerts"); ok {
		if channels, err = c2.ChannelsOf(c, c.Person.ID); err != nil {
			return out, err
		}
	}
	if out.Channel = channels > 0; !out.Channel {
		out.Missing = fault.Spec("IAM-15-E1")
	}
	out.When = m.choice(c.Person.ID, newsWhen)
	if mine >= suggested && PasskeysPossible(c.Meta) {
		keys, err := m.keysOf(c, c.Person.ID, HostOf(c.Meta))
		if err != nil {
			return out, err
		}
		out.Suggest = len(keys) == 0
	}
	return out, nil
}

// unanswered are the notices for the page after the sign-in.
func (m *Module) unanswered(ctx context.Context, person, session string) []News {
	l, err := m.newsOf(ctx, `n.person = ? AND n.session <> ? AND n.state = 'open' AND n.at > ?`, person, session, core.FormatTime(m.now().Add(-30*24*time.Hour)))
	if err != nil {
		m.k.Log.Warn("notices about new devices could not be read", "err", err)
		return nil
	}
	return l[:min(len(l), 5)]
}

func (m *Module) oneNews(c *core.Ctx, id string) (*News, error) {
	l, err := m.newsOf(c, `n.id = ? AND n.person = ?`, id, c.Person.ID)
	if err != nil {
		return nil, err
	}
	if len(l) != 1 {
		return nil, fault.NotFound()
	}
	return &l[0], nil
}

func (m *Module) answered(c *core.Ctx, n *News, state string) error {
	if _, err := m.k.Records.Exec(c, `UPDATE iam_news SET state = ?, answered_at = ? WHERE id = ?`, state, core.FormatTime(m.now()), n.ID); err != nil {
		return err
	}
	c.Note("device", n.Device)
	if d, ok := core.Use[*dsk.Desk](m.k, "desk"); ok {
		if err := d.Settle(c, newsCause(n.ID), c.Person.Name); err != nil {
			m.k.Log.Warn("a notice could not be settled", "err", err)
		}
	}
	return nil
}

func (m *Module) newsMine(c *core.Ctx, in idIn) (empty, error) {
	n, err := m.oneNews(c, in.ID)
	if err != nil {
		return empty{}, err
	}
	if n.State == "other" {
		return empty{}, fault.New(409, "IAM-ANSWERED", "You have already said that this was not you.", "If it was you, sign in again on that device.")
	}
	// Whoever signed in with something stolen would say so at once. The new
	// device itself has to show more than its session.
	if n.session == c.Session.ID && !m.now().Before(c.Session.ConfirmedUntil) {
		return empty{}, fault.New(403, "IDENTITY", "Show that it is you before this action.", "Use your passkey or code.").With("action", "iam.devices.mine")
	}
	return empty{}, m.answered(c, n, "mine")
}

// newsOther ends the session, blocks what was used and leaves the person with
// a way in.
func (m *Module) newsOther(c *core.Ctx, in idIn) (out OtherOut, err error) {
	out.Blocked = []string{}
	n, err := m.oneNews(c, in.ID)
	if err != nil {
		return out, err
	}
	if n.session == c.Session.ID {
		return out, fault.New(409, "IAM-THIS-DEVICE", "This is the browser in which you are working now.", "Say it in another browser, or sign out here.")
	}
	if out.Ended, err = m.end(c, ending{only: n.session, reason: "not-me", by: c.Person.ID, byName: c.Person.Name}); err != nil {
		return out, err
	}
	names := map[string]string{}
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		out.Blocked, out.Must = []string{}, ""
		off := func(what, name, q string, args ...any) error {
			r, err := tx.Exec(q, args...)
			if err != nil {
				return err
			}
			if k, _ := r.RowsAffected(); k > 0 {
				out.Blocked, names[what] = append(out.Blocked, what), name
			}
			return nil
		}
		password := func() error {
			return off("password", "", `UPDATE iam_password SET blocked = 1 WHERE person = ? AND blocked = 0`, c.Person.ID)
		}
		var err error
		switch n.Method {
		case "passkey":
			var name string
			if e := tx.QueryRow(`SELECT name FROM iam_passkey WHERE id = ? AND person = ?`, n.factor, c.Person.ID).Scan(&name); e != nil && !errNoRows(e) {
				return e
			}
			err = off("passkey", name, `UPDATE iam_passkey SET blocked = 1 WHERE id = ? AND person = ? AND blocked = 0`, n.factor, c.Person.ID)
		case "password":
			err = password()
		case "app":
			var name string
			if e := tx.QueryRow(`SELECT name FROM iam_totp WHERE id = ? AND person = ?`, n.factor, c.Person.ID).Scan(&name); e != nil && !errNoRows(e) {
				return e
			}
			err = errors.Join(password(), off("app", name, `DELETE FROM iam_totp WHERE id = ? AND person = ?`, n.factor, c.Person.ID))
		case "recovery":
			err = errors.Join(password(), off("recovery", "", `DELETE FROM iam_recovery_set WHERE person = ?`, c.Person.ID))
		}
		if err != nil {
			return err
		}
		// The browser of somebody else is not a known one.
		if _, err := tx.Exec(`DELETE FROM iam_device WHERE person = ? AND id = (SELECT mark FROM iam_session WHERE id = ?)`, c.Person.ID, n.session); err != nil {
			return err
		}
		var ways int
		if err := tx.QueryRow(`SELECT (SELECT count(*) FROM iam_passkey WHERE person = ?1 AND blocked = 0) + (SELECT count(*) FROM iam_password WHERE person = ?1 AND blocked = 0)`, c.Person.ID).Scan(&ways); err != nil {
			return err
		}
		if ways > 0 {
			return nil
		}
		// Nothing is left. The check of a moment ago counts for the new password.
		out.Must = "password"
		now := m.now()
		_, err = tx.Exec(`UPDATE iam_session SET must = 'password', confirmed_at = ?, confirmed_until = ?, confirmed_for = 'iam.password.set', confirmed_by = 'code', confirmed_once = 0, confirmed_ip = ? WHERE id = ? AND state = 'active'`,
			core.FormatTime(now), core.FormatTime(now.Add(10*time.Minute)), network(c.Meta.IP).String(), c.Session.ID)
		return err
	})
	if err != nil {
		return out, err
	}
	if err := m.answered(c, n, "other"); err != nil {
		return out, err
	}
	c.Note("ended", out.Ended)
	c.Note("blocked", out.Blocked)
	for _, what := range out.Blocked {
		m.factorChanged(c.Person, what, names[what], "blocked")
	}
	m.tell(c.Person, "session.new-device", core.Object{Kind: "session", ID: n.session, Name: n.Device}, core.Data{"person": c.Person.ID, "name": c.Person.Name, "device": n.Device, "place": n.IP, "mode": n.Mode, "strong": n.Strong, "answer": "other"})
	return out, nil
}

func (m *Module) forgetOwn(c *core.Ctx, in idIn) (out nameIn, err error) {
	err = m.k.DB().QueryRowContext(c, `SELECT name FROM iam_device WHERE id = ? AND person = ?`, in.ID, c.Person.ID).Scan(&out.Name)
	if errNoRows(err) {
		return out, fault.NotFound()
	}
	if err != nil {
		return out, err
	}
	if _, err = m.k.Records.Exec(c, `DELETE FROM iam_device WHERE id = ?`, in.ID); err != nil {
		return out, err
	}
	m.guard.forgetDevice(in.ID)
	c.Note("name", out.Name)
	return out, nil
}

// sweepNews follows the messages. One that has not left after an hour is shown
// to the Owners (IAM-15-E2); the alerts module goes on trying.
func (m *Module) sweepNews(ctx context.Context) {
	type waiting struct{ id, at, person, name, messages string }
	rows, err := m.k.DB().QueryContext(ctx, `SELECT n.id, n.at, n.person, i.name, n.messages FROM iam_news n JOIN iam_identity i ON i.id = n.person WHERE n.sent = 'waiting' LIMIT 200`)
	if err != nil {
		m.k.Log.Warn("notices about new devices could not be checked", "err", err)
		return
	}
	var list []waiting
	for rows.Next() {
		var w waiting
		if rows.Scan(&w.id, &w.at, &w.person, &w.name, &w.messages) == nil {
			list = append(list, w)
		}
	}
	rows.Close()
	c := m.courier()
	for _, w := range list {
		var ids []string
		_ = json.Unmarshal([]byte(w.messages), &ids)
		state := ""
		if c != nil {
			if ok, err := c.Arrived(ctx, ids); err == nil && ok {
				state = "sent"
			}
		}
		if state == "" && m.now().Sub(core.ParseTime(w.at)) > newsLate {
			state = "failed"
			m.tellOwners(ctx, dsk.Note{Cause: "iam.news-failed:" + w.person, Severity: dsk.Warning, Kind: dsk.KindNews, Module: "IAM", Title: fault.Spec("IAM-15-E2").Message,
				Body: w.name + " was not told outside of NOVA about a new device. Check the channels under Alerts.", Object: core.Object{Kind: "person", ID: w.person, Name: w.name}})
		}
		if state == "" {
			continue
		}
		if _, err := m.k.Records.Exec(ctx, `UPDATE iam_news SET sent = ? WHERE id = ?`, state, w.id); err != nil {
			m.k.Log.Warn("the state of a notice could not be stored", "err", err)
		}
	}
}

func (m *Module) tellOwners(ctx context.Context, n dsk.Note) {
	d, ok := core.Use[*dsk.Desk](m.k, "desk")
	if !ok {
		return
	}
	l, err := m.Owners(ctx)
	if err != nil {
		m.k.Log.Warn("the Owners could not be told", "err", err)
		return
	}
	for _, o := range l {
		if err := d.Tell(ctx, o.ID, n); err != nil {
			m.k.Log.Warn("an Owner could not be told", "err", err)
		}
	}
}
