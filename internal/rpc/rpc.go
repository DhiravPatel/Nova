// Package rpc is the only way NOVA's processes speak with each other: a unix
// socket, one connection for each call, small frames. A call has one request
// and one result, and may carry a stream in both directions in between.
package rpc

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"runtime/debug"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
)

const (
	kRequest = 'Q'
	kResult  = 'R'
	kFault   = 'X'
	kData    = 'D' // raw bytes
	kMessage = 'M' // JSON
	kEnd     = 'E' // the sender has no more stream frames

	// MaxFrame limits one frame, so that a peer cannot make us reserve memory.
	MaxFrame = 8 << 20
	// ChunkSize is the size in which raw bytes are cut.
	ChunkSize = 64 << 10

	helloTimeout = 5 * time.Second
	writeTimeout = 60 * time.Second
	// lingerTimeout limits the wait for a caller that has its answer.
	lingerTimeout = 5 * time.Second
)

type Request struct {
	Op     string          `json:"op"`
	Ticket string          `json:"ticket,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
}

// Frame is one received stream frame; exactly one field is set.
type Frame struct {
	Data    []byte
	Message json.RawMessage
}

// Stream is the two-way part of a call. Send methods may be used from several
// goroutines, Recv from one.
type Stream struct {
	ctx    context.Context
	cancel context.CancelFunc
	conn   net.Conn
	r      *bufio.Reader

	wmu sync.Mutex
	in  chan frame
	// rerr is set before in is closed.
	rerr error
	eof  bool
}

type frame struct {
	kind byte
	body []byte
}

func newStream(ctx context.Context, conn net.Conn) *Stream {
	c, cancel := context.WithCancel(ctx)
	return &Stream{ctx: c, cancel: cancel, conn: conn, r: bufio.NewReaderSize(conn, 32<<10), in: make(chan frame, 8)}
}

func (s *Stream) Context() context.Context { return s.ctx }

func (s *Stream) write(kind byte, body []byte) error {
	if len(body) > MaxFrame {
		return fmt.Errorf("rpc: frame of %d bytes is too large", len(body))
	}
	var h [5]byte
	h[0] = kind
	binary.BigEndian.PutUint32(h[1:], uint32(len(body)))
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_ = s.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	return send(s.conn, h[:], body)
}

func readFrame(r io.Reader) (frame, error) {
	var h [5]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return frame{}, err
	}
	n := binary.BigEndian.Uint32(h[1:])
	if n > MaxFrame {
		return frame{}, errors.New("rpc: frame too large")
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return frame{}, err
	}
	return frame{h[0], b}, nil
}

// pump reads until the connection ends. The end of the connection ends the
// context, so that work for a caller who has gone away stops.
func (s *Stream) pump() {
	defer close(s.in)
	for {
		f, err := readFrame(s.r)
		if err != nil {
			s.rerr = err
			s.cancel()
			return
		}
		select {
		case s.in <- f:
		case <-s.ctx.Done():
			s.rerr = s.ctx.Err()
			return
		}
	}
}

// Send passes a JSON message on.
func (s *Stream) Send(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.write(kMessage, b)
}

// Write passes raw bytes on, in pieces.
func (s *Stream) Write(p []byte) (int, error) {
	n := 0
	for len(p) > 0 {
		c := p[:min(len(p), ChunkSize)]
		if err := s.write(kData, c); err != nil {
			return n, err
		}
		n += len(c)
		p = p[len(c):]
	}
	return n, nil
}

// CloseSend tells the other side that nothing more will come.
func (s *Stream) CloseSend() error { return s.write(kEnd, nil) }

// Recv returns the next frame, or io.EOF when the other side is done.
func (s *Stream) Recv() (Frame, error) {
	if s.eof {
		return Frame{}, io.EOF
	}
	select {
	case f, ok := <-s.in:
		if !ok {
			if s.rerr == nil || errors.Is(s.rerr, io.EOF) {
				return Frame{}, io.ErrUnexpectedEOF
			}
			return Frame{}, s.rerr
		}
		switch f.kind {
		case kData:
			return Frame{Data: f.body}, nil
		case kMessage:
			return Frame{Message: f.body}, nil
		case kEnd:
			s.eof = true
			return Frame{}, io.EOF
		}
		return Frame{}, fmt.Errorf("rpc: unexpected frame %q", f.kind)
	case <-s.ctx.Done():
		return Frame{}, s.ctx.Err()
	}
}

// Reader reads the raw bytes of the stream; JSON messages are an error.
func (s *Stream) Reader() io.Reader { return &reader{recv: s.Recv} }

type reader struct {
	recv func() (Frame, error)
	rest []byte
}

func (r *reader) Read(p []byte) (int, error) {
	for len(r.rest) == 0 {
		f, err := r.recv()
		if err != nil {
			return 0, err
		}
		if f.Message != nil {
			return 0, errors.New("rpc: message where bytes were expected")
		}
		r.rest = f.Data
	}
	n := copy(p, r.rest)
	r.rest = r.rest[n:]
	return n, nil
}

// Handler answers one call. The returned value is the result.
type Handler func(ctx context.Context, peer Peer, req Request, s *Stream) (any, error)

type Server struct {
	// Allow decides by the account of the caller, which the kernel confirms.
	Allow   func(Peer) bool
	Handler Handler
	Log     *slog.Logger
	// Idle ends Serve after this time without a call, for parts on demand.
	Idle time.Duration
	// MaxCalls limits calls at the same time.
	MaxCalls int
}

func (srv *Server) Serve(ctx context.Context, l net.Listener) error {
	log := srv.Log
	if log == nil {
		log = slog.Default()
	}
	limit := srv.MaxCalls
	if limit == 0 {
		limit = 1024
	}
	slots := make(chan struct{}, limit)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	defer wg.Wait()
	activity := make(chan struct{}, 1)
	go func() {
		if srv.Idle <= 0 {
			<-ctx.Done()
			l.Close()
			return
		}
		t := time.NewTimer(srv.Idle)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				l.Close()
				return
			case <-activity:
				t.Reset(srv.Idle)
			case <-t.C:
				if len(slots) == 0 {
					l.Close()
					return
				}
				t.Reset(srv.Idle)
			}
		}
	}()
	poke := func() {
		select {
		case activity <- struct{}{}:
		default:
		}
	}
	for {
		conn, err := l.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		select {
		case slots <- struct{}{}:
		default:
			log.Warn("too many calls at the same time")
			conn.Close()
			continue
		}
		poke()
		wg.Go(func() {
			defer func() { <-slots; poke() }()
			srv.one(ctx, conn, log)
		})
	}
}

func (srv *Server) one(ctx context.Context, conn net.Conn, log *slog.Logger) {
	defer conn.Close()
	peer, err := peerOf(conn)
	if err != nil || srv.Allow == nil || !srv.Allow(peer) {
		log.Warn("caller refused", "uid", peer.UID, "err", err)
		return
	}
	s := newStream(ctx, conn)
	defer s.cancel()
	_ = conn.SetReadDeadline(time.Now().Add(helloTimeout))
	f, err := readFrame(s.r)
	if err != nil || f.kind != kRequest {
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	var req Request
	if json.Unmarshal(f.body, &req) != nil {
		return
	}
	go s.pump()
	res, err := srv.call(s.ctx, peer, req, s, log)
	if err == nil {
		var b []byte
		if b, err = json.Marshal(res); err == nil {
			if len(b) > MaxFrame {
				err = fault.New(413, "TOO-LARGE", "The answer is too large to be sent at once.", "Narrow the selection.")
			} else {
				s.last(kResult, b)
				return
			}
		}
	}
	b, _ := json.Marshal(fault.From(err))
	s.last(kFault, b)
}

// last sends the answer and then takes what the caller is still sending, until
// it closes. Closing a socket with unread bytes would throw the answer away.
func (s *Stream) last(kind byte, body []byte) {
	if s.write(kind, body) != nil {
		return
	}
	if u, ok := s.conn.(*net.UnixConn); ok {
		_ = u.CloseWrite()
	}
	t := time.NewTimer(lingerTimeout)
	defer t.Stop()
	for {
		select {
		case _, ok := <-s.in:
			if !ok {
				return
			}
		case <-s.ctx.Done():
			return
		case <-t.C:
			return
		}
	}
}

func (srv *Server) call(ctx context.Context, p Peer, req Request, s *Stream, log *slog.Logger) (res any, err error) {
	defer func() {
		if v := recover(); v != nil {
			log.Error("call failed unexpectedly", "op", req.Op, "panic", v, "stack", string(debug.Stack()))
			err = fault.New(500, "INTERNAL", "Something went wrong and the cause is not known.", "Try again, and report the time if it stays.")
		}
	}()
	return srv.Handler(ctx, p, req, s)
}

// Dialer opens a connection to a part.
type Dialer func(ctx context.Context) (net.Conn, error)

func Unix(path string) Dialer {
	return func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", path)
	}
}

// Call is an open call as the caller sees it.
type Call struct {
	*Stream
	done   bool
	result json.RawMessage
	err    error
	stop   func() bool
}

// Open sends the request. The caller must Close the call.
func Open(ctx context.Context, dial Dialer, req Request) (*Call, error) {
	conn, err := dial(ctx)
	if err != nil {
		return nil, fmt.Errorf("rpc: %w", err)
	}
	b, err := json.Marshal(req)
	if err != nil {
		conn.Close()
		return nil, err
	}
	s := newStream(ctx, conn)
	c := &Call{Stream: s}
	c.stop = context.AfterFunc(ctx, func() { conn.Close() })
	if err := s.write(kRequest, b); err != nil {
		c.Close()
		return nil, fmt.Errorf("rpc: %w", err)
	}
	go s.pump()
	return c, nil
}

func (c *Call) Close() { c.stop(); c.cancel(); c.conn.Close() }

// ErrLost ends a call whose other side has gone without an answer.
var ErrLost error = fault.Unavailable("A part of NOVA")

// Recv returns stream frames until the result arrives; then it returns io.EOF
// or the fault of the other side.
func (c *Call) Recv() (Frame, error) {
	if c.done {
		if c.err != nil {
			return Frame{}, c.err
		}
		return Frame{}, io.EOF
	}
	// Frames that have arrived are delivered before the end of the
	// connection is reported, because the result is the last frame.
	f, ok := <-c.in
	if !ok {
		c.done = true
		c.err = c.rerr
		if c.err == nil || errors.Is(c.err, io.EOF) {
			c.err = ErrLost
		}
		return Frame{}, c.err
	}
	switch f.kind {
	case kData:
		return Frame{Data: f.body}, nil
	case kMessage:
		return Frame{Message: f.body}, nil
	case kEnd:
		return c.Recv()
	case kResult:
		c.done, c.result = true, f.body
		return Frame{}, io.EOF
	case kFault:
		var x fault.Fault
		if err := json.Unmarshal(f.body, &x); err != nil {
			c.err = err
		} else {
			c.err = &x
		}
		c.done = true
		return Frame{}, c.err
	}
	c.done, c.err = true, fmt.Errorf("rpc: unexpected frame %q", f.kind)
	return Frame{}, c.err
}

func (c *Call) Reader() io.Reader { return &reader{recv: c.Recv} }

// Result waits for the end, ignoring remaining stream frames.
func (c *Call) Result() (json.RawMessage, error) {
	for {
		if _, err := c.Recv(); err != nil {
			if errors.Is(err, io.EOF) && c.err == nil {
				return c.result, nil
			}
			return nil, err
		}
	}
}

// Do is a call without a stream.
func Do(ctx context.Context, dial Dialer, req Request) (json.RawMessage, error) {
	c, err := Open(ctx, dial, req)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	return c.Result()
}
