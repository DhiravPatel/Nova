package edt

import (
	"bytes"
	"encoding/binary"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/fault"
)

// Encodings that a file can have. The browser always receives and sends UTF-8
// with plain line feeds; what the file had before is put back when saving.
const (
	UTF8    = "utf-8"
	UTF16LE = "utf-16le"
	UTF16BE = "utf-16be"
	Win1252 = "windows-1252"
	Latin1  = "iso-8859-1"
	Latin9  = "iso-8859-15"
)

var encodings = []string{UTF8, UTF16LE, UTF16BE, Win1252, Latin1, Latin9}

// Form is what a file has besides its text.
type Form struct {
	Encoding string `json:"encoding"`
	BOM      bool   `json:"bom,omitempty"`
	// LineEnds: lf, crlf, cr or mixed; empty for a file with one line.
	LineEnds string `json:"lineEnds,omitempty"`
}

// 0x80 to 0x9f of windows-1252. The five unused places stand for themselves,
// so that every file survives reading and writing unchanged.
var high1252 = [32]rune{0x20AC, 0x81, 0x201A, 0x0192, 0x201E, 0x2026, 0x2020, 0x2021, 0x02C6, 0x2030, 0x0160, 0x2039, 0x0152, 0x8D, 0x017D, 0x8F,
	0x90, 0x2018, 0x2019, 0x201C, 0x201D, 0x2022, 0x2013, 0x2014, 0x02DC, 0x2122, 0x0161, 0x203A, 0x0153, 0x9D, 0x017E, 0x0178}

var latin9 = map[byte]rune{0xA4: 0x20AC, 0xA6: 0x0160, 0xA8: 0x0161, 0xB4: 0x017D, 0xB8: 0x017E, 0xBC: 0x0152, 0xBD: 0x0153, 0xBE: 0x0178}

// oneByte returns the table of an encoding with one byte for each character.
func oneByte(enc string) (t [256]rune) {
	for i := range t {
		t[i] = rune(i)
	}
	switch enc {
	case Win1252:
		copy(t[0x80:], high1252[:])
	case Latin9:
		for b, r := range latin9 {
			t[b] = r
		}
	}
	return t
}

// guess finds the encoding of a content. text is false for programs, pictures
// and other content without letters; sure is false when a one-byte encoding
// was assumed.
func guess(b []byte) (f Form, text, sure bool) {
	switch {
	case bytes.HasPrefix(b, []byte{0xEF, 0xBB, 0xBF}):
		return Form{Encoding: UTF8, BOM: true}, true, true
	case bytes.HasPrefix(b, []byte{0xFF, 0xFE}):
		return Form{Encoding: UTF16LE, BOM: true}, true, true
	case bytes.HasPrefix(b, []byte{0xFE, 0xFF}):
		return Form{Encoding: UTF16BE, BOM: true}, true, true
	}
	head := b[:min(len(b), 64<<10)]
	if n := bytes.Count(head, []byte{0}); n > 0 {
		// Latin text in UTF-16 has a zero in every second place.
		var even, odd int
		for i, c := range head {
			if c == 0 {
				if i%2 == 0 {
					even++
				} else {
					odd++
				}
			}
		}
		half := len(head) / 2
		switch {
		case len(b)%2 == 0 && odd > half*7/10 && even <= half/50:
			return Form{Encoding: UTF16LE}, true, false
		case len(b)%2 == 0 && even > half*7/10 && odd <= half/50:
			return Form{Encoding: UTF16BE}, true, false
		}
		return Form{}, false, true
	}
	if utf8.Valid(b) {
		return Form{Encoding: UTF8}, true, true
	}
	odd := 0
	for _, c := range head {
		if c < 0x20 && c != '\n' && c != '\r' && c != '\t' && c != 0x0C && c != 0x1B && c != 0x08 {
			odd++
		}
	}
	if odd > len(head)/50 {
		return Form{}, false, true
	}
	return Form{Encoding: Win1252}, true, false
}

// decode turns the content into UTF-8. exact is false if something could not
// be read in this encoding; saving would then change it.
func decode(b []byte, f Form) (out []byte, exact bool) {
	switch f.Encoding {
	case UTF8:
		b = bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})
		if utf8.Valid(b) {
			return b, true
		}
		return bytes.ToValidUTF8(b, []byte("\uFFFD")), false
	case UTF16LE, UTF16BE:
		var o binary.ByteOrder = binary.LittleEndian
		if f.Encoding == UTF16BE {
			o = binary.BigEndian
		}
		u := make([]uint16, len(b)/2)
		for i := range u {
			u[i] = o.Uint16(b[2*i:])
		}
		exact = len(b)%2 == 0
		if len(u) > 0 && u[0] == 0xFEFF {
			u = u[1:]
		}
		out = make([]byte, 0, len(b))
		for i := 0; i < len(u); i++ {
			r := rune(u[i])
			if utf16.IsSurrogate(r) {
				r = utf8.RuneError
				if i+1 < len(u) {
					r = utf16.DecodeRune(rune(u[i]), rune(u[i+1]))
				}
				if r == utf8.RuneError {
					exact = false
				} else {
					i++
				}
			}
			out = utf8.AppendRune(out, r)
		}
		return out, exact
	}
	t := oneByte(f.Encoding)
	out = make([]byte, 0, len(b)+len(b)/8)
	for _, c := range b {
		out = utf8.AppendRune(out, t[c])
	}
	return out, true
}

// encode is the way back. It names the first characters that the encoding
// does not have instead of replacing them.
func encode(b []byte, f Form) ([]byte, error) {
	switch f.Encoding {
	case UTF8:
		if f.BOM {
			return append([]byte{0xEF, 0xBB, 0xBF}, b...), nil
		}
		return b, nil
	case UTF16LE, UTF16BE:
		var o binary.AppendByteOrder = binary.LittleEndian
		if f.Encoding == UTF16BE {
			o = binary.BigEndian
		}
		out := make([]byte, 0, 2*len(b)+2)
		if f.BOM {
			out = o.AppendUint16(out, 0xFEFF)
		}
		for _, r := range string(b) {
			if r > 0xFFFF {
				h, l := utf16.EncodeRune(r)
				out = o.AppendUint16(o.AppendUint16(out, uint16(h)), uint16(l))
			} else {
				out = o.AppendUint16(out, uint16(r))
			}
		}
		return out, nil
	}
	back := map[rune]byte{}
	for i, r := range oneByte(f.Encoding) {
		back[r] = byte(i)
	}
	out := make([]byte, 0, len(b))
	var missing []string
	for _, r := range string(b) {
		c, ok := back[r]
		if !ok {
			if m := string(r); len(missing) < 5 && !strings.Contains(strings.Join(missing, ""), m) {
				missing = append(missing, m)
			}
			continue
		}
		out = append(out, c)
	}
	if missing != nil {
		return nil, fault.New(422, "EDT-ENCODING", "The encoding of this file has no place for: "+strings.Join(missing, " "),
			"Save it as UTF-8, or replace these characters.").With("missing", missing).WithWork("Your text is still in the editor.")
	}
	return out, nil
}

// ends counts the three kinds of line ends.
func ends(b []byte) (lf, crlf, cr int) {
	for i := 0; i < len(b); {
		n := bytes.IndexAny(b[i:], "\r\n")
		if n < 0 {
			return
		}
		i += n
		switch {
		case b[i] == '\n':
			lf++
		case i+1 < len(b) && b[i+1] == '\n':
			crlf++
			i++
		default:
			cr++
		}
		i++
	}
	return
}

func lineEnds(b []byte) string {
	lf, crlf, cr := ends(b)
	switch {
	case lf+crlf+cr == 0:
		return ""
	case crlf+cr == 0:
		return "lf"
	case lf+cr == 0:
		return "crlf"
	case lf+crlf == 0:
		return "cr"
	}
	return "mixed"
}

// plain gives every line the end that the browser uses.
func plain(b []byte) []byte {
	if !bytes.Contains(b, []byte{'\r'}) {
		return b
	}
	b = bytes.ReplaceAll(b, []byte("\r\n"), []byte{'\n'})
	return bytes.ReplaceAll(b, []byte{'\r'}, []byte{'\n'})
}

type line struct{ text, end []byte }

func split(b []byte) (out []line) {
	for len(b) > 0 {
		n := bytes.IndexAny(b, "\r\n")
		if n < 0 {
			return append(out, line{b, nil})
		}
		e := 1
		if b[n] == '\r' && n+1 < len(b) && b[n+1] == '\n' {
			e = 2
		}
		out = append(out, line{b[:n], b[n : n+e]})
		b = b[n+e:]
	}
	return out
}

// withEnds puts line ends into text from the browser. Where a file mixes them,
// every line that already existed keeps its own (rule EDT-R5), and a new line
// takes the end of the line before it.
func withEnds(text []byte, kind string, old []byte) []byte {
	text = plain(text)
	switch kind {
	case "crlf":
		return bytes.ReplaceAll(text, []byte{'\n'}, []byte("\r\n"))
	case "cr":
		return bytes.ReplaceAll(text, []byte{'\n'}, []byte{'\r'})
	case "mixed":
	default:
		return text
	}
	was, now := split(old), split(text)
	a, b := 0, 0
	for a < len(was) && a < len(now) && bytes.Equal(was[a].text, now[a].text) {
		if len(now[a].end) > 0 && len(was[a].end) > 0 {
			now[a].end = was[a].end
		}
		a++
	}
	for b < len(was)-a && b < len(now)-a && bytes.Equal(was[len(was)-1-b].text, now[len(now)-1-b].text) {
		w, n := was[len(was)-1-b], &now[len(now)-1-b]
		if len(n.end) > 0 && len(w.end) > 0 {
			n.end = w.end
		}
		b++
	}
	// In between, lines are found again in their order.
	common := []byte{'\n'}
	if lf, crlf, cr := ends(old); crlf >= lf && crlf >= cr {
		common = []byte("\r\n")
	} else if cr > lf {
		common = []byte{'\r'}
	}
	last := common
	if a > 0 && len(now[a-1].end) > 0 {
		last = now[a-1].end
	}
	middle := was[a : len(was)-b]
	for i := a; i < len(now)-b; i++ {
		if len(now[i].end) == 0 {
			continue
		}
		for j := 0; j < min(len(middle), 200); j++ {
			if bytes.Equal(middle[j].text, now[i].text) && len(middle[j].end) > 0 {
				last, middle = middle[j].end, middle[j+1:]
				break
			}
		}
		now[i].end = last
	}
	out := make([]byte, 0, len(text)+len(now))
	for _, l := range now {
		out = append(append(out, l.text...), l.end...)
	}
	return out
}
