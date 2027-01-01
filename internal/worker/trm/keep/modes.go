package keep

import (
	"bytes"
	"slices"
	"strconv"
	"strings"
)

// modes follows the output just far enough to know how a screen has to be
// prepared when the beginning of the output is no longer saved: colours,
// character set and the switches that programs turn on.
type modes struct {
	st     byte // 0 text, 'e' after ESC, 'i' ESC with intermediate, '[' CSI, 's' string, 'S' ESC inside a string
	seq    []byte
	keypad bool
	g0     byte
	set    []int // switches that differ from their start
	fg, bg string
	ul     string
	flags  []int
	cursor string
}

// Switches that a program may leave on. 7 and 25 are on from the start.
var kept = []int{1049, 1047, 47, 1, 6, 7, 25, 1000, 1002, 1003, 1004, 1005, 1006, 1015, 2004}

func startsOn(m int) bool { return m == 7 || m == 25 }

const maxSeq = 128

// calm reports that no sequence is unfinished, so output can be cut here.
func (m *modes) calm() bool { return m.st == 0 }

func (m *modes) on(n int) bool { return slices.Contains(m.set, n) }

func (m *modes) alt() bool {
	return slices.Contains(m.set, 1049) || slices.Contains(m.set, 1047) || slices.Contains(m.set, 47)
}

func (m *modes) write(p []byte) {
	for i := 0; i < len(p); i++ {
		b := p[i]
		if m.st == 0 {
			// Most output is text. Look for the next ESC at once.
			n := bytes.IndexByte(p[i:], 0x1b)
			if n < 0 {
				return
			}
			i += n
			m.st = 'e'
			continue
		}
		switch m.st {
		case 'e':
			m.seq = m.seq[:0]
			switch {
			case b == '[':
				m.st = '['
			case b == ']' || b == 'P' || b == '_' || b == '^' || b == 'X':
				m.st = 's'
			case b >= 0x20 && b <= 0x2f:
				m.seq, m.st = append(m.seq, b), 'i'
			case b == 0x1b:
			default:
				m.st = 0
				switch b {
				case 'c':
					*m = modes{seq: m.seq}
				case '=':
					m.keypad = true
				case '>':
					m.keypad = false
				}
			}
		case 'i':
			if b >= 0x20 && b <= 0x2f {
				continue
			}
			if b == 0x1b {
				m.st = 'e'
				continue
			}
			if len(m.seq) == 1 && m.seq[0] == '(' {
				m.g0 = b
			}
			m.st = 0
		case '[':
			switch {
			case b >= 0x40 && b <= 0x7e:
				m.csi(b)
				m.st = 0
			case b == 0x1b:
				m.st = 'e'
			case b == 0x18 || b == 0x1a:
				m.st = 0
			case len(m.seq) < maxSeq:
				m.seq = append(m.seq, b)
			}
		case 's':
			switch b {
			case 0x07, 0x18, 0x1a:
				m.st = 0
			case 0x1b:
				m.st = 'S'
			}
		case 'S':
			if b == '\\' {
				m.st = 0
			} else {
				// Any other sequence ends the string and begins anew.
				m.st = 'e'
				i--
			}
		}
	}
}

func (m *modes) csi(final byte) {
	s := string(m.seq)
	switch {
	case final == 'm' && (s == "" || (s[0] >= '0' && s[0] <= ';')):
		m.sgr(s)
	case (final == 'h' || final == 'l') && strings.HasPrefix(s, "?"):
		for _, x := range strings.Split(s[1:], ";") {
			n, err := strconv.Atoi(x)
			if err != nil || !slices.Contains(kept, n) {
				continue
			}
			m.set = slices.DeleteFunc(m.set, func(v int) bool { return v == n })
			if (final == 'h') != startsOn(n) {
				m.set = append(m.set, n)
			}
		}
	case final == 'q' && strings.HasSuffix(s, " "):
		m.cursor = s
	case final == 'p' && s == "!": // soft reset
		alt := m.alt()
		*m = modes{seq: m.seq}
		if alt {
			m.set = []int{1049}
		}
	}
}

func (m *modes) sgr(s string) {
	p := strings.Split(s, ";")
	drop := func(list ...int) {
		m.flags = slices.DeleteFunc(m.flags, func(v int) bool { return slices.Contains(list, v) })
	}
	for i := 0; i < len(p); i++ {
		head, _, colon := strings.Cut(p[i], ":")
		n, _ := strconv.Atoi(head)
		switch {
		case n == 0:
			m.fg, m.bg, m.ul, m.flags = "", "", "", nil
		case n >= 1 && n <= 9 || n == 21 || n == 53:
			drop(n)
			m.flags = append(m.flags, n)
		case n == 22:
			drop(1, 2)
		case n == 24:
			drop(4, 21)
		case n == 25:
			drop(5, 6)
		case n == 23 || n >= 27 && n <= 29:
			drop(n - 20)
		case n == 55:
			drop(53)
		case n >= 30 && n <= 37 || n >= 90 && n <= 97:
			m.fg = p[i]
		case n >= 40 && n <= 47 || n >= 100 && n <= 107:
			m.bg = p[i]
		case n == 39:
			m.fg = ""
		case n == 49:
			m.bg = ""
		case n == 59:
			m.ul = ""
		case n == 38 || n == 48 || n == 58:
			v := p[i]
			if !colon && i+1 < len(p) {
				use := 0
				switch p[i+1] {
				case "5":
					use = 2
				case "2":
					use = 4
				}
				if use == 0 || i+use >= len(p) {
					return
				}
				v = strings.Join(p[i:i+use+1], ";")
				i += use
			}
			switch n {
			case 38:
				m.fg = v
			case 48:
				m.bg = v
			default:
				m.ul = v
			}
		}
	}
}

// prepare returns what brings a fresh screen into the present state.
func (m *modes) prepare() string {
	var b strings.Builder
	for _, k := range kept { // the second screen comes first
		if slices.Contains(m.set, k) {
			end := "h"
			if startsOn(k) {
				end = "l"
			}
			b.WriteString("\x1b[?" + strconv.Itoa(k) + end)
		}
	}
	if m.keypad {
		b.WriteString("\x1b=")
	}
	if m.g0 != 0 && m.g0 != 'B' {
		b.WriteString("\x1b(" + string(rune(m.g0)))
	}
	if m.cursor != "" {
		b.WriteString("\x1b[" + m.cursor + "q")
	}
	var sgr []string
	for _, f := range m.flags {
		sgr = append(sgr, strconv.Itoa(f))
	}
	for _, c := range []string{m.fg, m.bg, m.ul} {
		if c != "" {
			sgr = append(sgr, c)
		}
	}
	if len(sgr) > 0 {
		b.WriteString("\x1b[" + strings.Join(sgr, ";") + "m")
	}
	return b.String()
}
