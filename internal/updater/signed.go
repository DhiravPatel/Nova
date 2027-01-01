package updater

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Two lists are published, signed with different keys, so that a problem with
// one does not silence the other.
const (
	KindVersions = "nova-versions-v1"
	KindNotices  = "nova-notices-v1"
	// KindCalendar is the calendar of the languages (RUN-05). It is signed with
	// the key of the notices, and people bring it in from a file.
	KindCalendar = "nova-calendar-v1"
)

// Envelope carries a list exactly as it was signed. The kind is part of the
// signed text, so a list can never be taken for one of the other kind.
type Envelope struct {
	Kind       string   `json:"kind"`
	Payload    []byte   `json:"payload"`
	Signatures [][]byte `json:"signatures"`
}

// Head is the common beginning of both lists.
type Head struct {
	Serial  int64     `json:"serial"` // grows with every list
	Created time.Time `json:"created"`
	Expires time.Time `json:"expires"`
	// NewVersionsKey and NewNoticesKey announce the replacement of a key.
	NewVersionsKey string `json:"newVersionsKey,omitempty"`
	NewNoticesKey  string `json:"newNoticesKey,omitempty"`
}

type List struct {
	Head
	Versions []Version `json:"versions"`
	// Ends names channels that will end, and when (UPD-03).
	Ends map[string]time.Time `json:"ends,omitempty"`
}

type Version struct {
	Version        string    `json:"version"`
	Channel        string    `json:"channel"` // stable, long-term, early, nightly
	Date           time.Time `json:"date"`
	Security       bool      `json:"security"`           // closes a hole
	Critical       bool      `json:"critical,omitempty"` // a critical one: not held back by Share
	From           string    `json:"from"`               // smallest version that can be updated directly
	SupportedUntil time.Time `json:"supportedUntil"`
	Share          int       `json:"share"` // percent of servers that are offered it now
	Notes          []Text    `json:"notes"`
	Packages       []Package `json:"packages"`
}

// Text is one sentence of the notes in plain words.
type Text struct {
	Kind   string `json:"kind"` // changed, security, fixed, new
	Module string `json:"module,omitempty"`
	Text   string `json:"text"`
}

type Package struct {
	Format string `json:"format"` // deb or rpm
	Arch   string `json:"arch"`   // amd64 or arm64
	Path   string `json:"path"`   // below the address of the repository
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type Notices struct {
	Head
	Notices []Notice `json:"notices"`
}

// Notice describes a hole in a form that a server can evaluate itself.
type Notice struct {
	ID       string    `json:"id"`
	Date     time.Time `json:"date"`
	Severity string    `json:"severity"` // critical, high, medium, low
	Title    string    `json:"title"`
	Text     string    `json:"text"`
	Before   string    `json:"before"`              // the first version without the hole
	Since    string    `json:"since,omitempty"`     // the first version with it
	Settings []Need    `json:"settings,omitempty"`  // concerned only if one of these fits
	NeedsNet bool      `json:"needsNet,omitempty"`  // only if the server is reachable from outside
	Close    []string  `json:"close,omitempty"`     // modules or features to close until then
	CloseAs  string    `json:"closeName,omitempty"` // their name in a sentence, such as "Previews"
	Fixed    string    `json:"fixed,omitempty"`     // version with the correction, if it exists
}

type Need struct {
	Key    string   `json:"key"`
	Values []string `json:"values"`
}

var (
	ErrSignature = errors.New("the signature is not valid")
	ErrOld       = errors.New("the list is older than one seen before")
	ErrExpired   = errors.New("the list has expired")
)

func signedText(kind string, payload []byte) []byte {
	return append([]byte(kind+"\n"), payload...)
}

// Sign is used by the release tool, never by an installed NOVA.
func Sign(kind string, payload []byte, keys ...ed25519.PrivateKey) Envelope {
	e := Envelope{Kind: kind, Payload: payload}
	for _, k := range keys {
		e.Signatures = append(e.Signatures, ed25519.Sign(k, signedText(kind, payload)))
	}
	return e
}

func ParseKey(s string) (ed25519.PublicKey, error) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("this build has no key for checking updates")
	}
	return b, nil
}

// OpenCalendar reads a signed calendar of the languages.
func OpenCalendar(raw []byte, key ed25519.PublicKey, into any) error {
	return open(KindCalendar, raw, []ed25519.PublicKey{key}, into)
}

// open checks the signature before anything inside is looked at.
func open(kind string, raw []byte, keys []ed25519.PublicKey, into any) error {
	var e Envelope
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&e); err != nil || e.Kind != kind || len(e.Signatures) > 8 {
		return fmt.Errorf("%w: this is no list of the kind %s", ErrSignature, kind)
	}
	ok := slices.ContainsFunc(keys, func(k ed25519.PublicKey) bool {
		return len(k) == ed25519.PublicKeySize && slices.ContainsFunc(e.Signatures, func(s []byte) bool { return ed25519.Verify(k, signedText(kind, e.Payload), s) })
	})
	if !ok {
		return ErrSignature
	}
	// Fields of newer lists are ignored here, so that old versions can read them.
	return json.Unmarshal(e.Payload, into)
}

// Seen is the newest list of a kind that this server has accepted.
type Seen struct {
	Serial  int64     `json:"serial"`
	Created time.Time `json:"created"`
}

func (h Head) check(seen Seen, built, now time.Time) error {
	switch {
	case h.Serial < seen.Serial || h.Created.Before(seen.Created) || h.Created.Before(built):
		return ErrOld
	case h.Created.After(now.Add(24 * time.Hour)):
		return errors.New("the list comes from the future; the server's clock may be wrong")
	case !now.Before(h.Expires):
		return ErrExpired
	}
	return nil
}

func parseVersion(s string) (n [3]int, pre string, ok bool) {
	core, pre, has := strings.Cut(s, "-")
	if has && pre == "" {
		return n, "", false
	}
	p := strings.Split(core, ".")
	if len(p) != 3 {
		return n, "", false
	}
	for i, x := range p {
		v, err := strconv.Atoi(x)
		if err != nil || v < 0 || strconv.Itoa(v) != x {
			return n, "", false
		}
		n[i] = v
	}
	for _, r := range pre {
		if !strings.ContainsRune("0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ.-", r) {
			return n, "", false
		}
	}
	return n, pre, true
}

func ValidVersion(s string) bool { _, _, ok := parseVersion(s); return ok }

// Compare orders two versions as semantic versions do. A text that is no
// version comes before all others.
func Compare(a, b string) int {
	na, pa, oka := parseVersion(a)
	nb, pb, okb := parseVersion(b)
	if !oka || !okb {
		switch {
		case oka == okb:
			return strings.Compare(a, b)
		case okb:
			return -1
		}
		return 1
	}
	if c := slices.Compare(na[:], nb[:]); c != 0 {
		return c
	}
	if pa == pb {
		return 0
	}
	if pa == "" {
		return 1
	}
	if pb == "" {
		return -1
	}
	xa, xb := strings.Split(pa, "."), strings.Split(pb, ".")
	for i := range min(len(xa), len(xb)) {
		ia, ea := strconv.Atoi(xa[i])
		ib, eb := strconv.Atoi(xb[i])
		c := strings.Compare(xa[i], xb[i])
		switch {
		case ea == nil && eb == nil:
			c = ia - ib
		case ea == nil:
			c = -1
		case eb == nil:
			c = 1
		}
		if c != 0 {
			return c
		}
	}
	return len(xa) - len(xb)
}
