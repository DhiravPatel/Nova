package gate

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
)

const (
	patience = 3 * time.Second // for Core's word about a token
	slow     = 15 * time.Second
	// Large cookies of applications come along with each question.
	maxHeader = 256 << 10
	maxConns  = 4096
)

type Options struct {
	Core rpc.Dialer
	Log  *slog.Logger
	// Socket is entrance.GateSocket; development has its own.
	Socket string
}

// Gate answers for all protected sites. It knows nothing by itself: Core names
// the sites and decides about every token.
type Gate struct {
	core  rpc.Dialer
	log   *slog.Logger
	sites atomic.Pointer[map[string]*Site] // nil until Core has spoken
	known known
	tries tries
	hooks messages
	count *counter
}

func New(o Options) *Gate {
	if o.Log == nil {
		o.Log = slog.Default()
	}
	g := &Gate{core: o.Core, log: o.Log, count: newCounter(o.Core, o.Log)}
	g.known.init()
	g.hooks.init()
	return g
}

// Run works until ctx ends. A failure here must not end the previews, which
// share the process, so everything is tried again.
func Run(ctx context.Context, o Options) {
	g := New(o)
	var wg sync.WaitGroup
	wg.Go(func() { g.follow(ctx) })
	wg.Go(func() { g.count.run(ctx) })
	wg.Go(func() {
		t := time.NewTicker(keepOld)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-t.C:
				g.known.sweep(now)
			}
		}
	})
	wg.Go(func() {
		again(ctx, g.log, "the gate for visitors", func() error {
			l, err := listen(o.Socket)
			if err != nil {
				return err
			}
			return g.Serve(ctx, l)
		})
	})
	wg.Wait()
}

// again repeats fn with growing pauses until ctx ends. The same failure is
// logged once.
func again(ctx context.Context, log *slog.Logger, what string, fn func() error) {
	pause, said := 250*time.Millisecond, ""
	for ctx.Err() == nil {
		begun := time.Now()
		err := fn()
		if ctx.Err() != nil {
			return
		}
		if time.Since(begun) > 10*time.Second {
			pause, said = 250*time.Millisecond, ""
		}
		if s := errText(err); s != said {
			log.Warn(what+" was interrupted and is tried again", "err", err)
			said = s
		}
		select {
		case <-ctx.Done():
		case <-time.After(pause):
		}
		pause = min(2*pause, 5*time.Second)
	}
}

func errText(err error) string {
	if err == nil {
		return "ended"
	}
	return err.Error()
}

// listen opens the socket for the web servers, which run under accounts that
// NOVA does not know in advance. So everybody on this server may ask; the
// answers help only somebody who has a valid token already.
func listen(path string) (net.Listener, error) {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o666); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

// Serve answers on l until ctx ends.
func (g *Gate) Serve(ctx context.Context, l net.Listener) error {
	srv := &http.Server{Handler: g, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 20 * time.Second, WriteTimeout: 30 * time.Second,
		IdleTimeout: 2 * time.Minute, MaxHeaderBytes: maxHeader, ErrorLog: slog.NewLogLogger(g.log.Handler(), slog.LevelDebug)}
	stop := context.AfterFunc(ctx, func() {
		end, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		if srv.Shutdown(end) != nil {
			srv.Close()
		}
	})
	defer stop()
	return srv.Serve(&limited{Listener: l, slots: make(chan struct{}, maxConns)})
}

// limited closes connections beyond a number, so that a local account cannot
// use up the files of the process and with them the previews.
type limited struct {
	net.Listener
	slots chan struct{}
}

type slotConn struct {
	net.Conn
	once sync.Once
	free func()
}

func (c *slotConn) Close() error { c.once.Do(c.free); return c.Conn.Close() }

func (l *limited) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		select {
		case l.slots <- struct{}{}:
			return &slotConn{Conn: c, free: func() { <-l.slots }}, nil
		default:
			c.Close()
		}
	}
}

// follow keeps the list of sites. While Core is away the last list stays, but
// it opens nothing, because every token still needs Core's word.
func (g *Gate) follow(ctx context.Context) {
	again(ctx, g.log, "the list of protected addresses", func() error {
		c, err := rpc.Open(ctx, g.core, rpc.Request{Op: "internal." + OpSites, Params: json.RawMessage("{}")})
		if err != nil {
			return err
		}
		defer c.Close()
		for {
			f, err := c.Recv()
			if err != nil {
				return err
			}
			var s Sites
			if err := json.Unmarshal(f.Message, &s); err != nil {
				return err
			}
			g.set(s)
		}
	})
}

func (g *Gate) set(s Sites) {
	m := make(map[string]*Site, len(s.Sites))
	for i := range s.Sites {
		m[s.Sites[i].ID] = &s.Sites[i]
	}
	g.sites.Store(&m)
	// What was allowed under the former rules is asked again.
	g.known.forget()
	g.count.aim(s.Traffic)
}

func ask[Out any](ctx context.Context, g *Gate, limit time.Duration, op string, in any) (out Out, err error) {
	b, err := json.Marshal(in)
	if err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	raw, err := rpc.Do(ctx, g.core, rpc.Request{Op: "internal." + op, Params: b})
	if err != nil {
		return out, err
	}
	return out, json.Unmarshal(raw, &out)
}

// refused tells a decision of Core from a failure to reach it.
func refused(err error) (*fault.Fault, bool) {
	var f *fault.Fault
	if errors.As(err, &f) && f.Status >= 400 && f.Status < 500 && f.Status != 499 {
		return f, true
	}
	return nil, false
}

// one returns a field that the web server sets. A field that came twice was
// not set by it alone, and then nothing in it counts.
func one(h http.Header, name string) (string, bool) {
	v := h[name]
	if len(v) != 1 {
		return "", false
	}
	return v[0], true
}

// hostOf is the name that the visitor called, without the port.
func hostOf(r *http.Request) string {
	if i := strings.LastIndexByte(r.Host, ':'); i >= 0 {
		return r.Host[:i]
	}
	return r.Host
}

// site finds the site that the web server named and compares the name that
// the visitor called. The status is 0 if all is well.
func (g *Gate) site(r *http.Request) (*Site, int) {
	all := g.sites.Load()
	if all == nil {
		return nil, http.StatusServiceUnavailable
	}
	id, _ := one(r.Header, FieldSite)
	s := (*all)[id]
	if s == nil {
		return nil, http.StatusNotFound
	}
	host := hostOf(r)
	for _, n := range s.Names {
		if strings.EqualFold(n, host) {
			return s, 0
		}
	}
	return nil, http.StatusMisdirectedRequest
}

func (g *Gate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Path == CheckPath {
		g.check(w, r)
		return
	}
	if id, ok := strings.CutPrefix(r.URL.Path, entrance.HookPath); ok {
		g.hook(w, r, id)
		return
	}
	g.pages(w, r)
}
