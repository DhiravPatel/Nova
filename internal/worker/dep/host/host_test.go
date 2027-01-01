package host

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/release/hook"
	"github.com/nova-desktop/nova/internal/worker/git"
)

const (
	token   = "tok-1234567890-secret"
	signing = "a-secret-for-signing"
	commit  = "2222222222222222222222222222222222222222"
	address = "https://nova.example.com/hook/abcdefgh1234"
)

// fake is a code host. Its paths and fields are those of the public
// documentation of GitHub, GitLab and Gitea.
type fake struct {
	*httptest.Server
	t    *testing.T
	kind string
	mu   sync.Mutex
	log  []string // method and path of each call
	open []string // paths that were asked without access data

	page     int  // size of pages at most
	refuse   bool // the list and the changes of messages
	noRuns   bool // GitHub: a token with fine-grained rights
	scopes   string
	statuses []map[string]any
	runs     []map[string]any
	actions  []map[string]any
	reports  []map[string]any
	hooks    []map[string]any
	next     int
	special  func(w http.ResponseWriter, r *http.Request) bool
}

func start(t *testing.T, kind string) (*fake, *client) {
	f := &fake{t: t, kind: kind, page: 100, next: 7}
	f.Server = httptest.NewTLSServer(f)
	t.Cleanup(f.Close)
	return f, clientOf(f.Server)
}

func clientOf(s *httptest.Server) *client {
	pool := x509.NewCertPool()
	pool.AddCert(s.Certificate())
	return newClient(func(a netip.Addr) bool { return a.IsLoopback() }, pool)
}

func (f *fake) remote() string { return f.URL + "/Octo/shop.git" }

func (f *fake) root() string {
	switch f.kind {
	case hook.GitHub:
		return "/api/v3/repos/Octo/shop"
	case hook.GitLab:
		return "/api/v4/projects/Octo%2Fshop"
	}
	return "/api/v1/repos/Octo/shop"
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

type m = map[string]any

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := r.URL.EscapedPath()
	f.log = append(f.log, r.Method+" "+p)
	if f.special != nil && f.special(w, r) {
		return
	}
	p = r.URL.EscapedPath() // special may have changed it
	auth := r.Header.Get("Authorization")
	if auth == "" {
		f.open = append(f.open, p)
	}
	switch {
	case p == "/api/v4/version" && f.kind == hook.GitLab:
		reply(w, 401, m{"message": "401 Unauthorized"})
		return
	case p == "/api/v1/version" && f.kind == hook.Gitea:
		reply(w, 200, m{"version": "1.24.0"})
		return
	case p == "/api/v3/meta" && f.kind == hook.GitHub:
		w.Header().Set("X-GitHub-Request-Id", "A:B")
		reply(w, 401, m{"message": "Requires authentication"})
		return
	}
	want := "Bearer " + token
	if f.kind == hook.Gitea {
		want = "token " + token
	}
	if auth != want {
		if auth != "" {
			reply(w, 401, m{"message": "Bad credentials"})
			return
		}
		reply(w, 404, m{"message": "Not Found"})
		return
	}
	if p == "/api/v4/personal_access_tokens/self" && f.kind == hook.GitLab {
		reply(w, 200, m{"id": 1, "scopes": strings.Fields(f.scopes)})
		return
	}
	rest, ok := strings.CutPrefix(p, f.root())
	if !ok {
		reply(w, 404, m{"message": "Not Found"})
		return
	}
	f.repository(w, r, rest)
}

func (f *fake) list(r *http.Request, l []map[string]any) []map[string]any {
	n, _ := strconv.Atoi(r.URL.Query().Get("per_page") + r.URL.Query().Get("limit"))
	n = min(n, f.page)
	p, _ := strconv.Atoi(r.URL.Query().Get("page"))
	from := min((p-1)*n, len(l))
	return append([]map[string]any{}, l[from:min(from+n, len(l))]...)
}

func (f *fake) read(r *http.Request, fields ...string) map[string]any {
	in := m{}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		f.t.Error(err)
	}
	for k := range in {
		if !slices.Contains(fields, k) {
			f.t.Errorf("%s does not know the field %s", f.kind, k)
		}
	}
	return in
}

func (f *fake) repository(w http.ResponseWriter, r *http.Request, p string) {
	switch {
	case p == "":
		if f.kind == hook.GitHub && f.scopes != "" {
			w.Header().Set("X-OAuth-Scopes", f.scopes)
		}
		name := "full_name"
		if f.kind == hook.GitLab {
			name = "path_with_namespace"
		}
		reply(w, 200, m{"id": 1, name: "Octo/shop"})
	case p == "/commits/"+commit+"/status" && f.kind != hook.GitLab:
		reply(w, 200, m{"state": "pending", "sha": commit, "statuses": f.list(r, f.statuses), "total_count": len(f.statuses)})
	case p == "/repository/commits/"+commit+"/statuses" && f.kind == hook.GitLab:
		reply(w, 200, f.list(r, f.statuses))
	case p == "/commits/"+commit+"/check-runs" && f.kind == hook.GitHub:
		if f.noRuns {
			reply(w, 403, m{"message": "Resource not accessible by personal access token"})
			return
		}
		reply(w, 200, m{"total_count": len(f.runs), "check_runs": f.list(r, f.runs)})
	case p == "/actions/runs" && f.kind == hook.GitHub && r.URL.Query().Get("head_sha") == commit:
		if f.refuse {
			reply(w, 403, m{"message": "Resource not accessible by personal access token"})
			return
		}
		reply(w, 200, m{"total_count": len(f.actions), "workflow_runs": f.list(r, f.actions)})
	case p == "/statuses/"+commit && r.Method == "POST":
		in := f.read(r, "state", "context", "description", "target_url")
		states := []string{"error", "failure", "pending", "success"}
		if f.kind == hook.GitLab {
			states = []string{"pending", "running", "success", "failed", "canceled", "skipped"}
		}
		if !slices.Contains(states, in["state"].(string)) {
			f.t.Error("state", in["state"])
		}
		f.reports = append(f.reports, in)
		reply(w, 201, m{"id": 1})
	case p == "/hooks" || strings.HasPrefix(p, "/hooks/"):
		if f.refuse {
			status := map[string]int{hook.GitHub: 404, hook.GitLab: 403, hook.Gitea: 403}[f.kind]
			reply(w, status, m{"message": "no: " + token})
			return
		}
		f.orders(w, r, strings.TrimPrefix(p, "/hooks"))
	default:
		reply(w, 404, m{"message": "Not Found"})
	}
}

func (f *fake) orders(w http.ResponseWriter, r *http.Request, p string) {
	if p == "" && r.Method == "GET" {
		reply(w, 200, f.list(r, f.hooks))
		return
	}
	at := slices.IndexFunc(f.hooks, func(h map[string]any) bool { return "/"+fmt.Sprint(h["id"]) == p })
	change := "PATCH"
	fields := []string{"active", "events", "config"}
	if f.kind == hook.GitLab {
		change = "PUT"
		fields = []string{"url", "token", "push_events", "tag_push_events", "enable_ssl_verification"}
	}
	switch {
	case p == "" && r.Method == "POST":
		switch f.kind {
		case hook.GitHub:
			fields = append(fields, "name")
		case hook.Gitea:
			fields = append(fields, "type")
		}
		in := f.read(r, fields...)
		if f.kind == hook.GitHub && in["name"] != "web" || f.kind == hook.Gitea && in["type"] != "gitea" {
			f.t.Error(in)
		}
		f.next++
		in["id"] = f.next
		f.hooks = append(f.hooks, in)
		reply(w, 201, in)
	case at < 0:
		reply(w, 404, m{"message": "Not Found"})
	case r.Method == change:
		in := f.read(r, fields...)
		in["id"] = f.hooks[at]["id"]
		f.hooks[at] = in
		reply(w, 200, in)
	case r.Method == "DELETE":
		f.hooks = slices.Delete(f.hooks, at, at+1)
		w.WriteHeader(204)
	default:
		f.t.Error("method", r.Method)
	}
}

func each(t *testing.T, fn func(t *testing.T, f *fake, c *client)) {
	for _, k := range []string{hook.GitHub, hook.GitLab, hook.Gitea} {
		t.Run(k, func(t *testing.T) {
			f, c := start(t, k)
			fn(t, f, c)
		})
	}
}

func in(do string) release.HostIn {
	return release.HostIn{Do: do, Access: release.Access{User: "me", Secret: token}, Commit: commit, Target: address, Secret: signing}
}

func code(err error) string {
	if err == nil {
		return ""
	}
	return fault.From(err).Code
}

func quiet(t *testing.T, err error) {
	t.Helper()
	b, _ := json.Marshal(fault.From(err))
	if s := string(b) + err.Error(); strings.Contains(s, token) || strings.Contains(s, signing) {
		t.Error("a secret in an error:", s)
	}
}

func TestDEP03_T11_WhatTheTokenCan(t *testing.T) {
	each(t, func(t *testing.T, f *fake, c *client) {
		f.scopes = "repo api"
		if f.kind == hook.GitHub {
			f.scopes = "repo, gist"
		}
		out, err := c.do(t.Context(), f.remote(), in(Test))
		if err != nil || out.Kind != f.kind || out.Name != "Octo/shop" || !out.Can {
			t.Errorf("%+v %v", out, err)
		}
		for _, p := range f.open {
			if strings.Contains(p, "Octo") || strings.Contains(p, "personal") {
				t.Error("asked without access:", p)
			}
		}
		n := len(f.open)
		if _, err := c.do(t.Context(), f.remote(), in(Test)); err != nil || len(f.open) != n {
			t.Error("the kind was asked twice")
		}
		// Enough for reading only.
		if f.kind != hook.Gitea {
			f.scopes = "read_api"
			if out, err := c.do(t.Context(), f.remote(), in(Test)); err != nil || out.Can {
				t.Errorf("%+v %v", out, err)
			}
		}
		f.refuse = true
		if out, err := c.do(t.Context(), f.remote(), in(Test)); err != nil || out.Can || out.Name == "" {
			t.Errorf("%+v %v", out, err)
		}
		wrong := in(Test)
		wrong.Access.Secret = "other"
		if _, err := c.do(t.Context(), f.remote(), wrong); code(err) != noAccess {
			t.Error(err)
		}
		if _, err := c.do(t.Context(), f.URL+"/Octo/none", in(Test)); code(err) != "GIT-01-E1" {
			t.Error(err)
		}
		wrong.Access.Secret = "a\r\nX: y"
		if _, err := c.do(t.Context(), f.remote(), wrong); code(err) != "INVALID" {
			t.Error(err)
		}
	})
}

func TestDEP03_T01_Checks(t *testing.T) {
	ask := func(t *testing.T, f *fake, c *client, name, want string) {
		t.Helper()
		if out, err := c.do(t.Context(), f.remote(), in(Checks)); err != nil || out.Checks != want {
			t.Errorf("%s: %q instead of %q, %v", name, out.Checks, want, err)
		}
	}
	each(t, func(t *testing.T, f *fake, c *client) {
		id := 0
		status := func(name, state string) m {
			id++
			if f.kind == hook.GitHub {
				return m{"id": id, "context": name, "state": state}
			}
			if f.kind == hook.Gitea {
				return m{"id": id, "context": name, "status": state}
			}
			return m{"id": id, "name": name, "status": state, "ref": "main", "allow_failure": false}
		}
		bad := map[string]string{hook.GitHub: "error", hook.GitLab: "failed", hook.Gitea: "failure"}[f.kind]
		ask(t, f, c, "nothing", None)
		f.statuses = []map[string]any{status("nova/production", "pending"), status("Nova/test", bad)}
		ask(t, f, c, "only the own ones", None)
		f.statuses = append(f.statuses, status("build", "success"))
		ask(t, f, c, "good", Success)
		f.statuses = append(f.statuses, status("test", "pending"))
		ask(t, f, c, "waits", Pending)
		f.statuses[len(f.statuses)-1] = status("test", "something new")
		ask(t, f, c, "unknown state", Pending)
		f.statuses[len(f.statuses)-1] = status("test", bad)
		ask(t, f, c, "bad", Failure)
		// The bad one is on a later page, and pages are smaller than asked for.
		f.statuses = nil
		for i := range 130 {
			f.statuses = append(f.statuses, status("s"+strconv.Itoa(i), "success"))
		}
		f.statuses = append(f.statuses, status("last", bad))
		if f.kind == hook.Gitea {
			f.page = 20
		}
		ask(t, f, c, "pages", Failure)

		none := in(Checks)
		none.Commit = strings.Repeat("9", 40)
		if _, err := c.do(t.Context(), f.remote(), none); code(err) != "DEP-HOST-COMMIT" {
			t.Error(err)
		}
	})
}

func TestChecksOfGitHub(t *testing.T) {
	f, c := start(t, hook.GitHub)
	for _, x := range []struct{ status, conclusion, want string }{{"queued", "", Pending}, {"in_progress", "", Pending}, {"waiting", "", Pending}, {"completed", "success", Success}, {"completed", "neutral", Success}, {"completed", "skipped", Success},
		{"completed", "cancelled", Failure}, {"completed", "timed_out", Failure}, {"completed", "action_required", Failure}, {"completed", "stale", Failure}} {
		f.runs = []map[string]any{{"id": 1, "name": "build", "status": x.status, "conclusion": x.conclusion}}
		if out, err := c.do(t.Context(), f.remote(), in(Checks)); err != nil || out.Checks != x.want {
			t.Error(x, out, err)
		}
	}
	// Without the right for checks the runs of Actions are asked; the newest of each counts.
	f.noRuns = true
	f.actions = []map[string]any{{"workflow_id": 5, "event": "push", "status": "completed", "conclusion": "success"}, {"workflow_id": 5, "event": "push", "status": "completed", "conclusion": "failure"}}
	if out, err := c.do(t.Context(), f.remote(), in(Checks)); err != nil || out.Checks != Success {
		t.Error(out, err)
	}
	f.refuse = true
	_, err := c.do(t.Context(), f.remote(), in(Checks))
	if code(err) != noRight || fault.From(err).Data["need"] != "checks" {
		t.Error(err)
	}
}

func TestChecksOfGitLab(t *testing.T) {
	f, c := start(t, hook.GitLab)
	job := func(id int, name, state string, may bool) m {
		return m{"id": id, "name": name, "status": state, "ref": "main", "allow_failure": may}
	}
	for name, x := range map[string]struct {
		l    []map[string]any
		want string
	}{
		"may fail":               {[]map[string]any{job(1, "lint", "failed", true)}, Success},
		"button, optional":       {[]map[string]any{job(1, "a", "success", false), job(2, "deploy", "manual", true)}, Success},
		"button, stops":          {[]map[string]any{job(1, "a", "success", false), job(2, "deploy", "manual", false)}, Pending},
		"repeated in a new line": {[]map[string]any{job(9, "a", "success", false), job(1, "a", "failed", false)}, Success},
		"canceled":               {[]map[string]any{job(1, "a", "canceled", false)}, Failure},
	} {
		f.statuses = x.l
		if out, err := c.do(t.Context(), f.remote(), in(Checks)); err != nil || out.Checks != x.want {
			t.Error(name, out, err)
		}
	}
}

func TestDEP03_T01_Report(t *testing.T) {
	each(t, func(t *testing.T, f *fake, c *client) {
		for _, state := range []string{Pending, Success, Failure} {
			q := in(Report)
			q.State, q.Env, q.Target, q.Text = state, "production", "https://nova.example.com/releases", "Released\n"+strings.Repeat("é", 200)
			if out, err := c.do(t.Context(), f.remote(), q); err != nil || !out.Can {
				t.Fatal(err)
			}
			r := f.reports[len(f.reports)-1]
			want := state
			if f.kind == hook.GitLab && state == Failure {
				want = "failed"
			}
			if r["state"] != want || r["context"] != "nova/production" || r["target_url"] != q.Target || len([]rune(r["description"].(string))) != 140 || strings.Contains(r["description"].(string), "\n") {
				t.Error(r)
			}
		}
	})
	f, c := start(t, hook.GitLab)
	q := in(Report)
	q.State, q.Env = Pending, "production"
	f.special = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == "POST" {
			reply(w, 400, m{"message": `Cannot transition status via :enqueue from :pending (Reason(s): Status cannot transition via "enqueue")`})
			return true
		}
		return false
	}
	if _, err := c.do(t.Context(), f.remote(), q); err != nil {
		t.Error("the same report twice:", err)
	}
	q.State = Success
	if _, err := c.do(t.Context(), f.remote(), q); err == nil {
		t.Error("a real refusal was hidden")
	}
}

func TestDEP03_T01_Messages(t *testing.T) {
	each(t, func(t *testing.T, f *fake, c *client) {
		foreign := func(id int, u string) m {
			if f.kind == hook.GitLab {
				return m{"id": id, "url": u}
			}
			return m{"id": id, "url": "https://api.example/hooks/1", "config": m{"url": u}}
		}
		f.hooks = []map[string]any{foreign(1, "https://ci.example.com/hook"), foreign(2, "https://nova.example.com/hook/otherapp99")}
		out, err := c.do(t.Context(), f.remote(), in(MessageAdd))
		if err != nil || out.ID != "8" || len(f.hooks) != 3 {
			t.Fatalf("%+v %v %v", out, err, f.hooks)
		}
		h, _ := json.Marshal(f.hooks[2])
		for _, want := range []string{address, signing} {
			if !strings.Contains(string(h), want) {
				t.Error(string(h))
			}
		}
		if f.kind == hook.GitLab && (f.hooks[2]["push_events"] != true || f.hooks[2]["tag_push_events"] != true || f.hooks[2]["enable_ssl_verification"] != true) {
			t.Error(string(h))
		}
		// Again, at a new name of the server: changed and not doubled.
		q := in(MessageAdd)
		q.Target = strings.Replace(address, "nova.example.com/hook", "new.example.com/.well-known/nova-hook", 1)
		if out, err = c.do(t.Context(), f.remote(), q); err != nil || out.ID != "8" || len(f.hooks) != 3 {
			t.Fatalf("%+v %v %v", out, err, f.hooks)
		}
		if h, _ = json.Marshal(f.hooks[2]); !strings.Contains(string(h), "new.example.com") {
			t.Error(string(h))
		}
		// Doubled by an accident: one stays.
		f.hooks = append(f.hooks, foreign(20, address))
		if out, err = c.do(t.Context(), f.remote(), in(MessageAdd)); err != nil || out.ID != "8" || len(f.hooks) != 3 {
			t.Errorf("%+v %v %v", out, err, f.hooks)
		}
		// A number that belongs to somebody else is not touched.
		q = in(MessageRemove)
		q.Target, q.ID = "", "1"
		if _, err = c.do(t.Context(), f.remote(), q); err != nil || len(f.hooks) != 3 {
			t.Error(err, f.hooks)
		}
		q.ID = "8"
		for range 2 { // the second time there is nothing left
			if _, err = c.do(t.Context(), f.remote(), q); err != nil || len(f.hooks) != 2 {
				t.Error(err, f.hooks)
			}
		}
		f.refuse = true
		_, err = c.do(t.Context(), f.remote(), in(MessageAdd))
		if code(err) != noRight || fault.From(err).Data["need"] != "message" {
			t.Error(err)
		}
		quiet(t, err)
	})
}

func TestDEP03_T02_HostCannotReachTheServer(t *testing.T) {
	for kind, says := range map[string]any{
		hook.GitHub: m{"message": "Validation Failed", "errors": []m{{"resource": "Hook", "message": "url is not supported because it isn't reachable over the public Internet (localhost)"}}},
		hook.GitLab: m{"error": "Url is blocked: Requests to the local network are not allowed"},
	} {
		f, c := start(t, kind)
		f.special = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == "POST" {
				reply(w, 422, says)
				return true
			}
			return false
		}
		if _, err := c.do(t.Context(), f.remote(), in(MessageAdd)); code(err) != "DEP-03-E1" {
			t.Error(kind, err)
		}
	}
}

func TestRateLimits(t *testing.T) {
	reset := time.Now().Add(20 * time.Minute).Truncate(time.Second)
	epoch := strconv.FormatInt(reset.Unix(), 10)
	for name, x := range map[string]struct {
		status int
		head   map[string]string
		says   string
		in     time.Duration
	}{
		"github":           {403, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": epoch}, "", 20 * time.Minute},
		"github, second":   {403, nil, "You have exceeded a secondary rate limit", time.Minute},
		"gitlab":           {429, map[string]string{"RateLimit-Reset": epoch, "Retry-After": "120"}, "", 2 * time.Minute},
		"nothing said":     {429, nil, "", time.Minute},
		"nonsense":         {429, map[string]string{"Retry-After": "99999999999999999999"}, "", time.Minute},
		"too long":         {429, map[string]string{"Retry-After": "900000"}, "", time.Hour},
		"already over":     {429, map[string]string{"RateLimit-Reset": "1000"}, "", 0},
		"a time in a text": {429, map[string]string{"Retry-After": reset.UTC().Format(http.TimeFormat)}, "", 20 * time.Minute},
	} {
		f, c := start(t, hook.GitHub)
		f.special = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Header.Get("Authorization") == "" {
				return false
			}
			for k, v := range x.head {
				w.Header().Set(k, v)
			}
			reply(w, x.status, m{"message": x.says})
			return true
		}
		_, err := c.do(t.Context(), f.remote(), in(Checks))
		at, _ := fault.From(err).Data["until"].(time.Time)
		if d := time.Until(at) - x.in; code(err) != "DEP-HOST-BUSY" || d > 5*time.Second || d < -5*time.Second {
			t.Error(name, err, time.Until(at))
		}
	}
}

func TestTokenStaysAtItsHost(t *testing.T) {
	var got []string
	other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.URL.Path)
		reply(w, 200, m{"full_name": "Octo/shop"})
	}))
	defer other.Close()
	for _, to := range []string{other.URL + "/x", strings.Replace(other.URL, "https", "http", 1)} {
		f, c := start(t, hook.GitHub)
		c.http.Transport.(*http.Transport).TLSClientConfig.RootCAs.AddCert(other.Certificate())
		f.special = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Header.Get("Authorization") == "" {
				return false
			}
			http.Redirect(w, r, to, http.StatusTemporaryRedirect)
			return true
		}
		_, err := c.do(t.Context(), f.remote(), in(Test))
		if code(err) != "DEP-HOST-MOVED" || len(got) != 0 {
			t.Error(err, got)
		}
		quiet(t, err)
	}
	// On the same host a repository may have moved.
	f, c := start(t, hook.GitHub)
	f.special = func(w http.ResponseWriter, r *http.Request) bool {
		if strings.HasSuffix(r.URL.Path, "/repos/Octo/old") {
			http.Redirect(w, r, f.root(), http.StatusMovedPermanently)
			return true
		}
		return false
	}
	if out, err := c.do(t.Context(), f.URL+"/Octo/old", in(Test)); err != nil || out.Name != "Octo/shop" {
		t.Error(out, err)
	}
}

func TestUnknownHosts(t *testing.T) {
	f, c := start(t, "something else")
	out, err := c.do(t.Context(), f.remote(), in(Test))
	if err != nil || out.Kind != "" || out.Can {
		t.Error(out, err)
	}
	// A page for signing in elsewhere is no interface, and nothing was shown to it.
	f.special = func(w http.ResponseWriter, r *http.Request) bool {
		http.Redirect(w, r, "https://login.example.com/", http.StatusFound)
		return true
	}
	if out, err = c.do(t.Context(), f.remote(), in(Test)); err != nil || out.Kind != "" {
		t.Error(out, err)
	}
	if len(f.open) == 0 {
		t.Error("not asked")
	}
}

func TestBelowAFolder(t *testing.T) {
	f, c := start(t, hook.Gitea)
	f.special = func(w http.ResponseWriter, r *http.Request) bool {
		if p, ok := strings.CutPrefix(r.URL.Path, "/git"); ok {
			r.URL.Path = p
			return false
		}
		reply(w, 404, m{})
		return true
	}
	if out, err := c.do(t.Context(), f.URL+"/git/Octo/shop", in(Test)); err != nil || out.Name != "Octo/shop" {
		t.Error(out, err)
	}
}

func TestNetwork(t *testing.T) {
	f, c := start(t, hook.Gitea)
	bad := newClient(allowed, nil)
	if _, err := bad.do(t.Context(), f.remote(), in(Test)); code(err) != "DEP-HOST-INSIDE" {
		t.Error("the inside of this machine:", err)
	}
	strict := newClient(func(netip.Addr) bool { return true }, x509.NewCertPool())
	if _, err := strict.do(t.Context(), f.remote(), in(Test)); code(err) != "DEP-HOST-CERTIFICATE" {
		t.Error(err)
	}
	f.special = func(w http.ResponseWriter, r *http.Request) bool {
		_, _ = w.Write([]byte(strings.Repeat(" ", maxAnswer+10)))
		return true
	}
	if _, err := c.do(t.Context(), f.remote(), in(Test)); code(err) != "DEP-HOST-ANSWER" {
		t.Error(err)
	}
	f.Close()
	if _, err := c.do(t.Context(), f.remote(), in(Test)); code(err) != "DEP-HOST-NETWORK" {
		t.Error(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.do(ctx, f.remote(), in(Test)); code(err) != "STOPPED" {
		t.Error(err)
	}
	for a, want := range map[string]bool{"127.0.0.1": false, "::1": false, "::ffff:127.0.0.1": false, "169.254.169.254": false, "100.100.100.200": false, "0.0.0.0": false, "192.168.1.5": true, "100.64.0.7": true, "140.82.121.4": true} {
		if allowed(netip.MustParseAddr(a)) != want {
			t.Error(a)
		}
	}
}

func TestPlaces(t *testing.T) {
	c := newClient(allowed, nil)
	for s, want := range map[string]string{"git@github.com:o/r.git": "https://api.github.com", "ssh://git@ssh.github.com:443/o/r": "https://api.github.com", "https://gitlab.com/g/s/r": "https://gitlab.com/api/v4",
		"git@codeberg.org:o/r": "https://codeberg.org/api/v1", "https://octocorp.ghe.com/o/r": "https://api.octocorp.ghe.com"} {
		at, err := git.ParseAddress(s)
		if err != nil {
			t.Fatal(err)
		}
		if p, err := c.find(t.Context(), at); err != nil || p.base != want {
			t.Error(s, p, err)
		}
	}
	for s, want := range map[string]string{"ssh://git@git.example.com:2222/o/r": "git.example.com", "https://git.example.com:3000/o/r": "git.example.com:3000", "ssh://git@[fd00::1]:2222/o/r": "[fd00::1]"} {
		at, err := git.ParseAddress(s)
		if err != nil || webHost(at) != want {
			t.Error(s, webHost(at), err)
		}
	}
}

func TestDEP03_T06_UnfittingValues(t *testing.T) {
	c := newClient(func(netip.Addr) bool { t.Error("asked"); return false }, nil)
	for name, change := range map[string]func(*release.HostIn){
		"do":             func(i *release.HostIn) { i.Do = "delete" },
		"commit":         func(i *release.HostIn) { i.Do, i.Commit = Checks, "../main" },
		"state":          func(i *release.HostIn) { i.Do, i.Env, i.State = Report, "production", "running" },
		"env":            func(i *release.HostIn) { i.Do, i.Env, i.State = Report, "a/b", Success },
		"link":           func(i *release.HostIn) { i.Do, i.Env, i.State, i.Target = Report, "a", Success, "javascript:x" },
		"no secret":      func(i *release.HostIn) { i.Do, i.Secret = MessageAdd, "" },
		"not encrypted":  func(i *release.HostIn) { i.Do, i.Target = MessageAdd, strings.Replace(address, "https", "http", 1) },
		"other address":  func(i *release.HostIn) { i.Do, i.Target = MessageAdd, "https://nova.example.com/api/x" },
		"id":             func(i *release.HostIn) { i.Do, i.ID = MessageRemove, "1/../2" },
		"nothing to end": func(i *release.HostIn) { i.Do, i.Target = MessageRemove, "" },
	} {
		q := in(Test)
		change(&q)
		if _, err := c.do(t.Context(), "https://192.0.2.1/o/r", q); code(err) != "INVALID" {
			t.Error(name, err)
		}
	}
	if _, err := c.do(t.Context(), "http://192.0.2.1/o/r", in(Test)); code(err) != "INVALID" {
		t.Error("an address without encryption:", err)
	}
}
