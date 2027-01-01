package iam

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-webauthn/webauthn/protocol"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

type empty struct{}

type PasskeyIn struct {
	Passkey json.RawMessage `json:"passkey"`
	Stay    bool            `json:"stay"`
}

type PasswordIn struct {
	Login    string `json:"login"`
	Password string `json:"password"`
	Stay     bool   `json:"stay"`
}

type SecondIn struct {
	Ticket string `json:"ticket"`
	Kind   string `json:"kind"` // app or recovery
	Code   string `json:"code"`
	Stay   bool   `json:"stay"`
}

type SignInOut struct {
	Done bool `json:"done"`
	// Need is "second-factor" if the password was right and something is
	// still missing.
	Need    string   `json:"need,omitempty"`
	Ticket  string   `json:"ticket,omitempty"`
	Methods []string `json:"methods,omitempty"`
	// Must is "password" if the password has to be changed first.
	Must         string `json:"must,omitempty"`
	RecoveryLeft *int   `json:"recoveryLeft,omitempty"`
	// News are sign-ins on new devices that the person has not answered yet.
	News []News `json:"news,omitempty"`
	// Move is set if the person should register at NOVA's new address.
	Move *MoveAsk `json:"move,omitempty"`
}

var (
	errWrong     = fault.Spec("IAM-02-E1").WithStatus(403)
	errCode      = fault.Spec("IAM-02-E2").WithStatus(403)
	errSuspended = fault.Spec("IAM-02-E3").WithStatus(403)
	errUseKey    = fault.New(403, "IAM-SECOND-FACTOR", "Your account has a passkey, so the password alone is not enough.", "Sign in with the passkey, at an address where it works.")
	errTicket    = fault.New(403, "IAM-START-AGAIN", "That took too long, so the sign-in starts again.", "Enter your name and password again.")
	errAlarm     = fault.New(403, "IAM-SECOND-FACTOR", "Everyone was signed out, and until that is over a password alone is not enough.", "Ask an Owner of this server.")
	errNoSecond  = fault.New(403, "IAM-SECOND-FACTOR", "This address needs a second factor, and your account has none.", "Sign in through the SSH tunnel and set up an authenticator app or a passkey.")
)

func (m *Module) registerSignIn() {
	// The kernel does not record these itself: strangers could fill the audit
	// log. Attempts that reach the check are recorded below.
	pub := func(name, feature string) core.Action {
		return core.Action{Name: name, Feature: feature, Permission: core.Public, Risk: core.View, Finish: true}
	}
	core.Handle(m.k, pub("iam.passkey.challenge", "IAM-01"), func(c *core.Ctx, _ empty) (*protocol.PublicKeyCredentialRequestOptions, error) {
		return m.requestOptions(c.Meta, "sign-in", nil)
	})
	core.Handle(m.k, pub("iam.passkey.sign-in", "IAM-01"), m.signInPasskey)
	core.Handle(m.k, pub("iam.password.sign-in", "IAM-02"), m.signInPassword)
	core.Handle(m.k, pub("iam.second-factor", "IAM-02"), m.signInSecond)
}

func (m *Module) signInPasskey(c *core.Ctx, in PasskeyIn) (out SignInOut, err error) {
	if !Safe(c.Meta) {
		return out, errUnsafe
	}
	// A signature cannot be guessed, so there is no pause that somebody could
	// use to lock the real person out.
	p, key, err := m.verifyKey(c, in.Passkey, "sign-in")
	if err != nil {
		if p != nil {
			m.refused(c, p, "passkey", "copied", 1)
		}
		return out, err
	}
	if p.State != "active" {
		m.refused(c, p, "passkey", "suspended", 1)
		return out, errSuspended
	}
	return m.welcome(c, p, opening{method: "passkey", stay: in.Stay, factor: key.id})
}

// welcome opens the session and records it.
func (m *Module) welcome(c *core.Ctx, p *person, o opening) (SignInOut, error) {
	notice, strong, err := m.unusual(c, &p.Person, c.Meta)
	if err != nil {
		m.k.Log.Error("a sign-in could not be compared with earlier ones", "err", err)
	}
	id, err := m.open(c, &p.Person, o)
	if err != nil {
		return SignInOut{}, err
	}
	m.record(c, p, "done", core.Data{"method": o.method, "stay": o.stay})
	if notice {
		m.announce(c, &p.Person, News{session: id, factor: o.factor, Method: o.method, Strong: strong, Device: deviceName(c.Meta.Agent), IP: ipText(c.Meta.IP), Mode: mode(c.Meta)})
	}
	return SignInOut{Done: true, Must: o.must, News: m.unanswered(c, p.ID, id), Move: m.moveAsk(c, p.ID)}, nil
}

func (m *Module) record(c *core.Ctx, p *person, phase string, d core.Data) {
	if p != nil {
		c.Person = &p.Person
	}
	d["browser"], d["mode"] = deviceName(c.Meta.Agent), mode(c.Meta)
	if err := c.Record(phase, d); err != nil {
		m.k.Log.Error("a sign-in could not be recorded", "err", err)
	}
	if phase != "done" {
		c.Person = nil
	}
}

func (m *Module) refused(c *core.Ctx, p *person, method, reason string, failures int) {
	// The typed name is not recorded: people type passwords there by mistake.
	m.record(c, p, "refused", core.Data{"method": method, "reason": reason})
	d := core.Data{"reason": reason, "method": method, "ip": ipText(c.Meta.IP), "mode": mode(c.Meta), "failures": failures}
	o := core.Object{Kind: "sign-in"}
	if p != nil {
		o = personObject(&p.Person)
	}
	m.k.Emit("session.refused", o, d)
}

func tidyLogin(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

func waiting(d time.Duration) *fault.Fault {
	return fault.New(429, "IAM-WAIT", "Too many wrong attempts, so the next one has to wait.", "Wait a moment, or use a passkey or a browser in which you have signed in before.").
		With("retryAfterMs", d.Milliseconds()+1)
}

func blockedFor(d time.Duration) *fault.Fault {
	f := fault.Spec("IAM-09-E1").WithStatus(429).With("retryAfterMs", d.Milliseconds()+1)
	f.Message = strings.Replace(f.Message, "48 minutes", minutes(d), 1)
	return f
}

// open an attempt: the block of a network and the pause come before any work.
func (m *Module) attempt(c *core.Ctx, login string, p *person) (*attempt, error) {
	w := who{login: login, net: network(c.Meta.IP), public: Public(c.Meta)}
	id := ""
	if p != nil {
		id = p.ID
	}
	w.person = id
	w.device = m.deviceOf(c, c.Meta.Device, id)
	if w.public && w.device == "" {
		if left := m.blocked(c, w.net); left > 0 {
			return nil, blockedFor(left)
		}
	}
	a, wait := m.guard.begin(w)
	if a == nil {
		return nil, waiting(wait)
	}
	return a, nil
}

// lost counts a wrong attempt and draws the consequences.
func (m *Module) lost(c *core.Ctx, a *attempt, p *person, method, reason string) {
	v := a.failed()
	m.refused(c, p, method, reason, v.failures)
	if v.forgetDevice {
		m.forgetDevice(c, a.w.device)
	}
	if v.block {
		m.block(c, a.w.net, v.targets, v.failures)
	}
	if v.attack {
		d := core.Data{"pattern": "one-account", "networks": 0, "mode": mode(c.Meta), "accounts": []string{}}
		if p != nil {
			d["accounts"] = []string{p.Name}
		}
		m.k.Emit("signin.attack-detected", core.Object{Kind: "sign-in"}, d)
	}
}

func (m *Module) forgetDevice(ctx context.Context, id string) {
	if _, err := m.k.Records.Exec(ctx, `DELETE FROM iam_device WHERE id = ?`, id); err != nil {
		m.k.Log.Warn("a browser could not be forgotten", "err", err)
		return
	}
	m.guard.forgetDevice(id)
}

func (m *Module) signInPassword(c *core.Ctx, in PasswordIn) (out SignInOut, err error) {
	if !Safe(c.Meta) {
		return out, errUnsafe
	}
	login := tidyLogin(in.Login)
	if login == "" || len(login) > 256 {
		return out, fault.Invalid("login", "Enter your user name.")
	}
	if in.Password == "" || utf8.RuneCountInString(in.Password) > 256 || len(in.Password) > longestIn {
		return out, fault.Invalid("password", "Enter a password of at most 256 characters.")
	}
	// The same questions are asked for a name that does not exist.
	p, err := m.person(c, m.k.DB(), "i.login = ?", login)
	if err != nil && !errNoRows(err) {
		return out, err
	}
	id := ""
	if p != nil {
		id = p.ID
	}
	stored, err := m.passwordHash(c, id)
	if err != nil {
		return out, err
	}
	a, err := m.attempt(c, login, p)
	if err != nil {
		return out, err
	}
	defer a.release()
	ok, err := m.hash.check(c, stored, in.Password)
	if err != nil {
		return out, err
	}
	if !ok || p == nil {
		m.lost(c, a, p, "password", "credentials")
		return out, errWrong
	}
	if p.State != "active" {
		m.refused(c, p, "password", "suspended", 1)
		return out, errSuspended
	}
	must := ""
	if m.k.Settings.Bool("iam.leaked-passwords") && leaked(in.Password) {
		must = "password"
	}
	methods, any, err := m.seconds(c, p.ID)
	if err != nil {
		return out, err
	}
	if len(methods) > 0 {
		t := m.newTicket(c.Meta, p.ID, stored, must)
		return SignInOut{Need: "second-factor", Ticket: t, Methods: methods}, nil
	}
	alarm, err := m.needsSecond(c, p)
	if err != nil {
		return out, err
	}
	if any || alarm || Public(c.Meta) || m.k.Settings.String("iam.second-factor") == "everywhere" {
		// A password alone is not enough here, or the person has something
		// stronger that cannot be used on this page.
		m.refused(c, p, "password", "second-factor", 1)
		if any {
			return out, errUseKey
		}
		if alarm {
			return out, errAlarm
		}
		return out, errNoSecond
	}
	if stale(stored) {
		m.renewHash(c, p.ID, stored, in.Password)
	}
	a.succeeded()
	return m.welcome(c, p, opening{method: "password", stay: in.Stay, must: must})
}

func (m *Module) passwordHash(ctx context.Context, person string) (hash string, err error) {
	err = m.k.DB().QueryRowContext(ctx, `SELECT hash FROM iam_password WHERE person = ? AND blocked = 0`, person).Scan(&hash)
	if errNoRows(err) {
		err = nil
	}
	return hash, err
}

func (m *Module) renewHash(ctx context.Context, person, old, password string) {
	h, err := m.hash.make(ctx, password)
	if err == nil {
		_, err = m.k.Records.Exec(ctx, `UPDATE iam_password SET hash = ? WHERE person = ? AND hash = ?`, h, person, old)
	}
	if err != nil {
		m.k.Log.Warn("a password hash was not renewed", "err", err)
	}
}

// seconds lists what can follow the password. any is true if the person has a
// strong method at all.
func (m *Module) seconds(ctx context.Context, person string) (methods []string, any bool, err error) {
	var apps, codes, keys int
	err = m.k.DB().QueryRowContext(ctx, `SELECT
	  (SELECT count(*) FROM iam_totp WHERE person = ?1 AND active = 1),
	  (SELECT count(*) FROM iam_recovery r JOIN iam_recovery_set s ON s.id = r.set_id WHERE s.person = ?1 AND r.used_at = ''),
	  (SELECT count(*) FROM iam_passkey WHERE person = ?1 AND blocked = 0)`, person).Scan(&apps, &codes, &keys)
	if apps > 0 {
		methods = append(methods, "app")
	}
	if codes > 0 && apps+keys > 0 {
		methods = append(methods, "recovery")
	}
	return methods, apps+keys > 0, err
}

const ticketLife = 5 * time.Minute

type halfway struct {
	Person string `json:"p"`
	Mark   string `json:"h"` // of the password hash: a changed password ends it
	Host   string `json:"o"`
	Must   string `json:"m"`
	At     int64  `json:"t"`
}

// newTicket says that the password was right. It is not a secret of the
// server's records but a signed note, useless after five minutes, after a
// change of the password and after a restart.
func (m *Module) newTicket(meta core.Meta, person, hash, must string) string {
	b, _ := json.Marshal(halfway{person, b64.EncodeToString(digest(hash)), HostOf(meta), must, m.tick().Milliseconds()})
	return b64.EncodeToString(b) + "." + b64.EncodeToString(m.keys.proof(b, "second-factor"))
}

func (m *Module) openTicket(meta core.Meta, t string) (h halfway, ok bool) {
	x, y, _ := strings.Cut(t, ".")
	b, err1 := b64.DecodeString(x)
	mac, err2 := b64.DecodeString(y)
	if len(t) > 1000 || errors.Join(err1, err2) != nil || subtle.ConstantTimeCompare(mac, m.keys.proof(b, "second-factor")) != 1 || json.Unmarshal(b, &h) != nil {
		return h, false
	}
	age := m.tick() - time.Duration(h.At)*time.Millisecond
	return h, h.Host == HostOf(meta) && age >= 0 && age <= ticketLife
}

func (m *Module) signInSecond(c *core.Ctx, in SecondIn) (out SignInOut, err error) {
	if !Safe(c.Meta) {
		return out, errUnsafe
	}
	h, ok := m.openTicket(c.Meta, in.Ticket)
	if !ok {
		return out, errTicket
	}
	p, err := m.person(c, m.k.DB(), "i.id = ?", h.Person)
	if err != nil {
		return out, err
	}
	stored, err := m.passwordHash(c, p.ID)
	if err != nil {
		return out, err
	}
	if b64.EncodeToString(digest(stored)) != h.Mark {
		return out, errTicket
	}
	digits, code := "", ""
	switch in.Kind {
	case "app":
		if digits = tidyDigits(in.Code); digits == "" {
			return out, fault.Invalid("code", "Enter the six digits from your app.")
		}
	case "recovery":
		if code = TidyCode(in.Code, recoveryGroups); code == "" {
			return out, fault.Invalid("code", "Enter a recovery code with twelve letters and digits.")
		}
	default:
		return out, fault.Invalid("kind", "Choose the authenticator app or a recovery code.")
	}
	a, err := m.attempt(c, p.login, p)
	if err != nil {
		return out, err
	}
	defer a.release()
	left := -1
	if digits != "" {
		ok, err = m.useApp(c, p.ID, digits)
	} else {
		ok, left, err = m.useRecovery(c, p.ID, code)
	}
	if err != nil {
		return out, err
	}
	if !ok {
		m.lost(c, a, p, in.Kind, "code")
		return out, errCode
	}
	if p.State != "active" {
		m.refused(c, p, in.Kind, "suspended", 1)
		return out, errSuspended
	}
	a.succeeded()
	factor := ""
	if in.Kind == "app" {
		// The one whose code was used a moment ago.
		if err := m.k.DB().QueryRowContext(c, `SELECT id FROM iam_totp WHERE person = ? AND active = 1 ORDER BY used_at DESC LIMIT 1`, p.ID).Scan(&factor); err != nil && !errNoRows(err) {
			return out, err
		}
	}
	if out, err = m.welcome(c, p, opening{method: in.Kind, stay: in.Stay, must: h.Must, factor: factor}); err == nil && left >= 0 {
		out.RecoveryLeft = &left
		m.tell(&p.Person, "identity.recovery-used", personObject(&p.Person), core.Data{"left": left, "ip": ipText(c.Meta.IP), "mode": mode(c.Meta)})
	}
	return out, err
}

// useApp accepts a code of any app of the person, each one once. The key of
// the table decides between two that arrive together.
func (m *Module) useApp(ctx context.Context, person, digits string) (bool, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id, secret FROM iam_totp WHERE person = ? AND active = 1`, person)
	if err != nil {
		return false, err
	}
	type app struct {
		id     string
		secret []byte
	}
	var apps []app
	for rows.Next() {
		var a app
		if err := rows.Scan(&a.id, &a.secret); err != nil {
			rows.Close()
			return false, err
		}
		apps = append(apps, a)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return false, err
	}
	now := m.now()
	for _, a := range apps {
		secret, err := m.box.Open(a.secret, a.id, person)
		if err != nil {
			m.k.Log.Error("the secret of an authenticator app cannot be opened", "app", a.id)
			continue
		}
		step, ok := totpMatch(secret, digits, stepOf(now), 1)
		clear(secret)
		if !ok {
			continue
		}
		used := false
		err = m.k.Tx(ctx, func(tx *sql.Tx) error {
			used, err = burnStep(tx, a.id, step)
			if err == nil && used {
				_, err = tx.Exec(`UPDATE iam_totp SET used_at = ? WHERE id = ?`, core.FormatTime(now), a.id)
			}
			return err
		})
		if err != nil || used {
			return used, err
		}
	}
	return false, nil
}

const stepsKept = 100

// burnStep notes the use of a code. It remembers codes by number and not by
// time, so that a clock that was set back does not make old codes new.
func burnStep(tx *sql.Tx, factor string, step int64) (fresh bool, err error) {
	r, err := tx.Exec(`INSERT INTO iam_totp_used (factor, step, nr) SELECT ?1, ?2, coalesce(max(nr), 0) + 1 FROM iam_totp_used WHERE factor = ?1 ON CONFLICT DO NOTHING`, factor, step)
	if err != nil {
		return false, err
	}
	if n, err := r.RowsAffected(); err != nil || n != 1 {
		return false, err
	}
	_, err = tx.Exec(`DELETE FROM iam_totp_used WHERE factor = ?1 AND nr <= (SELECT max(nr) FROM iam_totp_used WHERE factor = ?1) - ?2`, factor, stepsKept)
	return true, err
}

// useRecovery crosses a code off. One slow hash covers all codes of the set.
func (m *Module) useRecovery(ctx context.Context, person, code string) (ok bool, left int, err error) {
	var set string
	var salt []byte
	err = m.k.DB().QueryRowContext(ctx, `SELECT id, salt FROM iam_recovery_set WHERE person = ?`, person).Scan(&set, &salt)
	if errNoRows(err) {
		return false, 0, nil
	}
	if err != nil {
		return false, 0, err
	}
	var key []byte
	if err := m.hash.do(ctx, func() { key = recoveryParams.key([]byte(code), salt) }); err != nil {
		return false, 0, err
	}
	err = m.k.Tx(ctx, func(tx *sql.Tx) error {
		r, err := tx.Exec(`UPDATE iam_recovery SET used_at = ? WHERE set_id = ? AND hash = ? AND used_at = ''`, core.FormatTime(m.now()), set, key)
		if err != nil {
			return err
		}
		n, err := r.RowsAffected()
		if err != nil {
			return err
		}
		ok = n == 1
		return tx.QueryRow(`SELECT count(*) FROM iam_recovery WHERE set_id = ? AND used_at = ''`, set).Scan(&left)
	})
	return ok, left, err
}
