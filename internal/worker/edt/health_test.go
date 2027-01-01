package edt

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/fault"
)

func TestEDT12_T03_WhatIsWorse(t *testing.T) {
	good := Health{Active: "active", Ports: []int{80, 443}, Answers: map[string]int{"http://a.example": 200, "http://b.example": 502, "http://c.example": 404}}
	for name, c := range map[string]struct {
		now  Health
		want string
	}{
		"same":     {good, ""},
		"ended":    {Health{Active: "failed", Ports: good.Ports, Answers: good.Answers}, "no longer running"},
		"restarts": {Health{Active: "active", Restarts: 1, Ports: good.Ports, Answers: good.Answers}, "started again"},
		"port":     {Health{Active: "active", Ports: []int{80}, Answers: good.Answers}, "port 443"},
		"error":    {Health{Active: "active", Ports: good.Ports, Answers: map[string]int{"http://a.example": 502, "http://c.example": 404}}, "a.example answers with the error 502"},
		"silent":   {Health{Active: "active", Ports: good.Ports, Answers: map[string]int{"http://a.example": 200}}, "c.example does not answer"},
		"better":   {Health{Active: "active", Ports: append([]int{22}, good.Ports...), Answers: map[string]int{"http://a.example": 301, "http://b.example": 200, "http://c.example": 200}}, ""},
	} {
		if s := good.Worse(c.now); c.want == "" && s != "" || !strings.Contains(s, c.want) {
			t.Errorf("%s: %q", name, s)
		}
	}
	for _, s := range []string{"", "-x.service", "a b.service", "nginx", "../a.service", "a.service\n"} {
		if _, err := health(t.Context(), HealthIn{Service: s}); fault.From(err).Code == "EDT-NO-SYSTEMD" {
			t.Errorf("%q was asked for", s)
		}
	}
}

func TestEDT14_T02_PicturesFromOutside(t *testing.T) {
	answer := "\x89PNG\r\n\x1a\n" + strings.Repeat("x", 50)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/away" {
			http.Redirect(w, r, "file:///etc/passwd", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(answer))
	}))
	defer srv.Close()
	if _, err := picture(t.Context(), PictureIn{srv.URL}); err == nil {
		t.Fatal("addresses inside are never asked")
	}
	insideAllowed = true
	defer func() { insideAllowed = false }()
	if p, err := picture(t.Context(), PictureIn{srv.URL}); err != nil || p.Type != "image/png" || string(p.Data) != answer {
		t.Fatal(p, err)
	}
	if _, err := picture(t.Context(), PictureIn{srv.URL + "/away"}); err == nil {
		t.Fatal("led away")
	}
	answer = "<html><script>alert(1)</script>"
	if _, err := picture(t.Context(), PictureIn{srv.URL}); err == nil {
		t.Fatal("no picture")
	}
	for _, u := range []string{"", "ftp://a/b", "//a/b", "https://user:pw@a.example/b", "javascript:1", "/etc/passwd"} {
		if _, err := picture(t.Context(), PictureIn{u}); fault.From(err).Code == "EDT-NO-PICTURE" {
			t.Error(u)
		}
	}
	for a, want := range map[string]bool{"1.1.1.1": true, "10.0.0.1": false, "127.0.0.1": false, "169.254.169.254": false, "::1": false, "fd00::1": false, "::ffff:10.0.0.1": false, "100.64.1.1": false, "0.0.0.0": false, "224.0.0.1": false, "2606:4700::1111": true, "64:ff9b::a00:1": false} {
		if outside(netip.MustParseAddr(a)) != want {
			t.Error(a)
		}
	}
}
