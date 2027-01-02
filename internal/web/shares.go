package web

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/preview"
	"github.com/nova-desktop/nova/internal/rpc"
)

// previews stands before the handler for NOVA itself and sorts out the one name
// under which previews are shared (PRV-03). Requests for it go to the Preview
// Gate, which is another process, and nothing of the desktop ever answers under
// that name. Core tells the name; without an answer of Core there is none.
func (s *Server) previews(ctx context.Context, wg *sync.WaitGroup, e *entries, ip func(*http.Request) netip.Addr, next http.Handler) http.Handler {
	if s.Shares == "" {
		return next
	}
	var host atomic.Pointer[string]
	wg.Go(func() { s.followShares(ctx, &host) })
	type from struct{}
	px := &httputil.ReverseProxy{
		FlushInterval: -1,
		ErrorLog:      slog.NewLogLogger(s.Log.Handler(), slog.LevelDebug),
		Transport: &http.Transport{Proxy: nil, DisableCompression: true, MaxIdleConnsPerHost: 32, IdleConnTimeout: 30 * time.Second, MaxResponseHeaderBytes: 1 << 20,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", s.Shares)
			}},
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL.Scheme, r.Out.URL.Host = "http", "shares"
			r.Out.Host = r.In.Host
			r.Out.URL.RawQuery = r.In.URL.RawQuery
			r.Out.Header.Del(entrance.DoorField)
			a, _ := r.In.Context().Value(from{}).(netip.Addr)
			r.Out.Header[preview.VisitorField] = []string{a.String()} // in the place of whatever came
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			s.Log.Debug("the gate for shared previews does not answer", "err", err)
			w.Header().Set("Retry-After", "5")
			http.Error(w, "This preview cannot be reached at the moment.", http.StatusServiceUnavailable)
		},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := host.Load()
		if h == nil || *h == "" || !strings.EqualFold(strings.TrimSuffix(r.Host, ":443"), *h) {
			next.ServeHTTP(w, r)
			return
		}
		// Core refuses such a name too. This is the last place where foreign code
		// could be shown under a name of NOVA.
		var proxies []netip.Prefix
		for _, x := range e.all() {
			if slices.ContainsFunc(x.Hosts, func(n string) bool { return preview.Clash(*h, strings.ToLower(n)) }) {
				next.ServeHTTP(w, r)
				return
			}
			proxies = append(proxies, x.Proxies...)
		}
		a := ip(r)
		if !a.IsValid() {
			nobody(w)
			return
		}
		a = visitor(a, r.Header.Values(entrance.DoorField), proxies)
		r.Host = *h
		_ = http.NewResponseController(w).EnableFullDuplex()
		px.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), from{}, a)))
	})
}

func (s *Server) followShares(ctx context.Context, host *atomic.Pointer[string]) {
	none := ""
	again(ctx, s.Log, "the name of the shared previews", func() error {
		defer host.Store(&none)
		c, err := rpc.Open(ctx, s.Core, rpc.Request{Op: "internal." + preview.OpShareHost, Params: json.RawMessage("{}")})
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
			var h preview.ShareHost
			if err := json.Unmarshal(f.Message, &h); err != nil {
				return err
			}
			host.Store(&h.Host)
		}
	})
}
