package sec

import (
	"context"
	"crypto/ed25519"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/nova-desktop/nova/internal/fault"
)

func TestSEC05_KeysOfACodeHost(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	k, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k)))
	asked := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		switch r.URL.Path {
		case "/sam.keys":
			_, _ = w.Write([]byte(line + " sam@home\n\n" + line + "\n"))
		case "/none.keys":
		case "/page.keys":
			_, _ = w.Write([]byte("<html>"))
		case "/options.keys":
			_, _ = w.Write([]byte(`command="rm" ` + line + "\n"))
		case "/away.keys":
			http.Redirect(w, r, "/sam.keys", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer s.Close()
	a := asker{hosts: map[string]string{"github": s.URL}, client: s.Client()}
	ctx := context.Background()
	l, err := a.keys(ctx, HostIn{"github", "sam"})
	if err != nil || len(l) != 2 || l[0].Key != line || l[0].Kind != "ssh-ed25519" || l[0].Fingerprint != ssh.FingerprintSHA256(k) {
		t.Fatalf("%+v %v", l, err)
	}
	if l, err := a.keys(ctx, HostIn{"github", "none"}); err != nil || l == nil || len(l) != 0 {
		t.Errorf("no keys: %v %v", l, err)
	}
	for user, code := range map[string]string{"nobody": "SEC-HOST-NOBODY", "away": "SEC-HOST-NOBODY", "page": "SEC-HOST-ODD", "options": "SEC-HOST-ODD"} {
		if _, err := a.keys(ctx, HostIn{"github", user}); fault.From(err).Code != code {
			t.Errorf("%s: %v", user, err)
		}
	}
	before := asked
	for _, in := range []HostIn{{"github", ""}, {"github", "../x"}, {"github", "a/b"}, {"github", "a?b"}, {"github", "a..b"}, {"github", "-a"}, {"github", strings.Repeat("a", 200)}, {"evil.example", "sam"}, {"gitlab", "sam"}, {"", "sam"}} {
		if _, err := a.keys(ctx, in); fault.From(err).Code != "INVALID" {
			t.Errorf("%+v: %v", in, err)
		}
	}
	if asked != before {
		t.Error("a wrong value reached the host")
	}
	s.Close()
	if _, err := a.keys(ctx, HostIn{"github", "sam"}); fault.From(err).Code != "SEC-HOST-SILENT" {
		t.Errorf("a silent host: %v", err)
	}
}
