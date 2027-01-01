package iam

import (
	"encoding/json"
	"time"
	"unicode/utf8"

	"github.com/go-webauthn/webauthn/protocol"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

type MeOut struct {
	Person      MePerson  `json:"person"`
	Roles       []string  `json:"roles"`
	Permissions []string  `json:"permissions"`
	Session     MeSession `json:"session"`
	Server      Server    `json:"server"`
	// Must is "password" if nothing else is possible until it is changed.
	Must string `json:"must,omitempty"`
	// Recovery tells whether the reminder of IAM-04 has to be shown.
	Recovery RecoveryState `json:"recovery"`
	// Raised are the raised rights of this session (PRM-08).
	Raised *MeRaised `json:"raised,omitempty"`
	// EndsAt is when the last right of the person ends (PRM-06).
	EndsAt string `json:"endsAt,omitempty"`
}

type MeRaised struct {
	ID     string `json:"id"`
	Since  string `json:"since"`
	Until  string `json:"until"`
	Reason string `json:"reason"`
}

type MePerson struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Account     string `json:"account"`
	FullControl bool   `json:"fullControl"`
}

type MeSession struct {
	ID             string `json:"id"`
	ConfirmedUntil string `json:"confirmedUntil"`
}

type ConfirmOptionsIn struct {
	Action string `json:"action"`
}

type ConfirmOptions struct {
	Methods []string                                    `json:"methods"` // passkey, code, password
	Passkey *protocol.PublicKeyCredentialRequestOptions `json:"passkey,omitempty"`
	// Minutes that one check may cover; 0 means this action only.
	Minutes int `json:"minutes"`
}

type ConfirmIn struct {
	Action   string          `json:"action"`
	Passkey  json.RawMessage `json:"passkey,omitempty"`
	Code     string          `json:"code,omitempty"`
	Password string          `json:"password,omitempty"`
	Once     bool            `json:"once,omitempty"`
}

type ConfirmOut struct {
	ConfirmedUntil string `json:"confirmedUntil"`
}

const wrongChecks = 3

var (
	errCheck    = fault.Spec("IAM-05-E1").WithStatus(403)
	errNoStrong = fault.Spec("IAM-05-E2").WithStatus(403)
	errLocked   = fault.Spec("IAM-05-E3").WithStatus(401)
)

func (m *Module) registerConfirm() {
	signedIn := core.Action{Feature: "IAM-05", Permission: core.SignedIn, Risk: core.View, Finish: true}
	act := func(name string) core.Action { a := signedIn; a.Name = name; return a }
	core.Handle(m.k, act("me.get"), m.me)
	core.Handle(m.k, act("iam.confirm.options"), m.confirmOptions)
	core.Handle(m.k, act("iam.confirm"), m.confirm)
}

func (m *Module) me(c *core.Ctx, _ empty) (out MeOut, err error) {
	p := c.Person
	out = MeOut{Person: MePerson{p.ID, p.Name, p.Account, p.FullControl}, Roles: p.Roles, Permissions: m.k.Permissions(p),
		Session: MeSession{ID: c.Session.ID}, Server: m.Server(c.Meta)}
	if out.Roles == nil {
		out.Roles = []string{}
	}
	if !c.Session.ConfirmedUntil.IsZero() {
		out.Session.ConfirmedUntil = core.FormatTime(c.Session.ConfirmedUntil)
	}
	now := m.now()
	if g := p.Raised(now); g != nil {
		out.Raised = &MeRaised{g.ID, core.FormatTime(g.Since), core.FormatTime(g.Until), g.Reason}
	}
	last := time.Time{}
	for _, g := range p.Rights(now) {
		if g.Session != "" {
			continue
		}
		if g.Until.IsZero() {
			last = time.Time{}
			break
		}
		if g.Until.After(last) {
			last = g.Until
		}
	}
	if !last.IsZero() {
		out.EndsAt = core.FormatTime(last)
	}
	if err := m.k.DB().QueryRowContext(c, `SELECT must FROM iam_session WHERE id = ?`, c.Session.ID).Scan(&out.Must); err != nil {
		return out, err
	}
	out.Recovery, err = m.recoveryState(c, p.ID)
	return out, err
}

// ways lists how a person can prove their presence at this address, and
// whether any strong method exists.
func (m *Module) ways(c *core.Ctx) (methods []string, keys []storedKey, strong bool, err error) {
	person := c.Person.ID
	if PasskeysPossible(c.Meta) {
		all, err := m.keysOf(c, person, HostOf(c.Meta))
		if err != nil {
			return nil, nil, false, err
		}
		for _, k := range all {
			if !k.blocked {
				keys = append(keys, k)
			}
		}
	}
	if len(keys) > 0 {
		methods = append(methods, "passkey")
	}
	var apps, anyKey, pass int
	err = m.k.DB().QueryRowContext(c, `SELECT (SELECT count(*) FROM iam_totp WHERE person = ?1 AND active = 1),
	  (SELECT count(*) FROM iam_passkey WHERE person = ?1 AND blocked = 0), (SELECT count(*) FROM iam_password WHERE person = ?1)`, person).Scan(&apps, &anyKey, &pass)
	if err != nil {
		return nil, nil, false, err
	}
	if apps > 0 {
		methods = append(methods, "code")
	}
	strong = apps+anyKey > 0
	if !strong && pass > 0 {
		methods = append(methods, "password")
	}
	return methods, keys, strong, nil
}

func (m *Module) riskOf(action string) (core.Risk, bool) {
	for _, a := range m.k.Actions() {
		if a.Name == action {
			return a.Risk, a.Permission != core.Public && a.Permission != core.Local
		}
	}
	return 0, false
}

func (m *Module) confirmOptions(c *core.Ctx, in ConfirmOptionsIn) (out ConfirmOptions, err error) {
	risk, ok := m.riskOf(in.Action)
	if !ok {
		return out, fault.Invalid("action", "This action is not known.")
	}
	methods, keys, strong, err := m.ways(c)
	if err != nil {
		return out, err
	}
	if !strong && risk > core.Change || len(methods) == 0 {
		return out, errNoStrong
	}
	out = ConfirmOptions{Methods: methods, Minutes: m.k.Settings.Int("iam.validity-of-an-identity-check")}
	if risk >= core.Critical {
		out.Minutes = 0
	}
	if len(keys) > 0 {
		out.Passkey, err = m.requestOptions(c.Meta, confirmPurpose(c.Session.ID, in.Action), keys)
	}
	return out, err
}

// confirmPurpose binds a challenge to the session and the action, so that a
// signature that was given for one thing is worthless for another.
func confirmPurpose(session, action string) string { return "confirm\x00" + session + "\x00" + action }

func (m *Module) confirm(c *core.Ctx, in ConfirmIn) (out ConfirmOut, err error) {
	risk, ok := m.riskOf(in.Action)
	if !ok {
		return out, fault.Invalid("action", "This action is not known.")
	}
	given := 0
	for _, x := range []bool{len(in.Passkey) > 0, in.Code != "", in.Password != ""} {
		if x {
			given++
		}
	}
	digits := tidyDigits(in.Code)
	switch {
	case given != 1:
		return out, fault.Invalid("method", "Use exactly one method.")
	case in.Code != "" && digits == "":
		return out, fault.Invalid("code", "Enter the six digits from your app.")
	case in.Password != "" && (utf8.RuneCountInString(in.Password) > 256 || len(in.Password) > longestIn):
		return out, fault.Invalid("password", "Enter a password of at most 256 characters.")
	}
	_, _, strong, err := m.ways(c)
	if err != nil {
		return out, err
	}
	if in.Password != "" && (strong || risk > core.Change) || !strong && in.Password == "" {
		return out, errNoStrong
	}
	// The attempt is counted before it is checked. More than three together
	// do not get through either.
	r, err := m.k.Records.Exec(c, `UPDATE iam_session SET failed = failed + 1 WHERE id = ? AND state = 'active' AND failed < ?`, c.Session.ID, wrongChecks)
	if err != nil {
		return out, err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return out, m.lock(c)
	}
	method := ""
	switch {
	case digits != "":
		method = "code"
		ok, err = m.useApp(c, c.Person.ID, digits)
	case in.Password != "":
		method = weak
		var stored string
		if stored, err = m.passwordHash(c, c.Person.ID); err == nil {
			ok, err = m.hash.check(c, stored, in.Password)
		}
	default:
		method = "passkey"
		var p *person
		var verr error
		p, _, verr = m.verifyKey(c, in.Passkey, confirmPurpose(c.Session.ID, in.Action))
		ok = verr == nil && p.ID == c.Person.ID
		if verr == errLate { //nolint:errorlint // the exact value
			// Late is not wrong.
			_, _ = m.k.Records.Exec(c, `UPDATE iam_session SET failed = max(0, failed - 1) WHERE id = ?`, c.Session.ID)
			return out, errLate
		}
	}
	if err != nil {
		_, _ = m.k.Records.Exec(c, `UPDATE iam_session SET failed = max(0, failed - 1) WHERE id = ?`, c.Session.ID)
		return out, err
	}
	d := core.Data{"for": in.Action, "method": method}
	if !ok {
		_ = c.Record("refused", d)
		var failed int
		if err := m.k.DB().QueryRowContext(c, `SELECT failed FROM iam_session WHERE id = ?`, c.Session.ID).Scan(&failed); err != nil {
			return out, err
		}
		if failed >= wrongChecks {
			return out, m.lock(c)
		}
		return out, errCheck.With("left", wrongChecks-failed)
	}
	now := m.now()
	length, once := time.Duration(m.k.Settings.Int("iam.validity-of-an-identity-check"))*time.Minute, in.Once
	if length == 0 || in.Once {
		// Enough time to repeat the wish that is waiting.
		length, once = 2*time.Minute, true
	}
	until := now.Add(length)
	r, err = m.k.Records.Exec(c, `UPDATE iam_session SET failed = 0, confirmed_at = ?, confirmed_until = ?, confirmed_for = ?, confirmed_by = ?, confirmed_once = ?, confirmed_ip = ?
	  WHERE id = ? AND state = 'active'`, core.FormatTime(now), core.FormatTime(until), in.Action, method, once, network(c.Meta.IP).String(), c.Session.ID)
	if err != nil {
		return out, err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return out, fault.SignedOut()
	}
	if err := c.Record("done", d); err != nil {
		return out, err
	}
	m.tell(c.Person, "identity.confirmed", core.Object{Kind: "session", ID: c.Session.ID}, core.Data{"for": in.Action, "class": risk.String(), "method": method})
	return ConfirmOut{core.FormatTime(until)}, nil
}

// lock hides the desktop after three wrong checks. The browser shows the
// sign-in page over the open work; a sign-in continues with a new session.
func (m *Module) lock(c *core.Ctx) error {
	if _, err := m.k.Records.Exec(c, `UPDATE iam_session SET state = 'locked', confirmed_until = '' WHERE id = ? AND state = 'active'`, c.Session.ID); err != nil {
		return err
	}
	m.k.EndSession(c.Session.ID)
	_ = c.Record("refused", core.Data{"locked": true})
	return errLocked
}
