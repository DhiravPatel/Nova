package companion

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/modules/api"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/iam"
	"github.com/nova-desktop/nova/internal/modules/iam/iamtest"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/web"
)

const passphrase = "river candle orbit 77"

type projectIn struct {
	ID    string   `json:"id"`
	Count int      `json:"count,omitempty"`
	Tags  []string `json:"tags,omitempty"`
	Hard  bool     `json:"hard,omitempty"`
	// Password shows how secrets are taken.
	Password string `json:"password,omitempty"`
}

// Object names what is touched, as the inputs of real actions do.
func (i projectIn) Object() core.Object {
	o := core.Object{Kind: "project", ID: i.ID, Name: i.ID, Project: i.ID}
	for _, p := range (places{}).All() {
		if p.ID == i.ID {
			o.Name = p.Name
		}
	}
	return o
}

type places struct{}

func (places) All() []core.Object {
	return []core.Object{{ID: "p-shop", Name: "shop"}, {ID: "p-blog", Name: "blog"}, {ID: "p-evil", Name: "evil\x1b[2J$(id)"}}
}

// server is the Front Door in front of a Core, both real.
type server struct {
	*coretest.Kit
	t    *testing.T
	url  string
	b    *iamtest.Browser
	d    *iamtest.Device
	dir  string
	door http.Handler
	mu   sync.Mutex
	done []projectIn
	last func(http.ResponseWriter, *http.Request) bool // before the door; true ends the request
}

// seen are the wishes that were carried out.
func (x *server) seen() []projectIn {
	x.mu.Lock()
	defer x.mu.Unlock()
	return slices.Clone(x.done)
}

func newServer(t *testing.T) *server {
	t.Helper()
	x := &server{t: t, dir: filepath.Join(t.TempDir(), "nova")}
	var m *iam.Module
	x.Kit = coretest.New(t, iam.Register, dsk.Register, api.Register, func(k *core.Kernel) error {
		m, _ = core.Use[*iam.Module](k, "iam")
		k.Provide("prj.where", places{})
		k.Locate("project", func(_ context.Context, _ *core.Person, o core.Object) ([]core.Object, bool) {
			for _, p := range (places{}).All() {
				if p.ID == o.ID {
					return []core.Object{{Kind: "project", ID: p.ID, Name: p.Name, Project: p.ID}}, true
				}
			}
			return nil, false
		})
		reach := map[string]core.Reach{}
		for n, a := range map[string]core.Action{
			"projects.list": {Permission: "projects.read", Risk: core.View}, "projects.start": {Permission: "projects.run", Risk: core.Change},
			"projects.restart": {Permission: "projects.run", Risk: core.Disrupt}, "projects.delete": {Permission: "projects.delete", Risk: core.Destroy},
			"projects.build.start": {Permission: "projects.run", Risk: core.Change},
		} {
			a.Name, a.Feature = n, "PRJ-08"
			core.Handle(k, a, func(c *core.Ctx, in projectIn) ([]map[string]any, error) {
				x.mu.Lock()
				defer x.mu.Unlock()
				x.done = append(x.done, in)
				return []map[string]any{{"id": in.ID, "name": "shop\x1b]0;x\x07", "running": true, "at": "2027-01-01T10:00:00Z"}}, nil
			})
			reach[n] = core.Reach{Mode: core.ReachAt, At: []string{"project:id"}}
		}
		core.Handle(k, core.Action{Name: "projects.work", Feature: "PRJ-08", Permission: "projects.run", Risk: core.Change}, func(c *core.Ctx, in projectIn) (core.JobInfo, error) {
			return c.K.Jobs.Start(c, core.JobSpec{Kind: "test", Title: "Working", Object: core.Object{Kind: "project", ID: in.ID, Project: in.ID}}, func(*core.Job) (any, error) {
				if in.Hard {
					return nil, errors.New("no")
				}
				return nil, nil
			})
		})
		reach["projects.work"] = reach["projects.list"]
		for _, a := range k.Actions() {
			if _, ok := reach[a.Name]; !ok {
				reach[a.Name] = core.Reach{Mode: core.ReachItself}
			}
		}
		k.Retire("projects.reboot", core.Ending{Version: "3", Use: "projects.restart"})
		k.Reaches(reach)
		return nil
	})
	hash, err := m.Digest(t.Context(), passphrase)
	if err != nil {
		t.Fatal(err)
	}
	if err := x.Tx(t.Context(), func(tx *sql.Tx) error {
		_, err1 := tx.Exec(`INSERT INTO iam_identity (id,login,name,state,account,handle,created_at) VALUES ('d','dana','Dana','active','dana',?,?)`, iam.NewHandle(), core.Now())
		_, err2 := m.Give(tx, "d", iam.Right{Grant: core.Grant{Role: "Owner", Scope: core.Scope{Kind: core.ScopeEverything}, By: "test"}})
		_, err3 := tx.Exec(`INSERT INTO iam_password (person,hash,changed_at) VALUES ('d',?,?)`, hash, core.Now())
		return errors.Join(err1, err2, err3)
	}); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("/tmp", "nv-companion-") // short enough for a socket
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "core.sock")
	l, err := rpc.Listen(sock, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	uid := uint32(os.Getuid())
	log := slog.New(slog.DiscardHandler)
	go func() {
		_ = (&rpc.Server{Allow: rpc.AllowUIDs(uid), Handler: x.Handler(uid), Log: log}).Serve(t.Context(), l)
	}()
	x.door = (&web.Server{Core: rpc.Unix(sock), Log: log, UI: fstest.MapFS{"index.html": {Data: []byte("nova")}}}).Handler()
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if x.last == nil || !x.last(w, r) {
			x.door.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(h.Close)
	x.url = h.URL
	x.b = iamtest.Tunnel(x.Kernel)
	x.b.Do(t, "iam.password.sign-in", iam.PasswordIn{Login: "dana", Password: passphrase}, nil)
	x.b.Do(t, "iam.confirm", iam.ConfirmIn{Action: "iam.passkey.begin", Password: passphrase}, nil)
	var o struct {
		Flow    string
		Passkey json.RawMessage
	}
	x.b.Do(t, "iam.passkey.begin", nil, &o)
	d, raw := iamtest.Create(t, o.Passkey, x.b.Meta.Origin)
	x.b.Do(t, "iam.passkey.finish", map[string]any{"flow": o.Flow, "name": "Laptop", "passkey": raw}, nil)
	x.d = d
	return x
}

func (x *server) confirm(action string) {
	x.t.Helper()
	var o struct{ Passkey json.RawMessage }
	x.b.Do(x.t, "iam.confirm.options", iam.ConfirmOptionsIn{Action: action}, &o)
	x.b.Do(x.t, "iam.confirm", iam.ConfirmIn{Action: action, Passkey: x.d.Sign(x.t, o.Passkey, x.b.Meta.Origin)}, nil)
}

func (x *server) token(name string, permissions ...string) string {
	x.t.Helper()
	x.confirm("iam.tokens.create")
	in := iam.TokenIn{Name: name, Days: 30}
	for _, p := range permissions {
		in.Rights = append(in.Rights, iam.TokenRight{Permission: p, Scope: core.Scope{Kind: core.ScopeEverything}})
	}
	var out iam.TokenMade
	x.b.Do(x.t, "iam.tokens.create", in, &out, name)
	return out.Secret
}

type result struct {
	code     int
	out, err string
}

type typing struct {
	people  bool
	in      string
	env     map[string]string
	version string
	browser func(string) error
}

func (x *server) run(y typing, args ...string) result {
	x.t.Helper()
	var out, errOut bytes.Buffer
	e := &Env{Version: y.version, In: strings.NewReader(y.in), Out: &out, ErrOut: &errOut, People: y.people, Table: y.people, Dir: x.dir,
		Getenv: func(k string) string { return y.env[k] }, Browser: y.browser}
	if e.Version == "" {
		e.Version = x.Version
	}
	if e.Browser == nil {
		e.Browser = func(string) error { return errors.New("none") }
	}
	code := Run(x.t.Context(), e, args)
	for _, s := range []string{out.String(), errOut.String()} {
		if strings.ContainsAny(s, "\x1b\x07") {
			x.t.Errorf("control characters in %q", s)
		}
		if tokenForm.MatchString(s) {
			x.t.Errorf("a token was printed by %v", args)
		}
	}
	return result{code, out.String(), errOut.String()}
}

// way looks into the audit log for the way that a wish has taken.
func (x *server) way(action, way string) {
	x.t.Helper()
	l, err := x.Audit.Query(x.t.Context(), `WHERE action = ? AND phase = 'done' ORDER BY seq`, action)
	if err != nil || len(l) == 0 || !strings.Contains(string(l[0].Detail), way) {
		x.t.Errorf("%v: %+v does not show %s", err, l, way)
	}
}

func (r result) want(t *testing.T, code int, parts ...string) {
	t.Helper()
	if r.code != code {
		t.Fatalf("code %d, wanted %d\n%s%s", r.code, code, r.out, r.err)
	}
	for _, p := range parts {
		if !strings.Contains(r.out+r.err, p) {
			t.Errorf("%q is missing in\n%s%s", p, r.out, r.err)
		}
	}
}

// linked signs the companion in with a token.
func linked(t *testing.T, permissions ...string) *server {
	t.Helper()
	x := newServer(t)
	s := x.token("cli", permissions...)
	x.run(typing{in: s + "\n"}, "sign-in", x.url, "--name", "web-1", "--token-from", "-").want(t, Done, "Signed in to web-1")
	return x
}

func TestMain(m *testing.M) {
	pairEvery, jobEvery = 20*time.Millisecond, 20*time.Millisecond
	os.Exit(m.Run())
}

func TestAPI02_T01_SignInThroughTheBrowser(t *testing.T) {
	x := newServer(t)
	opened := ""
	codes := make(chan string, 1)
	y := typing{people: true, browser: func(a string) error {
		opened = a
		go func() {
			// The person reads the code in the terminal and types it in the browser.
			code := <-codes
			x.confirm("iam.companion.allow")
			x.b.Do(x.t, "iam.companion.allow", iam.CompanionAllow{Code: code, May: "all", Days: 30}, nil)
		}()
		return nil
	}}
	x.last = func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.HasSuffix(r.URL.Path, "iam.companion.begin") {
			return false
		}
		rec := httptest.NewRecorder()
		x.door.ServeHTTP(rec, r)
		var a struct{ Data iam.CompanionCode }
		_ = json.Unmarshal(rec.Body.Bytes(), &a)
		codes <- a.Data.Code
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
		return true
	}
	x.run(y, "sign-in", x.url).want(t, Done, "Open this page and type the code", "as Dana", "This ends on")
	if !strings.HasPrefix(opened, x.url+"/#/account") || strings.Contains(opened, "code=") {
		t.Errorf("opened %s", opened)
	}
	st, err := os.Stat(filepath.Join(x.dir, "servers.json"))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("%v %v", st, err)
	}
	x.run(typing{}, "start", "project", "shop").want(t, Done)
	if len(x.seen()) != 1 || x.seen()[0].ID != "p-shop" {
		t.Errorf("%+v", x.seen())
	}
	x.way("projects.start", "companion")
	x.run(typing{}, "sign-out").want(t, Done, "The access token was revoked.")
	x.run(typing{}, "about").want(t, NotAllowed, "not signed in")
}

func TestAPI02_T02_NewerThanTheServer(t *testing.T) {
	x := linked(t, "projects.run", "projects.read")
	x.run(typing{version: "99.0.0"}, "teleport", "project", "shop").want(t, Failed, "This companion is newer than the server.", "nova start projects", "API-02-E1")
	x.run(typing{}, "teleport", "project", "shop").want(t, WrongUse, "has no function", "nova restart projects")
	x.run(typing{}, "reboot", "projects", "shop").want(t, Failed, "This function ended with version 3.", "nova restart projects")
	if newer("1.1.9", "1.2.0") || !newer("1.10.0", "1.9.9") || newer("1.0.0", "1.0.0-dev") {
		t.Error("versions")
	}
}

func TestAPI02_T03_AScriptIsNeverAsked(t *testing.T) {
	x := linked(t, "projects.run", "projects.read", "projects.delete")
	x.run(typing{in: "yes\n"}, "restart", "project", "shop").want(t, NeedsWord, "--confirm 'shop'", "Nothing was done")
	r := x.run(typing{}, "delete", "project", "shop", "--output", "programs")
	r.want(t, NeedsWord)
	var f struct{ Error struct{ Code string } }
	if r.out != "" || json.Unmarshal([]byte(r.err), &f) != nil || f.Error.Code != "CONFIRM" {
		t.Errorf("%q %q", r.out, r.err)
	}
	x.run(typing{}, "delete", "project", "shop", "--confirm", "blog").want(t, NeedsWord)
	if len(x.seen()) != 0 {
		t.Fatalf("%+v", x.seen())
	}
	x.run(typing{}, "delete", "project", "shop", "--confirm", "shop").want(t, Done)
	x.run(typing{}, "sign-in", x.url).want(t, WrongUse, "NOVA_TOKEN")
	// A person is asked in the same way as on the screen.
	x.run(typing{people: true, in: "shp\n"}, "delete", "project", "shop").want(t, NeedsWord, "Type shop to go on", "Nothing was done.")
	x.run(typing{people: true, in: "shop\n"}, "delete", "project", "shop").want(t, Done)
	x.run(typing{people: true, in: "yes\n"}, "restart", "project", "shop").want(t, Done)
	if len(x.seen()) != 3 {
		t.Errorf("%+v", x.seen())
	}
}

func TestAPI02_T04_SeveralServers(t *testing.T) {
	x := linked(t, "projects.read")
	s := x.token("second", "projects.read")
	x.run(typing{in: s}, "sign-in", x.url, "--name", "live", "--token-from", "-").want(t, Done, "--server live")
	x.run(typing{}, "list", "projects", "shop").want(t, WrongUse, "say which one is meant", "web-1", "live")
	x.run(typing{}, "list", "projects", "shop", "--server", "live").want(t, Done)
	x.run(typing{}, "servers", "default", "web-1").want(t, Done)
	x.run(typing{}, "list", "projects", "shop").want(t, Done)
	x.run(typing{env: map[string]string{"NOVA_SERVER": "gone"}}, "list", "projects", "shop").want(t, WrongUse, "no linked server")
	e := &Env{Dir: x.dir}
	l, err := e.load()
	if err != nil {
		t.Fatal(err)
	}
	l.find("live").Label = "Production"
	if err := e.store(l); err != nil {
		t.Fatal(err)
	}
	x.run(typing{}, "servers", "default", "live").want(t, WrongUse, "never meant silently")
	// A file that others can read is not used.
	if err := os.Chmod(filepath.Join(x.dir, "servers.json"), 0o644); err != nil {
		t.Fatal(err)
	}
	x.run(typing{}, "servers").want(t, NotAllowed, "can be read by others")
}

func TestAPI02_T05_UnfittingValues(t *testing.T) {
	x := linked(t, "projects.run", "projects.read")
	for _, c := range []struct {
		args []string
		say  string
	}{
		{[]string{"list", "projects", "--output", "xml"}, "no such --output"},
		{[]string{"start", "project", "shop", "--count", "many"}, "whole number"},
		{[]string{"start", "project", "shop", "--colour", "red"}, "Its fields are: count, hard, id"},
		{[]string{"start", "project", "shop", "blog"}, "one word too many"},
		{[]string{"start", "project", "shop", "--hard=maybe"}, "yes or no"},
		{[]string{"start", "project", "shop", "--password", "hunter2"}, "can be seen by everybody"},
		{[]string{"start", "project", "--input", "{"}, "not correct JSON"},
		{[]string{"start"}, "no such command"},
		{[]string{"sign-in", "http://nova.example.com", "--token-from", "-"}, "could read your access token"},
		{[]string{"sign-in", "https://a.example/?x=1", "--token-from", "-"}, "not the address"},
		{[]string{"sign-in", x.url, "--token-from", "-"}, "not an access token"},
	} {
		x.run(typing{in: "x"}, c.args...).want(t, WrongUse, c.say)
	}
	if len(x.seen()) != 0 {
		t.Fatalf("%+v", x.seen())
	}
	x.run(typing{in: "hunter2\n"}, "call", "projects.start", "shop", "--count=3", "--tags", "a", "--tags", "b", "--hard", "--password", "@-").want(t, Done)
	if in := x.seen()[0]; in.ID != "p-shop" || in.Count != 3 || len(in.Tags) != 2 || !in.Hard || in.Password != "hunter2" {
		t.Errorf("%+v", in)
	}
	x.run(typing{}, "start", "projects", "--input", `{"id":"p-blog","count":1}`, "--count", "2").want(t, Done)
	if in := x.seen()[1]; in.ID != "p-blog" || in.Count != 2 {
		t.Errorf("%+v", in)
	}
}

func TestAPI02_TheFormForPrograms(t *testing.T) {
	x := linked(t, "projects.run", "projects.read")
	r := x.run(typing{}, "list", "projects", "shop", "--output", "programs")
	r.want(t, Done)
	var l []struct {
		ID      string
		Running bool
	}
	if err := json.Unmarshal([]byte(r.out), &l); err != nil || len(l) != 1 || l[0].ID != "p-shop" || r.err != "" {
		t.Errorf("%v %q %q", err, r.out, r.err)
	}
	r = x.run(typing{}, "list", "projects", "shop")
	r.want(t, Done, "RUNNING", "yes")
	x.run(typing{}, "restart", "project", "shop", "--trial").want(t, Done, "Touches: project shop", "Nothing was done.", "--confirm")
	if len(x.seen()) != 2 {
		t.Errorf("the trial run did something: %+v", x.seen())
	}
	x.run(typing{}, "delete", "project", "shop", "--trial", "--output", "programs").want(t, NotAllowed, `"allowed":false`, `"done":false`)
	x.run(typing{}, "delete", "project", "shop", "--confirm", "shop").want(t, NotAllowed, "This needs the right to delete projects.")
	x.run(typing{}, "functions", "restart").want(t, Done, "nova restart projects")
	x.run(typing{}, "functions", "zzzz").want(t, Done, "No function matches.")
	x.run(typing{}, "describe", "projects.restart").want(t, Done, "--count", "Scripts need --confirm")
	x.run(typing{}, "restart", "projects", "--help").want(t, Done, "Exact name: projects.restart")
	x.run(typing{}, "about").want(t, Done, "Dana", "cli")
}

func TestAPI02_TasksAreFollowed(t *testing.T) {
	x := linked(t, "projects.run", "projects.read")
	x.run(typing{people: true}, "work", "project", "shop").want(t, Done, "Done: Working")
	x.run(typing{}, "work", "project", "shop", "--hard", "--wait").want(t, Failed)
	r := x.run(typing{}, "work", "project", "shop", "--wait", "--output", "programs")
	r.want(t, Done, `"state":"succeeded"`)
	if strings.Count(r.out, "\n") != 1 {
		t.Errorf("%q", r.out)
	}
}

func TestAPI02_ABrokenConnectionIsTriedAgainOnce(t *testing.T) {
	x := linked(t, "projects.run", "projects.read")
	x.run(typing{}, "start", "project", "shop").want(t, Done)
	breaks := 1
	x.last = func(w http.ResponseWriter, r *http.Request) bool {
		if breaks == 0 || !strings.HasSuffix(r.URL.Path, "/projects.start") {
			return false
		}
		breaks--
		// The wish arrives, and its answer is lost.
		x.door.ServeHTTP(httptest.NewRecorder(), r)
		c, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			c.Close()
		}
		return true
	}
	x.run(typing{}, "start", "project", "shop").want(t, Done)
	if len(x.seen()) != 2 {
		t.Errorf("carried out %d times", len(x.seen()))
	}
}

func TestAPI02_SecretsGoIntoAFile(t *testing.T) {
	x := linked(t, "tokens.manage", "projects.read")
	in := `{"name":"Child","days":1,"rights":[{"permission":"projects.read","scope":{"kind":"everything"}}],"networks":[]}`
	x.run(typing{}, "create", "iam-tokens", "--input", in, "--confirm", "Child").want(t, WrongUse, "--secret-to")
	to := filepath.Join(t.TempDir(), "secret")
	x.run(typing{}, "create", "token", "--input", in, "--secret-to", to).want(t, NeedsWord)
	if _, err := os.Stat(to); err == nil {
		t.Error("an empty file was left")
	}
	x.run(typing{}, "create", "token", "--input", in, "--secret-to", to, "--confirm", "Child").want(t, Done)
	b, err := os.ReadFile(to)
	st, _ := os.Stat(to)
	if err != nil || !tokenForm.Match(b) || st.Mode().Perm() != 0o600 {
		t.Errorf("%v %v", err, st)
	}
}

func TestAPI02_T09_CompletesNames(t *testing.T) {
	x := linked(t, "projects.run", "projects.read")
	for _, c := range []struct{ words, want string }{
		{"rest", "restart"}, {"sign-", "sign-in"}, {"restart|pro", "projects"}, {"restart|project|sh", "shop"}, {"call|projects.res", "projects.restart"},
		{"restart|project|shop|--co", "--count"}, {"list|projects|--server|w", "web-1"}, {"start|projects|shop|--hard|", "yes"}, {"completion|f", "fish"},
	} {
		r := x.run(typing{}, append([]string{"__complete"}, strings.Split(c.words, "|")...)...)
		if r.code != 0 || !strings.Contains("\n"+r.out, "\n"+c.want) || r.err != "" {
			t.Errorf("%s: %q %q", c.words, r.out, r.err)
		}
	}
	for _, s := range []string{"bash", "zsh", "fish"} {
		x.run(typing{}, "completion", s).want(t, Done, "__complete")
	}
	x.run(typing{}, "completion", "tcsh").want(t, WrongUse)
}

func TestAPI02_NoServer(t *testing.T) {
	x := linked(t, "projects.read")
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	e := map[string]string{"NOVA_TOKEN": "nova_" + strings.Repeat("a", 24) + "_" + strings.Repeat("b", 43), "NOVA_SERVER": gone.URL}
	x.run(typing{env: e}, "about").want(t, Unreachable, "does not answer")
	strange := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, x.url+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer strange.Close()
	e["NOVA_SERVER"] = strange.URL
	x.run(typing{env: e}, "about").want(t, Failed, "it is not NOVA")
	e["NOVA_SERVER"] = x.url
	x.run(typing{env: e}, "about").want(t, NotAllowed, "does not work")
}
