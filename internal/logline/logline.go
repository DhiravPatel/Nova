// Package logline holds what all readers of logs share: the raw line, batches,
// cleaning of control sequences and levels.
package logline

import (
	"context"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Raw is one line as its source wrote it. It never goes to a browser in this
// form.
type Raw struct {
	At    int64  `json:"at"` // nanoseconds since 1970
	Text  string `json:"text"`
	Err   bool   `json:"err,omitempty"`   // from the output for errors
	Level string `json:"level,omitempty"` // if the source knows it
	From  string `json:"from,omitempty"`  // program and number
	Cut   int    `json:"cut,omitempty"`   // bytes that were left out
	Pos   string `json:"pos,omitempty"`   // position in the source
	Unit  string `json:"unit,omitempty"`  // the service, if one source holds several
	// Local: the time names no zone, and it could not be found out.
	Local bool `json:"local,omitempty"`
}

// Batch is a message of a reader. Live is set when everything that existed at
// the beginning has been sent.
type Batch struct {
	Lines []Raw `json:"lines"`
	Live  bool  `json:"live,omitempty"`
}

const (
	// MaxLine is the longest line that is kept. The rest is counted.
	MaxLine = 64 << 10

	batchLines = 500
	batchBytes = 512 << 10
	batchWait  = 50 * time.Millisecond
	quiet      = 200 * time.Millisecond
)

// Pump reads lines with next until it fails, and sends them in batches. next
// blocks; it ends when ctx ends, because its source is closed then. While send
// waits for a slow reader, the source waits too and nothing piles up.
func Pump(ctx context.Context, next func() (Raw, error), send func(Batch) error) error {
	lines := make(chan Raw, batchLines)
	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		for {
			l, err := next()
			if err != nil {
				done <- err
				close(lines)
				return
			}
			select {
			case lines <- l:
			case <-ctx.Done():
				done <- ctx.Err()
				close(lines)
				return
			}
		}
	}()
	var b Batch
	size, live := 0, false
	flush := func() error {
		if len(b.Lines) == 0 && !b.Live {
			return nil
		}
		err := send(b)
		b, size = Batch{}, 0
		return err
	}
	timer := time.NewTimer(quiet)
	defer timer.Stop()
	for {
		select {
		case l, ok := <-lines:
			if !ok {
				if err := flush(); err != nil {
					return err
				}
				return <-done
			}
			b.Lines = append(b.Lines, l)
			if size += len(l.Text); len(b.Lines) >= batchLines || size >= batchBytes {
				if err := flush(); err != nil {
					return err
				}
				timer.Reset(quiet)
			} else if len(b.Lines) == 1 {
				timer.Reset(batchWait)
			}
		case <-timer.C:
			if len(b.Lines) == 0 && !live {
				b.Live, live = true, true
			}
			if err := flush(); err != nil {
				return err
			}
			if !live {
				timer.Reset(quiet)
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Shorten cuts a line that is too long, at the last space nearby, so that no
// half of a key remains at the end. It returns how much is missing.
func Shorten(s string) (string, int) {
	if len(s) <= MaxLine {
		return s, 0
	}
	at := MaxLine
	if i := strings.LastIndexAny(s[MaxLine-1024:MaxLine], " \t,;"); i >= 0 {
		at = MaxLine - 1024 + i
	} else {
		at -= 1024
	}
	for at > 0 && !utf8.RuneStart(s[at]) {
		at--
	}
	return s[:at], len(s) - at
}

// Clean removes what would steer a terminal or deceive the eye: control
// sequences, other control characters, marks for the direction of text and
// invisible characters. Broken UTF-8 becomes �. What was drawn over with a
// carriage return is gone, as in a terminal.
func Clean(s string) string {
	if plain(s) {
		return s
	}
	s = strings.TrimRight(s, "\r\n")
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		c := s[i]
		if c == 0x1b {
			i = sequence(s, i+1)
			continue
		}
		r, n := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == 0x9b: // the same as ESC [
			i = csi(s, i+n)
			continue
		case r == 0x90 || r == 0x9d || r == 0x9e || r == 0x9f || r == 0x98:
			i = untilEnd(s, i+n)
			continue
		case r == '\t':
			b.WriteByte('\t')
		case r == '\r':
			if rest := s[i+1:]; strings.Trim(rest, "\r") != "" {
				b.Reset()
			}
		case r == '\b':
			t := b.String()
			_, k := utf8.DecodeLastRuneInString(t)
			b.Reset()
			b.WriteString(t[:len(t)-k])
		case r == '\n':
			b.WriteByte(' ')
		case r < 0x20 || r >= 0x7f && r < 0xa0, unicode.Is(unicode.Cf, r) && r != 0x200d && r != 0x200c, r == 0x2028, r == 0x2029:
		default:
			b.WriteRune(r) // RuneError for broken bytes
		}
		i += n
	}
	return b.String()
}

func plain(s string) bool {
	for i := range len(s) {
		if s[i] < 0x20 && s[i] != '\t' || s[i] >= 0x7f {
			return false
		}
	}
	return true
}

func sequence(s string, i int) int {
	if i >= len(s) {
		return i
	}
	switch s[i] {
	case '[':
		return csi(s, i+1)
	case ']', 'P', 'X', '^', '_':
		return untilEnd(s, i+1)
	}
	for i < len(s) && s[i] >= 0x20 && s[i] <= 0x2f {
		i++
	}
	if i < len(s) && s[i] < 0x80 {
		i++
	}
	return i
}

func csi(s string, i int) int {
	for i < len(s) && s[i] >= 0x20 && s[i] <= 0x3f {
		i++
	}
	if i < len(s) && s[i] >= 0x40 && s[i] <= 0x7e {
		i++
	}
	return i
}

// untilEnd skips a title or another long sequence. Without an end only the
// beginning is dropped, so that nothing can hide the rest of a line.
func untilEnd(s string, i int) int {
	for k := i; k < len(s); k++ {
		if s[k] == 7 {
			return k + 1
		}
		if s[k] == 0x1b && k+1 < len(s) && s[k+1] == '\\' {
			return k + 2
		}
	}
	return i
}

// Levels that people see.
const (
	Error   = "error"
	Warning = "warning"
	Info    = "info"
	Debug   = "debug"
)

var words = map[string]string{"error": Error, "err": Error, "fatal": Error, "panic": Error, "crit": Error, "critical": Error, "emerg": Error, "emergency": Error, "alert": Error, "severe": Error, "eror": Error,
	"warn": Warning, "warning": Warning, "wrn": Warning, "info": Info, "inf": Info, "notice": Info, "information": Info, "log": Info, "debug": Debug, "dbg": Debug, "trace": Debug, "trc": Debug, "verbose": Debug,
	"f": Error, "e": Error, "w": Warning, "i": Info, "d": Debug}

// Level finds the level that a line states about itself. "" if it says none.
// Only the usual places count: a field named level, or a word near the
// beginning that stands alone in capitals, brackets or before a colon.
func Level(s string) string {
	low := s
	if len(low) > 400 {
		low = low[:400]
	}
	for _, k := range []string{`"level":`, `"severity":`, `"lvl":`, `"levelname":`, `level=`, `lvl=`, `severity=`} {
		i := strings.Index(low, k)
		if i < 0 {
			continue
		}
		v := strings.TrimLeft(low[i+len(k):], ` "'`)
		e := strings.IndexFunc(v, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
		if e < 0 {
			e = len(v)
		}
		if l, ok := words[strings.ToLower(v[:e])]; ok {
			return l
		}
		switch v[:e] { // numbers of the logger pino
		case "60", "50":
			return Error
		case "40":
			return Warning
		case "30":
			return Info
		case "20", "10":
			return Debug
		}
	}
	// E1227 10:00:00.000000 as Kubernetes writes it.
	if len(low) > 6 && low[5] == ' ' && low[1] >= '0' && low[1] <= '9' && low[4] >= '0' && low[4] <= '9' {
		switch low[0] {
		case 'E', 'F':
			return Error
		case 'W':
			return Warning
		case 'I':
			return Info
		}
	}
	if len(low) > 120 {
		low = low[:120]
	}
	for i := 0; i < len(low); {
		if !letter(low[i]) {
			i++
			continue
		}
		e := i
		for e < len(low) && letter(low[e]) {
			e++
		}
		w := low[i:e]
		if len(w) >= 3 && len(w) <= 11 || len(w) == 1 && i > 0 && low[i-1] == '[' {
			if l, ok := words[strings.ToLower(w)]; ok {
				capital := w == strings.ToUpper(w) && (len(w) > 1 || e < len(low) && low[e] == ']')
				bracket := i > 0 && (low[i-1] == '[' || low[i-1] == '<') && e < len(low) && (low[e] == ']' || low[e] == '>' || low[e] == ':')
				colon := e < len(low) && low[e] == ':'
				if capital || bracket || colon {
					return l
				}
			}
		}
		i = e
	}
	if strings.HasPrefix(s, "Traceback (most recent call last)") || strings.HasPrefix(s, "Exception in thread") {
		return Error
	}
	return ""
}

func letter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
