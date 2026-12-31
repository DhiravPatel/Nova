package db

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
)

// toy is an engine that knows a few words.
type toy struct {
	mu     sync.Mutex
	open   bool
	back   int
	closed chan struct{}
	loaded int
}

func (t *toy) Hello() Hello { return Hello{Kind: Postgres, Version: "16.4", Number: 160004} }
func (t *toy) Run(ctx context.Context, q Query, out Sink) (Done, error) {
	switch {
	case q.SQL == "sleep":
		<-ctx.Done()
		return Done{}, ctx.Err()
	case q.SQL == "wrong":
		return Done{}, &Failure{Class: FailSyntax, Position: 3, Message: "wrong"}
	case strings.HasPrefix(q.SQL, "rows"):
		c := NewCollector(q, out)
		if err := out.Columns([]Column{{Name: "a", Type: "int4", Class: Number}, {Name: "b", Type: "text", Class: Text}}); err != nil {
			return Done{}, err
		}
		for range 5000 {
			more, err := c.Add([]Cell{String("1"), Null()})
			if err != nil {
				return Done{}, err
			}
			if !more {
				break
			}
		}
		return c.End()
	}
	return Done{Affected: 3}, nil
}
func (t *toy) set(open bool, back int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.open, t.back = open, t.back+back
}
func (t *toy) Begin(context.Context, Begin) error { t.set(true, 0); return nil }
func (t *toy) Commit(context.Context) error       { t.set(false, 0); return nil }
func (t *toy) Rollback(context.Context) error     { t.set(false, 1); return nil }
func (t *toy) Load(ctx context.Context, l Load, next func() ([][]Cell, error)) (Done, error) {
	if l.Table == "refuses" {
		return Done{}, &Failure{Class: FailTable, Message: "no such table"}
	}
	var n int64
	for {
		r, err := next()
		if err != nil || len(r) == 0 {
			return Done{Affected: n}, err
		}
		n += int64(len(r))
	}
}
func (t *toy) Close() { close(t.closed) }

func start(t *testing.T) (*toy, *Session) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "nvdb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "s")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	e := &toy{closed: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	srv := &rpc.Server{Allow: func(rpc.Peer) bool { return true }, Handler: func(ctx context.Context, _ rpc.Peer, r rpc.Request, s *rpc.Stream) (any, error) {
		var a Address
		if err := ops.Decode(r.Params, &a); err != nil {
			return nil, err
		}
		return nil, ServeSession(ctx, func(context.Context, Address) (Engine, error) {
			if a.Password == "wrong" {
				return nil, &Failure{Class: FailPassword, Message: "no"}
			}
			return e, nil
		}, a, s)
	}}
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(ctx, l) }()
	t.Cleanup(func() { cancel(); <-done })
	if _, err := Connect(ctx, Through(rpc.Unix(path)), Address{Password: "wrong"}); !Is(err, FailPassword) {
		t.Fatal("a refused password:", err)
	}
	s, err := Connect(ctx, Through(rpc.Unix(path)), Address{Kind: Postgres})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return e, s
}

func TestSession(t *testing.T) {
	_, s := start(t)
	ctx := context.Background()
	if s.Hello.Number != 160004 {
		t.Fatal(s.Hello)
	}
	r, err := s.All(ctx, Query{SQL: "rows", Rows: 1200})
	if err != nil || len(r.Rows) != 1200 || !r.Cut || r.Done.Rows != 1200 || len(r.Columns) != 2 || !r.Rows[0][1].Null {
		t.Fatal(len(r.Rows), r.Done, err)
	}
	if r, err = s.All(ctx, Query{SQL: "rows", Stream: true}); err != nil || len(r.Rows) != 5000 || r.Cut {
		t.Fatal(len(r.Rows), err)
	}
	if _, err := s.All(ctx, Query{SQL: "wrong"}); !Is(err, FailSyntax) || Failed(err).Position != 3 {
		t.Fatal(err)
	}
	// The receiver has enough: the session stays usable.
	mine := errors.New("enough")
	if _, err := s.Run(ctx, Query{SQL: "rows", Stream: true}, nil, func([][]Cell) error { return mine }); !errors.Is(err, mine) {
		t.Fatal(err)
	}
	if d, err := s.Run(ctx, Query{SQL: "x"}, nil, nil); err != nil || d.Affected != 3 {
		t.Fatal(d, err)
	}
}

func TestStopAndTimeLimit(t *testing.T) {
	_, s := start(t)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := s.All(ctx, Query{SQL: "sleep"}); !Is(err, FailTimeout, FailStopped) {
		t.Fatal("stopped by the caller:", err)
	}
	if _, err := s.All(context.Background(), Query{SQL: "sleep", TimeoutMs: 40}); !Is(err, FailTimeout) {
		t.Fatal("time limit:", err)
	}
	if _, err := s.All(context.Background(), Query{SQL: "x"}); err != nil {
		t.Fatal("afterwards:", err)
	}
}

// An open step that nobody decides about is taken back, and neither a further
// statement nor the late decision counts outside of it.
func TestOpenStepExpires(t *testing.T) {
	e, s := start(t)
	ctx := context.Background()
	if err := s.Begin(ctx, Begin{HoldMs: 1000}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(600 * time.Millisecond)
	if _, err := s.All(ctx, Query{SQL: "x"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(600 * time.Millisecond)
	if _, err := s.All(ctx, Query{SQL: "x"}); err != nil {
		t.Fatal("the statement in between counts as life:", err)
	}
	time.Sleep(1300 * time.Millisecond)
	if _, err := s.All(ctx, Query{SQL: "x"}); !Is(err, FailExpired) {
		t.Fatal(err)
	}
	if err := s.Commit(ctx); !Is(err, FailExpired) {
		t.Fatal(err)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.open || e.back != 1 {
		t.Fatal(e.open, e.back)
	}
}

func TestLoad(t *testing.T) {
	_, s := start(t)
	ctx := context.Background()
	feed := func(n int) func() ([][]Cell, error) {
		return func() ([][]Cell, error) {
			if n == 0 {
				return nil, nil
			}
			n--
			return [][]Cell{{String("a")}, {String("b")}}, nil
		}
	}
	if d, err := s.Load(ctx, Load{Table: "t"}, feed(500)); err != nil || d.Affected != 1000 {
		t.Fatal(d, err)
	}
	if _, err := s.Load(ctx, Load{Table: "refuses"}, feed(100_000_000)); !Is(err, FailTable) {
		t.Fatal(err)
	}
	mine := errors.New("the file ended")
	if _, err := s.Load(ctx, Load{Table: "t"}, func() ([][]Cell, error) { return nil, mine }); !errors.Is(err, mine) {
		t.Fatal(err)
	}
	if _, err := s.All(ctx, Query{SQL: "x"}); err != nil {
		t.Fatal(err)
	}
}

func TestCallerGoneClosesTheConnection(t *testing.T) {
	e, s := start(t)
	if err := s.Begin(context.Background(), Begin{HoldMs: 60_000}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	select {
	case <-e.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("the connection stayed open")
	}
	if _, err := s.All(context.Background(), Query{SQL: "x"}); !Is(err, FailConnection) {
		t.Fatal(err)
	}
}

func TestCell(t *testing.T) {
	c := NewCollector(Query{}, nil)
	long := strings.Repeat("ä", CellMax)
	for _, x := range []Cell{Null(), String(""), String("null"), Bytes([]byte{0, 255}), c.Cell([]byte(long), false), c.Cell([]byte(long), true)} {
		b, err := json.Marshal(x)
		if err != nil {
			t.Fatal(err)
		}
		var y Cell
		if err := json.Unmarshal(b, &y); err != nil || y != x {
			t.Fatalf("%s became %+v, %v", b[:min(len(b), 80)], y, err)
		}
	}
	if x := c.Cell([]byte(long), false); x.Size != 2*CellMax || strings.ContainsRune(x.Text, '\uFFFD') {
		t.Fatal(x.Size)
	}
}
