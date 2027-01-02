package prv

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
	"github.com/nova-desktop/nova/internal/ops"
)

// Before somebody shares a preview, this looks at the start page of the
// application (PRV-03, step 1). It reads one page of a loopback address and says
// only what was recognised, never what the page shows.

type PeekIn struct {
	Port    int    `json:"port"`
	Address string `json:"address"`
}

type Peek struct {
	// Page is false if nothing answered like a web page.
	Page bool `json:"page"`
	// SignIn: the application asks who somebody is.
	SignIn bool `json:"signIn"`
	// Debug: it shows its insides, for example a console or its source.
	Debug bool `json:"debug"`
	// Database names the kind of database that the program uses now, so what it
	// shows may be real.
	Database string `json:"database,omitempty"`
}

const peekMost = 256 << 10

var insides = []string{"/@vite/client", "webpack-hmr", "__webpack_hmr", "/_next/static/development", "/_next/webpack-hmr", "__next_dev", "werkzeug", "__debugger__", "web-console", "better_errors",
	"DEBUG = True", "sockjs-node", "/@react-refresh", "livereload.js", "turbopack", "browser-sync"}

func peek(ctx context.Context, in PeekIn) (out Peek, err error) {
	a, err := netip.ParseAddr(in.Address)
	if err != nil || !a.IsLoopback() || in.Port < 1 || in.Port > 65535 {
		return out, fault.Invalid("address", "Only a program on this server can be looked at.")
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	at := net.JoinHostPort(a.String(), strconv.Itoa(in.Port))
	c := &http.Client{
		Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true, MaxResponseHeaderBytes: 64 << 10,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "tcp", at)
			}},
		// Never to another place, whatever the application answers.
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) > 3 || r.URL.Host != via[0].URL.Host {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost:"+strconv.Itoa(in.Port)+"/", nil)
	if err != nil {
		return out, err
	}
	r.Header.Set("Accept", "text/html")
	if resp, err := c.Do(r); err == nil {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, peekMost))
		resp.Body.Close()
		out.Page = true
		low := bytes.ToLower(b)
		to := strings.ToLower(resp.Request.URL.Path + " " + resp.Header.Get("Location"))
		out.SignIn = resp.StatusCode == http.StatusUnauthorized || resp.Header.Get("Www-Authenticate") != "" ||
			bytes.Contains(low, []byte(`type="password"`)) || bytes.Contains(low, []byte(`type=password`)) || bytes.Contains(low, []byte(`type='password'`)) ||
			slices.ContainsFunc([]string{"login", "signin", "sign-in", "sign_in", "auth"}, func(w string) bool { return strings.Contains(to, w) })
		out.Debug = slices.ContainsFunc(insides, func(w string) bool { return bytes.Contains(low, []byte(strings.ToLower(w))) })
	}
	out.Database = databaseOf(in.Port)
	return out, nil
}

// databaseOf looks with whom the program of a port talks.
func databaseOf(port int) string {
	l, err := ports.Scan()
	if err != nil {
		return ""
	}
	t, err := ports.NewWatcher().Look(ports.Search{})
	if err != nil {
		return ""
	}
	for _, e := range l {
		if e.Port != port {
			continue
		}
		for _, s := range t.Streams {
			same := e.ID != 0 && s.ID == e.ID || e.Unit.ID != "" && s.Unit.ID == e.Unit.ID && e.Unit.Kind != "session"
			if k := ports.KindOf("", s.Door); same && s.Direction == ports.OutTo && k.Class == ports.Database {
				return k.ID
			}
		}
	}
	return ""
}

func registerPeek(r *ops.Registry) {
	ops.Handle(r, "prv.peek", func(c *ops.Call, in PeekIn) (Peek, error) { return peek(c, in) })
}
