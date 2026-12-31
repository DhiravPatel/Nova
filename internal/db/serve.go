package db

import (
	"context"
	"errors"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Sink receives a result: the columns once, then the rows in portions.
type Sink interface {
	Columns([]Column) error
	Rows([][]Cell) error
}

// Engine is one connection to a database. Its methods are called one after
// another. Ending the context ends the statement inside the database too, and
// the engine stays usable; errors are *Failure.
type Engine interface {
	Hello() Hello
	Run(ctx context.Context, q Query, out Sink) (Done, error)
	Begin(ctx context.Context, b Begin) error
	Commit(ctx context.Context) error
	Rollback(ctx context.Context) error
	// Load asks next for portions until it returns none.
	Load(ctx context.Context, l Load, next func() ([][]Cell, error)) (Done, error)
	Close()
}

type Opener func(ctx context.Context, a Address) (Engine, error)

const (
	openTime  = 15 * time.Second
	closeTime = 10 * time.Second
	timeMax   = 24 * time.Hour // for imports and exports in the background
	holdMax   = 10 * time.Minute
)

type sink struct {
	s  *rpc.Stream
	id int64
}

func (k sink) Columns(c []Column) error { return k.s.Send(answer{ID: k.id, Columns: c}) }
func (k sink) Rows(r [][]Cell) error {
	if len(r) == 0 {
		return nil
	}
	return k.s.Send(answer{ID: k.id, Rows: r})
}

func asFailure(err error) *Failure {
	if f := Failed(err); f != nil {
		return f
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return &Failure{Class: FailTimeout, Message: "time limit"}
	case errors.Is(err, context.Canceled):
		return &Failure{Class: FailStopped, Message: "stopped"}
	}
	return &Failure{Class: FailOther, Message: err.Error()}
}

func within(ms int64) time.Duration {
	d := time.Duration(ms) * time.Millisecond
	if ms <= 0 || d <= 0 || d > timeMax {
		return timeMax
	}
	return d
}

// ServeSession answers one session until its caller has gone. Then the engine
// is closed, and with it goes everything that was not made final.
func ServeSession(ctx context.Context, open Opener, a Address, s *rpc.Stream) error {
	octx, stop := context.WithTimeout(s.Context(), openTime)
	e, err := open(octx, a)
	stop()
	if err != nil {
		return s.Send(answer{Failure: asFailure(err)})
	}
	defer e.Close()
	h := e.Hello()
	if err := s.Send(answer{Hello: &h}); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(s.Context())
	defer cancel()

	asks, rows := make(chan ask), make(chan ask)
	stops := make(chan int64, 16)
	go func() {
		defer cancel()
		defer close(asks)
		for {
			f, err := s.Recv()
			if err != nil || f.Message == nil {
				return
			}
			var x ask
			if ops.Decode(f.Message, &x) != nil {
				return
			}
			to := asks
			switch x.Do {
			case doStop:
				select {
				case stops <- x.ID:
				default:
				}
				continue
			case doRows, doEnd:
				to = rows
			}
			select {
			case to <- x:
			case <-ctx.Done():
				return
			}
		}
	}()

	var hold time.Duration // of the open step; 0 without one
	expired := false
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	for {
		var x ask
		var ok bool
		select {
		case <-timer.C:
			// Nobody has decided: an open step makes others wait.
			rctx, end := context.WithTimeout(context.WithoutCancel(ctx), closeTime)
			err := e.Rollback(rctx)
			end()
			if err != nil {
				return nil // closing the connection takes it back as well
			}
			hold, expired = 0, true
			continue
		case r := <-rows: // remains of an import that ended early
			_ = r
			continue
		case <-stops: // came too late
			continue
		case x, ok = <-asks:
			if !ok {
				return nil
			}
		}
		timer.Stop()
		d, err := func() (Done, error) {
			if expired && x.Do != doBegin {
				if x.Do == doRollback {
					expired = false
					return Done{}, nil
				}
				if x.Do == doCommit {
					expired = false
				}
				// A statement meant for the step must not run outside of it.
				return Done{}, &Failure{Class: FailExpired, Message: "the open step was taken back"}
			}
			limit := closeTime
			switch {
			case x.Query != nil:
				limit = within(x.Query.TimeoutMs)
			case x.Load != nil:
				limit = within(x.Load.TimeoutMs)
			case x.Do == doCommit:
				limit = 5 * time.Minute
			}
			rctx, end := context.WithTimeout(ctx, limit)
			defer end()
			finished := make(chan struct{})
			watched := make(chan struct{})
			go func() {
				defer close(watched)
				for {
					select {
					case id := <-stops:
						if id == x.ID {
							end()
							return
						}
					case <-finished:
						return
					}
				}
			}()
			defer func() { close(finished); <-watched }()
			start := time.Now()
			d, err := do(rctx, e, x, sink{s, x.ID}, rows)
			d.TookMs = time.Since(start).Milliseconds()
			if err != nil && errors.Is(rctx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
				err = &Failure{Class: FailTimeout, Message: "time limit"}
			}
			return d, err
		}()
		if ctx.Err() != nil {
			return nil
		}
		switch x.Do {
		case doBegin:
			expired = false
			if err == nil {
				hold = min(max(time.Duration(x.Begin.HoldMs)*time.Millisecond, time.Second), holdMax)
			}
		case doCommit, doRollback:
			hold = 0
		}
		if hold > 0 {
			timer.Reset(hold)
		}
		a := answer{ID: x.ID, Done: &d}
		if err != nil {
			a = answer{ID: x.ID, Failure: asFailure(err)}
		}
		if err := s.Send(a); err != nil {
			return err
		}
	}
}

func do(ctx context.Context, e Engine, x ask, out Sink, rows <-chan ask) (Done, error) {
	switch {
	case x.Do == doRun && x.Query != nil:
		q := *x.Query
		if q.Stream {
			q.Rows, q.Bytes = 0, 0
		} else {
			if q.Rows <= 0 || q.Rows > RowsMax {
				q.Rows = RowsMax
			}
			if q.Bytes <= 0 || q.Bytes > BytesMax {
				q.Bytes = BytesMax
			}
		}
		return e.Run(ctx, q, out)
	case x.Do == doBegin && x.Begin != nil:
		return Done{}, e.Begin(ctx, *x.Begin)
	case x.Do == doCommit:
		return Done{}, e.Commit(ctx)
	case x.Do == doRollback:
		return Done{}, e.Rollback(ctx)
	case x.Do == doLoad && x.Load != nil:
		return e.Load(ctx, *x.Load, func() ([][]Cell, error) {
			select {
			case r := <-rows:
				if r.Do == doEnd {
					return nil, nil
				}
				return r.Rows, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		})
	}
	return Done{}, fault.NotFound()
}

// Collector gathers rows into portions for a Sink and watches over the limits.
// Every engine delivers through it, so all keep the same limits.
type Collector struct {
	out   Sink
	q     Query
	rows  [][]Cell
	size  int
	total int64
	n     int64
	Cut   bool
}

func NewCollector(q Query, out Sink) *Collector { return &Collector{out: out, q: q} }

// Cell shortens a value. binary is told by the engine, by the kind of column.
func (c *Collector) Cell(b []byte, binary bool) Cell {
	if b == nil {
		return Null()
	}
	limit, n := CellMax, len(b)
	if c.q.Whole {
		limit = WholeMax
	}
	if n > limit {
		b = b[:limit]
		if !binary {
			for len(b) > 0 && b[len(b)-1]&0xC0 == 0x80 {
				b = b[:len(b)-1]
			}
			if len(b) > 0 && b[len(b)-1] >= 0xC0 {
				b = b[:len(b)-1]
			}
		}
	}
	if binary {
		x := Bytes(b)
		x.Size = n
		return x
	}
	x := String(string(b))
	if n > limit {
		x.Size = n
	}
	return x
}

// Add takes a row and tells whether another one is wanted. If it is not, the
// row was too many and the engine has to stop fetching.
func (c *Collector) Add(row []Cell) (more bool, err error) {
	size := 0
	for _, x := range row {
		size += len(x.Text) + 8
	}
	if !c.q.Stream && (c.n >= int64(c.q.Rows) || c.n > 0 && c.total+int64(size) > c.q.Bytes) {
		c.Cut = true
		return false, nil
	}
	if c.size > 0 && c.size+size > BatchSize {
		if err := c.flush(); err != nil {
			return false, err
		}
	}
	c.rows = append(c.rows, row)
	c.size += size
	c.total += int64(size)
	c.n++
	if len(c.rows) >= batchRows {
		return true, c.flush()
	}
	return true, nil
}

func (c *Collector) flush() error {
	r := c.rows
	c.rows, c.size = nil, 0
	return c.out.Rows(r)
}

// End delivers the rest.
func (c *Collector) End() (Done, error) {
	return Done{Rows: c.n, Cut: c.Cut}, c.flush()
}
