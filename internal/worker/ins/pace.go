package ins

import (
	"context"
	"time"
)

// pace keeps the search at one part in `share` of one processor. It counts the
// time in which this thread really worked, so waiting for a disk costs nothing.
type pace struct {
	began, used time.Duration
	at          time.Time
	free        func()
}

func newPace() *pace {
	p := &pace{free: hold(), at: time.Now()}
	p.began = worked()
	return p
}

func (p *pace) end() { p.free() }

// rest sleeps until the work done so far is a small enough part of the time.
func (p *pace) rest(ctx context.Context) {
	p.used = worked() - p.began
	due := p.used*share - time.Since(p.at)
	if due < 5*time.Millisecond {
		return
	}
	t := time.NewTimer(min(due, time.Second))
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
