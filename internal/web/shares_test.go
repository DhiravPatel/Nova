package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/preview"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/web/ways"
)

// The one name of shared previews leads to the gate, and nothing else does.
func TestPRV03_TheDoorSortsOutTheName(t *testing.T) {
	c := newWayCore(t)
	c.stop() // replaced by one that also tells the name
	_ = os.Remove(c.sock)
	l, err := rpc.Listen(c.sock, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	names := make(chan string, 4)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	srv := &rpc.Server{Allow: rpc.AllowUIDs(uint32(os.Getuid())), Handler: func(ctx context.Context, _ rpc.Peer, r rpc.Request, s *rpc.Stream) (any, error) {
		switch r.Op {
		case "internal." + ways.Op:
			_ = s.Send(ways.List{Ways: []ways.Way{{ID: "1", Kind: "address", Hosts: []string{"nova.example.com"}, Port: 443, Proxies: []netip.Prefix{netip.MustParsePrefix("198.51.100.0/24")}}}})
			<-ctx.Done()
		case "internal." + preview.OpShareHost:
			for {
				select {
				case <-ctx.Done():
					return nil, nil
				case n := <-names:
					if err := s.Send(preview.ShareHost{Host: n}); err != nil {
						return nil, err
					}
				}
			}
		}
		return nil, nil
	}}
	go func() { defer close(done); _ = srv.Serve(ctx, l) }()
	t.Cleanup(func() { cancel(); <-done })

	c.server.Shares = filepath.Join(c.dir, "shares")
	gl, err := net.Listen("unix", c.server.Shares)
	if err != nil {
		t.Fatal(err)
	}
	gate := &http.Server{ReadHeaderTimeout: time.Minute, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := json.Marshal(r.Header)
		fmt.Fprintf(w, "gate %s %s %s", r.Host, r.URL.RequestURI(), b)
	})}
	go func() { _ = gate.Serve(gl) }()
	t.Cleanup(func() { gate.Close() })

	door := c.door()
	const ip = "203.0.113.9"
	eventually(t, "the door opens", func() bool { r, _ := ask(t, door, "GET", "/", "nova.example.com", ip); return r.StatusCode == 200 })
	// Without a name from Core nothing leads to the gate.
	if r, body := ask(t, door, "GET", "/", "preview.example.com", ip); strings.HasPrefix(body, "gate") || r.StatusCode < 400 && r.StatusCode != 0 {
		t.Fatal(r.Status, body)
	}
	names <- "preview.example.com"
	eventually(t, "the name is served", func() bool {
		_, body := ask(t, door, "GET", "/a%2Fb?x=1;y", "preview.example.com", ip)
		return strings.HasPrefix(body, "gate preview.example.com /a%2Fb?x=1;y ")
	})
	// A visitor cannot say where they come from.
	_, body := ask(t, door, "GET", "/", "PREVIEW.example.com:443", ip, preview.VisitorField+": 10.0.0.1", "nova-visitor: 10.0.0.2", "X-Forwarded-For: 10.0.0.3")
	if !strings.Contains(body, `"Nova-Visitor":["`+ip+`"]`) || strings.Contains(body, "10.0.0.1") || strings.Contains(body, "10.0.0.2") {
		t.Fatal(body)
	}
	for _, host := range []string{"nova.example.com", "x.preview.example.com", "example.com", "preview.example.com.evil.example", "preview.example.com:8443", ""} {
		if _, body := ask(t, door, "GET", "/", host, ip); strings.HasPrefix(body, "gate") {
			t.Errorf("%q reached the gate", host)
		}
	}
	if _, body := ask(t, door, "GET", "/", "preview.example.com", ""); strings.HasPrefix(body, "gate") {
		t.Error("a request without an address reached the gate")
	}
	// Whatever Core says: a name of NOVA never leads to the gate.
	for _, n := range []string{"nova.example.com", "example.com", "x.nova.example.com"} {
		names <- n
		names <- "preview.example.com"
		names <- n
		time.Sleep(50 * time.Millisecond)
		if _, body := ask(t, door, "GET", "/", n, ip); strings.HasPrefix(body, "gate") {
			t.Errorf("%s reached the gate", n)
		}
	}
	names <- "preview.example.com"
	eventually(t, "the name is back", func() bool {
		_, body := ask(t, door, "GET", "/", "preview.example.com", ip)
		return strings.HasPrefix(body, "gate")
	})
	names <- ""
	eventually(t, "the name is gone", func() bool {
		_, body := ask(t, door, "GET", "/", "preview.example.com", ip)
		return !strings.HasPrefix(body, "gate")
	})
}
