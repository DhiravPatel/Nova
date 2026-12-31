package wire

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/names"
	"github.com/nova-desktop/nova/internal/rpc"
)

// TestRealNames asks the real internet: NOVA_REAL_NAMES="example.com …" go test -run RealNames -v
func TestRealNames(t *testing.T) {
	s := os.Getenv("NOVA_REAL_NAMES")
	if s == "" {
		t.Skip("NOVA_REAL_NAMES is not set")
	}
	p := New(Options{Proofs: t.TempDir()})
	for _, n := range strings.Fields(s) {
		start := time.Now()
		l, err := p.look(t.Context(), names.LookIn{Name: n})
		b, _ := json.MarshalIndent(l, "", " ")
		t.Logf("%s %v %v\n%s", n, time.Since(start), err, b)
	}
	start := time.Now()
	x, err := p.self(t.Context())
	t.Log(len(x.V4), "of version 4,", len(x.V6), "of version 6, behind:", x.Behind, err, time.Since(start))
}

// TestInstalledRole asks a part that systemd has started, as Core does:
// NOVA_NAMES_SOCKET=/run/nova/names.sock, run as nova-core.
func TestInstalledRole(t *testing.T) {
	s := os.Getenv("NOVA_NAMES_SOCKET")
	if s == "" {
		t.Skip("NOVA_NAMES_SOCKET is not set")
	}
	c := names.Client{Dial: rpc.Unix(s)}
	me, err := c.Self(t.Context())
	if err != nil || len(me.V4) == 0 {
		t.Fatal(me, err)
	}
	t.Log("behind:", me.Behind)
	l, err := c.Look(t.Context(), names.LookIn{Name: "example.com"})
	if err != nil || l.Zone != "example.com" || len(l.Real[0].V4) == 0 {
		t.Fatalf("%+v %v", l, err)
	}
	p, err := c.Probe(t.Context(), names.ProbeIn{Probes: []names.Probe{{Address: "127.0.0.1", Port: 8443, Path: "/api/v1/hello"}, {Address: "169.254.169.254", Port: 80, Path: "/"}, {Address: "127.0.0.1", Port: 22}}})
	if err != nil || p.Results[0].Status != 200 || p.Results[1].Failed != names.ProbeForbidden || !p.Results[2].Open {
		t.Fatalf("%+v %v", p, err)
	}
	// Refused before the network: this shows that the folder for proofs is there and the guard works.
	if _, err = c.Account(t.Context(), names.AccountIn{Authority: names.Authority{Directory: "https://127.0.0.1:8443/"}}); fault.From(err).Code != "INVALID" {
		t.Fatal(err)
	}
}
