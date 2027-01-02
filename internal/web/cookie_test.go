package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/web/ways"
)

func cookies(r *http.Response) map[string]*http.Cookie {
	out := map[string]*http.Cookie{}
	for _, c := range r.Cookies() {
		out[c.Name] = c
	}
	return out
}

// On an encrypted way no other name of the same domain can plant a session.
func TestCookiePrefixOnEncryptedWays(t *testing.T) {
	c := newWayCore(t)
	path := c.door()
	const name = "nova.example.com"
	c.set(ways.Way{ID: "a", Kind: ways.Door, Hosts: []string{name}, Port: 443})
	eventually(t, "open", func() bool { r, _ := ask(t, path, "GET", "/", name, "198.51.100.1"); return r.StatusCode == 200 })
	wish := func(cookie string) (map[string]*http.Cookie, core.Meta) {
		t.Helper()
		r, body := ask(t, path, "POST", "/api/v1/wish/x", name, "198.51.100.1", "Origin: https://"+name, "Cookie: "+cookie)
		var got struct{ Data core.Meta }
		if err := json.Unmarshal([]byte(body), &got); err != nil {
			t.Fatal(r.Status, body)
		}
		return cookies(r), got.Data
	}
	set, _ := wish("other=1")
	if k := set[HostPrefix+Cookie]; len(set) != 1 || k == nil || k.Value != "secret" || !k.Secure || !k.HttpOnly || k.Path != "/" || k.Domain != "" || k.SameSite != http.SameSiteStrictMode {
		t.Errorf("%v", set)
	}
	// From before the update: it counts, is marked as old, and goes with the
	// next sign-in.
	set, m := wish(Cookie + "=old; " + DeviceCookie + "=dev")
	if !m.OldCookie || m.Device != "dev" {
		t.Errorf("%+v", m)
	}
	if old, now := set[Cookie], set[HostPrefix+Cookie]; old == nil || old.MaxAge >= 0 || old.Value != "" || now == nil || now.Value != "secret" {
		t.Errorf("%v", set)
	}
	// Beside the right one a planted one is nothing, also if the right one is empty.
	for _, x := range []string{HostPrefix + Cookie + "=right; " + Cookie + "=planted; " + DeviceCookie + "=planted; " + HostPrefix + DeviceCookie + "=dev", HostPrefix + Cookie + "=; " + Cookie + "=planted; " + HostPrefix + DeviceCookie + "=dev"} {
		if _, m := wish(x); m.OldCookie || m.Device != "dev" {
			t.Errorf("%s: %+v", x, m)
		}
	}
}

func TestCookieWhichTokenCounts(t *testing.T) {
	for _, x := range []struct {
		tls         bool
		cookie, tok string
		old         bool
	}{
		{true, HostPrefix + Cookie + "=a", "a", false},
		{true, Cookie + "=b; " + HostPrefix + Cookie + "=a", "a", false},
		{true, Cookie + "=b", "b", true},
		{true, HostPrefix + Cookie + "=" + strings.Repeat("x", 201) + "; " + Cookie + "=b", "", false},
		{true, "", "", false},
		// http://localhost through the tunnel: a browser keeps no such prefix there.
		{false, Cookie + "=b", "b", false},
		{false, HostPrefix + Cookie + "=a", "", false},
	} {
		r, _ := http.NewRequest("GET", "/", nil)
		r.Header.Set("Cookie", x.cookie)
		s := &Server{TLS: x.tls}
		if tok, old := s.cookie(r, Cookie); tok != x.tok || old != x.old || s.token(r) != x.tok || s.meta(r).OldCookie != x.old {
			t.Errorf("%+v: %q %v", x, tok, old)
		}
	}
}
