package vault

import (
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/chacha20poly1305"
)

// The standard list of 2048 English words (BIP-39, MIT licence): the first four
// letters of each word are enough to recognise it.
//
//go:embed words.txt
var wordText string

var words = strings.Fields(wordText)

var (
	ErrWords = errors.New("vault: these words do not belong together")
	// ErrKey: the words or the password are not the right ones.
	ErrKey = errors.New("vault: this key does not open the copies")
	// ErrDamaged: something is not as it was written.
	ErrDamaged = errors.New("vault: damaged")
	ErrFormat  = errors.New("vault: written by a newer version")
)

// Secret is what people keep outside of the server: twelve words, and a
// password if they chose one.
type Secret struct {
	Entropy  [16]byte
	Password string
}

// NewSecret makes new words.
func NewSecret() (s Secret) {
	_, _ = rand.Read(s.Entropy[:]) // never fails
	return s
}

// Words shows the secret: 128 bits and a checksum of 4 bits, 11 bits a word.
func (s Secret) Words() []string {
	sum := sha256.Sum256(s.Entropy[:])
	b := append(slices.Clone(s.Entropy[:]), sum[0])
	out := make([]string, 12)
	for i := range out {
		n := 0
		for j := i * 11; j < i*11+11; j++ {
			n = n<<1 | int(b[j/8]>>(7-j%8)&1)
		}
		out[i] = words[n]
	}
	return out
}

// ParseWords reads them back, as people type them.
func ParseWords(text string) (s Secret, err error) {
	l := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return r < 'a' || r > 'z' })
	if len(l) != 12 {
		return s, ErrWords
	}
	var b [17]byte
	for i, w := range l {
		n, ok := slices.BinarySearch(words, w)
		if !ok && len(w) >= 4 && n < len(words) && strings.HasPrefix(words[n], w[:4]) {
			ok = strings.HasPrefix(words[n], w) // shortened, never misspelt
		}
		if !ok {
			return s, fmt.Errorf("%w: word %d is not in the list", ErrWords, i+1)
		}
		for j := range 11 {
			if n>>(10-j)&1 == 1 {
				at := i*11 + j
				b[at/8] |= 1 << (7 - at%8)
			}
		}
	}
	copy(s.Entropy[:], b[:16])
	if sum := sha256.Sum256(s.Entropy[:]); sum[0]>>4 != b[16]>>4 {
		return Secret{}, ErrWords
	}
	return s, nil
}

const (
	format    = 1
	argonTime = 3
	argonKB   = 64 << 10
)

// kept is the object keys/<id>.json: the key of the copies, closed with the
// secret of the people.
type kept struct {
	Format   int    `json:"format"`
	ID       string `json:"id"`
	At       string `json:"at"`
	Salt     []byte `json:"salt"`
	Password bool   `json:"password"`
	Time     uint32 `json:"argonTime,omitempty"`
	KB       uint32 `json:"argonKB,omitempty"`
	Closed   []byte `json:"closed"` // nonce and closed key
}

func (s Secret) derive(k kept) (cipher.AEAD, error) {
	in := s.Entropy[:]
	if k.Password {
		if k.Time < 1 || k.Time > 20 || k.KB < 8<<10 || k.KB > 1<<20 {
			return nil, ErrDamaged
		}
		in = append(slices.Clone(in), argon2.IDKey([]byte(s.Password), k.Salt, k.Time, k.KB, 1, 32)...)
	}
	key, err := hkdf.Key(sha256.New, in, k.Salt, "nova copies: key of people", 32)
	if err != nil {
		return nil, err
	}
	return chacha20poly1305.NewX(key)
}

// Keys closes and opens copies.
type Keys struct {
	id     [8]byte
	master [32]byte
	box    cipher.AEAD
	naming []byte
	gear   [256]uint64
}

// NewKeys makes a new key for copies.
func NewKeys() (*Keys, error) {
	var b [40]byte
	_, _ = rand.Read(b[:])
	return KeysFrom(b[:])
}

// KeysFrom restores what Bytes returned.
func KeysFrom(b []byte) (*Keys, error) {
	if len(b) != 40 {
		return nil, ErrDamaged
	}
	k := &Keys{}
	copy(k.id[:], b)
	copy(k.master[:], b[8:])
	part := func(what string, n int) []byte {
		p, err := hkdf.Expand(sha256.New, k.master[:], "nova copies: "+what, n)
		if err != nil {
			panic(err) // only for impossible lengths
		}
		return p
	}
	k.naming = part("names of pieces", 32)
	for i := range k.gear {
		k.gear[i] = binary.LittleEndian.Uint64(part(fmt.Sprintf("dividing %d", i), 8))
	}
	var err error
	k.box, err = chacha20poly1305.NewX(part("contents", 32))
	return k, err
}

// Bytes is the open key, for the sealed records of the server.
func (k *Keys) Bytes() []byte { return append(slices.Clone(k.id[:]), k.master[:]...) }

// ID names the key without telling anything about it.
func (k *Keys) ID() string { return hex.EncodeToString(k.id[:]) }

// KeyName is the object in which the key lies, closed with a Secret.
func KeyName(id string) string { return "keys/" + id + ".json" }

// Close makes the object that lies at every target.
func (k *Keys) Close(s Secret, now time.Time) ([]byte, error) {
	x := kept{Format: format, ID: k.ID(), At: now.UTC().Format(time.RFC3339), Salt: make([]byte, 16), Password: s.Password != ""}
	if x.Password {
		x.Time, x.KB = argonTime, argonKB
	}
	_, _ = rand.Read(x.Salt)
	box, err := s.derive(x)
	if err != nil {
		return nil, err
	}
	x.Closed = shut(box, k.master[:], KeyName(x.ID))
	return json.MarshalIndent(x, "", "  ")
}

// OpenKeys opens such an object. NeedsPassword of the same object tells whether
// a password belongs to it.
func OpenKeys(object []byte, s Secret) (*Keys, error) {
	x, err := parseKept(object)
	if err != nil {
		return nil, err
	}
	box, err := s.derive(x)
	if err != nil {
		return nil, err
	}
	m, err := open(box, x.Closed, KeyName(x.ID))
	if err != nil {
		return nil, ErrKey
	}
	id, _ := hex.DecodeString(x.ID)
	return KeysFrom(append(id, m...))
}

func NeedsPassword(object []byte) (bool, error) {
	x, err := parseKept(object)
	return x.Password, err
}

func parseKept(object []byte) (x kept, err error) {
	if err := json.Unmarshal(object, &x); err != nil {
		return x, ErrDamaged
	}
	if x.Format > format {
		return x, ErrFormat
	}
	if id, err := hex.DecodeString(x.ID); err != nil || len(id) != 8 || len(x.Salt) != 16 {
		return x, ErrDamaged
	}
	return x, nil
}

// shut encrypts with a new random nonce, which comes first. at binds the
// result to its place.
func shut(box cipher.AEAD, value []byte, at string) []byte {
	out := make([]byte, box.NonceSize(), box.NonceSize()+len(value)+box.Overhead())
	_, _ = rand.Read(out)
	return box.Seal(out, out, value, []byte(at))
}

func open(box cipher.AEAD, closed []byte, at string) ([]byte, error) {
	n := box.NonceSize()
	if len(closed) < n+box.Overhead() {
		return nil, ErrDamaged
	}
	v, err := box.Open(nil, closed[:n], closed[n:], []byte(at))
	if err != nil {
		return nil, ErrDamaged
	}
	return v, nil
}

// ID names a piece by its content. Only who has the key can tell which
// content belongs to it.
type ID [16]byte

func (i ID) String() string               { return hex.EncodeToString(i[:]) }
func (i ID) MarshalText() ([]byte, error) { return []byte(i.String()), nil }
func (i *ID) UnmarshalText(b []byte) error {
	x, err := hex.DecodeString(string(b))
	if err != nil || len(x) != len(i) {
		return ErrDamaged
	}
	copy(i[:], x)
	return nil
}

func (k *Keys) name(raw []byte) (id ID) {
	h := hmac.New(sha256.New, k.naming)
	h.Write(raw)
	copy(id[:], h.Sum(nil))
	return id
}
