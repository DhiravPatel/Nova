package broker

import (
	"context"
	"errors"
	"io"

	"crypto/ed25519"
	"encoding/binary"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/guard"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/logline"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/ticket"
)

// client calls the broker over a real socket with real tickets.
type client struct {
	t    testing.TB
	reg  *ops.Registry
	dial rpc.Dialer
	key  *ticket.Issuer
	fake *fake
}

// fakes finds the fake engine behind a broker.
var fakes sync.Map

// fence orders what a test changes in the fake engine between two calls.
func (c *client) fence() {
	if c.fake != nil {
		c.fake.mu.Lock()
		defer c.fake.mu.Unlock()
	}
}

func serve(t testing.TB, b *broker) *client {
	t.Helper()
	pub, key, _ := ed25519.GenerateKey(nil)
	dir, err := os.MkdirTemp("/tmp", "ctrb")
	if err != nil {
		t.Fatal(err)
	}
	l, err := rpc.Listen(filepath.Join(dir, "s"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	r := ops.New("broker")
	register(r, b)
	log := slog.New(slog.DiscardHandler)
	ctx, cancel := context.WithCancel(context.Background())
	srv := &rpc.Server{Allow: rpc.AllowUIDs(uint32(os.Getuid())), Handler: r.Handler(ticket.NewVerifier(pub, "broker", ""), log), Log: log}
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(ctx, l) }()
	t.Cleanup(func() { cancel(); <-done; os.RemoveAll(dir) })
	c := &client{t: t, reg: r, dial: rpc.Unix(filepath.Join(dir, "s")), key: ticket.NewIssuer(key)}
	if f, ok := fakes.Load(b); ok {
		c.fake = f.(*fake)
	}
	return c
}

func (c *client) request(op string, in any) rpc.Request {
	c.fence()
	p, _ := json.Marshal(in)
	tk, err := c.key.Issue(ticket.Claims{Audience: "broker", Person: "p", Op: op, Audit: "a"}, p)
	if err != nil {
		c.t.Fatal(err)
	}
	return rpc.Request{Op: op, Params: p, Ticket: tk}
}

func do[Out any](c *client, op string, in any) (out Out, err error) {
	c.t.Helper()
	raw, err := rpc.Do(context.Background(), c.dial, c.request(op, in))
	c.fence()
	if err == nil {
		err = json.Unmarshal(raw, &out)
	}
	return out, err
}

func must[Out any](c *client, op string, in any) Out {
	c.t.Helper()
	out, err := do[Out](c, op, in)
	if err != nil {
		f := fault.From(err)
		c.t.Fatalf("%s: %v (%s) %v", op, err, f.Detail, f.Data)
	}
	return out
}

func refused(c *client, op string, in any, code string) *fault.Fault {
	c.t.Helper()
	_, err := do[any](c, op, in)
	if err == nil {
		c.t.Fatalf("%s was carried out, expected %s", op, code)
	}
	f := fault.From(err)
	if f.Code != code {
		c.t.Fatalf("%s: %s %q, expected %s", op, f.Code, f.Detail, code)
	}
	return f
}

// ---- A small engine for this computer --------------------------------------

type fake struct {
	mu       sync.Mutex
	version  map[string]any
	things   map[string]string // identity -> inspect
	requests []string
	logs     []byte
	logCode  int
	events   chan string
	b        *broker
	stop     func()
	more     func(w http.ResponseWriter, r *http.Request, path string) bool // answers first
}

func id(c string) string { return strings.Repeat(c, 64) }

const plain = `{"Id":"%ID%","Name":"/%NAME%","Image":"sha256:1","Created":"2026-01-01T00:00:00Z","Path":"app","Args":["--password=Tr0ub4dor&3xyz"],"RestartCount":2,
"State":{"Status":"running","Running":true,"StartedAt":"2026-01-02T00:00:00Z","FinishedAt":"0001-01-01T00:00:00Z","ExitCode":0},
"Config":{"Image":"shop:1","Env":["PATH=/bin","DB_PASSWORD=correct-horse","DATABASE_URL=postgres://u:hunter2hunter@db/x","EMPTY_SECRET="],"Labels":{"com.docker.compose.project":"shop","com.docker.compose.service":"web","com.docker.compose.depends_on":"db:service_healthy:false"%LABELS%}},
"HostConfig":{"Memory":268435456,"LogConfig":{"Type":"json-file","Config":{}},"RestartPolicy":{"Name":"always","MaximumRetryCount":0}%HOST%},
"Mounts":[],"NetworkSettings":{"Ports":{"80/tcp":[{"HostIp":"127.0.0.1","HostPort":"8080"}],"9000/tcp":null},"Networks":{}}}`

func thing(id, name, labels, host string) string {
	return strings.NewReplacer("%ID%", id, "%NAME%", name, "%LABELS%", labels, "%HOST%", host).Replace(plain)
}

func newFake(t testing.TB) *fake {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "ctre")
	if err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "docker.sock")
	f := &fake{events: make(chan string, 10), version: map[string]any{"Version": "29.1.3", "ApiVersion": "1.52", "MinAPIVersion": "1.44"},
		things: map[string]string{id("a"): thing(id("a"), "web", "", ""), id("b"): thing(id("b"), "danger", "", `,"Privileged":true`), id("c"): thing(id("c"), "swarmed", `,"com.docker.swarm.service.name":"x"`, "")}}
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: f}
	go func() { _ = srv.Serve(l) }()
	f.stop = func() { srv.Close() }
	t.Cleanup(func() { srv.Close(); os.RemoveAll(dir) })
	f.b = &broker{config: filepath.Join(dir, "none"), places: []place{{api.Docker, "Docker", sock, []string{"/bin/sh"}}, {api.Podman, "Podman", filepath.Join(dir, "podman.sock"), nil}}}
	fakes.Store(f.b, f)
	t.Cleanup(func() { fakes.Delete(f.b) })
	return f
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, r.Method+" "+r.URL.RequestURI())
	p := r.URL.Path
	say := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	if p == "/version" {
		say(f.version)
		return
	}
	_, p, _ = strings.Cut(strings.TrimPrefix(p, "/"), "/")
	if f.more != nil && f.more(w, r, p) {
		return
	}
	switch parts := strings.Split(p, "/"); {
	case p == "info":
		say(map[string]any{"Driver": "overlay2", "LoggingDriver": "json-file", "SecurityOptions": []string{"name=seccomp,profile=builtin"}, "Warnings": []string{"WARNING: API is accessible on http://0.0.0.0:2375 without encryption."}})
	case p == "networks":
		say([]any{})
	case p == "volumes":
		say(map[string]any{"Volumes": nil})
	case p == "events" && r.FormValue("until") != "":
		if r.FormValue("since") != "1500000000.000000007" {
			w.WriteHeader(400)
		}
	case p == "events":
		w.(http.Flusher).Flush()
		f.mu.Unlock()
		for {
			select {
			case e := <-f.events:
				_, _ = w.Write([]byte(e))
				w.(http.Flusher).Flush()
				continue
			case <-r.Context().Done():
			}
			break
		}
		f.mu.Lock()
	case p == "containers/json":
		l := []any{}
		for k := range f.things {
			l = append(l, map[string]any{"Id": k})
		}
		say(l)
	case len(parts) == 3 && f.things[parts[1]] == "":
		w.WriteHeader(404)
		say(map[string]string{"message": "No such container"})
	case len(parts) == 3 && parts[2] == "json":
		_, _ = w.Write([]byte(f.things[parts[1]]))
	case len(parts) == 3 && parts[2] == "changes":
		say([]any{map[string]any{"Path": "/etc/x", "Kind": 1}})
	case len(parts) == 3 && parts[2] == "logs":
		if f.logCode != 0 {
			w.WriteHeader(f.logCode)
			say(map[string]string{"message": "configured logging driver does not support reading"})
			return
		}
		_, _ = w.Write(f.logs)
	case r.Method == http.MethodPost:
		w.WriteHeader(204)
	default:
		w.WriteHeader(500)
	}
}

func (f *fake) posts() (out []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.requests {
		if strings.HasPrefix(r, "POST") {
			out = append(out, r)
		}
	}
	return out
}

var rules = api.Rules{Policy: guard.Strict()}

func ref(c, name string) api.Ref { return api.Ref{Engine: api.Docker, ID: id(c), Name: name} }

func TestCTR01_T01_ClosedList(t *testing.T) {
	c := serve(t, newFake(t).b)
	want := []string{"clean.look", "clean.run", "containers.act", "containers.changes", "containers.describe", "containers.fetch", "containers.holds", "containers.inspect", "containers.limits", "containers.list", "containers.log-around", "containers.log-search", "containers.logs", "containers.make", "containers.plan", "containers.remove", "containers.replace", "containers.reveal", "containers.save", "containers.shell", "containers.swap", "containers.try", "databases.dump", "databases.install", "databases.load", "databases.look", "databases.offer", "databases.remove", "engine.events", "engine.look", "images.build", "images.layers", "images.list", "images.look", "images.name", "images.pull", "images.push", "images.remove", "networks.connect", "networks.create", "networks.list", "networks.remove", "networks.test", "networks.way", "registries.try", "release.build", "release.fetch", "release.kept", "release.once", "release.remove", "release.start", "release.states", "release.stop", "release.usage", "stacks.apply", "stacks.list", "stacks.plan", "stacks.remove", "volumes.close", "volumes.copy", "volumes.create", "volumes.files", "volumes.list", "volumes.pack", "volumes.read", "volumes.remove", "volumes.see", "volumes.unpack", "volumes.write"}
	if got := c.reg.Names(); !slices.Equal(got, want) {
		t.Errorf("%v", got)
	}
	// Nothing beside the known fields is accepted, such as a free path.
	refused(c, api.OpAct, map[string]any{"engine": "docker", "id": id("a"), "name": "web", "verb": "stop", "path": "/x", "rules": rules}, "INVALID")
	refused(c, api.OpAct, api.ActIn{Ref: ref("a", "web"), Verb: "exec", Rules: rules}, "INVALID")
	refused(c, api.OpAct, api.ActIn{Ref: ref("a", "web"), Verb: "../../images/prune", Rules: rules}, "INVALID")
	for _, x := range []string{"", "web", "../" + id("a"), id("a") + "/kill", id("A"), id("a")[:63] + "\n"} {
		refused(c, api.OpInspect, api.InspectIn{Ref: api.Ref{Engine: api.Docker, ID: x}, Rules: rules}, "INVALID")
	}
	refused(c, api.OpList, api.ListIn{Engine: "/tmp/x.sock", Rules: rules}, "INVALID")
}

func TestCTR01_T01_VersionsAndWeaknesses(t *testing.T) {
	f := newFake(t)
	c := serve(t, f.b)
	l := must[[]api.Engine](c, api.OpLook, nothing{})
	if len(l) != 2 || l[0].State != api.Works || l[0].API != "1.52" || l[0].Version != "29.1.3" || l[1].State != api.Absent {
		t.Errorf("%+v", l)
	}
	if !slices.Equal(l[0].Weak, []string{"open-network", "no-live-restore", "no-log-limit"}) {
		t.Errorf("%v", l[0].Weak)
	}
	for _, x := range []struct{ version, most, least, state, api string }{
		{"25.0.1", "1.44", "1.24", api.Works, "1.44"},
		{"99.0.0", "1.90", "1.50", api.Works, "1.52"},
		{"99.0.0", "1.90", "1.60", api.TooNew, ""},
		{"24.0.7", "1.43", "1.12", api.Old, "1.43"},
		{"18.0.0", "1.30", "1.12", api.TooOld, ""},
		{"99.0.0", "2.1", "2.0", api.TooOld, ""},
	} {
		f.mu.Lock()
		f.version = map[string]any{"Version": x.version, "ApiVersion": x.most, "MinAPIVersion": x.least}
		f.mu.Unlock()
		e := must[[]api.Engine](c, api.OpLook, nothing{})[0]
		if e.State != x.state || e.API != x.api {
			t.Errorf("%v: %+v", x, e)
		}
	}
	// Podman behind the socket of Docker is called by its name.
	f.mu.Lock()
	f.version = map[string]any{"Version": "5.4.0", "ApiVersion": "1.41", "MinAPIVersion": "1.24", "Components": []any{map[string]string{"Name": "Podman Engine", "Version": "5.4.0"}}}
	f.mu.Unlock()
	if e := must[[]api.Engine](c, api.OpLook, nothing{})[0]; e.Name != "Podman" || e.State != api.Works || e.API != "1.41" || !slices.Contains(e.Missing, "live-restore") {
		t.Errorf("%+v", e)
	}
}

func TestCTR01_T02_NotRunning(t *testing.T) {
	f := newFake(t)
	c := serve(t, f.b)
	f.stop()
	if e := must[[]api.Engine](c, api.OpLook, nothing{})[0]; e.State != api.Stopped {
		t.Errorf("%+v", e)
	}
	if x := refused(c, api.OpList, api.ListIn{Engine: api.Docker, Rules: rules}, "CTR-01-E1"); x.Message != "Docker is installed but not running." {
		t.Error(x.Message)
	}
}

func TestCTR01_T03_OldVersionIsViewOnly(t *testing.T) {
	f := newFake(t)
	f.version = map[string]any{"Version": "24.0.7", "ApiVersion": "1.43", "MinAPIVersion": "1.12"}
	c := serve(t, f.b)
	if l := must[api.ListOut](c, api.OpList, api.ListIn{Engine: api.Docker, Rules: rules}); len(l.Containers) != 3 {
		t.Error(l)
	}
	if x := refused(c, api.OpAct, api.ActIn{Ref: ref("a", "web"), Verb: "stop", Rules: rules}, "CTR-01-E2"); x.Message != "This Docker version no longer gets security updates." {
		t.Error(x.Message)
	}
}

func TestCTR03_T01_Rows(t *testing.T) {
	c := serve(t, newFake(t).b)
	l := must[api.ListOut](c, api.OpList, api.ListIn{Engine: api.Docker, IDs: []string{id("a"), id("d")}, Rules: rules})
	if len(l.Containers) != 1 || l.Failed != 1 {
		t.Fatalf("%+v", l)
	}
	x := l.Containers[0]
	if x.Name != "web" || x.Project != "shop" || x.Service != "web" || !slices.Equal(x.DependsOn, []string{"db"}) || x.Restarts != 2 || x.FinishedAt != "" || x.LogLimited {
		t.Errorf("%+v", x)
	}
	if len(x.Ports) != 2 || x.Ports[0] != (api.Port{Address: "127.0.0.1", Port: 8080, Inside: 80, Protocol: "tcp"}) || x.Ports[1].Port != 0 {
		t.Errorf("%+v", x.Ports)
	}
	for _, f := range x.Findings {
		if f.Others == guard.Refused {
			t.Errorf("a usual container was refused: %+v", f)
		}
	}
}

func TestCTR04_T01_GuardBeforeStart(t *testing.T) {
	f := newFake(t)
	c := serve(t, f.b)
	must[api.ActOut](c, api.OpAct, api.ActIn{Ref: ref("a", "web"), Verb: "start", Rules: rules})
	n := 5
	must[api.ActOut](c, api.OpAct, api.ActIn{Ref: ref("a", "web"), Verb: "stop", TimeoutSec: &n, Rules: rules})
	n = 601
	refused(c, api.OpAct, api.ActIn{Ref: ref("a", "web"), Verb: "stop", TimeoutSec: &n, Rules: rules}, "INVALID")
	refused(c, api.OpAct, api.ActIn{Ref: ref("a", "other"), Verb: "stop", Rules: rules}, "CTR-RENAMED")
	refused(c, api.OpAct, api.ActIn{Ref: ref("c", "swarmed"), Verb: "stop", Rules: rules}, "CTR-OTHER-TOOL")
	refused(c, api.OpAct, api.ActIn{Ref: ref("d", "gone"), Verb: "stop", Rules: rules}, "CTR-06-E1")

	for _, verb := range []string{"start", "restart", "unpause"} {
		x := refused(c, api.OpAct, api.ActIn{Ref: ref("b", "danger"), Verb: verb, Rules: rules}, "CTR-GUARD-REFUSED")
		if raw, _ := json.Marshal(x.Data["findings"]); !strings.Contains(string(raw), "privileged") {
			t.Errorf("%s", raw)
		}
		// Not even a reason of an administrator is enough: this is Critical.
		x = refused(c, api.OpAct, api.ActIn{Ref: ref("b", "danger"), Verb: verb, Admin: true, Reason: true, Rules: rules}, "CTR-GUARD-ASKS")
		if x.Data["critical"] != true {
			t.Error(x.Data)
		}
	}
	mark := must[api.ListOut](c, api.OpList, api.ListIn{Engine: api.Docker, IDs: []string{id("b")}, Rules: rules}).Containers[0].Mark
	out := must[api.ActOut](c, api.OpAct, api.ActIn{Ref: ref("b", "danger"), Verb: "start", Rules: rules, Except: []string{mark}})
	if len(out.Findings) == 0 {
		t.Error("the exception was not named")
	}
	// Stopping something dangerous is always possible.
	must[api.ActOut](c, api.OpAct, api.ActIn{Ref: ref("b", "danger"), Verb: "stop", Rules: rules})
	want := []string{"POST /v1.52/containers/" + id("a") + "/start", "POST /v1.52/containers/" + id("a") + "/stop?t=5", "POST /v1.52/containers/" + id("b") + "/start", "POST /v1.52/containers/" + id("b") + "/stop"}
	if got := f.posts(); !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}

func TestCTR06_T04_SecretsAreCovered(t *testing.T) {
	c := serve(t, newFake(t).b)
	d := must[api.Details](c, api.OpInspect, api.InspectIn{Ref: ref("a", "web"), Rules: rules, Raw: true})
	all, _ := json.Marshal(d)
	for _, s := range []string{"correct-horse", "hunter2hunter", "Tr0ub4dor"} {
		if strings.Contains(string(all), s) {
			t.Errorf("%s is visible in %s", s, all)
		}
	}
	if len(d.Variables) != 4 || d.Variables[0].Secret || !d.Variables[1].Secret || !d.Variables[2].Secret || d.Variables[3].Secret || d.Variables[1].Name != "DB_PASSWORD" {
		t.Errorf("%+v", d.Variables)
	}
	if v := must[api.RevealOut](c, api.OpReveal, api.RevealIn{Ref: ref("a", "web"), Variable: "DB_PASSWORD"}); v.Value != "correct-horse" {
		t.Error(v)
	}
	refused(c, api.OpReveal, api.RevealIn{Ref: ref("a", "web"), Variable: "NOPE"}, "NOT-FOUND")
	if x := must[api.ChangesOut](c, api.OpChanges, ref("a", "web")); x.Total != 1 || x.Files[0].Kind != "added" {
		t.Error(x)
	}
}

func frame(out byte, s string) []byte {
	b := make([]byte, 8, 8+len(s))
	b[0] = out
	binary.BigEndian.PutUint32(b[4:], uint32(len(s)))
	return append(b, s...)
}

func readLogs(t testing.TB, c *client, in api.LogsIn) (h api.LogsHead, out []logline.Raw, err error) {
	t.Helper()
	call, err := rpc.Open(context.Background(), c.dial, c.request(api.OpLogs, in))
	if err != nil {
		return h, nil, err
	}
	defer call.Close()
	f, err := call.Recv()
	if err != nil {
		return h, nil, err
	}
	if err := json.Unmarshal(f.Message, &h); err != nil {
		t.Fatal(err)
	}
	for {
		f, err := call.Recv()
		if err != nil {
			return h, out, nil
		}
		var b api.LogsBatch
		if err := json.Unmarshal(f.Message, &b); err != nil {
			t.Fatal(err)
		}
		out = append(out, b.Lines...)
	}
}

func TestCTR07_T01_Frames(t *testing.T) {
	f := newFake(t)
	const at = "2026-01-02T03:04:05.000000001Z "
	long := strings.Repeat("x", 16384)
	f.logs = slices.Concat(frame(1, at+"hello\n"), frame(2, at+"ERROR broken \xff\xfe\n"), frame(1, at+"\n"),
		frame(1, at+long), frame(2, at+"between\n"), frame(1, at+long), frame(1, at+"end\n"), frame(1, at+"no end"))
	c := serve(t, f.b)
	h, l, err := readLogs(t, c, api.LogsIn{Ref: ref("a", "web"), Lines: 10})
	if err != nil || h.Driver != "json-file" || h.Limited || h.StartedAt == "" {
		t.Fatal(h, err)
	}
	if len(l) != 6 {
		t.Fatalf("%d lines", len(l))
	}
	if l[0].Text != "hello" || l[0].Err || l[0].At%1e9 != 1 || !l[1].Err || l[2].Text != "" || l[3].Text != "between" || l[4].Text != long+long+"end" || l[5].Text != "no end" {
		t.Errorf("%.300v", l)
	}
	f.mu.Lock()
	f.things[id("a")] = strings.Replace(f.things[id("a")], `"Type":"json-file"`, `"Type":"syslog"`, 1)
	f.logCode = 500
	f.mu.Unlock()
	if _, _, err := readLogs(t, c, api.LogsIn{Ref: ref("a", "web")}); fault.From(err).Code != "CTR-07-E1" || fault.From(err).Data["driver"] != "syslog" {
		t.Error(err)
	}
}

func TestCTR03_T07_Events(t *testing.T) {
	f := newFake(t)
	c := serve(t, f.b)
	call, err := rpc.Open(context.Background(), c.dial, c.request(api.OpEvents, map[string]string{"engine": api.Docker}))
	if err != nil {
		t.Fatal(err)
	}
	defer call.Close()
	next := func() (e api.Event) {
		m, err := call.Recv()
		if err != nil {
			t.Fatal(err)
		}
		_ = json.Unmarshal(m.Message, &e)
		return e
	}
	if next().Action != "connected" {
		t.Fatal("not connected")
	}
	start := time.Now()
	f.events <- `{"Type":"container","Action":"die","Actor":{"ID":"` + id("a") + `","Attributes":{"name":"web","exitCode":"137"}},"timeNano":5}` + "\n"
	if e := next(); e.ID != id("a") || e.ExitCode != 137 || e.At != 5 || time.Since(start) > time.Second {
		t.Errorf("%+v", e)
	}
	past, err := rpc.Open(context.Background(), c.dial, c.request(api.OpEvents, api.EventsIn{Engine: api.Docker, Since: 1_500_000_000_000_000_007}))
	if err != nil {
		t.Fatal(err)
	}
	defer past.Close()
	if _, err := past.Recv(); err != nil {
		t.Fatal(err)
	}
	if _, err := past.Recv(); !errors.Is(err, io.EOF) {
		t.Error("the past has no end:", err)
	}
	f.stop()
	if _, err := call.Recv(); fault.From(err).Code != "CTR-01-E1" {
		t.Error(err)
	}
}
