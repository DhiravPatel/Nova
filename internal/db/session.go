package db

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Open begins an operation in the part that has the connections.
type Open = func(ctx context.Context, op string, in any) (*rpc.Call, error)

// Through is the way for a part that knows Core by its account and needs no
// ticket.
func Through(dial rpc.Dialer) Open {
	return func(ctx context.Context, op string, in any) (*rpc.Call, error) {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		return rpc.Open(ctx, dial, rpc.Request{Op: op, Params: b})
	}
}

// Try tests the way to a database step by step.
func Try(ctx context.Context, open Open, a Address) (t Test, err error) {
	c, err := open(ctx, OpTest, a)
	if err != nil {
		return t, err
	}
	defer c.Close()
	b, err := c.Result()
	if err != nil {
		return t, err
	}
	return t, json.Unmarshal(b, &t)
}

// Session is a connection to a database as Core sees it. One statement runs at
// a time; others wait.
type Session struct {
	Hello Hello

	call *rpc.Call
	turn chan struct{}
	mu   sync.Mutex
	next int64
	dead error
	gone chan struct{}
	once sync.Once
}

// stopTime limits the wait for a statement that was told to stop.
const stopTime = 10 * time.Second

// Connect opens a session. It lives until Close or the end of ctx.
func Connect(ctx context.Context, open Open, a Address) (*Session, error) {
	c, err := open(ctx, OpSession, a)
	if err != nil {
		return nil, err
	}
	s := &Session{call: c, turn: make(chan struct{}, 1), gone: make(chan struct{})}
	x, err := s.recv()
	switch {
	case err != nil:
		c.Close()
		return nil, err
	case x.Failure != nil:
		c.Close()
		return nil, x.Failure
	case x.Hello == nil:
		c.Close()
		return nil, errors.New("db: no greeting")
	}
	s.Hello = *x.Hello
	return s, nil
}

func (s *Session) Close() { s.end(&Failure{Class: FailConnection, Message: "closed"}) }

// Gone is closed as soon as the session is known to be over.
func (s *Session) Gone() <-chan struct{} { return s.gone }

func (s *Session) end(err error) {
	s.once.Do(func() {
		s.mu.Lock()
		s.dead = err
		s.mu.Unlock()
		close(s.gone)
		s.call.Close()
	})
}

func (s *Session) recv() (answer, error) {
	f, err := s.call.Recv()
	if err != nil {
		var x *fault.Fault
		if errors.As(err, &x) {
			return answer{}, err
		}
		return answer{}, &Failure{Class: FailConnection, Message: "the connection ended"}
	}
	var x answer
	if err := json.Unmarshal(f.Message, &x); err != nil {
		return x, err
	}
	return x, nil
}

func (s *Session) do(ctx context.Context, x ask, each func(answer) error, feed func(over <-chan struct{}) error) (d Done, err error) {
	select {
	case s.turn <- struct{}{}:
		defer func() { <-s.turn }()
	case <-ctx.Done():
		return d, asFailure(ctx.Err())
	case <-s.gone:
	}
	s.mu.Lock()
	dead := s.dead
	s.next++
	x.ID = s.next
	s.mu.Unlock()
	if dead != nil {
		return d, dead
	}
	if ctx.Err() != nil {
		return d, asFailure(ctx.Err())
	}
	if err := s.call.Send(x); err != nil {
		s.end(&Failure{Class: FailConnection, Message: "the connection ended"})
		return d, s.dead
	}
	// Ending ctx stops the statement in the database, not only the waiting.
	over := make(chan struct{})
	var once sync.Once
	halt := func() {
		once.Do(func() {
			select {
			case <-over:
				return
			default:
			}
			_ = s.call.Send(ask{ID: x.ID, Do: doStop})
			go func() {
				t := time.NewTimer(stopTime)
				defer t.Stop()
				select {
				case <-over:
				case <-s.gone:
				case <-t.C:
					s.end(&Failure{Class: FailConnection, Message: "no answer after stopping"})
				}
			}()
		})
	}
	stop := context.AfterFunc(ctx, halt)
	defer stop()
	defer close(over)
	var fed chan error
	var answered chan struct{} // the database has decided; more rows are of no use
	if feed != nil {
		fed = make(chan error, 1)
		answered = make(chan struct{})
		go func() {
			err := feed(answered)
			if err != nil {
				halt()
			}
			fed <- err
		}()
	}
	var own error // of each: the rest is still read, the session stays usable
	for {
		a, err := s.recv()
		if err != nil {
			s.end(err)
			return d, err
		}
		if a.ID != x.ID {
			continue
		}
		switch {
		case a.Done != nil || a.Failure != nil:
			if fed != nil {
				close(answered)
				select {
				case err := <-fed:
					if err != nil {
						return d, err
					}
				case <-s.gone:
				}
			}
			if own != nil {
				return d, own
			}
			if a.Failure != nil {
				if ctx.Err() != nil && a.Failure.Class == FailStopped {
					return d, asFailure(ctx.Err())
				}
				return d, a.Failure
			}
			return *a.Done, nil
		case each != nil && own == nil:
			if own = each(a); own != nil {
				halt()
			}
		}
	}
}

// Run runs one statement and hands on its result in portions. columns may be
// nil. An error of the functions stops the statement.
func (s *Session) Run(ctx context.Context, q Query, columns func([]Column) error, rows func([][]Cell) error) (Done, error) {
	return s.do(ctx, ask{Do: doRun, Query: &q}, func(a answer) error {
		if a.Columns != nil && columns != nil {
			if err := columns(a.Columns); err != nil {
				return err
			}
		}
		if len(a.Rows) > 0 && rows != nil {
			return rows(a.Rows)
		}
		return nil
	}, nil)
}

type Result struct {
	Columns []Column `json:"columns"`
	Rows    [][]Cell `json:"rows"`
	Done
}

// All runs one statement and returns its whole result.
func (s *Session) All(ctx context.Context, q Query) (Result, error) {
	r := Result{Columns: []Column{}, Rows: [][]Cell{}}
	d, err := s.Run(ctx, q, func(c []Column) error { r.Columns = c; return nil }, func(x [][]Cell) error { r.Rows = append(r.Rows, x...); return nil })
	r.Done = d
	return r, err
}

func (s *Session) Begin(ctx context.Context, b Begin) error {
	_, err := s.do(ctx, ask{Do: doBegin, Begin: &b}, nil, nil)
	return err
}

// Commit makes the open step final. If the connection is lost meanwhile,
// nobody can say whether it became final; the class is then FailConnection.
func (s *Session) Commit(ctx context.Context) error {
	_, err := s.do(ctx, ask{Do: doCommit}, nil, nil)
	return err
}

func (s *Session) Rollback(ctx context.Context) error {
	_, err := s.do(ctx, ask{Do: doRollback}, nil, nil)
	return err
}

// Load brings in rows. next returns no rows at the end.
func (s *Session) Load(ctx context.Context, l Load, next func() ([][]Cell, error)) (Done, error) {
	return s.do(ctx, ask{Do: doLoad, Load: &l}, nil, func(over <-chan struct{}) error {
		for {
			select {
			case <-over:
				return s.call.Send(ask{Do: doEnd})
			default:
			}
			r, err := next()
			if err != nil {
				return err
			}
			if len(r) == 0 {
				return s.call.Send(ask{Do: doEnd})
			}
			if err := s.call.Send(ask{Do: doRows, Rows: r}); err != nil {
				return err
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
		}
	})
}
