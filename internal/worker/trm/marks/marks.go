// Package marks lets a shell tell NOVA where its commands begin and end, and
// reads what it tells. The marks are sequences in the output that no screen
// shows. Each carries a word that only this shell knows, so that a file that
// is merely printed cannot pretend that a command ran (TRM-R5).
//
//	ESC ] 7733 ; <word> ; P ; <folder> BEL        a prompt begins
//	ESC ] 7733 ; <word> ; B BEL                   the prompt ends, typing begins
//	ESC ] 7733 ; <word> ; C ; <how> ; <text> BEL  a command begins
//	ESC ] 7733 ; <word> ; D ; <code> BEL          it has ended
//
// <how> is + for a new text, = if the shell did not add it to its own history
// (then it is the text before), and - if it must not be remembered.
package marks

import (
	"bytes"
	_ "embed"
	"strings"
)

// Number of the sequence. Programs that do not know it skip it.
const Number = "7733"

const most = 16 << 10 // of one sequence; longer ones are not ours

//go:embed bash.sh
var bash string

//go:embed zsh.sh
var zsh string

//go:embed fish.fish
var fish string

// Script is what a shell reads at its start; empty for shells without marks.
func Script(shell, word string) string {
	s := map[string]string{"bash": bash, "rbash": "", "zsh": zsh, "fish": fish}[shell]
	return strings.ReplaceAll(s, "@WORD@", word)
}

// Mark is one message of the shell.
type Mark struct {
	Kind byte   // P, B, C or D
	How  byte   // of C
	Text string // folder, command or code
	// Space: the first thing typed after the prompt was a blank. Only of C.
	Space bool
}

// Reader finds the marks in the output, wherever it is cut.
type Reader struct {
	Word string

	st    byte // 0 text, 'e' after ESC, ']' in a sequence of this kind, '[' CSI, 'x' ESC inside of ]
	buf   []byte
	typed byte // 1: waiting for the first typed sign, 2: it was a blank
}

// Write passes output on. fn is called with every mark.
func (r *Reader) Write(p []byte, fn func(Mark)) {
	if r.Word == "" {
		return
	}
	for i := 0; i < len(p); i++ {
		b := p[i]
		switch r.st {
		case 0:
			if r.typed == 1 {
				if b != 0x1b {
					if b >= 0x20 && b != 0x7f {
						r.typed = 0
						if b == ' ' {
							r.typed = 2
						}
					}
					continue
				}
			} else {
				n := bytes.IndexByte(p[i:], 0x1b)
				if n < 0 {
					return
				}
				i += n
			}
			r.st = 'e'
		case 'e':
			switch b {
			case ']':
				r.st, r.buf = ']', r.buf[:0]
			case '[':
				r.st = '['
			case 0x1b:
			default:
				r.st = 0
			}
		case '[':
			if b >= 0x40 && b <= 0x7e {
				r.st = 0
			} else if b == 0x1b {
				r.st = 'e'
			}
		case ']':
			switch {
			case b == 0x07:
				r.take(fn)
			case b == 0x1b:
				r.st = 'x'
			case b == 0x18 || b == 0x1a:
				r.st = 0
			case len(r.buf) < most:
				r.buf = append(r.buf, b)
			}
		case 'x':
			if b == '\\' {
				r.take(fn)
			} else {
				r.st = 'e'
				i--
			}
		}
	}
}

func (r *Reader) take(fn func(Mark)) {
	r.st = 0
	s, ok := strings.CutPrefix(string(r.buf), Number+";"+r.Word+";")
	if cap(r.buf) > 4<<10 {
		r.buf = nil
	}
	if !ok || s == "" {
		return
	}
	kind, rest, _ := strings.Cut(s, ";")
	if len(kind) != 1 {
		return
	}
	m := Mark{Kind: kind[0], Text: Unescape(rest)}
	switch m.Kind {
	case 'B':
		r.typed = 1
	case 'C':
		how, text, _ := strings.Cut(rest, ";")
		if len(how) != 1 {
			return
		}
		m.How, m.Text, m.Space = how[0], Unescape(text), r.typed == 2
		r.typed = 0
	case 'P', 'D':
		r.typed = 0
	default:
		return
	}
	fn(m)
}

// Unescape reads \\ and \xNN, as the scripts write them.
func Unescape(s string) string {
	if strings.IndexByte(s, '\\') < 0 {
		return s
	}
	hex := func(c byte) int { return strings.IndexByte("0123456789abcdef", c|0x20) }
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] != '\\':
			b.WriteByte(s[i])
		case i+1 < len(s) && s[i+1] == '\\':
			b.WriteByte('\\')
			i++
		case i+3 < len(s) && s[i+1] == 'x' && hex(s[i+2]) >= 0 && hex(s[i+3]) >= 0:
			b.WriteByte(byte(hex(s[i+2])<<4 | hex(s[i+3])))
			i += 3
		default:
			b.WriteByte('\\')
		}
	}
	return b.String()
}

// Plain leaves out everything that a screen does not show as a sign. It may be
// given output that is cut anywhere.
type Plain struct {
	// Colours keeps the sequences that only colour text, and nothing else.
	Colours bool
	st      byte
	seq     []byte
}

// Add appends the visible part of p to out. Line ends stay.
func (f *Plain) Add(out, p []byte) []byte {
	for _, b := range p {
		switch f.st {
		case 0:
			if b == 0x1b {
				f.st = 'e'
			} else if b >= 0x20 && b != 0x7f || b == '\n' || b == '\t' || b == '\r' || b == '\b' {
				out = append(out, b)
			}
		case 'e':
			switch {
			case b == '[':
				f.st, f.seq = '[', f.seq[:0]
			case b == ']' || b == 'P' || b == '_' || b == '^' || b == 'X':
				f.st = ']'
			case b >= 0x20 && b <= 0x2f:
				f.st = 'i'
			case b == 0x1b:
			default:
				f.st = 0
			}
		case 'i':
			if b > 0x2f {
				f.st = 0
			}
		case '[':
			if f.Colours && (b >= '0' && b <= ';' || b == 'm') && len(f.seq) < 64 {
				if f.seq = append(f.seq, b); b == 'm' {
					out = append(append(out, 0x1b, '['), f.seq...)
				}
			} else {
				f.seq = append(f.seq[:0], make([]byte, 64)...) // something else
			}
			if b >= 0x40 && b <= 0x7e || b == 0x18 || b == 0x1a {
				f.st = 0
			} else if b == 0x1b {
				f.st = 'e'
			}
		case ']':
			if b == 0x07 || b == 0x18 || b == 0x1a {
				f.st = 0
			} else if b == 0x1b {
				f.st = 'e'
			}
		}
	}
	return out
}

// Lines turns visible output into text as it stands on the screen in the end:
// a return begins the line again, so that only the last state of a progress
// line stays.
func Lines(plain []byte) []byte {
	out := make([]byte, 0, len(plain))
	for len(plain) > 0 {
		l, rest, nl := bytes.Cut(plain, []byte{'\n'})
		l = bytes.TrimRight(l, "\r")
		if bytes.IndexAny(l, "\r\b") >= 0 {
			l = overwrite(l)
		}
		out = append(out, l...)
		if nl {
			out = append(out, '\n')
		}
		plain = rest
	}
	return out
}

func overwrite(l []byte) []byte {
	var line []rune
	at := 0
	for _, r := range string(l) {
		switch r {
		case '\r':
			at = 0
		case '\b':
			at = max(0, at-1)
		default:
			if at < len(line) {
				line[at] = r
			} else {
				line = append(line, r)
			}
			at++
		}
	}
	return []byte(strings.TrimRight(string(line), " "))
}
