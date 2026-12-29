package iam

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/netip"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

const challengeLife = 2 * time.Minute

// challenges are random values that a device signs. The server does not store
// the open ones, because strangers could ask for millions. A challenge carries
// its age and a proof (HMAC) that this process made it for this purpose. Only
// one that was signed correctly is remembered until its end, so that it cannot
// be used a second time; that needs a registered passkey and so stays small.
type challenges struct {
	key  []byte
	tick func() time.Duration
	mu   sync.Mutex
	used map[string]time.Duration
}

func newChallenges(tick func() time.Duration) *challenges {
	return &challenges{key: random(32), tick: tick, used: map[string]time.Duration{}}
}

func (s *challenges) proof(b []byte, purpose string) []byte {
	h := hmac.New(sha256.New, s.key)
	// The length keeps the two parts apart, whatever they contain.
	h.Write(binary.BigEndian.AppendUint64(nil, uint64(len(purpose))))
	h.Write([]byte(purpose))
	h.Write(b)
	return h.Sum(nil)
}

// make returns nonce (16), time in ms (8) and proof (32).
func (s *challenges) make(purpose string) []byte {
	b := binary.BigEndian.AppendUint64(random(16), uint64(s.tick().Milliseconds()))
	return append(b, s.proof(b, purpose)...)
}

// valid tells whether the challenge is ours, for this purpose, and in time.
func (s *challenges) valid(c []byte, purpose string) bool {
	if len(c) != 56 || !hmac.Equal(c[24:], s.proof(c[:24], purpose)) {
		return false
	}
	age := s.tick() - time.Duration(binary.BigEndian.Uint64(c[16:24]))*time.Millisecond
	return age >= 0 && age <= challengeLife
}

// use succeeds once for each challenge.
func (s *challenges) use(c []byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.tick()
	for k, end := range s.used {
		if now > end {
			delete(s.used, k)
		}
	}
	if _, dup := s.used[string(c)]; dup {
		return false
	}
	s.used[string(c)] = now + challengeLife + time.Second
	return true
}

// PasskeysPossible: a passkey belongs to a name. A bare number has none.
func PasskeysPossible(meta core.Meta) bool {
	h := HostOf(meta)
	if _, err := netip.ParseAddr(h); err == nil || h == "" {
		return false
	}
	return protocol.ValidateRPID(h) == nil && Safe(meta)
}

func (m *Module) relyingParty(meta core.Meta) (*webauthn.WebAuthn, error) {
	if !PasskeysPossible(meta) {
		return nil, fault.New(409, "IAM-NO-PASSKEYS", "Passkeys need an address with a name, and this one is only a number.", "Open NOVA under localhost instead of 127.0.0.1, or use a password.")
	}
	yes := true
	// Meta.Origin was compared with the address of the request by the Front
	// Door; the answer of the device must name exactly the same.
	return webauthn.New(&webauthn.Config{RPID: HostOf(meta), RPDisplayName: "NOVA " + m.Server(meta).Name, RPOrigins: []string{meta.Origin},
		AttestationPreference:  protocol.PreferNoAttestation,
		AuthenticatorSelection: protocol.AuthenticatorSelection{RequireResidentKey: &yes, ResidentKey: protocol.ResidentKeyRequirementRequired, UserVerification: protocol.VerificationRequired},
		Timeouts:               webauthn.TimeoutsConfig{Login: webauthn.TimeoutConfig{Timeout: challengeLife}, Registration: webauthn.TimeoutConfig{Timeout: challengeLife}}})
}

// holder is a person as the library wants it.
type holder struct {
	handle      []byte
	login, name string
	creds       []webauthn.Credential
}

func (h *holder) WebAuthnID() []byte                         { return h.handle }
func (h *holder) WebAuthnName() string                       { return h.login }
func (h *holder) WebAuthnDisplayName() string                { return h.name }
func (h *holder) WebAuthnCredentials() []webauthn.Credential { return h.creds }

type storedKey struct {
	id, person, name string
	blocked          bool
	cred             webauthn.Credential
}

func (m *Module) keysOf(ctx context.Context, person, host string) ([]storedKey, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id, person, name, blocked, credential, sign_count FROM iam_passkey WHERE person = ? AND host = ? ORDER BY created_at`, person, host)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []storedKey
	for rows.Next() {
		var s storedKey
		var raw string
		var n uint32
		if err := rows.Scan(&s.id, &s.person, &s.name, &s.blocked, &raw, &n); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &s.cred); err != nil {
			return nil, err
		}
		s.cred.Authenticator.SignCount = n
		out = append(out, s)
	}
	return out, rows.Err()
}

// requestOptions asks a device for a signature. creds empty: the device offers
// what it has, and the page learns nothing about who has an account.
func (m *Module) requestOptions(meta core.Meta, purpose string, keys []storedKey) (*protocol.PublicKeyCredentialRequestOptions, error) {
	w, err := m.relyingParty(meta)
	if err != nil {
		return nil, err
	}
	o, _, err := w.BeginDiscoverableLogin(webauthn.WithChallenge(m.keys.make(purpose)))
	if err != nil {
		return nil, err
	}
	for _, k := range keys {
		if !k.blocked {
			o.Response.AllowedCredentials = append(o.Response.AllowedCredentials, k.cred.Descriptor())
		}
	}
	return &o.Response, nil
}

var (
	errNoKey  = fault.Spec("IAM-01-E1").WithStatus(403)
	errLate   = fault.Spec("IAM-01-E2").WithStatus(403)
	errCopied = fault.Spec("IAM-01-E3").WithStatus(403)
)

// verifyKey checks the answer of a device completely: challenge, origin,
// relying party, presence, verification, signature and counter.
func (m *Module) verifyKey(c *core.Ctx, raw json.RawMessage, purpose string) (*person, *storedKey, error) {
	w, err := m.relyingParty(c.Meta)
	if err != nil {
		return nil, nil, err
	}
	if len(raw) > 32<<10 {
		return nil, nil, fault.Invalid("passkey", "The answer of the device is too long.")
	}
	a, err := protocol.ParseCredentialRequestResponseBytes(raw)
	if err != nil {
		return nil, nil, fault.Invalid("passkey", "The answer of the device could not be read.")
	}
	challenge, err := base64.RawURLEncoding.DecodeString(a.Response.CollectedClientData.Challenge)
	if err != nil || !m.keys.valid(challenge, purpose) {
		return nil, nil, errLate
	}
	var p *person
	var key *storedKey
	find := func(rawID, handle []byte) (webauthn.User, error) {
		if p, err = m.person(c, m.k.DB(), "i.handle = ?", handle); err != nil {
			return nil, err
		}
		list, err := m.keysOf(c, p.ID, HostOf(c.Meta))
		if err != nil {
			return nil, err
		}
		h := &holder{handle: p.handle, login: p.login, name: p.Name}
		for i := range list {
			if bytes.Equal(list[i].cred.ID, rawID) {
				key = &list[i]
				h.creds = append(h.creds, list[i].cred)
			}
		}
		return h, nil
	}
	s := webauthn.SessionData{Challenge: base64.RawURLEncoding.EncodeToString(challenge), RelyingPartyID: HostOf(c.Meta), UserVerification: protocol.VerificationRequired}
	_, cred, err := w.ValidatePasskeyLogin(find, s, a)
	if err != nil {
		m.k.Log.Debug("passkey refused", "err", err)
		return nil, nil, errNoKey
	}
	if key == nil || p == nil { // cannot happen after a success
		return nil, nil, errNoKey
	}
	if !m.keys.use(challenge) {
		return nil, nil, errLate
	}
	if key.blocked {
		return p, key, errCopied
	}
	if cred.Authenticator.CloneWarning {
		if _, err := m.k.Records.Exec(c, `UPDATE iam_passkey SET blocked = 1 WHERE id = ?`, key.id); err != nil {
			return nil, nil, err
		}
		m.tell(&p.Person, "identity.factor-changed", personObject(&p.Person), core.Data{"factor": "passkey", "name": key.name, "change": "blocked", "reason": "copied"})
		return p, key, errCopied
	}
	// The condition catches a second sign-in with the same counter that ran at
	// the same moment.
	b, err := json.Marshal(cred)
	if err != nil {
		return nil, nil, err
	}
	r, err := m.k.Records.Exec(c, `UPDATE iam_passkey SET sign_count = ?, credential = ?, used_at = ? WHERE id = ? AND blocked = 0 AND (sign_count < ? OR sign_count = 0)`,
		cred.Authenticator.SignCount, string(b), core.FormatTime(m.now()), key.id, max(cred.Authenticator.SignCount, 1))
	if err != nil {
		return nil, nil, err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return nil, nil, errLate
	}
	return p, key, nil
}

// pendingKeys holds registrations that were begun, a few for each owner.
type pendingKeys struct {
	mu sync.Mutex
	m  map[string]pendingKey
}

type pendingKey struct {
	owner string
	s     webauthn.SessionData
	h     *holder
	until time.Duration
}

const pendingLife = 10 * time.Minute

// BeginKey starts the registration of a passkey. owner is the session or the
// enrolment that will finish it.
func (m *Module) BeginKey(c *core.Ctx, owner, login, name string, handle []byte, have []storedKey) (flow string, o *protocol.PublicKeyCredentialCreationOptions, err error) {
	w, err := m.relyingParty(c.Meta)
	if err != nil {
		return "", nil, err
	}
	h := &holder{handle: handle, login: login, name: name}
	var not []protocol.CredentialDescriptor
	for _, k := range have {
		not = append(not, k.cred.Descriptor())
	}
	cc, s, err := w.BeginRegistration(h, webauthn.WithExclusions(not))
	if err != nil {
		return "", nil, err
	}
	flow = core.NewID()
	now := m.tick()
	m.adding.mu.Lock()
	defer m.adding.mu.Unlock()
	if m.adding.m == nil {
		m.adding.m = map[string]pendingKey{}
	}
	mine := 0
	for k, v := range m.adding.m {
		if now > v.until {
			delete(m.adding.m, k)
		} else if v.owner == owner {
			mine++
		}
	}
	if mine >= 8 || len(m.adding.m) >= 1000 {
		return "", nil, fault.New(429, "IAM-TOO-MANY-STARTED", "Too many passkeys were started and not finished.", "Wait ten minutes and try again.")
	}
	m.adding.m[flow] = pendingKey{owner: owner, s: *s, h: h, until: now + pendingLife}
	return flow, &cc.Response, nil
}

// NewKey is a verified passkey that is not stored yet.
type NewKey struct {
	Name, Host string
	Handle     []byte
	cred       *webauthn.Credential
}

// FinishKey verifies the answer of the device. Each flow works once.
func (m *Module) FinishKey(c *core.Ctx, owner, flow, name string, raw json.RawMessage) (*NewKey, error) {
	w, err := m.relyingParty(c.Meta)
	if err != nil {
		return nil, err
	}
	m.adding.mu.Lock()
	p, ok := m.adding.m[flow]
	if ok && p.owner == owner {
		delete(m.adding.m, flow)
	}
	m.adding.mu.Unlock()
	if !ok || p.owner != owner || m.tick() > p.until {
		return nil, errLate
	}
	if len(raw) > 64<<10 {
		return nil, fault.Invalid("passkey", "The answer of the device is too long.")
	}
	a, err := protocol.ParseCredentialCreationResponseBytes(raw)
	if err != nil {
		return nil, fault.Invalid("passkey", "The answer of the device could not be read.")
	}
	cred, err := w.CreateCredential(p.h, p.s, a)
	if err != nil {
		m.k.Log.Debug("passkey not registered", "err", err)
		return nil, fault.New(409, "IAM-PASSKEY-REFUSED", "The device's answer could not be verified, so no passkey was added.", "Try again, or use another device.")
	}
	return &NewKey{Name: name, Host: HostOf(c.Meta), Handle: p.h.handle, cred: cred}, nil
}

const keysAllowed = 20

func (m *Module) storeKey(tx *sql.Tx, person string, k *NewKey) error {
	var n int
	if err := tx.QueryRow(`SELECT count(*) FROM iam_passkey WHERE person = ?`, person).Scan(&n); err != nil {
		return err
	}
	if n >= keysAllowed {
		return fault.New(409, "IAM-TOO-MANY-PASSKEYS", "You already have twenty passkeys.", "Remove one that you no longer use.")
	}
	var dup int
	if err := tx.QueryRow(`SELECT count(*) FROM iam_passkey WHERE credential_id = ?`, k.cred.ID).Scan(&dup); err != nil {
		return err
	}
	if dup > 0 {
		return fault.New(409, "IAM-PASSKEY-KNOWN", "This device already has a passkey for this server.", "Use it to sign in.")
	}
	b, err := json.Marshal(k.cred)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO iam_passkey (id,person,name,credential_id,host,credential,sign_count,created_at) VALUES (?,?,?,?,?,?,?,?)`,
		core.NewID(), person, k.Name, k.cred.ID, k.Host, string(b), k.cred.Authenticator.SignCount, core.FormatTime(m.now()))
	return err
}

var errNoRows = func(err error) bool { return errors.Is(err, sql.ErrNoRows) }
