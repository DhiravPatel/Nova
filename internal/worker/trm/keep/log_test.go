package keep

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"
)

func read(t *testing.T, l *Log, from uint64) []byte {
	t.Helper()
	var out []byte
	p := make([]byte, 7000)
	for at := from; at < l.End(); {
		n, err := l.ReadAt(p, at)
		if err != nil || n == 0 {
			t.Fatalf("at %d: %d %v", at, n, err)
		}
		out = append(out, p[:n]...)
		at += uint64(n)
	}
	return out
}

func TestLog(t *testing.T) {
	for _, chunk := range []int{1, 17, 1000, 32 << 10} {
		if chunk == 1 && testing.Short() {
			continue
		}
		dir := t.TempDir()
		l := NewLog(dir, 1000)
		var all bytes.Buffer
		total := 3 << 20
		if chunk == 1 {
			total = 600 << 10
		}
		for i := 0; all.Len() < total; i++ {
			fmt.Fprintf(&all, "\x1b[3%dmline %d ü %s\r\n", i%8, i, strings.Repeat("·", i%90))
		}
		b := all.Bytes()
		for i := 0; i < len(b); i += chunk {
			l.Append(b[i:min(i+chunk, len(b))])
			if i%(700*chunk) == 0 {
				l.Rest()
			}
		}
		check := func(l *Log, what string) {
			got := read(t, l, l.Start())
			if !bytes.Equal(got, b[l.Start():]) {
				t.Fatalf("chunk %d, %s: %d bytes differ from the original", chunk, what, len(got))
			}
			if n := bytes.Count(got, []byte("\n")); n < 1000 {
				t.Fatalf("chunk %d: %d lines kept", chunk, n)
			}
			if chunk > 1 && uint64(len(got)) > l.maxBytes+2*segBytes && l.maxBytes > 0 {
				t.Fatalf("%d bytes kept", len(got))
			}
			if s := l.Start(); s > 0 && b[s-1] != '\n' {
				t.Fatalf("chunk %d: cut inside of a line at %d", chunk, s)
			}
		}
		check(l, "live")
		for l.Rest() {
		}
		check(l, "resting")
		l.Close()
		o, err := OpenLog(dir)
		if err != nil {
			t.Fatal(err)
		}
		check(o, "afterwards")
		if o.Pre() != l.Pre() || l.Start() > 0 && !strings.HasPrefix(l.Pre(), "\x1b[3") {
			t.Fatalf("%q %q", o.Pre(), l.Pre())
		}
	}
}

func TestLogWithoutDisk(t *testing.T) {
	dir := t.TempDir()
	l := NewLog(dir, 1000)
	l.Append([]byte("before\n"))
	l.Flush()
	os.RemoveAll(dir)
	l.f.Close()
	var all bytes.Buffer
	all.WriteString("before\n")
	for i := range 100_000 {
		s := fmt.Sprintf("number %d of many\n", i)
		all.WriteString(s)
		l.Append([]byte(s))
	}
	if !l.full || len(l.hot) > hotFull {
		t.Fatal(l.full, len(l.hot))
	}
	if got := read(t, l, l.Start()); !bytes.Equal(got, all.Bytes()[l.Start():]) || len(got) < hotFull/4 {
		t.Fatal("output differs", len(got))
	}
}

func TestModes(t *testing.T) {
	for in, want := range map[string]string{
		"plain text":                        "",
		"\x1b[1;31mred":                     "\x1b[1;31m",
		"\x1b[1;31mred\x1b[0m":              "",
		"\x1b[31;1m\x1b[22;39m":             "",
		"\x1b[38;5;200;48;2;1;2;3mx":        "\x1b[38;5;200;48;2;1;2;3m",
		"\x1b[38:2::1:2:3mx":                "\x1b[38:2::1:2:3m",
		"\x1b[?1049h\x1b[?25l\x1b[?2004h":   "\x1b[?1049h\x1b[?25l\x1b[?2004h",
		"\x1b[?1049h\x1b[?1049l":            "",
		"\x1b]0;title\x1b[31m":              "\x1b[31m",
		"\x1b]0;title\x1b\\\x1b[32m":        "\x1b[32m",
		"\x1b(0lqk":                         "\x1b(0",
		"\x1b(0lqk\x1b(B":                   "",
		"\x1b=\x1b[4 q":                     "\x1b=\x1b[4 q",
		"\x1b[?25l\x1bc":                    "",
		"\x1b[?9999h\x1b[999999999999999mx": "",
		"\x1b[31\x1b[32m":                   "\x1b[32m",
	} {
		for cut := 0; cut <= len(in); cut++ {
			var m modes
			m.write([]byte(in[:cut]))
			m.write([]byte(in[cut:]))
			if got := m.prepare(); got != want {
				t.Errorf("%q cut at %d: %q, expected %q", in, cut, got, want)
			}
		}
	}
}

func FuzzModes(f *testing.F) {
	f.Add([]byte("\x1b[38;5m\x1b[;;;m\x1b]x\x1b"))
	f.Fuzz(func(t *testing.T, b []byte) {
		var m modes
		m.write(b)
		var again modes
		again.write([]byte(m.prepare()))
		if m.prepare() != again.prepare() {
			t.Fatalf("%q then %q", m.prepare(), again.prepare())
		}
	})
}
