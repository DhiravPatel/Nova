package safefs

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/fault"
)

// Name is a file name or a path with exactly its bytes.
//
// In JSON it is a string. Everything that is valid UTF-8 stands for itself.
// A byte that is not part of valid UTF-8 travels as U+0000 followed by two
// lower-case hexadecimal digits: the name "a\xff" is "a\u0000ff". This is
// without loss and cannot be confused with anything, because no name on Linux
// contains the byte 0. Programs that only pass names on need not know this.
type Name string

const (
	hexDigits = "0123456789abcdef"
	// MaxName and MaxPath are limits of Linux.
	MaxName = 255
	MaxPath = 4096
)

// Wire is the form in JSON.
func (n Name) Wire() string {
	s := string(n)
	if utf8.ValidString(s) {
		return s
	}
	var b strings.Builder
	for len(s) > 0 {
		r, w := utf8.DecodeRuneInString(s)
		if r == utf8.RuneError && w == 1 {
			b.Write([]byte{0, hexDigits[s[0]>>4], hexDigits[s[0]&15]})
		} else {
			b.WriteString(s[:w])
		}
		s = s[w:]
	}
	return b.String()
}

// FromWire reads the form in JSON. Only the one form that Wire writes is
// accepted, so that two texts never mean the same name.
func FromWire(s string) (Name, error) {
	if !strings.Contains(s, "\x00") {
		return Name(s), nil
	}
	bad := fault.Invalid("name", "This name is not written correctly.")
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != 0 {
			b.WriteByte(s[i])
			continue
		}
		if i+2 >= len(s) {
			return "", bad
		}
		h, l := strings.IndexByte(hexDigits, s[i+1]), strings.IndexByte(hexDigits, s[i+2])
		if h < 0 || l < 0 {
			return "", bad
		}
		b.WriteByte(byte(h<<4 | l))
		i += 2
	}
	n := Name(b.String())
	if n.Wire() != s {
		return "", bad
	}
	return n, nil
}

func (n Name) MarshalJSON() ([]byte, error) { return json.Marshal(n.Wire()) }

func (n *Name) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	v, err := FromWire(s)
	*n = v
	return err
}

// Display is safe to show: control characters, line breaks, marks that change
// the direction of writing and bytes without a meaning become visible signs.
func (n Name) Display() string {
	s := string(n)
	safe := utf8.ValidString(s)
	for _, r := range s {
		if !safe {
			break
		}
		safe = visible(r)
	}
	if safe {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r < 0x20:
			b.WriteRune(0x2400 + r) // the signs for control characters
		case r == 0x7f:
			b.WriteRune(0x2421)
		case !visible(r):
			b.WriteRune(utf8.RuneError)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func visible(r rune) bool {
	if r == utf8.RuneError || unicode.IsControl(r) || r == 0x2028 || r == 0x2029 {
		return false
	}
	// Format characters are invisible. The joiners are needed for writing
	// some languages and for composed symbols.
	return !unicode.Is(unicode.Cf, r) || r == 0x200c || r == 0x200d
}

// Check says whether this is one name inside a folder.
func (n Name) Check() error {
	switch s := string(n); {
	case s == "":
		return fault.Invalid("name", "Enter a name.")
	case s == "." || s == "..":
		return fault.Invalid("name", "This name has a special meaning for Linux. Choose another one.")
	case strings.ContainsAny(s, "/\x00"):
		return fault.Invalid("name", "A name cannot contain a slash.")
	case len(s) > MaxName:
		return fault.Invalid("name", "This name is too long. Linux allows 255 bytes.")
	}
	return nil
}

// CheckPath says whether this is an absolute path without detours.
func (n Name) CheckPath() error {
	s := string(n)
	if s == "" || s[0] != '/' || strings.Contains(s, "\x00") || len(s) >= MaxPath || filepath.Clean(s) != s {
		return fault.Invalid("path", "This is not a complete path.")
	}
	return nil
}

// CheckRelative says whether this is a path that stays below a folder.
func (n Name) CheckRelative() error {
	if n == "" || len(n) >= MaxPath {
		return fault.Invalid("path", "This is not a path inside the folder.")
	}
	for p := range strings.SplitSeq(string(n), "/") {
		if err := Name(p).Check(); err != nil {
			return err
		}
	}
	return nil
}

// Base and Parent take a checked path apart; Join puts one together.
func (n Name) Base() Name   { return Name(filepath.Base(string(n))) }
func (n Name) Parent() Name { return Name(filepath.Dir(string(n))) }
func (n Name) Join(child Name) Name {
	if n == "/" {
		return "/" + child
	}
	return n + "/" + child
}

// Hidden names begin with a dot.
func (n Name) Hidden() bool { return strings.HasPrefix(string(n), ".") }

// Within reports whether n is p or lies below it, by text alone.
func (n Name) Within(p Name) bool {
	return n == p || p == "/" || strings.HasPrefix(string(n), string(p)+"/")
}
