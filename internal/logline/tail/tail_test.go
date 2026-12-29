package tail

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/logline"
)

func add(t *testing.T, p, s string) {
	t.Helper()
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(s); err != nil {
		t.Fatal(err)
	}
}

func next(t *testing.T, x *Tail, want string) string {
	t.Helper()
	l, err := x.Next()
	if err != nil || l.Text != want {
		t.Fatalf("%.80q, %v; expected %q", l.Text, err, want)
	}
	return l.Pos
}

func TestLOG02_T02_FilesContinueAtTheirPosition(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	p := filepath.Join(t.TempDir(), "x.log")
	open := func() (*os.File, error) { return os.Open(p) }
	for i := range 30_000 {
		if i%10_000 == 0 {
			add(t, p, strings.Repeat("filler\n", 10_000))
		}
	}
	add(t, p, "one\ntwo\r\nthree")
	x, err := New(ctx, open, 2, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { x.Close() }()
	pos := next(t, x, "two") // the unfinished line counts as the last one
	add(t, p, " more\nfour\n")
	next(t, x, "three more")
	next(t, x, "four")
	// After an interruption nothing is missing and nothing comes twice.
	var at int64
	_, _ = fmt.Sscan(pos, &at)
	y, err := New(ctx, open, 500, at, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { y.Close() }()
	next(t, y, "three more")
	next(t, y, "four")
	// Exchanged by logrotate, with a last line in the old file.
	add(t, p, "last\n")
	if err := os.Rename(p, p+".1"); err != nil {
		t.Fatal(err)
	}
	add(t, p, "new file\n")
	next(t, x, "last")
	next(t, x, "new file")
	// Cut in place.
	if err := os.WriteFile(p, []byte("cut\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	next(t, x, "cut")
	// A position behind the end belongs to a former file.
	z, err := New(ctx, open, 5, 1<<30, 3)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	next(t, z, "cut")
	if _, err := z.Next(); !errors.Is(err, io.EOF) {
		t.Error(err)
	}
	// One endless line stays within limits.
	add(t, p, strings.Repeat("a b ", 200_000)+"\nafter\n")
	l, err := x.Next()
	if err != nil || len(l.Text) > logline.MaxLine || len(l.Text)+l.Cut != 800_000 {
		t.Error(len(l.Text), l.Cut, err)
	}
	next(t, x, "after")
}
