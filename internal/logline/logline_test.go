package logline

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func TestLOG02_T01_CleanForeignText(t *testing.T) {
	for in, want := range map[string]string{
		"plain\ttext": "plain\ttext", "\x1b[31mred\x1b[0m": "red", "\x1b]0;title\x07x": "x", "\x1b]8;;https://evil\x1b\\link\x1b]8;;\x1b\\": "link", "\x1b]0;no end": "0;no end",
		"10%\r50%\rdone\r": "done", "ab\bc": "ac", "a\x00b\x07c": "abc", "bro\xffken": "bro\ufffdken", "\u202egpj.exe": "gpj.exe", "zero\u200bwidth": "zerowidth", "\u009b31mx": "x", "Grüße 世界 👩\u200d💻": "Grüße 世界 👩\u200d💻",
		"\x1b(Bx": "x", "\x1bPq#0\x1b\\y": "y", "\x1b": "", "a\u2028b": "ab", "pass\x1b[1mword=hunter2": "password=hunter2", "\r\n": "",
	} {
		if got := Clean(in); got != want {
			t.Errorf("%q → %q, expected %q", in, got, want)
		}
	}
}

func TestLOG02_T01_Levels(t *testing.T) {
	for in, want := range map[string]string{
		`{"level":"error","msg":"x"}`: Error, `{"level":50,"msg":"x"}`: Error, "ts=1 level=warn msg=x": Warning, "2026-12-27 10:00:00 ERROR [main] x": Error, "[error] 7#7: *1 open() failed": Error, "WARN: disk": Warning, "error: no such file": Error,
		"E1227 10:00:00.000000 1 x.go:1] y": Error, "I1227 10:00:00.000000 1 x.go:1] y": Info, "2026-12-27 10:00:00.000 UTC [1] FATAL:  password": Error, "2026-12-27 10:00:00.000 UTC [1] LOG:  ready": Info, "[I 10:00 server] x": "",
		"0 errors found": "", "no error here": "", "GET /error 200": "", "info about the shop": "", "Traceback (most recent call last):": Error, "": "", "[W] x": Warning, "DEBUG x": Debug, "err=nil level=info": Info,
	} {
		if got := Level(in); got != want {
			t.Errorf("%q: %q, expected %q", in, got, want)
		}
	}
}

func TestLOG02_T01_LongLinesAreCut(t *testing.T) {
	s, cut := Shorten(strings.Repeat("ä ", MaxLine) + "end")
	if len(s) > MaxLine || cut == 0 || len(s)+cut != 3*MaxLine+3 || !utf8.ValidString(s) {
		t.Error(len(s), cut)
	}
	// A key at the cut is dropped as a whole.
	s, _ = Shorten(strings.Repeat("a", MaxLine-20) + " key=secretsecretsecretsecretsecret")
	if strings.Contains(s, "secret") {
		t.Error(s[len(s)-30:])
	}
}

func TestLOG02_T01_PumpWaitsForTheReader(t *testing.T) {
	var n atomic.Int64
	sent, live := 0, 0
	block := make(chan struct{})
	err := Pump(context.Background(), func() (Raw, error) {
		if n.Load() == 5000 {
			<-block
			return Raw{}, io.EOF
		}
		n.Add(1)
		return Raw{Text: "x"}, nil
	}, func(b Batch) error {
		if sent += len(b.Lines); sent < 1500 {
			time.Sleep(20 * time.Millisecond)
			if ahead := int(n.Load()) - sent; ahead > 2*batchLines+2 {
				t.Errorf("%d lines were read ahead", ahead)
			}
		}
		if b.Live {
			live++
			close(block)
		}
		return nil
	})
	if !errors.Is(err, io.EOF) || sent != 5000 || live != 1 {
		t.Error(err, sent, live)
	}
}

func FuzzClean(f *testing.F) {
	f.Add("\x1b[31m\u202e\x9b\xc2\x9b")
	f.Fuzz(func(t *testing.T, s string) {
		c := Clean(s)
		if !utf8.ValidString(c) || strings.ContainsAny(c, "\x1b\r\n\x00\u009b\u202e") {
			t.Fatalf("%q → %q", s, c)
		}
		Level(c)
	})
}
