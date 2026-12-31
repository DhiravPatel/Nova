package dialect

import (
	"context"
	"time"

	"github.com/nova-desktop/nova/internal/db"
)

// Session is what Perform needs; *db.Session has it.
type Session interface {
	Runner
	Begin(ctx context.Context, b db.Begin) error
	Commit(ctx context.Context) error
	Rollback(ctx context.Context) error
}

// cleanTime limits the cleaning up after a failure or a stop.
const cleanTime = 30 * time.Second

// Perform runs planned steps: those of one part together or not at all, those
// outside alone. It returns the number of steps that are final and the first
// failure. each may be nil; it is told a step before that runs.
func Perform(ctx context.Context, s Session, l []Step, each func(int)) (final int, err error) {
	open := false
	for i := 0; i < len(l) && err == nil; i++ {
		x := l[i]
		if open && (x.Outside || x.Part != l[i-1].Part) {
			open = false
			if err = s.Commit(ctx); err != nil {
				break
			}
			final = i
		}
		if !x.Outside && !open {
			if err = s.Begin(ctx, db.Begin{HoldMs: (10 * time.Minute).Milliseconds()}); err != nil {
				break
			}
			open = true
		}
		if each != nil {
			each(i)
		}
		var r db.Result
		r, err = s.All(ctx, db.Query{SQL: x.SQL, Args: x.Args, Rows: 1, TimeoutMs: left(ctx)})
		if err == nil && x.Empty && len(r.Rows) > 0 {
			err = &db.Failure{Class: db.FailReference, Message: "rows without a partner are left"}
		}
		if err == nil && x.Outside {
			final = i + 1
		}
		if err != nil && x.OnFail != "" {
			clean(ctx, s, x.OnFail)
		}
	}
	if open && err == nil {
		if err = s.Commit(ctx); err == nil {
			final, open = len(l), false
		}
	}
	if err == nil {
		return final, nil
	}
	if open {
		c, end := context.WithTimeout(context.WithoutCancel(ctx), cleanTime)
		_ = s.Rollback(c)
		end()
	}
	for _, x := range l[final:] {
		if x.Always {
			clean(ctx, s, x.SQL)
		}
	}
	return final, err
}

// clean runs a statement although ctx may be over. If it fails, the session is
// of no use anyway, and the first failure is the one to tell.
func clean(ctx context.Context, s Session, sql string) {
	c, end := context.WithTimeout(context.WithoutCancel(ctx), cleanTime)
	defer end()
	_, _ = s.All(c, db.Query{SQL: sql, TimeoutMs: cleanTime.Milliseconds()})
}

// left is the time that ctx still gives, at most a day.
func left(ctx context.Context) int64 {
	if t, ok := ctx.Deadline(); ok {
		return max(time.Until(t).Milliseconds(), 1)
	}
	return (24 * time.Hour).Milliseconds()
}
