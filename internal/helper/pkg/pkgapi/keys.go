package pkgapi

import (
	"bytes"
	"crypto/sha1" //nolint:gosec // the fingerprint of OpenPGP is defined with it
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
)

// MostKey is the largest key file that is looked at.
const MostKey = 1 << 20

// armor are the lines around a key in text form.
const armor = "-----BEGIN PGP PUBLIC KEY BLOCK-----"

// Dearmor returns the key in its short form, whether it was given as text or not.
func Dearmor(b []byte) ([]byte, error) {
	if !bytes.Contains(b, []byte(armor)) {
		return b, nil
	}
	var out []byte
	rest := string(b)
	for {
		_, after, ok := strings.Cut(rest, armor)
		if !ok {
			return out, nil
		}
		body, next, ok := strings.Cut(after, "-----END PGP PUBLIC KEY BLOCK-----")
		if !ok {
			return nil, badKey("The end of the key is missing.")
		}
		rest = next
		var sb strings.Builder
		head := true
		for l := range strings.Lines(body) {
			l = strings.TrimSpace(l)
			switch {
			case l == "" || l == ".":
				if sb.Len() > 0 {
					head = false
				}
			case head && strings.Contains(l, ": "): // Version, Comment
			case strings.HasPrefix(l, "=") && len(l) == 5: // the sum
			default:
				head = false
				sb.WriteString(l)
			}
		}
		k, err := base64.StdEncoding.DecodeString(sb.String())
		if err != nil {
			return nil, badKey("The text of the key is damaged.")
		}
		out = append(out, k...)
	}
}

func badKey(why string) *fault.Fault {
	return fault.New(422, "PKG-KEY", "This is not a usable public key. "+why, "Copy the whole key from the page of the publisher, with its first and last line.").With("field", "key")
}

type packet struct {
	tag  byte
	body []byte
}

func packets(b []byte) ([]packet, error) {
	var out []packet
	for len(b) > 0 {
		h := b[0]
		if h&0x80 == 0 || len(b) < 2 {
			return nil, badKey("It has another form.")
		}
		b = b[1:]
		var tag byte
		n := -1
		if h&0x40 != 0 { // new form
			tag = h & 0x3f
			switch {
			case b[0] < 192:
				n, b = int(b[0]), b[1:]
			case b[0] < 224 && len(b) >= 2:
				n, b = (int(b[0])-192)<<8+int(b[1])+192, b[2:]
			case b[0] == 255 && len(b) >= 5:
				n, b = int(binary.BigEndian.Uint32(b[1:])), b[5:]
			}
		} else {
			tag = h >> 2 & 0x0f
			switch size := 1 << (h & 3); {
			case size == 8 || len(b) < size:
			default:
				n = 0
				for range size {
					n, b = n<<8|int(b[0]), b[1:]
				}
			}
		}
		if n < 0 || n > len(b) {
			return nil, badKey("A part of it is missing.")
		}
		out = append(out, packet{tag, b[:n]})
		b = b[n:]
	}
	return out, nil
}

// ReadKeys takes the keys out of a file: fingerprints, owners and ends. It
// does not prove who made them; the person compares the fingerprint.
func ReadKeys(raw []byte, now time.Time) ([]Key, error) {
	if len(raw) > MostKey {
		return nil, badKey("It is too large.")
	}
	b, err := Dearmor(raw)
	if err != nil {
		return nil, err
	}
	l, err := packets(b)
	if err != nil {
		return nil, err
	}
	out := []Key{}
	var made time.Time
	var newest uint32 // the last word of the owner about the end counts
	sub := false
	for _, p := range l {
		switch p.tag {
		case 5, 7:
			return nil, badKey("It contains a private key. Nobody should ever receive that one.")
		case 6:
			if len(p.body) < 6 {
				return nil, badKey("It is damaged.")
			}
			if p.body[0] != 4 {
				return nil, badKey("Its version is not supported by NOVA.")
			}
			h := sha1.New() //nolint:gosec // see above
			h.Write([]byte{0x99, byte(len(p.body) >> 8), byte(len(p.body))})
			h.Write(p.body)
			made = time.Unix(int64(binary.BigEndian.Uint32(p.body[1:])), 0).UTC()
			out = append(out, Key{Print: strings.ToUpper(hex.EncodeToString(h.Sum(nil))), Created: made.Format(time.RFC3339)})
			newest, sub = 0, false
		case 14:
			sub = true
		case 13:
			if len(out) > 0 && out[len(out)-1].Owner == "" {
				out[len(out)-1].Owner = owner(p.body)
			}
		case 2:
			if len(out) == 0 {
				continue
			}
			k := &out[len(out)-1]
			kind, when, life, ok := signature(p.body, k.Print)
			if !ok {
				continue
			}
			if kind == 0x20 {
				k.Revoked = true
			}
			if sub || kind != 0x13 && kind != 0x10 && kind != 0x11 && kind != 0x12 && kind != 0x1f || when < newest {
				continue
			}
			newest = when
			k.Ends, k.Expired = "", false
			if life > 0 {
				end := made.Add(time.Duration(life) * time.Second)
				k.Ends, k.Expired = end.Format(time.RFC3339), now.After(end)
			}
		}
	}
	if len(out) == 0 {
		return nil, badKey("No key was found in it.")
	}
	return out, nil
}

func owner(b []byte) string {
	s := strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return -1
		}
		return r
	}, strings.ToValidUTF8(string(b), ""))
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200])
	}
	return s
}

// signature reads kind, time and lifetime of a signature that the key made
// about itself. What others said about the key is of no interest.
func signature(b []byte, print string) (kind byte, when, life uint32, ok bool) {
	if len(b) < 6 || b[0] != 4 {
		return 0, 0, 0, false
	}
	kind = b[1]
	n := int(binary.BigEndian.Uint16(b[4:]))
	if len(b) < 6+n+2 {
		return 0, 0, 0, false
	}
	hashed := b[6 : 6+n]
	m := int(binary.BigEndian.Uint16(b[6+n:]))
	if len(b) < 8+n+m {
		return 0, 0, 0, false
	}
	own, named := false, false
	read := func(b []byte, trusted bool) {
		for len(b) > 0 {
			n, skip := int(b[0]), 1
			switch {
			case b[0] == 255 && len(b) >= 5:
				n, skip = int(binary.BigEndian.Uint32(b[1:])), 5
			case b[0] >= 192 && len(b) >= 2:
				n, skip = (int(b[0])-192)<<8+int(b[1])+192, 2
			}
			if n < 1 || skip+n > len(b) {
				return
			}
			t, v := b[skip]&0x7f, b[skip+1:skip+n]
			b = b[skip+n:]
			switch {
			case t == 2 && len(v) == 4 && trusted:
				when = binary.BigEndian.Uint32(v)
			case t == 9 && len(v) == 4 && trusted:
				life = binary.BigEndian.Uint32(v)
			case t == 16 && len(v) == 8:
				named = true
				own = own || strings.HasSuffix(print, strings.ToUpper(hex.EncodeToString(v)))
			case t == 33 && len(v) == 21:
				named = true
				own = own || print == strings.ToUpper(hex.EncodeToString(v[1:]))
			}
		}
	}
	read(hashed, true)
	read(b[8+n:8+n+m], false)
	return kind, when, life, own || !named
}
