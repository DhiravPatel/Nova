package iam

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"

	"github.com/nova-desktop/nova/internal/fault"
)

// params of Argon2id. 32 MiB and four passes take about a tenth to a quarter
// of a second on a small cloud processor. With two at the same time, guessing
// costs at most 64 MiB, which a machine with 1 GB can spare.
type params struct {
	memory  uint32 // KiB
	passes  uint32
	threads uint8
}

var (
	passwordParams = params{32 << 10, 4, 1}
	// A recovery code has 58 random bits. The hash is slow because the
	// specification wants that for every stored secret, not because the code
	// is weak; ten of them have to be made in one go.
	recoveryParams = params{16 << 10, 2, 1}
)

const (
	hashLen   = 32
	saltLen   = 16
	atOnce    = 2
	inLine    = 16
	longestIn = 1024 // bytes of a password: 256 characters
)

// hasher limits how many slow hashes run at the same time. The others wait in
// a short line; behind that the answer is "busy" at once.
type hasher struct {
	run  chan struct{}
	line chan struct{}
}

func newHasher() *hasher {
	return &hasher{run: make(chan struct{}, atOnce), line: make(chan struct{}, atOnce+inLine)}
}

func busy() *fault.Fault {
	return fault.New(503, "IAM-BUSY", "Too many sign-ins are being checked right now.", "Try again in a few seconds.")
}

func (h *hasher) do(ctx context.Context, fn func()) error {
	select {
	case h.line <- struct{}{}:
		defer func() { <-h.line }()
	default:
		return busy()
	}
	t := time.NewTimer(10 * time.Second)
	defer t.Stop()
	select {
	case h.run <- struct{}{}:
		defer func() { <-h.run }()
	case <-t.C:
		return busy()
	case <-ctx.Done():
		return ctx.Err()
	}
	fn()
	return nil
}

func (p params) key(secret, salt []byte) []byte {
	return argon2.IDKey(secret, salt, p.passes, p.memory, p.threads, hashLen)
}

var b64 = base64.RawStdEncoding

func random(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b) // never fails; the program ends instead
	return b
}

func (h *hasher) make(ctx context.Context, password string) (out string, err error) {
	salt := random(saltLen)
	p := passwordParams
	err = h.do(ctx, func() { out = p.text([]byte(password), salt) })
	return out, err
}

// text is the slow hash in its usual written form.
func (p params) text(secret, salt []byte) string {
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, p.memory, p.passes, p.threads, b64.EncodeToString(salt), b64.EncodeToString(p.key(secret, salt)))
}

// tries lets a key through a few times and then once in six seconds.
type tries struct {
	mu sync.Mutex
	m  map[string]try
}

type try struct {
	left float64
	at   time.Duration
}

const triesAtOnce = 10

func (t *tries) allow(key string, now time.Duration) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.m == nil || len(t.m) > 4096 {
		t.m = map[string]try{}
	}
	x, ok := t.m[key]
	if !ok {
		x = try{triesAtOnce, now}
	}
	x.left = min(triesAtOnce, x.left+(now-x.at).Seconds()/6)
	x.at = now
	ok = x.left >= 1
	if ok {
		x.left--
	}
	t.m[key] = x
	return ok
}

var errHash = errors.New("stored password hash is damaged")

func parseHash(s string) (p params, salt, key []byte, err error) {
	f := strings.Split(s, "$")
	if len(f) != 6 || f[0] != "" || f[1] != "argon2id" || f[2] != fmt.Sprintf("v=%d", argon2.Version) {
		return p, nil, nil, errHash
	}
	if _, err := fmt.Sscanf(f[3], "m=%d,t=%d,p=%d", &p.memory, &p.passes, &p.threads); err != nil {
		return p, nil, nil, errHash
	}
	salt, err1 := b64.DecodeString(f[4])
	key, err2 := b64.DecodeString(f[5])
	if err1 != nil || err2 != nil || len(salt) < 8 || len(key) != hashLen || p.memory < 1024 || p.memory > 256<<10 || p.passes < 1 || p.passes > 16 || p.threads < 1 || p.threads > 4 {
		return p, nil, nil, errHash
	}
	return p, salt, key, nil
}

// dummy costs the same as a real hash and matches nothing.
var dummySalt, dummyKey = random(saltLen), random(hashLen)

// check compares a password with a stored hash. An empty hash, for an unknown
// name or a person without a password, costs the same and never matches.
func (h *hasher) check(ctx context.Context, stored, password string) (ok bool, err error) {
	p, salt, key := passwordParams, dummySalt, dummyKey
	if stored != "" {
		if p, salt, key, err = parseHash(stored); err != nil {
			return false, err
		}
	}
	err = h.do(ctx, func() { ok = subtle.ConstantTimeCompare(p.key([]byte(password), salt), key) == 1 })
	return ok && stored != "", err
}

// stale reports a hash with other parameters than today's.
func stale(stored string) bool {
	p, _, _, err := parseHash(stored)
	return err == nil && p != passwordParams
}
