package prv

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPRV03_Peek(t *testing.T) {
	outer := 0
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { outer++ }))
	defer other.Close()
	for what, c := range map[string]struct {
		h    http.HandlerFunc
		want Peek
	}{
		"plain":    {func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "<h1>Hello</h1>") }, Peek{Page: true}},
		"password": {func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `<input type="password">`) }, Peek{Page: true, SignIn: true}},
		"basic": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("WWW-Authenticate", "Basic")
			w.WriteHeader(401)
		}, Peek{Page: true, SignIn: true}},
		"login": {func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/login" {
				http.Redirect(w, r, "/login", 302)
			}
		}, Peek{Page: true, SignIn: true}},
		"vite": {func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `<script src="/@vite/client">`) }, Peek{Page: true, Debug: true}},
		"endless": {func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, strings.Repeat("x", 4<<20), "__debugger__")
		}, Peek{Page: true}},
		// It never leaves for where the application points.
		"away": {func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, 302) }, Peek{Page: true}},
	} {
		s := httptest.NewServer(c.h)
		got, err := peek(context.Background(), PeekIn{Port: s.Listener.Addr().(*net.TCPAddr).Port, Address: "127.0.0.1"})
		s.Close()
		if got.Database = ""; err != nil || got != c.want {
			t.Errorf("%s: %+v %v", what, got, err)
		}
	}
	if outer != 0 {
		t.Fatal("it followed to another place")
	}
	for _, in := range []PeekIn{{80, "169.254.169.254"}, {80, "192.0.2.1"}, {80, "0.0.0.0"}, {80, "localhost"}, {80, "127.0.0.1@x"}, {0, "127.0.0.1"}, {70000, "127.0.0.1"}, {80, ""}, {80, "::ffff:10.0.0.1"}} {
		if _, err := peek(context.Background(), in); err == nil {
			t.Errorf("%+v was asked", in)
		}
	}
}
