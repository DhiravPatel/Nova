package iam

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-webauthn/webauthn/protocol"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/qr"
)

const (
	recoveryGroups = 3
	recoveryCodes  = 10
)

type AccountOut struct {
	Person struct {
		ID          string   `json:"id"`
		Name        string   `json:"name"`
		Login       string   `json:"login"`
		Account     string   `json:"account"`
		FullControl []string `json:"fullControl"`
	} `json:"person"`
	Passkeys []PasskeyOut `json:"passkeys"`
	Apps     []AppOut     `json:"apps"`
	Password struct {
		Set       bool   `json:"set"`
		ChangedAt string `json:"changedAt"`
		Shortest  int    `json:"shortest"`
	} `json:"password"`
	Recovery         RecoveryState `json:"recovery"`
	PasskeysPossible bool          `json:"passkeysPossible"`
	OnlyOwner        bool          `json:"onlyOwner"`
	// Move is set while this person should register at NOVA's new address.
	Move *MoveAsk `json:"move,omitempty"`
}

type PasskeyOut struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Host      string `json:"host"`
	Here      bool   `json:"here"`
	Blocked   bool   `json:"blocked"`
	CreatedAt string `json:"createdAt"`
	UsedAt    string `json:"usedAt"`
}

type AppOut struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	CreatedAt string `json:"createdAt"`
	UsedAt    string `json:"usedAt"`
}

type RecoveryState struct {
	Left  int  `json:"left"`
	Saved bool `json:"saved"`
}

type idIn struct {
	ID string `json:"id"`
}

type nameIn struct {
	Name string `json:"name"`
}

type keyBegun struct {
	Flow    string                                       `json:"flow"`
	Passkey *protocol.PublicKeyCredentialCreationOptions `json:"passkey"`
}

type keyDone struct {
	Flow    string          `json:"flow"`
	Name    string          `json:"name"`
	Passkey json.RawMessage `json:"passkey"`
}

// AppSetup is what a person needs to set up an authenticator app.
type AppSetup struct {
	ID        string   `json:"id"`
	Secret    string   `json:"secret"` // for typing, in groups
	URI       string   `json:"uri"`
	Picture   []string `json:"picture"` // rows of 0 and 1
	ExpiresAt string   `json:"expiresAt"`
}

type appDone struct {
	ID   string `json:"id"`
	Code string `json:"code"`
}

type codesOut struct {
	Codes []string `json:"codes"`
}

type codeIn struct {
	Code string `json:"code"`
}

type passwordSet struct {
	Password  string `json:"password"`
	Repeat    string `json:"repeat"`
	EndOthers *bool  `json:"endOthers"` // yes, if left out
}

type passwordDone struct {
	Ended int `json:"ended"`
}

func (m *Module) registerMethods() {
	own := func(name, feature string, r core.Risk) core.Action {
		// A program never touches the ways in which a person proves who they are.
		return core.Action{Name: name, Feature: feature, Permission: core.SignedIn, Risk: r, Programs: core.No}
	}
	// IAM-R6: every change of a sign-in method needs a fresh check.
	fresh := func(name, feature string) core.Action {
		a := own(name, feature, core.Change)
		a.Fresh = core.Yes
		return a
	}
	core.Handle(m.k, own("iam.account.get", "IAM-06", core.View), m.account)
	core.Handle(m.k, fresh("iam.passkey.begin", "IAM-01"), m.beginOwnKey)
	core.Handle(m.k, fresh("iam.passkey.finish", "IAM-01"), m.finishOwnKey)
	core.Handle(m.k, own("iam.passkey.rename", "IAM-01", core.Change), m.renameKey)
	core.Handle(m.k, fresh("iam.passkey.remove", "IAM-01"), m.removeKey)
	core.Handle(m.k, fresh("iam.app.begin", "IAM-03"), m.beginApp)
	core.Handle(m.k, own("iam.app.finish", "IAM-03", core.Change), m.finishApp)
	core.Handle(m.k, fresh("iam.app.remove", "IAM-03"), m.removeApp)
	core.Handle(m.k, fresh("iam.recovery.create", "IAM-04"), m.newRecovery)
	core.Handle(m.k, own("iam.recovery.saved", "IAM-04", core.Change), m.recoverySaved)
	core.Handle(m.k, fresh("iam.password.set", "IAM-11"), m.setPassword)
	core.Handle(m.k, fresh("iam.password.remove", "IAM-11"), m.removePassword)
}

func (m *Module) recoveryState(ctx context.Context, person string) (r RecoveryState, err error) {
	err = m.k.DB().QueryRowContext(ctx, `SELECT saved, (SELECT count(*) FROM iam_recovery WHERE set_id = s.id AND used_at = '') FROM iam_recovery_set s WHERE person = ?`, person).Scan(&r.Saved, &r.Left)
	if errNoRows(err) {
		err = nil
	}
	return r, err
}

func (m *Module) account(c *core.Ctx, _ empty) (out AccountOut, err error) {
	p, err := m.person(c, m.k.DB(), "i.id = ?", c.Person.ID)
	if err != nil {
		return out, err
	}
	out.Person.ID, out.Person.Name, out.Person.Login, out.Person.Account, out.Person.FullControl = p.ID, p.Name, p.login, p.Account, p.why
	out.Passkeys, out.Apps = []PasskeyOut{}, []AppOut{}
	rows, err := m.k.DB().QueryContext(c, `SELECT id, name, host, blocked, created_at, used_at FROM iam_passkey WHERE person = ? ORDER BY created_at`, p.ID)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var k PasskeyOut
		if err := rows.Scan(&k.ID, &k.Name, &k.Host, &k.Blocked, &k.CreatedAt, &k.UsedAt); err != nil {
			rows.Close()
			return out, err
		}
		k.Here = k.Host == HostOf(c.Meta)
		out.Passkeys = append(out.Passkeys, k)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return out, err
	}
	if rows, err = m.k.DB().QueryContext(c, `SELECT id, name, created_at, used_at FROM iam_totp WHERE person = ? AND active = 1 ORDER BY created_at`, p.ID); err != nil {
		return out, err
	}
	for rows.Next() {
		var a AppOut
		if err := rows.Scan(&a.ID, &a.Name, &a.CreatedAt, &a.UsedAt); err != nil {
			rows.Close()
			return out, err
		}
		out.Apps = append(out.Apps, a)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return out, err
	}
	err = m.k.DB().QueryRowContext(c, `SELECT changed_at FROM iam_password WHERE person = ? AND blocked = 0`, p.ID).Scan(&out.Password.ChangedAt)
	out.Password.Set = err == nil
	if err != nil && !errNoRows(err) {
		return out, err
	}
	out.Password.Shortest = m.k.Settings.Int("iam.shortest-password")
	if out.Recovery, err = m.recoveryState(c, p.ID); err != nil {
		return out, err
	}
	out.PasskeysPossible = PasskeysPossible(c.Meta)
	var owners int
	err = m.k.DB().QueryRowContext(c, `SELECT count(*) FROM iam_owner`).Scan(&owners)
	out.OnlyOwner = owners == 1
	out.Move = m.moveAsk(c, p.ID)
	return out, err
}

func (m *Module) factorChanged(p *core.Person, factor, name, change string) {
	m.tell(p, "identity.factor-changed", personObject(p), core.Data{"factor": factor, "name": name, "change": change})
}

// shortName checks a name that a person gives to one of their methods.
func shortName(field, s, otherwise string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		s = otherwise
	}
	if n := utf8.RuneCountInString(s); n < 1 || n > 40 || !printable(s) {
		return "", fault.Invalid(field, "Enter a name of 1 to 40 characters.")
	}
	return s, nil
}

// printable refuses control characters and marks that turn text around.
func printable(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) })
}

func (m *Module) beginOwnKey(c *core.Ctx, _ empty) (out keyBegun, err error) {
	p, err := m.person(c, m.k.DB(), "i.id = ?", c.Person.ID)
	if err != nil {
		return out, err
	}
	have, err := m.keysOf(c, p.ID, HostOf(c.Meta))
	if err != nil {
		return out, err
	}
	if len(have) >= keysAllowed {
		return out, fault.New(409, "IAM-TOO-MANY-PASSKEYS", "You already have twenty passkeys.", "Remove one that you no longer use.")
	}
	out.Flow, out.Passkey, err = m.BeginKey(c, "session "+c.Session.ID, p.login, p.Name, p.handle, have)
	return out, err
}

func (m *Module) finishOwnKey(c *core.Ctx, in keyDone) (out nameIn, err error) {
	name, err := shortName("name", in.Name, deviceName(c.Meta.Agent))
	if err != nil {
		return out, err
	}
	k, err := m.FinishKey(c, "session "+c.Session.ID, in.Flow, name, in.Passkey)
	if err != nil {
		return out, err
	}
	if err := m.k.Tx(c, func(tx *sql.Tx) error { return m.storeKey(tx, c.Person.ID, k) }); err != nil {
		return out, err
	}
	c.Note("name", name)
	c.Note("host", k.Host)
	m.factorChanged(c.Person, "passkey", name, "added")
	return nameIn{name}, nil
}

func (m *Module) renameKey(c *core.Ctx, in struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}) (out nameIn, err error) {
	name, err := shortName("name", in.Name, "")
	if err != nil {
		return out, err
	}
	r, err := m.k.Records.Exec(c, `UPDATE iam_passkey SET name = ? WHERE id = ? AND person = ?`, name, in.ID, c.Person.ID)
	if err != nil {
		return out, err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return out, fault.NotFound()
	}
	c.Note("name", name)
	return nameIn{name}, nil
}

var errLastMethod = fault.New(409, "IAM-LAST-METHOD", "This is your last strong way to sign in, so it stays.", "Add another passkey or an authenticator app first, then remove this one.")

// strongLeft counts the strong methods inside the same step of the records
// that removes one, so that two removals at once cannot take the last two.
func strongLeft(tx *sql.Tx, person string) (n int, err error) {
	err = tx.QueryRow(`SELECT (SELECT count(*) FROM iam_passkey WHERE person = ?1 AND blocked = 0) + (SELECT count(*) FROM iam_totp WHERE person = ?1 AND active = 1)
	  * EXISTS(SELECT 1 FROM iam_password WHERE person = ?1 AND blocked = 0)`, person).Scan(&n)
	return n, err
}

func (m *Module) removeKey(c *core.Ctx, in idIn) (out nameIn, err error) {
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		if err := tx.QueryRow(`SELECT name FROM iam_passkey WHERE id = ? AND person = ?`, in.ID, c.Person.ID).Scan(&out.Name); err != nil {
			if errNoRows(err) {
				return fault.NotFound()
			}
			return err
		}
		if _, err := tx.Exec(`DELETE FROM iam_passkey WHERE id = ?`, in.ID); err != nil {
			return err
		}
		if n, err := strongLeft(tx, c.Person.ID); err != nil || n == 0 {
			return errors.Join(err, errLastMethod)
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	c.Note("name", out.Name)
	m.factorChanged(c.Person, "passkey", out.Name, "removed")
	return out, nil
}

// NewAppSecret makes the parts that a person needs for an app.
func (m *Module) NewAppSecret(meta core.Meta, login string) (secret []byte, s AppSetup, err error) {
	secret = random(totpSecret)
	s, err = m.appSetup(meta, login, secret)
	return secret, s, err
}

func (m *Module) appSetup(meta core.Meta, login string, secret []byte) (s AppSetup, err error) {
	s = AppSetup{Secret: grouped(b32.EncodeToString(secret)), URI: totpURI(secret, m.Server(meta).Name, login), ExpiresAt: core.FormatTime(m.now().Add(pendingLife))}
	s.Picture, err = qr.Rows(s.URI)
	return s, err
}

func (m *Module) beginApp(c *core.Ctx, in nameIn) (out AppSetup, err error) {
	name, err := shortName("name", in.Name, "Authenticator")
	if err != nil {
		return out, err
	}
	p, err := m.person(c, m.k.DB(), "i.id = ?", c.Person.ID)
	if err != nil {
		return out, err
	}
	secret, out, err := m.NewAppSecret(c.Meta, p.login)
	if err != nil {
		return out, err
	}
	defer clear(secret)
	out.ID = core.NewID()
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		// A new start replaces one that was not finished.
		if _, err := tx.Exec(`DELETE FROM iam_totp WHERE person = ? AND active = 0`, p.ID); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(`SELECT count(*) FROM iam_totp WHERE person = ?`, p.ID).Scan(&n); err != nil {
			return err
		}
		if n >= 5 {
			return fault.New(409, "IAM-TOO-MANY-APPS", "You already have five authenticator apps.", "Remove one that you no longer use.")
		}
		_, err := tx.Exec(`INSERT INTO iam_totp (id,person,name,secret,created_at) VALUES (?,?,?,?,?)`, out.ID, p.ID, name, m.box.Seal(secret, out.ID, p.ID), core.FormatTime(m.now()))
		return err
	})
	c.Note("name", name)
	return out, err
}

// slow compares a refused code with those of the neighbouring minutes. Only
// for a secret that is being set up: during a sign-in it would help guessing.
func slow(secret []byte, code string, now time.Time) *fault.Fault {
	f := fault.Spec("IAM-03-E1")
	if step, ok := totpMatch(secret, code, stepOf(now), 20); ok {
		f = f.With("clockOffsetSeconds", (step-stepOf(now))*totpPeriod)
	}
	return f
}

// CheckNewApp proves that an app was set up correctly. It returns the step
// that was used.
func (m *Module) CheckNewApp(secret []byte, code string) (step int64, err error) {
	digits := tidyDigits(code)
	if digits == "" {
		return 0, fault.Invalid("code", "Enter the six digits from your app.")
	}
	now := m.now()
	step, ok := totpMatch(secret, digits, stepOf(now), 1)
	if !ok {
		return 0, slow(secret, digits, now)
	}
	return step, nil
}

func (m *Module) finishApp(c *core.Ctx, in appDone) (out nameIn, err error) {
	var sealed []byte
	var created string
	err = m.k.DB().QueryRowContext(c, `SELECT name, secret, created_at FROM iam_totp WHERE id = ? AND person = ? AND active = 0`, in.ID, c.Person.ID).Scan(&out.Name, &sealed, &created)
	if errNoRows(err) || err == nil && m.now().Sub(core.ParseTime(created)) > pendingLife {
		return out, fault.Spec("IAM-03-E2")
	}
	if err != nil {
		return out, err
	}
	secret, err := m.box.Open(sealed, in.ID, c.Person.ID)
	if err != nil {
		return out, err
	}
	defer clear(secret)
	step, err := m.CheckNewApp(secret, in.Code)
	if err != nil {
		return out, err
	}
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		r, err := tx.Exec(`UPDATE iam_totp SET active = 1 WHERE id = ? AND person = ? AND active = 0`, in.ID, c.Person.ID)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n != 1 {
			return fault.Spec("IAM-03-E2")
		}
		_, err = burnStep(tx, in.ID, step)
		return err
	})
	if err != nil {
		return out, err
	}
	c.Note("name", out.Name)
	m.factorChanged(c.Person, "app", out.Name, "added")
	return out, nil
}

func (m *Module) removeApp(c *core.Ctx, in idIn) (out nameIn, err error) {
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		if err := tx.QueryRow(`SELECT name FROM iam_totp WHERE id = ? AND person = ? AND active = 1`, in.ID, c.Person.ID).Scan(&out.Name); err != nil {
			if errNoRows(err) {
				return fault.NotFound()
			}
			return err
		}
		if _, err := tx.Exec(`DELETE FROM iam_totp WHERE id = ?`, in.ID); err != nil {
			return err
		}
		if n, err := strongLeft(tx, c.Person.ID); err != nil || n == 0 {
			return errors.Join(err, errLastMethod)
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	c.Note("name", out.Name)
	m.factorChanged(c.Person, "app", out.Name, "removed")
	return out, nil
}

// Codes is a new set of recovery codes with its hashes.
type Codes struct {
	Plain  []string
	salt   []byte
	hashes [][]byte
}

func (m *Module) NewCodes(ctx context.Context) (*Codes, error) {
	s := &Codes{salt: random(saltLen)}
	err := m.hash.do(ctx, func() {
		for range recoveryCodes {
			c := NewCode(recoveryGroups)
			s.Plain = append(s.Plain, c)
			s.hashes = append(s.hashes, recoveryParams.key([]byte(TidyCode(c, recoveryGroups)), s.salt))
		}
	})
	return s, err
}

func (m *Module) storeCodes(tx *sql.Tx, person string, s *Codes) error {
	if _, err := tx.Exec(`DELETE FROM iam_recovery_set WHERE person = ?`, person); err != nil {
		return err
	}
	id := core.NewID()
	if _, err := tx.Exec(`INSERT INTO iam_recovery_set (person,id,salt,created_at) VALUES (?,?,?,?)`, person, id, s.salt, core.FormatTime(m.now())); err != nil {
		return err
	}
	for _, h := range s.hashes {
		if _, err := tx.Exec(`INSERT INTO iam_recovery (set_id, hash) VALUES (?,?)`, id, h); err != nil {
			return err
		}
	}
	return nil
}

func (m *Module) newRecovery(c *core.Ctx, _ empty) (out codesOut, err error) {
	s, err := m.NewCodes(c)
	if err != nil {
		return out, err
	}
	if err := m.k.Tx(c, func(tx *sql.Tx) error { return m.storeCodes(tx, c.Person.ID, s) }); err != nil {
		return out, err
	}
	m.factorChanged(c.Person, "recovery", "", "added")
	return codesOut{s.Plain}, nil
}

// recoverySaved takes one code back as a proof that the list was kept. The
// code is not used up.
func (m *Module) recoverySaved(c *core.Ctx, in codeIn) (out RecoveryState, err error) {
	code := TidyCode(in.Code, recoveryGroups)
	if code == "" {
		return out, fault.Spec("IAM-04-E2")
	}
	var set string
	var salt []byte
	err = m.k.DB().QueryRowContext(c, `SELECT id, salt FROM iam_recovery_set WHERE person = ?`, c.Person.ID).Scan(&set, &salt)
	if errNoRows(err) {
		return out, fault.Spec("IAM-04-E1")
	}
	if err != nil {
		return out, err
	}
	var key []byte
	if err := m.hash.do(c, func() { key = recoveryParams.key([]byte(code), salt) }); err != nil {
		return out, err
	}
	r, err := m.k.Records.Exec(c, `UPDATE iam_recovery_set SET saved = 1 WHERE id = ? AND EXISTS (SELECT 1 FROM iam_recovery WHERE set_id = ? AND hash = ?)`, set, set, key)
	if err != nil {
		return out, err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return out, fault.Spec("IAM-04-E2")
	}
	return m.recoveryState(c, c.Person.ID)
}

// CheckPassword applies the rules for a new password: length, leaks, and
// nothing that everybody here would try first.
func (m *Module) CheckPassword(password string, avoid ...string) error {
	n, least := utf8.RuneCountInString(password), m.k.Settings.Int("iam.shortest-password")
	if n < least || n > 256 || len(password) > longestIn || !utf8.ValidString(password) {
		return fault.Invalid("password", fmt.Sprintf("Enter a password of %d to 256 characters.", least))
	}
	low := strings.ToLower(password)
	for _, a := range avoid {
		// The password may contain the name, but must not be made of it.
		if a = strings.ToLower(strings.TrimSpace(a)); a != "" && strings.Trim(strings.ReplaceAll(low, a, ""), "0123456789 !.-_") == "" {
			return fault.Invalid("password", "Do not use the name of the server or your own name as a password.")
		}
	}
	if simple(password) || m.k.Settings.Bool("iam.leaked-passwords") && leaked(password) {
		return fault.Spec("IAM-11-E1").With("field", "password")
	}
	return nil
}

func (m *Module) setPassword(c *core.Ctx, in passwordSet) (out passwordDone, err error) {
	if in.Password != in.Repeat {
		return out, fault.Spec("IAM-11-E2").With("field", "repeat")
	}
	p, err := m.person(c, m.k.DB(), "i.id = ?", c.Person.ID)
	if err != nil {
		return out, err
	}
	if err := m.CheckPassword(in.Password, m.Server(c.Meta).Name, p.login, p.Name, p.Account); err != nil {
		return out, err
	}
	// A blocked one is compared as well: it never comes back.
	var old string
	if err := m.k.DB().QueryRowContext(c, `SELECT hash FROM iam_password WHERE person = ?`, p.ID).Scan(&old); err != nil && !errNoRows(err) {
		return out, err
	}
	if old != "" {
		same, err := m.hash.check(c, old, in.Password)
		if err != nil {
			return out, err
		}
		if same {
			return out, fault.Invalid("password", "This is the password you already have. Choose a new one.")
		}
	}
	h, err := m.hash.make(c, in.Password)
	if err != nil {
		return out, err
	}
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO iam_password (person,hash,changed_at) VALUES (?,?,?) ON CONFLICT DO UPDATE SET hash = excluded.hash, changed_at = excluded.changed_at, blocked = 0`, p.ID, h, core.FormatTime(m.now())); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE iam_session SET must = '' WHERE id = ?`, c.Session.ID)
		return err
	})
	if err != nil {
		return out, err
	}
	if in.EndOthers == nil || *in.EndOthers {
		if out.Ended, err = m.end(c, ending{person: p.ID, except: c.Session.ID, reason: "password", by: p.ID, byName: p.Name}); err != nil {
			return out, err
		}
		// Browsers that were trusted under the old password are strangers now.
		if _, err := m.k.Records.Exec(c, `DELETE FROM iam_device WHERE person = ? AND token <> ?`, p.ID, digest(c.Meta.Device)); err != nil {
			return out, err
		}
	}
	c.Note("ended", out.Ended)
	m.tell(c.Person, "identity.password-changed", personObject(c.Person), core.Data{"ended": out.Ended})
	return out, nil
}

func (m *Module) removePassword(c *core.Ctx, _ empty) (out empty, err error) {
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		var keys int
		if err := tx.QueryRow(`SELECT count(*) FROM iam_passkey WHERE person = ? AND blocked = 0`, c.Person.ID).Scan(&keys); err != nil {
			return err
		}
		if keys == 0 {
			return fault.New(409, "IAM-LAST-METHOD", "Without a passkey you need your password to sign in.", "Add a passkey first.")
		}
		r, err := tx.Exec(`DELETE FROM iam_password WHERE person = ? AND blocked = 0`, c.Person.ID)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n != 1 {
			return fault.NotFound()
		}
		return nil
	})
	if err == nil {
		m.factorChanged(c.Person, "password", "", "removed")
	}
	return out, err
}
