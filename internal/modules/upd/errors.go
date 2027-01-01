package upd

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"
)

// Problem is one of the last errors of Core.
type Problem struct {
	At    time.Time `json:"at"`
	Level string    `json:"level"` // warning or error
	Text  string    `json:"text"`
}

// ring keeps the last errors in memory. They also stand in the journal of the
// system, which Core cannot read.
type ring struct {
	mu sync.Mutex
	l  []Problem
}

const ringSize, problemSize = 300, 500

func (r *ring) add(p Problem) {
	if t := []rune(p.Text); len(t) > problemSize {
		p.Text = string(t[:problemSize]) + "…"
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.l = append(r.l, p); len(r.l) > ringSize {
		r.l = append([]Problem{}, r.l[len(r.l)-ringSize:]...)
	}
}

// since returns the errors from a time on, newest first.
func (r *ring) since(t time.Time, most int) []Problem {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []Problem{}
	for i := len(r.l) - 1; i >= 0 && len(out) < most; i-- {
		if r.l[i].At.Before(t) {
			break
		}
		out = append(out, r.l[i])
	}
	return out
}

// listener passes everything on and remembers warnings and errors.
type listener struct {
	slog.Handler
	r *ring
}

func (h *listener) Handle(ctx context.Context, rec slog.Record) error {
	if rec.Level >= slog.LevelWarn {
		var b strings.Builder
		b.WriteString(rec.Message)
		rec.Attrs(func(a slog.Attr) bool {
			b.WriteString(" " + a.Key + "=" + a.Value.String())
			return true
		})
		p := Problem{At: rec.Time.UTC(), Level: "warning", Text: strings.Join(strings.Fields(b.String()), " ")}
		if rec.Level >= slog.LevelError {
			p.Level = "error"
		}
		h.r.add(p)
	}
	return h.Handler.Handle(ctx, rec)
}

func (h *listener) WithAttrs(a []slog.Attr) slog.Handler {
	return &listener{h.Handler.WithAttrs(a), h.r}
}
func (h *listener) WithGroup(n string) slog.Handler { return &listener{h.Handler.WithGroup(n), h.r} }
