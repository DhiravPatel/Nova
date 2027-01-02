package nets

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNET03_T06_NamesOfStrangers(t *testing.T) {
	var n atomic.Int32
	b := &book{names: map[string]entry{}, ask: func(_ context.Context, a string) ([]string, error) {
		n.Add(1)
		switch a {
		case "203.0.113.1":
			return []string{"good.example."}, nil
		case "203.0.113.2":
			return []string{"<script>alert(1)</script>."}, nil
		case "203.0.113.3":
			return []string{strings.Repeat("a.", 400)}, nil
		}
		return nil, errors.New("no such name")
	}}
	in := []string{"203.0.113.1", "203.0.113.2", "203.0.113.3", "203.0.113.4", "-x", "fe80::1%eth0;id", "a.example"}
	for range 2 {
		out := b.look(t.Context(), in)
		if len(out) != 4 || out["203.0.113.1"] != "good.example" || out["203.0.113.2"]+out["203.0.113.3"]+out["203.0.113.4"] != "" {
			t.Fatalf("%q", out)
		}
	}
	if n := n.Load(); n != 4 {
		t.Errorf("asked %d times", n)
	}
}

func TestNET03_NamesDoNotHoldUp(t *testing.T) {
	b := &book{names: map[string]entry{}, ask: func(ctx context.Context, _ string) ([]string, error) { <-ctx.Done(); return nil, ctx.Err() }}
	begun := time.Now()
	if out := b.look(t.Context(), []string{"203.0.113.1"}); len(out) != 0 || len(b.names) != 0 || time.Since(begun) > 10*time.Second {
		t.Fatal(out, time.Since(begun))
	}
}
