package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
)

func serve(t *testing.T, srv *Server) Dialer {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "nr")
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "s")
	l, err := Listen(p, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(ctx, l) }()
	t.Cleanup(func() { cancel(); <-done; os.RemoveAll(dir) })
	return Unix(p)
}

func me() func(Peer) bool { return AllowUIDs(uint32(os.Getuid())) }

func TestResultFaultAndPanic(t *testing.T) {
	d := serve(t, &Server{Allow: me(), Handler: func(_ context.Context, _ Peer, r Request, _ *Stream) (any, error) {
		switch r.Op {
		case "ok":
			return map[string]string{"a": string(r.Params)}, nil
		case "bad":
			return nil, fault.Spec("FIL-08-E1")
		}
		panic("x")
	}})
	b, err := Do(t.Context(), d, Request{Op: "ok", Params: json.RawMessage(`1`)})
	if err != nil || string(b) != `{"a":"1"}` {
		t.Fatal(string(b), err)
	}
	_, err = Do(t.Context(), d, Request{Op: "bad"})
	if !errors.Is(err, fault.Spec("FIL-08-E1")) {
		t.Fatal(err)
	}
	if _, err = Do(t.Context(), d, Request{Op: "panic"}); fault.From(err).Code != "INTERNAL" {
		t.Fatal(err)
	}
}

func TestOtherAccountIsRefused(t *testing.T) {
	d := serve(t, &Server{Allow: AllowUIDs(4242), Handler: func(context.Context, Peer, Request, *Stream) (any, error) {
		t.Error("handler ran for a foreign account")
		return nil, nil
	}})
	if _, err := Do(t.Context(), d, Request{Op: "ok"}); err == nil {
		t.Fatal("accepted")
	}
}

func TestStreamBothWays(t *testing.T) {
	d := serve(t, &Server{Allow: me(), Handler: func(_ context.Context, _ Peer, _ Request, s *Stream) (any, error) {
		n, err := io.Copy(s, s.Reader())
		return n, err
	}})
	c, err := Open(t.Context(), d, Request{Op: "echo"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	want := bytes.Repeat([]byte("nova"), 300_000)
	go func() { _, _ = c.Write(want); _ = c.CloseSend() }()
	got, err := io.ReadAll(c.Reader())
	if err != nil || !bytes.Equal(got, want) {
		t.Fatal(len(got), err)
	}
	if r, err := c.Result(); err != nil || string(r) != "1200000" {
		t.Fatal(string(r), err)
	}
}

func TestCallerGoneStopsWork(t *testing.T) {
	stopped := make(chan struct{})
	d := serve(t, &Server{Allow: me(), Handler: func(ctx context.Context, _ Peer, _ Request, _ *Stream) (any, error) {
		<-ctx.Done()
		close(stopped)
		return nil, ctx.Err()
	}})
	c, err := Open(t.Context(), d, Request{Op: "wait"})
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("work went on")
	}
}

func TestIdleServerEnds(t *testing.T) {
	dir := t.TempDir()
	l, err := Listen(filepath.Join(dir, "s"), 0o600)
	if err != nil {
		t.Skip(err) // the path of the temporary folder can be too long
	}
	done := make(chan error, 1)
	go func() { done <- (&Server{Allow: me(), Idle: 50 * time.Millisecond}).Serve(t.Context(), l) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("did not end")
	}
}

func FuzzReadFrame(f *testing.F) {
	f.Add([]byte{'Q', 0, 0, 0, 1, 'x'})
	f.Add([]byte{'Q', 255, 255, 255, 255})
	f.Fuzz(func(t *testing.T, b []byte) { _, _ = readFrame(bytes.NewReader(b)) })
}

// The answer must arrive although the caller is still sending.
func TestEarlyRefusalReachesASendingCaller(t *testing.T) {
	d := serve(t, &Server{Allow: me(), Handler: func(context.Context, Peer, Request, *Stream) (any, error) {
		return nil, fault.Spec("FIL-04-E2")
	}})
	for range 50 {
		c, err := Open(t.Context(), d, Request{Op: "up"})
		if err != nil {
			t.Fatal(err)
		}
		go func() { _, _ = c.Write(make([]byte, 2<<20)) }()
		if _, err := c.Result(); !errors.Is(err, fault.Spec("FIL-04-E2")) {
			t.Fatal(err)
		}
		c.Close()
	}
}
