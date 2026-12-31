package redact

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
)

// Shortest value that a fingerprint can find. Shorter ones would hide
// ordinary words everywhere.
const MinValue = 6

// Print is the fingerprint of one value: its length, a coarse number for a
// quick look at its first six characters, and a keyed hash of all of it.
type Print struct {
	Kind string `json:"kind"`
	Len  int    `json:"len"`
	Head uint32 `json:"head"`
	Sum  []byte `json:"sum"`
}

// Prints belong to one key. The key is as sensitive as a list of hashed
// passwords: it stays in memory and never reaches a browser or a file.
type Prints struct {
	Key  []byte  `json:"key"`
	List []Print `json:"list"`
}

func NewPrints() *Prints {
	p := &Prints{Key: make([]byte, 40), List: []Print{}}
	if _, err := rand.Read(p.Key); err != nil {
		panic(err)
	}
	return p
}

func (p *Prints) mul() uint64 { return binary.LittleEndian.Uint64(p.Key[32:]) | 1 }

func (p *Prints) sum(s string) []byte {
	m := hmac.New(sha256.New, p.Key[:32])
	m.Write([]byte(s))
	return m.Sum(nil)[:16]
}

const headMask = 1<<48 - 1

// head has 24 bits: enough to skip nearly every place in a text, too few to
// tell the first six characters (48 bits).
func head(mul, x uint64) uint32 { return uint32((x & headMask) * mul >> 40) }

// Add takes the fingerprints of a value and of its usual encodings: base64
// (also in the middle of something longer), hexadecimal, percent signs and
// JSON. The value itself is not kept.
func (p *Prints) Add(kind, v string) {
	if len(v) < MinValue {
		return
	}
	forms := []string{v, hex.EncodeToString([]byte(v)), strings.ToUpper(hex.EncodeToString([]byte(v))), url.QueryEscape(v), url.PathEscape(v)}
	if b, err := json.Marshal(v); err == nil {
		forms = append(forms, string(b[1:len(b)-1]))
	}
	for _, enc := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
		for pad := range 3 {
			// Characters at the edges also depend on the neighbours.
			s := enc.EncodeToString([]byte(strings.Repeat("x", pad) + v))
			from := []int{0, 2, 3}[pad]
			to := len(s)
			if (pad+len(v))%3 != 0 {
				to--
			}
			if s = s[from:to]; len(s) >= 8 {
				forms = append(forms, s)
			}
		}
	}
	slices.Sort(forms)
	for _, f := range slices.Compact(forms) {
		if len(f) >= MinValue {
			p.List = append(p.List, Print{Kind: kind, Len: len(f), Head: head(p.mul(), first(f)), Sum: p.sum(f)})
		}
	}
}

func first(s string) (x uint64) {
	for i := range MinValue {
		x = x<<8 | uint64(s[i])
	}
	return x
}

type set struct {
	Prints
	k    uint64
	bits [1024]uint64
	by   map[uint32][]Print
}

func (p Prints) set() *set {
	if len(p.Key) != 40 || len(p.List) == 0 {
		return nil
	}
	s := &set{Prints: p, k: p.mul(), by: map[uint32][]Print{}}
	for _, x := range p.List {
		if x.Len < MinValue {
			continue
		}
		s.bits[x.Head>>14&1023] |= 1 << (x.Head >> 8 & 63)
		s.by[x.Head] = append(s.by[x.Head], x)
	}
	for _, l := range s.by { // the longest value wins
		slices.SortFunc(l, func(a, b Print) int { return b.Len - a.Len })
	}
	return s
}

func (s *set) find(t string, out []span) []span {
	var x uint64
	skip := 0
	for i := range len(t) {
		x = x<<8 | uint64(t[i])
		if i < MinValue-1 || i < skip {
			continue
		}
		h := head(s.k, x)
		if s.bits[h>>14&1023]&(1<<(h>>8&63)) == 0 {
			continue
		}
		from := i - MinValue + 1
		for _, p := range s.by[h] {
			if from+p.Len <= len(t) && hmac.Equal(s.sum(t[from:from+p.Len]), p.Sum) {
				out = append(out, span{from: from, to: from + p.Len, kind: p.Kind})
				skip = from + p.Len
				break
			}
		}
	}
	return out
}

// Finder looks for the values themselves, without the known forms of keys. It
// returns the kinds that it met in a text.
func (p Prints) Finder() func(text string) []string {
	s := p.set()
	return func(t string) (kinds []string) {
		if s == nil {
			return nil
		}
		for _, x := range s.find(t, nil) {
			if !slices.Contains(kinds, x.kind) {
				kinds = append(kinds, x.kind)
			}
		}
		return kinds
	}
}

// SecretName reports whether a variable or field with this name usually holds
// a secret, for covering its value where names are known.
func SecretName(n string) bool {
	if f := name(n); f != nil {
		return true
	}
	u := strings.ToUpper(n)
	for _, w := range []string{"PASSWORD", "PASSWD", "SECRET", "TOKEN", "APIKEY", "API_KEY", "PRIVATE_KEY", "CREDENTIAL", "ACCESS_KEY", "ENCRYPTION_KEY", "MASTER_KEY"} {
		if strings.Contains(u, w) && !strings.HasSuffix(u, "_FILE") && !strings.HasSuffix(u, "_PATH") {
			return true
		}
	}
	return strings.HasSuffix(u, "_KEY") || strings.HasSuffix(u, "_PASS") || strings.HasSuffix(u, "_PW") || strings.HasSuffix(u, "_DSN") || u == "DATABASE_URL"
}
