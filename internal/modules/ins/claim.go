package ins

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/protocol"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/iam"
	"github.com/nova-desktop/nova/internal/modules/prm"
)

const (
	codeGroups = 5 // 20 letters, 98 bits
	codeLife   = 30 * time.Minute
	codeTries  = 5
	sweepEvery = time.Minute
)

type claim struct {
	State     string
	Code      []byte
	Wrong     int
	Created   time.Time
	Expires   time.Time
	Account   string
	Person    string
	Ownership bool
}

type query interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (m *Module) load(ctx context.Context, q query) (c claim, err error) {
	var created, expires string
	err = q.QueryRowContext(ctx, `SELECT state, code, wrong, created_at, expires_at, account, person, ownership FROM ins_claim`).
		Scan(&c.State, &c.Code, &c.Wrong, &created, &expires, &c.Account, &c.Person, &c.Ownership)
	c.Created, c.Expires = core.ParseTime(created), core.ParseTime(expires)
	return c, err
}

// late is also true for a code from the future: then the clock was set back,
// and thirty minutes could last for years.
func (c claim) late() bool {
	now := time.Now()
	return !now.Before(c.Expires) || now.Before(c.Created.Add(-time.Minute))
}

// destroy removes the code. An unclaimed server waits for another one; a
// requested reset stays requested.
func destroy(tx *sql.Tx) error {
	_, err := tx.Exec(`UPDATE ins_claim SET code = NULL, wrong = 0, state = CASE state WHEN 'code-issued' THEN 'unclaimed' ELSE state END WHERE code IS NOT NULL`)
	return err
}

func (m *Module) expire(ctx context.Context) {
	c, err := m.load(ctx, m.k.DB())
	if err == nil && c.Code != nil && c.late() {
		err = m.k.Tx(ctx, func(tx *sql.Tx) error {
			c, err := m.load(ctx, tx)
			if err != nil || c.Code == nil || !c.late() {
				return err
			}
			return destroy(tx)
		})
	}
	if err != nil {
		m.k.Log.Warn("the enrolment code could not be checked", "err", err)
	}
}

// issue stores a new code inside a step of the records. Earlier codes stop.
func issue(tx *sql.Tx, state, account, person string, ownership bool) (code string, until time.Time, err error) {
	code = iam.NewCode(codeGroups)
	h := sha256.Sum256([]byte(iam.TidyCode(code, codeGroups)))
	now := time.Now()
	until = now.Add(codeLife)
	_, err = tx.Exec(`UPDATE ins_claim SET state = ?, code = ?, wrong = 0, created_at = ?, expires_at = ?, account = ?, person = ?, ownership = ?`,
		state, h[:], core.FormatTime(now), core.FormatTime(until), account, person, ownership)
	return code, until, err
}

var (
	errExpired = fault.Spec("INS-05-E1").WithStatus(403)
	errTries   = fault.Spec("INS-05-E2").WithStatus(403)
	errOwned   = fault.Spec("INS-05-E3")
	errUnsafe  = fault.New(403, "INS-UNSAFE", "This address is not encrypted, so the code must not be typed here.", "Open NOVA through the SSH tunnel.")
)

// check compares a code. Every page of the claim sends it again; there is no
// second secret that could be stolen instead.
func (m *Module) check(c *core.Ctx, typed string) (cl claim, err error) {
	if !iam.Safe(c.Meta) {
		return cl, errUnsafe
	}
	tidy := iam.TidyCode(typed, codeGroups)
	if tidy == "" {
		return cl, fault.Invalid("code", "Enter the code with its twenty letters and digits.")
	}
	h := sha256.Sum256([]byte(tidy))
	// The result is decided inside one step, so that parallel attempts are
	// counted one by one; the refusal must not roll the counter back.
	var refuse error
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		refuse = nil
		if cl, err = m.load(c, tx); err != nil {
			return err
		}
		switch {
		case cl.Code == nil && cl.State == "claimed":
			refuse = errOwned
			return nil
		case cl.Code == nil:
			refuse = errExpired
			return nil
		case cl.late():
			refuse = errExpired
			return destroy(tx)
		case subtle.ConstantTimeCompare(h[:], cl.Code) == 1:
			return nil
		}
		if cl.Wrong+1 >= codeTries {
			refuse = errTries
			return destroy(tx)
		}
		refuse = fault.New(403, "INS-CODE-WRONG", "That is not the right code.", "Compare it with the one in the server's SSH session.").With("left", codeTries-cl.Wrong-1).With("field", "code")
		_, err := tx.Exec(`UPDATE ins_claim SET wrong = wrong + 1`)
		return err
	})
	if err != nil {
		return cl, err
	}
	if refuse != nil {
		if refuse == errTries || fault.From(refuse).Code == "INS-CODE-WRONG" { //nolint:errorlint // the exact value
			_ = c.Record("refused", core.Data{"reason": fault.From(refuse).Code})
		}
		return cl, refuse
	}
	return cl, nil
}

type codeIn struct {
	Code string `json:"code"`
}

type InfoOut struct {
	ServerName string    `json:"serverName"`
	HostKeys   []HostKey `json:"hostKeys"`
	CodeWaits  bool      `json:"codeWaits"` // a valid code exists
}

type BeginOut struct {
	Kind        string        `json:"kind"` // claim or reset
	Accounts    []prm.Account `json:"accounts"`
	Account     string        `json:"account"` // suggested
	Name        string        `json:"name"`
	Login       string        `json:"login"`
	Passkeys    bool          `json:"passkeys"`
	Shortest    int           `json:"shortest"` // password
	KeepsPerson bool          `json:"keepsPerson"`
}

type KeyIn struct {
	Code  string `json:"code"`
	Name  string `json:"name"`
	Login string `json:"login"`
}

type KeyOut struct {
	Flow    string                                       `json:"flow"`
	Passkey *protocol.PublicKeyCredentialCreationOptions `json:"passkey"`
}

type FinishIn struct {
	Code    string `json:"code"`
	Name    string `json:"name"`
	Login   string `json:"login"`
	Account string `json:"account"`
	// Either a passkey, with a password for emergencies if wanted ...
	Flow    string          `json:"flow,omitempty"`
	Passkey json.RawMessage `json:"passkey,omitempty"`
	// ... or a password with an app.
	Password string `json:"password,omitempty"`
	App      string `json:"app,omitempty"`
	AppCode  string `json:"appCode,omitempty"`
}

type FinishOut struct {
	RecoveryCodes []string `json:"recoveryCodes"`
	FullControl   []string `json:"fullControl"`
	Password      bool     `json:"password"` // the codes work together with it
}

func (m *Module) registerClaim() {
	act := func(name string) core.Action {
		// The kernel records nothing here: strangers could fill the audit log
		// before there is an owner. Whoever holds the code is recorded below.
		return core.Action{Name: name, Feature: "INS-05", Permission: core.Public, Risk: core.View, Finish: true}
	}
	core.Handle(m.k, act("ins.claim.info"), func(c *core.Ctx, _ struct{}) (out InfoOut, err error) {
		cl, err := m.load(c, m.k.DB())
		if err != nil {
			return out, err
		}
		if cl.State == "claimed" {
			return out, errOwned
		}
		return InfoOut{ServerName: m.iam.Server(c.Meta).Name, HostKeys: hostKeys(), CodeWaits: cl.Code != nil && !cl.late()}, nil
	})
	core.Handle(m.k, act("ins.claim.begin"), m.begin)
	core.Handle(m.k, act("ins.claim.passkey"), m.beginKey)
	core.Handle(m.k, act("ins.claim.app"), m.beginApp)
	core.Handle(m.k, act("ins.claim.finish"), m.finish)
}

// subject is the person who will own the server: a new one, or the one whose
// methods were reset.
func (m *Module) subject(ctx context.Context, cl claim) (iam.Identity, error) {
	if cl.Person == "" {
		return iam.Identity{}, nil
	}
	list, err := m.iam.Owners(ctx)
	if err != nil {
		return iam.Identity{}, err
	}
	for _, o := range list {
		if o.ID == cl.Person {
			return o, nil
		}
	}
	return iam.Identity{}, errors.New("the person of the reset is no longer an Owner")
}

func (m *Module) begin(c *core.Ctx, in codeIn) (out BeginOut, err error) {
	cl, err := m.check(c, in.Code)
	if err != nil {
		return out, err
	}
	who, err := m.subject(c, cl)
	if err != nil {
		return out, err
	}
	p, err := m.prm()
	if err != nil {
		return out, err
	}
	if out.Accounts, err = p.List(c); err != nil {
		return out, err
	}
	out.Kind, out.Account, out.Name, out.Login = "claim", cl.Account, who.Name, who.Login
	if who.ID != "" {
		out.Kind, out.Account, out.KeepsPerson = "reset", who.Account, !cl.Ownership
	}
	if !slices.ContainsFunc(out.Accounts, func(a prm.Account) bool { return a.Name == out.Account }) {
		out.Account = ""
		if len(out.Accounts) == 1 {
			out.Account = out.Accounts[0].Name
		}
	}
	if out.Login == "" {
		out.Login = out.Account
	}
	out.Passkeys = iam.PasskeysPossible(c.Meta)
	out.Shortest = m.k.Settings.Int("iam.shortest-password")
	return out, nil
}

func (m *Module) beginKey(c *core.Ctx, in KeyIn) (out KeyOut, err error) {
	cl, err := m.check(c, in.Code)
	if err != nil {
		return out, err
	}
	who, err := m.subject(c, cl)
	if err != nil {
		return out, err
	}
	name, login, err := names(in.Name, in.Login)
	if err != nil {
		return out, err
	}
	handle := who.Handle
	if handle == nil {
		handle = iam.NewHandle()
	}
	out.Flow, out.Passkey, err = m.iam.BeginKey(c, owner(cl), login, name, handle, nil)
	return out, err
}

// owner binds what was begun to the code that it was begun with.
func owner(cl claim) string { return "claim " + string(cl.Code) }

func names(name, login string) (string, string, error) {
	n, err := iam.TidyName(name)
	if err != nil {
		return "", "", err
	}
	l, err := iam.TidyLogin(login)
	return n, l, err
}

// pendingApps keeps secrets of apps that are being set up. Only somebody with
// the code gets here.
type pendingApps struct {
	mu sync.Mutex
	m  map[string]pendingApp
}

type pendingApp struct {
	owner  string
	secret []byte
	at     time.Time // with the clock that nobody can set
}

func (m *Module) beginApp(c *core.Ctx, in KeyIn) (out iam.AppSetup, err error) {
	cl, err := m.check(c, in.Code)
	if err != nil {
		return out, err
	}
	login, err := iam.TidyLogin(in.Login)
	if err != nil {
		return out, err
	}
	secret, out, err := m.iam.NewAppSecret(c.Meta, login)
	if err != nil {
		return out, err
	}
	out.ID = core.NewID()
	m.apps.mu.Lock()
	defer m.apps.mu.Unlock()
	if m.apps.m == nil {
		m.apps.m = map[string]pendingApp{}
	}
	for k, v := range m.apps.m {
		if time.Since(v.at) > codeLife || v.owner != owner(cl) {
			delete(m.apps.m, k)
		}
	}
	if len(m.apps.m) >= 20 {
		return iam.AppSetup{}, fault.New(429, "INS-TOO-MANY-STARTED", "The set-up was started too often.", "Create a new code on the server.")
	}
	m.apps.m[out.ID] = pendingApp{owner(cl), secret, time.Now()}
	out.ExpiresAt = core.FormatTime(cl.Expires)
	return out, nil
}

func (m *Module) finish(c *core.Ctx, in FinishIn) (out FinishOut, err error) {
	c.Action.Risk = core.Critical // for the audit log
	cl, err := m.check(c, in.Code)
	if err != nil {
		return out, err
	}
	who, err := m.subject(c, cl)
	if err != nil {
		return out, err
	}
	if who.ID != "" && !cl.Ownership {
		in.Name, in.Login = who.Name, who.Login
	}
	o := iam.NewOwner{Person: who.ID, Handle: who.Handle}
	if o.Name, o.Login, err = names(in.Name, in.Login); err != nil {
		return out, err
	}
	p, err := m.prm()
	if err != nil {
		return out, err
	}
	account, err := p.Check(c, in.Account)
	if err != nil {
		return out, err
	}
	if account.UsedBy, err = m.iam.AccountUser(c, m.k.DB(), account.Name, who.ID); err != nil {
		return out, err
	}
	if account.UsedBy != "" {
		return out, iam.AccountTaken(account.UsedBy)
	}
	o.Account, o.Full = account.Name, account.FullControl
	if in.Password != "" {
		if err := m.iam.CheckPassword(in.Password, m.iam.Server(c.Meta).Name, o.Login, o.Name, o.Account); err != nil {
			return out, err
		}
	}
	method := "passkey"
	if len(in.Passkey) == 0 {
		method = "app"
		if in.Password == "" {
			return out, fault.Invalid("password", "Enter a password, or use a passkey.")
		}
		m.apps.mu.Lock()
		a, ok := m.apps.m[in.App]
		m.apps.mu.Unlock()
		if !ok || a.owner != owner(cl) || time.Since(a.at) > codeLife {
			return out, fault.Spec("IAM-03-E2")
		}
		if o.Step, err = m.iam.CheckNewApp(a.secret, in.AppCode); err != nil {
			return out, err
		}
		o.Secret = a.secret
	}
	// Slow work before the last check of the device, because its answer can
	// be used once only.
	if o.Codes, err = m.iam.NewCodes(c); err != nil {
		return out, err
	}
	if in.Password != "" {
		if o.Hash, err = m.iam.HashPassword(c, in.Password); err != nil {
			return out, err
		}
	}
	if method == "passkey" {
		if o.Key, err = m.iam.FinishKey(c, owner(cl), in.Flow, "First passkey", in.Passkey); err != nil {
			return out, err
		}
		if o.Handle = o.Key.Handle; who.ID != "" {
			o.Handle = who.Handle
		}
	} else if o.Handle == nil {
		o.Handle = iam.NewHandle()
	}
	c.Target = core.Object{Kind: "server", Name: m.iam.Server(c.Meta).Name}
	facts := core.Data{"account": o.Account, "method": method, "fullControl": o.Full, "kind": cl.State}
	if err := c.Record("intent", facts); err != nil {
		return out, fault.New(503, "AUDIT", "NOVA cannot write its audit log, so this action was not carried out.", "Free some space on the disk and try again.")
	}
	var id string
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		// Whoever is stored first wins: the code is gone for the second.
		now, err := m.load(c, tx)
		if err != nil {
			return err
		}
		if now.Code == nil || subtle.ConstantTimeCompare(now.Code, cl.Code) != 1 {
			if now.State == "claimed" {
				return errOwned
			}
			return errExpired
		}
		if id, err = m.iam.StoreOwner(tx, o); err != nil {
			return err
		}
		_, err = tx.Exec(`UPDATE ins_claim SET state = 'claimed', code = NULL, wrong = 0, account = '', person = '', ownership = 0, claimed_at = ?`, core.Now())
		return err
	})
	if err != nil {
		_ = c.Record("failed", core.Data{"error": fault.From(err).Code})
		return out, err
	}
	m.apps.mu.Lock()
	clear(m.apps.m)
	m.apps.mu.Unlock()
	person, err := m.iam.SignInOwner(c, id, "claim")
	if person != nil {
		c.Person = person
	}
	if rerr := c.Record("done", facts); rerr != nil {
		m.k.Log.Error("the claim could not be recorded", "err", rerr)
	}
	m.k.Emit("server.claimed", c.Target, core.Data{"person": id, "name": o.Name, "account": o.Account, "fullControl": len(o.Full) > 0, "mode": m.iam.Server(c.Meta).Mode, "kind": cl.State})
	if err != nil {
		// The Owner exists. Only the first session is missing.
		return out, fault.Spec("INS-05-E4")
	}
	return FinishOut{RecoveryCodes: o.Codes.Plain, FullControl: append([]string{}, o.Full...), Password: o.Hash != ""}, nil
}
