package web

import (
	"strings"
	"testing"
)

func TestAPI_ProgramsUseTheirTokenAndNothingElse(t *testing.T) {
	h := start(t)
	wish := h.URL + "/api/v1/wish/"
	foreign := map[string]string{"Authorization": "Bearer nova_x", "Origin": "https://evil.example", "Cookie": Cookie + "=browser; " + DeviceCookie + "=mark", "X-Nova-Idle": "1", "Idempotency-Key": "k1"}

	if r, b := do(t, "POST", wish+"who", "{}", foreign); r.StatusCode != 200 || !strings.Contains(b, "nova_x") || strings.Contains(b, "browser") {
		t.Errorf("the token was not what counts: %d %s", r.StatusCode, b)
	}
	if _, b := do(t, "POST", wish+"meta", "{}", foreign); !strings.Contains(b, `"program":true`) || strings.Contains(b, "mark") || !strings.Contains(b, `"idle":false`) || !strings.Contains(b, `"idem":"k1"`) {
		t.Errorf("meta of a program: %s", b)
	}
	for _, bad := range []string{"Basic YTpi", "Bearer", "Bearer  ", "nova_x", "Bearer " + strings.Repeat("a", 300)} {
		r, b := do(t, "POST", wish+"who", "{}", map[string]string{"Authorization": bad, "Cookie": Cookie + "=browser"})
		if r.StatusCode != 401 || r.Header.Get("WWW-Authenticate") == "" || strings.Contains(b, "browser") {
			t.Errorf("%.20q: %d %s", bad, r.StatusCode, b)
		}
	}
	if r, _ := do(t, "GET", h.URL+"/api/v1/live", "", map[string]string{"Authorization": "Bearer nova_x"}); r.StatusCode != 403 {
		t.Errorf("live channel for a program: %d", r.StatusCode)
	}
}

func TestAPI05_HeadsSayWhatIsLeft(t *testing.T) {
	h := start(t)
	a := map[string]string{"Authorization": "Bearer nova_x"}
	r, _ := do(t, "POST", h.URL+"/api/v1/wish/program", "{}", a)
	for k, want := range map[string]string{"RateLimit-Limit": "300", "RateLimit-Remaining": "7", "RateLimit-Reset": "9", "Nova-Ends": "version 2.0", "Nova-Use": "better.thing", "Sunset": "Wed, 01 Mar 2028 00:00:00 GMT"} {
		if got := r.Header.Get(k); got != want {
			t.Errorf("%s: %q, wanted %q", k, got, want)
		}
	}
	if len(r.Header.Values("Set-Cookie")) != 0 {
		t.Error("a program got a cookie")
	}
	if r, _ := do(t, "POST", h.URL+"/api/v1/wish/busy", "{}", a); r.StatusCode != 429 || r.Header.Get("Retry-After") != "12" {
		t.Errorf("busy: %d %q", r.StatusCode, r.Header.Get("Retry-After"))
	}
	if r, b := do(t, "GET", h.URL+"/api/v1/description", "", a); r.StatusCode != 200 || !strings.Contains(b, `"openapi"`) || !strings.Contains(b, "nova_x") {
		t.Errorf("description: %d %s", r.StatusCode, b)
	}
}
