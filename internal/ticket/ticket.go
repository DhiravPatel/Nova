// Package ticket issues and checks the permission tickets that Core gives to
// the parts that act. A ticket allows one operation with exactly one set of
// parameters, for one account, once, for ten seconds.
package ticket

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"
)

const Lifetime = 10 * time.Second

// skew tolerates small steps of the clock between issuing and checking.
const skew = 2 * time.Second

type Claims struct {
	Audience string `json:"aud"`
	Op       string `json:"op"`
	Account  string `json:"acc,omitempty"`
	Person   string `json:"sub"`
	Audit    string `json:"aid,omitempty"`
	Hash     string `json:"h"`
	Nonce    string `json:"n"`
	Issued   int64  `json:"iat"`
	Expires  int64  `json:"exp"`
}

var ErrRefused = errors.New("ticket refused")

type Issuer struct {
	key ed25519.PrivateKey
	now func() time.Time
}

func NewIssuer(key ed25519.PrivateKey) *Issuer { return &Issuer{key: key, now: time.Now} }

func hash(params []byte) string {
	h := sha256.Sum256(params)
	return base64.RawURLEncoding.EncodeToString(h[:])
}

// Issue fills in the hash, nonce and times and signs the claims.
func (i *Issuer) Issue(c Claims, params []byte) (string, error) {
	if c.Audience == "" || c.Op == "" {
		return "", errors.New("ticket: audience and operation are required")
	}
	n := make([]byte, 18)
	if _, err := rand.Read(n); err != nil {
		return "", err
	}
	now := i.now()
	c.Nonce = base64.RawURLEncoding.EncodeToString(n)
	c.Hash = hash(params)
	c.Issued, c.Expires = now.UnixMilli(), now.Add(Lifetime).UnixMilli()
	body, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	e := base64.RawURLEncoding
	return e.EncodeToString(body) + "." + e.EncodeToString(ed25519.Sign(i.key, body)), nil
}

type Verifier struct {
	key      ed25519.PublicKey
	audience string
	account  string
	now      func() time.Time

	mu   sync.Mutex
	used map[string]int64
}

// NewVerifier checks tickets for one part. account is empty for parts that do
// not act as a person's account.
func NewVerifier(key ed25519.PublicKey, audience, account string) *Verifier {
	return &Verifier{key: key, audience: audience, account: account, now: time.Now, used: map[string]int64{}}
}

// Verify checks signature, audience, operation, account, parameters and time,
// and then marks the ticket as used. The reason of a refusal is not revealed.
func (v *Verifier) Verify(token, op string, params []byte) (Claims, error) {
	var c Claims
	b, s, ok := strings.Cut(token, ".")
	if !ok || len(token) > 4096 || len(v.key) != ed25519.PublicKeySize {
		return c, ErrRefused
	}
	body, err1 := base64.RawURLEncoding.DecodeString(b)
	sig, err2 := base64.RawURLEncoding.DecodeString(s)
	if err1 != nil || err2 != nil || !ed25519.Verify(v.key, body, sig) {
		return c, ErrRefused
	}
	if err := json.Unmarshal(body, &c); err != nil {
		return Claims{}, ErrRefused
	}
	now := v.now()
	if c.Audience != v.audience || c.Op != op || c.Account != v.account || c.Hash != hash(params) || c.Nonce == "" ||
		now.UnixMilli() >= c.Expires || now.Add(skew).UnixMilli() < c.Issued ||
		c.Expires-c.Issued > Lifetime.Milliseconds() {
		return Claims{}, ErrRefused
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	for n, exp := range v.used {
		if exp < now.UnixMilli() {
			delete(v.used, n)
		}
	}
	if _, again := v.used[c.Nonce]; again {
		return Claims{}, ErrRefused
	}
	v.used[c.Nonce] = c.Expires
	return c, nil
}
