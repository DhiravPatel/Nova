package iam

import (
	"context"
	"encoding/json"
	"time"

	"github.com/go-webauthn/webauthn/protocol"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

// The lock screen (IAM-07). The state lives here and not in the page: the
// kernel gives a locked browser nothing but the actions of this file, and ends
// everything that it was being shown.

const (
	lockAfter   = "iam.lock-the-screen-after"
	lockShows   = "iam.on-the-lock-screen"
	lockMost    = "iam.lock-at-the-latest-after"
	displayDays = "iam.life-of-a-display"

	// A page reports activity at most once a minute, and the message takes its
	// time. Only after this much more does the server lock by itself, for a
	// page that was closed, or stopped by the computer that it runs on.
	lockGrace = 90 * time.Second
)

var (
	errLockOver    = fault.Spec("IAM-07-E2").WithStatus(401)
	errLockDisplay = fault.New(409, "IAM-DISPLAY", "This browser is a display, which is never locked.", "Sign out to end it.")
	errLockAlways  = fault.New(409, "IAM-LOCK-ALWAYS", "On this server every screen is locked after a while.", "Choose a time instead.")
)

// lockTime is the time without activity after which a browser is locked; 0 is
// never.
func (m *Module) lockTime(person string, never bool) time.Duration {
	n := 0
	if !never {
		v, _ := m.k.Settings.Get(person, lockAfter)
		n, _ = v.(int)
	}
	if most := m.k.Settings.Int(lockMost); most > 0 && (n == 0 || n > most) {
		n = most
	}
	return time.Duration(n) * time.Minute
}

func (m *Module) lockDue(r *row, now int64) bool {
	if r.display {
		return false
	}
	t := m.lockTime(r.person, r.neverLock)
	return t > 0 && now-r.active >= (t+lockGrace).Milliseconds()
}

// hide locks a session and ends what it is being shown.
func (m *Module) hide(ctx context.Context, id, why string) error {
	_, err := m.k.Records.Exec(context.WithoutCancel(ctx), `UPDATE iam_session SET state = 'locked', locked_why = ?, confirmed_until = '', failed = 0 WHERE id = ? AND state = 'active'`, why, id)
	m.k.LockSession(id)
	return err
}

type LockOut struct {
	Locked bool   `json:"locked"`
	Why    string `json:"why,omitempty"` // person, idle, checks
	// Shows is what the person allowed: nothing, clock or alerts.
	Shows  string `json:"shows"`
	Alerts *int   `json:"alerts,omitempty"` // how many, never which
	// Name is the person, unless nothing may be shown.
	Name    string                                      `json:"name,omitempty"`
	Methods []string                                    `json:"methods"` // passkey, code, password
	Passkey *protocol.PublicKeyCredentialRequestOptions `json:"passkey,omitempty"`
	Left    int                                         `json:"left"` // attempts
}

type UnlockIn struct {
	Passkey  json.RawMessage `json:"passkey,omitempty"`
	Code     string          `json:"code,omitempty"`
	Password string          `json:"password,omitempty"`
}

type LockChoice struct {
	// Never is the choice for this browser only.
	Never bool `json:"never"`
}

type LockOptions struct {
	Minutes int    `json:"minutes"` // what the person chose; 0 is never
	Most    int    `json:"most"`    // of this server; 0 is none
	Shows   string `json:"shows"`
	Never   bool   `json:"never"` // in this browser
	// Known is false if this browser cannot be remembered.
	Known bool `json:"known"`
}

func (m *Module) registerLock() {
	a := core.Action{Feature: "IAM-07", Permission: core.SignedIn, Risk: core.View, Programs: core.No}
	act := func(name string) core.Action { x := a; x.Name = name; return x }
	always := func(name string) core.Action { x := act(name); x.WhenLocked, x.Finish = true, true; return x }
	// Locking is written down nowhere: it happens all day. Failed attempts to
	// unlock are recorded below.
	core.Handle(m.k, always("iam.lock"), func(c *core.Ctx, _ empty) (empty, error) {
		if c.Session.Display {
			return empty{}, errLockDisplay
		}
		return empty{}, m.hide(c, c.Session.ID, "person")
	})
	core.Handle(m.k, always("iam.lock.get"), m.lockGet)
	core.Handle(m.k, always("iam.unlock"), m.unlock)
	core.Handle(m.k, act("iam.lock.options"), m.lockOptions)
	never := act("iam.lock.never")
	never.Risk = core.Change
	core.Handle(m.k, never, m.lockNever)
	// A screen on a wall: everything that could change something goes, and
	// nobody has to switch the lock off for it.
	display := act("iam.display.start")
	display.Risk = core.Change
	core.Handle(m.k, display, func(c *core.Ctx, _ empty) (empty, error) {
		if _, err := m.k.Records.Exec(c, `UPDATE iam_session SET display = 1, confirmed_until = '' WHERE id = ? AND state = 'active'`, c.Session.ID); err != nil {
			return empty{}, err
		}
		// Streams were opened with the full rights.
		m.k.LockSession(c.Session.ID)
		return empty{}, nil
	})
	// The page sends this while somebody types or clicks without a wish, at
	// most once a minute, and asks with it how long the session still lives.
	core.Handle(m.k, act("iam.active"), func(c *core.Ctx, _ empty) (Left, error) { return m.left(c) })
}

func (m *Module) lockGet(c *core.Ctx, _ empty) (out LockOut, err error) {
	shows, _ := m.k.Settings.Get(c.Person.ID, lockShows)
	out = LockOut{Locked: c.Session.Locked, Shows: shows.(string), Methods: []string{}}
	if !out.Locked {
		return out, nil
	}
	var state string
	var failed int
	if err := m.k.DB().QueryRowContext(c, `SELECT state, locked_why, failed FROM iam_session WHERE id = ?`, c.Session.ID).Scan(&state, &out.Why, &failed); err != nil {
		return out, err
	}
	if state == "active" {
		out.Why = "idle" // nobody has written it down yet
	}
	out.Left = max(0, wrongChecks-failed)
	if out.Shows != "nothing" {
		out.Name = c.Person.Name
	}
	if out.Shows == "alerts" {
		if a, ok := core.Use[interface {
			OpenFor(context.Context, *core.Person) int
		}](m.k, "alerts"); ok {
			p, err := m.Person(c, c.Person.ID)
			if err != nil {
				return out, err
			}
			n := a.OpenFor(c, p)
			out.Alerts = &n
		}
	}
	methods, keys, _, err := m.ways(c)
	if err != nil {
		return out, err
	}
	out.Methods = append(out.Methods, methods...)
	if len(keys) > 0 {
		out.Passkey, err = m.requestOptions(c.Meta, unlockPurpose(c.Session.ID), keys)
	}
	return out, err
}

func unlockPurpose(session string) string { return "unlock\x00" + session }

// unlock continues the same session, so that everything is where it was.
func (m *Module) unlock(c *core.Ctx, in UnlockIn) (out empty, err error) {
	if !c.Session.Locked {
		return out, nil
	}
	p := proof{in.Passkey, in.Code, in.Password}
	if err := p.check(); err != nil {
		return out, err
	}
	_, _, strong, err := m.ways(c)
	if err != nil {
		return out, err
	}
	if in.Password != "" && strong {
		return out, errUnlockWeak
	}
	if err := m.hide(c, c.Session.ID, "idle"); err != nil { // if only time has locked it
		return out, err
	}
	r, err := m.k.Records.Exec(c, `UPDATE iam_session SET failed = failed + 1 WHERE id = ? AND state = 'locked' AND failed < ?`, c.Session.ID, wrongChecks)
	if err != nil {
		return out, err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return out, m.lockOver(c)
	}
	method, ok, err := m.atKeyboard(c, p, unlockPurpose(c.Session.ID))
	if err != nil { // late is not wrong
		_, _ = m.k.Records.Exec(c, `UPDATE iam_session SET failed = max(0, failed - 1) WHERE id = ?`, c.Session.ID)
		return out, err
	}
	if !ok {
		_ = c.Record("refused", core.Data{"method": method})
		var failed int
		if err := m.k.DB().QueryRowContext(c, `SELECT failed FROM iam_session WHERE id = ?`, c.Session.ID).Scan(&failed); err != nil {
			return out, err
		}
		if failed >= wrongChecks {
			return out, m.lockOver(c)
		}
		return out, errCheck.With("left", wrongChecks-failed)
	}
	r, err = m.k.Records.Exec(c, `UPDATE iam_session SET state = 'active', locked_why = '', failed = 0, active = ?, seen_at = ? WHERE id = ? AND state = 'locked'`,
		m.steady(), core.FormatTime(m.now()), c.Session.ID)
	if err != nil {
		return out, err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return out, fault.SignedOut()
	}
	return out, nil
}

var errUnlockWeak = fault.New(403, "IAM-UNLOCK-STRONG", "Your password alone does not unlock the screen.", "Use your passkey or the code from your app.")

// lockOver ends the session after three failures. The drafts stay in the
// browser and the windows in the records (IAM-07-E2).
func (m *Module) lockOver(c *core.Ctx) error {
	_ = c.Record("refused", core.Data{"ended": true})
	if _, err := m.end(context.WithoutCancel(c), ending{only: c.Session.ID, reason: "locked"}); err != nil {
		return err
	}
	return errLockOver
}

func (m *Module) lockOptions(c *core.Ctx, _ empty) (out LockOptions, err error) {
	minutes, _ := m.k.Settings.Get(c.Person.ID, lockAfter)
	shows, _ := m.k.Settings.Get(c.Person.ID, lockShows)
	out = LockOptions{Minutes: minutes.(int), Most: m.k.Settings.Int(lockMost), Shows: shows.(string)}
	err = m.k.DB().QueryRowContext(c, `SELECT d.never_lock FROM iam_session s JOIN iam_device d ON d.id = s.mark WHERE s.id = ?`, c.Session.ID).Scan(&out.Never)
	if errNoRows(err) {
		return out, nil
	}
	out.Known = err == nil
	return out, err
}

func (m *Module) lockNever(c *core.Ctx, in LockChoice) (empty, error) {
	if in.Never && m.k.Settings.Int(lockMost) > 0 {
		return empty{}, errLockAlways
	}
	r, err := m.k.Records.Exec(c, `UPDATE iam_device SET never_lock = ? WHERE person = ? AND id = (SELECT mark FROM iam_session WHERE id = ?)`, in.Never, c.Person.ID, c.Session.ID)
	if err != nil {
		return empty{}, err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return empty{}, fault.New(409, "IAM-BROWSER-UNKNOWN", "This browser does not keep the mark by which NOVA knows it.", "Allow cookies for this address, sign in again and repeat this.")
	}
	c.Note("never", in.Never)
	return empty{}, nil
}
