package hook

import (
	"time"

	"github.com/nova-desktop/nova/internal/release"
)

// Pick says what follows from new commits.
type Pick struct {
	Commit string `json:"commit,omitempty"` // to release, "" for nothing
	// Skipped are not released on their own: something newer is, or their
	// message asks for it (Skip). The newest is first.
	Skipped []release.CommitInfo `json:"skipped"`
	// Jump: the branch was rewritten, so the former release is not among the
	// ancestors of this one.
	Jump bool `json:"jump,omitempty"`
}

// Newest chooses among everything that arrived since the last look. last is
// the commit that was released or tried last, "" for none; c are the commits
// from there to the end of the branch, the newest first, where the trigger
// names folders only those that touch them.
func Newest(last string, c release.Commits) Pick {
	p := Pick{Skipped: []release.CommitInfo{}}
	if c.Commit == "" || c.Commit == last {
		return p
	}
	p.Jump = last != "" && (c.Back || c.Jump || c.Gone)
	if last != "" && (c.Back || p.Jump && len(c.Commits) == 0) {
		// The branch was set back: nothing is new, but its state is another one.
		p.Commit = c.Commit
		return p
	}
	for _, x := range c.Commits {
		if x.ID == last {
			break
		}
		if p.Commit == "" && !x.Skip {
			p.Commit = x.ID
			if last == "" {
				break // what is older was never waiting
			}
			continue
		}
		p.Skipped = append(p.Skipped, x)
	}
	if p.Commit == "" {
		p.Jump = false
	}
	return p
}

const (
	askEvery = time.Minute
	askMost  = 15 * time.Minute
	// A host that names a later time than this is not believed.
	askLatest = time.Hour
)

// Wait is the time between two questions after so many failures in a row.
func Wait(failures int) time.Duration {
	d := askEvery
	for range min(max(failures, 0), 10) {
		d *= 2
	}
	return min(d, askMost)
}

// Next is the time of the next question. until comes from a host that asked for
// patience (data "until" of DEP-HOST-BUSY); the zero value means none.
func Next(now time.Time, failures int, until time.Time) time.Time {
	t := now.Add(Wait(failures))
	if until.After(t) {
		t = until
	}
	if m := now.Add(askLatest); t.After(m) {
		t = m
	}
	return t
}
