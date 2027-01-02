package web

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/user"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/web/ways"
)

// Besides the inner address, NOVA may be reached through the web server of this
// server (INS-08, INS-09) or through a private network (INS-10). Core opens and
// closes these ways. Whoever comes on a way that is not open, or from an address
// that is not allowed, gets an answer that does not tell what stands here.

// through is how a request came, if not on the inner address.
type through struct{ ip netip.Addr } // of the visitor

type throughKey struct{}

func throughOf(r *http.Request) *through {
	t, _ := r.Context().Value(throughKey{}).(*through)
	return t
}

// tls tells whether the browser's connection is encrypted.
func (s *Server) tls(r *http.Request) bool { return s.TLS || throughOf(r) != nil }

type open struct {
	way    ways.Way
	ctx    context.Context // ends when the way is closed
	cancel context.CancelFunc
	timer  *time.Timer
}

// entries are the open ways.
type entries struct {
	mu   sync.Mutex
	list map[string]*open
	// changed is called with each new list, without the lock.
	changed func([]ways.Way)
}

// set replaces the list. What is not in it any more is cut, with all its
// connections, and so is a way whose visitors are fewer now.
func (e *entries) set(l []ways.Way) {
	e.mu.Lock()
	if e.list == nil {
		e.list = map[string]*open{}
	}
	keep := map[string]bool{}
	for _, w := range l {
		keep[w.ID] = true
		o := e.list[w.ID]
		if o != nil && (!slices.Equal(o.way.Allow, w.Allow) || !slices.Equal(o.way.Hosts, w.Hosts) || !slices.Equal(o.way.Proxies, w.Proxies) || o.way.Port != w.Port || o.way.Card != w.Card) {
			o.end()
			o = nil
		}
		if o == nil {
			o = &open{}
			o.ctx, o.cancel = context.WithCancel(context.Background())
			e.list[w.ID] = o
		}
		if o.timer != nil {
			o.timer.Stop()
			o.timer = nil
		}
		o.way = w
		if w.Left > 0 {
			o.timer = time.AfterFunc(time.Duration(w.Left)*time.Millisecond, func() { e.drop(w.ID, o) })
		}
	}
	for id, o := range e.list {
		if !keep[id] {
			o.end()
			delete(e.list, id)
		}
	}
	e.mu.Unlock()
	e.tell()
}

func (o *open) end() {
	if o.timer != nil {
		o.timer.Stop()
	}
	o.cancel()
}

// drop ends a way whose time is over, whether Core is there or not.
func (e *entries) drop(id string, o *open) {
	e.mu.Lock()
	gone := e.list[id] == o && o.timer != nil
	if gone {
		o.end()
		delete(e.list, id)
	}
	e.mu.Unlock()
	if gone {
		e.tell()
	}
}

func (e *entries) all() (l []ways.Way) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, o := range e.list {
		l = append(l, o.way)
	}
	return l
}

func (e *entries) tell() {
	if e.changed != nil {
		e.changed(e.all())
	}
}

// find returns the way for a host as it stands in the browser, and a context
// that ends with it.
func (e *entries) find(hostport string) (w ways.Way, ctx context.Context, ok bool) {
	host, port := hostport, 443
	if h, p, err := net.SplitHostPort(hostport); err == nil {
		n, err := strconv.Atoi(p)
		if err != nil {
			return w, nil, false
		}
		host, port = h, n
	}
	host = strings.ToLower(strings.Trim(host, "[]"))
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, o := range e.list {
		if o.way.Port == port && slices.Contains(o.way.Hosts, host) {
			return o.way, o.ctx, true
		}
	}
	return w, nil, false
}

func in(l []netip.Prefix, a netip.Addr) bool {
	return slices.ContainsFunc(l, func(p netip.Prefix) bool { return p.Contains(a) })
}

// visitor finds the address of the browser. from is the other end of the
// connection to this server. Only if that is a known service, the field
// counts, and then the last address in it that is not of the service too:
// everything before it could be invented.
func visitor(from netip.Addr, field []string, proxies []netip.Prefix) netip.Addr {
	if !in(proxies, from) {
		return from
	}
	l := strings.Split(strings.Join(field, ","), ",")
	for _, x := range slices.Backward(l) {
		x = strings.TrimSpace(x)
		a, err := netip.ParseAddr(strings.Trim(x, "[]"))
		if err != nil {
			p, err := netip.ParseAddrPort(x)
			if err != nil {
				break
			}
			a = p.Addr()
		}
		if a = a.Unmap().WithZone(""); !in(proxies, a) {
			return a
		}
		from = a
	}
	return from
}

// behind answers requests of one kind of way. ip gives the address at the other
// end of the connection to this server.
func (s *Server) behind(e *entries, ip func(*http.Request) netip.Addr) http.Handler {
	h := s.Handler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		way, open, ok := e.find(r.Host)
		from := ip(r)
		if !ok || !from.IsValid() {
			nobody(w)
			return
		}
		t := &through{ip: visitor(from, r.Header.Values(entrance.DoorField), way.Proxies)}
		if len(way.Allow) > 0 && !in(way.Allow, t.ip) {
			nobody(w)
			return
		}
		ctx, cancel := context.WithCancel(context.WithValue(r.Context(), throughKey{}, t))
		defer cancel()
		defer context.AfterFunc(open, cancel)()
		h.ServeHTTP(w, r.WithContext(ctx))
	})
}

// nobody is the answer of an ordinary server without this page.
func nobody(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/plain")
	w.Header().Set("Connection", "close")
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write([]byte("Not found\n"))
}

// follow keeps the list of ways as Core tells it.
func (s *Server) follow(ctx context.Context, kind string, e *entries) {
	raw, _ := json.Marshal(ways.In{Kind: kind})
	again(ctx, s.Log, "the list of ways to NOVA", func() error {
		c, err := rpc.Open(ctx, s.Core, rpc.Request{Op: "internal." + ways.Op, Params: raw})
		if err != nil {
			return err
		}
		defer c.Close()
		for {
			f, err := c.Recv()
			if err != nil {
				return err
			}
			if f.Message == nil {
				continue
			}
			var l ways.List
			if err := json.Unmarshal(f.Message, &l); err != nil {
				return err
			}
			e.set(l.Ways)
		}
	})
	e.set(nil)
}

// again repeats fn with growing pauses until ctx ends. The same failure is
// logged once.
func again(ctx context.Context, log *slog.Logger, what string, fn func() error) {
	pause, said := 100*time.Millisecond, ""
	for ctx.Err() == nil {
		begun := time.Now()
		err := fn()
		if ctx.Err() != nil {
			return
		}
		if time.Since(begun) > 10*time.Second {
			pause, said = 100*time.Millisecond, ""
		}
		if text := errText(err); text != said {
			log.Warn(what+" was interrupted and is tried again", "err", err)
			said = text
		}
		select {
		case <-ctx.Done():
		case <-time.After(pause):
		}
		pause = min(2*pause, 3*time.Second)
	}
}

func errText(err error) string {
	if err == nil {
		return "ended"
	}
	return err.Error()
}

// Accounts under which the web servers run that NOVA can write settings for.
var servers = []string{"root", "www-data", "nginx", "apache", "caddy", "http", "wwwrun"}

// ServeDoor answers the web server at a socket until ctx ends. extra are more
// accounts that may ask; development and tests need their own.
func (s *Server) ServeDoor(ctx context.Context, path string, extra ...uint32) {
	e := &entries{}
	var wg sync.WaitGroup
	wg.Go(func() { s.follow(ctx, ways.Door, e) })
	ip := func(r *http.Request) netip.Addr {
		// Set by the web server from the connection, whatever the visitor sent.
		l := r.Header.Values("X-Real-Ip")
		if len(l) != 1 {
			return netip.Addr{}
		}
		a, err := netip.ParseAddr(l[0])
		if err != nil {
			return netip.Addr{}
		}
		return a.Unmap().WithZone("")
	}
	h := s.previews(ctx, &wg, e, ip, s.behind(e, ip))
	again(ctx, s.Log, "the door for the web server", func() error {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		l, err := net.Listen("unix", path)
		if err != nil {
			return err
		}
		defer l.Close()
		// The account of the web server is not known in advance, so the socket is
		// open and each caller is looked at.
		if err := os.Chmod(path, 0o666); err != nil {
			return err
		}
		return s.serve(ctx, h, &callers{Listener: l, extra: extra, log: s.Log})
	})
	wg.Wait()
}

// callers lets only web servers in. A program of another account could name
// any address as that of its visitor.
type callers struct {
	net.Listener
	extra []uint32
	log   *slog.Logger
	said  sync.Map
}

func (l *callers) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		p, err := rpc.PeerOf(c)
		if err == nil && l.may(p.UID) {
			return c, nil
		}
		if _, known := l.said.LoadOrStore(p.UID, true); !known {
			l.log.Warn("an account that runs no web server was turned away at the door", "uid", p.UID, "err", err)
		}
		c.Close()
	}
}

func (l *callers) may(uid uint32) bool {
	if uid == 0 || slices.Contains(l.extra, uid) {
		return true
	}
	u, err := user.LookupId(strconv.FormatUint(uint64(uid), 10))
	return err == nil && slices.Contains(servers, u.Username)
}
