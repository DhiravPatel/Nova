package tables

import (
	"bufio"
	"bytes"
	"io"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	UTF8    = "utf-8"
	UTF8BOM = "utf-8-bom" // for writing: spreadsheets see by it what it is
	UTF16LE = "utf-16le"
	UTF16BE = "utf-16be"
	Win1252 = "windows-1252"
	Latin1  = "iso-8859-1"
)

var charsets = []string{UTF8, UTF8BOM, UTF16LE, UTF16BE, Win1252, Latin1}

// high are the signs of Windows-1252 from 0x80 to 0x9f, where it differs from
// Latin-1. 0 stands for the five that are not used.
var high = [32]rune{0x20ac, 0, 0x201a, 0x0192, 0x201e, 0x2026, 0x2020, 0x2021, 0x02c6, 0x2030, 0x0160, 0x2039, 0x0152, 0, 0x017d, 0,
	0, 0x2018, 0x2019, 0x201c, 0x201d, 0x2022, 0x2013, 0x2014, 0x02dc, 0x2122, 0x0161, 0x203a, 0x0153, 0, 0x017e, 0x0178}

// charsetOf looks at the beginning of a file. whole says that it is all of it.
func charsetOf(b []byte, whole bool) string {
	switch {
	case bytes.HasPrefix(b, []byte{0xef, 0xbb, 0xbf}):
		return UTF8
	case bytes.HasPrefix(b, []byte{0xff, 0xfe}):
		return UTF16LE
	case bytes.HasPrefix(b, []byte{0xfe, 0xff}):
		return UTF16BE
	}
	var zero [2]int
	for i, c := range b {
		if c == 0 {
			zero[i&1]++
		}
	}
	if half := len(b) / 2; half > 0 {
		switch { // western text has a zero in every second byte
		case zero[1] > half*2/5 && zero[0] < half/20+1:
			return UTF16LE
		case zero[0] > half*2/5 && zero[1] < half/20+1:
			return UTF16BE
		}
	}
	if !whole { // a sign may be cut at the end
		for i := 0; i < utf8.UTFMax-1 && len(b) > 0 && !utf8.Valid(b[max(0, len(b)-utf8.UTFMax):]); i++ {
			b = b[:len(b)-1]
		}
	}
	if utf8.Valid(b) {
		return UTF8
	}
	return Win1252
}

// decode reads any of the character sets as UTF-8, without a mark at the
// beginning. Broken UTF-8 passes; whoever reads the lines finds and names it.
func decode(r io.Reader, charset string) io.Reader {
	b := bufio.NewReaderSize(r, 64<<10)
	mark := map[string][]byte{UTF8: {0xef, 0xbb, 0xbf}, UTF8BOM: {0xef, 0xbb, 0xbf}, UTF16LE: {0xff, 0xfe}, UTF16BE: {0xfe, 0xff}}[charset]
	if h, _ := b.Peek(len(mark)); len(mark) > 0 && bytes.Equal(h, mark) {
		_, _ = b.Discard(len(mark))
	}
	switch charset {
	case UTF16LE, UTF16BE, Win1252, Latin1:
		return &decoder{r: b, charset: charset}
	}
	return b
}

type decoder struct {
	r       *bufio.Reader
	charset string
	buf     []byte
	rest    []byte
	held    rune // a second unit that was read too early, -1 without
	has     bool
}

func (d *decoder) unit() (rune, error) {
	if d.has {
		d.has = false
		return d.held, nil
	}
	a, err := d.r.ReadByte()
	if err != nil {
		return 0, err
	}
	b, err := d.r.ReadByte()
	if err != nil {
		return utf8.RuneError, nil //nolint:nilerr // half a sign at the end
	}
	if d.charset == UTF16BE {
		a, b = b, a
	}
	return rune(a) | rune(b)<<8, nil
}

func (d *decoder) one() (rune, error) {
	switch d.charset {
	case Win1252, Latin1:
		c, err := d.r.ReadByte()
		if r := rune(c); d.charset == Win1252 && r >= 0x80 && r < 0xa0 && high[r-0x80] != 0 {
			return high[r-0x80], err
		}
		return rune(c), err
	}
	u, err := d.unit()
	if err != nil || !utf16.IsSurrogate(u) {
		return u, err
	}
	v, err := d.unit()
	if err != nil {
		return utf8.RuneError, nil //nolint:nilerr // half a sign at the end
	}
	if r := utf16.DecodeRune(u, v); r != utf8.RuneError {
		return r, nil
	}
	d.held, d.has = v, true
	return utf8.RuneError, nil
}

func (d *decoder) Read(p []byte) (int, error) {
	if len(d.rest) == 0 {
		d.buf = d.buf[:0]
		for len(d.buf) < 32<<10 {
			r, err := d.one()
			if err != nil {
				if len(d.buf) > 0 {
					break
				}
				return 0, err
			}
			d.buf = utf8.AppendRune(d.buf, r)
		}
		d.rest = d.buf
	}
	n := copy(p, d.rest)
	d.rest = d.rest[n:]
	return n, nil
}

// encoder writes UTF-8 in another character set. Lost counts the signs that it
// does not have; a question mark stands for them.
type encoder struct {
	w       io.Writer
	charset string
	begun   bool
	rest    []byte // a sign that was cut
	out     []byte
	Lost    int64
}

func (e *encoder) Write(p []byte) (int, error) {
	if e.charset == UTF8 || e.charset == "" {
		return e.w.Write(p)
	}
	if e.out = e.out[:0]; !e.begun {
		e.begun = true
		switch e.charset {
		case UTF8BOM:
			e.out = append(e.out, 0xef, 0xbb, 0xbf)
		case UTF16LE:
			e.out = append(e.out, 0xff, 0xfe)
		case UTF16BE:
			e.out = append(e.out, 0xfe, 0xff)
		}
	}
	if e.charset == UTF8BOM {
		if _, err := e.w.Write(e.out); err != nil {
			return 0, err
		}
		e.charset = UTF8
		return e.w.Write(p)
	}
	b := p
	if len(e.rest) > 0 {
		b = append(e.rest, p...)
		e.rest = nil
	}
	for len(b) > 0 {
		if !utf8.FullRune(b) {
			e.rest = bytes.Clone(b)
			break
		}
		r, n := utf8.DecodeRune(b)
		b = b[n:]
		switch e.charset {
		case UTF16LE:
			for _, u := range utf16.AppendRune(nil, r) {
				e.out = append(e.out, byte(u), byte(u>>8))
			}
		case UTF16BE:
			for _, u := range utf16.AppendRune(nil, r) {
				e.out = append(e.out, byte(u>>8), byte(u))
			}
		default:
			c, ok := narrow(r, e.charset)
			if !ok {
				e.Lost++
			}
			e.out = append(e.out, c)
		}
	}
	if _, err := e.w.Write(e.out); err != nil {
		return 0, err
	}
	return len(p), nil
}

func narrow(r rune, charset string) (byte, bool) {
	if r < 0x80 || r >= 0xa0 && r < 0x100 || charset == Latin1 && r < 0x100 {
		return byte(r), true
	}
	if charset == Win1252 {
		for i, h := range high {
			if h == r && h != 0 {
				return byte(0x80 + i), true
			}
		}
	}
	return '?', false
}

// Text opens a file of text as UTF-8.
func Text(in Input, charset string) (io.ReadCloser, error) {
	r, err := in.Open()
	if err != nil {
		return nil, err
	}
	return struct {
		io.Reader
		io.Closer
	}{decode(r, charset), r}, nil
}
