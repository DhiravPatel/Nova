package broker

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/guard"
	"github.com/nova-desktop/nova/internal/db/recipe"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
)

const (
	boss = "boss-Password_0123456789"
	word = "shop-Password_0123456789"
)

func wish() api.DbInstallIn {
	return api.DbInstallIn{Engine: api.Docker, Kind: recipe.Postgres, Version: "18", Name: "shop", Port: 15432, Size: recipe.Normal, MemoryMB: 512,
		AdminPassword: boss, Database: "shop", User: "shop", Password: word, Project: "shop", Rules: rules}
}

// cellar is what the fake engine keeps for databases. run plays the program
// that is started in a container and gives its exit code.
type cellar struct {
	*fake
	volumes map[string]map[string]string
	body    []byte
	archive map[string]*tar.Header
	inside  string
	start   int // status of starting
	execs   [][]string
	envs    []string
	codes   map[string]int // by number of the run; -1 while it runs
	run     func(argv []string, in io.Reader, out, bad io.Writer) int
}

func frames(w io.Writer, kind byte) io.Writer { return framer{w, kind} }

type framer struct {
	w    io.Writer
	kind byte
}

func (f framer) Write(p []byte) (int, error) {
	_, err := f.w.Write(frame(f.kind, string(p)))
	return len(p), err
}

func newCellar(t *testing.T) *cellar {
	c := &cellar{fake: newFake(t), volumes: map[string]map[string]string{}, start: 204, codes: map[string]int{}}
	c.run = func([]string, io.Reader, io.Writer, io.Writer) int { return 0 }
	c.more = c.answer
	return c
}

func (c *cellar) answer(w http.ResponseWriter, r *http.Request, p string) bool {
	say := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	parts := strings.Split(p, "/")
	switch {
	case p == "images/create":
		for _, m := range []string{`{"status":"Pulling from library/postgres","id":"18"}`, `{"status":"Downloading","id":"a","progressDetail":{"current":50,"total":100}}`, `{"status":"Downloading","id":"b","progressDetail":{"current":1,"total":100}}`, `{"status":"Download complete","id":"a","progressDetail":{}}`} {
			_, _ = io.WriteString(w, m+"\n")
		}
	case parts[0] == "images":
		say(map[string]any{"RepoDigests": []string{"evil/postgres@sha256:" + id("e"), "postgres@sha256:" + id("f")}, "Config": map[string]any{"Env": []string{"PG_VERSION=18.1-1.pgdg13+2"}}})
	case p == "volumes/create":
		var v struct {
			Name   string
			Labels map[string]string
		}
		_ = json.NewDecoder(r.Body).Decode(&v)
		if c.volumes[v.Name] == nil {
			c.volumes[v.Name] = v.Labels
		}
		say(v)
	case parts[0] == "volumes" && len(parts) == 2:
		switch l, ok := c.volumes[parts[1]]; {
		case !ok:
			w.WriteHeader(404)
		case r.Method == http.MethodDelete:
			delete(c.volumes, parts[1])
			w.WriteHeader(204)
		default:
			say(map[string]any{"Driver": "local", "Labels": l})
		}
	case p == "containers/create":
		c.body, _ = io.ReadAll(r.Body)
		var x struct{ Labels map[string]string }
		_ = json.Unmarshal(c.body, &x)
		l, _ := json.Marshal(x.Labels)
		c.things[id("9")] = `{"Id":"` + id("9") + `","Name":"/` + r.FormValue("name") + `","State":{"Status":"running"},"Config":{"Image":"postgres:18","Labels":` + string(l) + `},"HostConfig":{},"NetworkSettings":{"Ports":{"5432/tcp":[{"HostIp":"127.0.0.1","HostPort":"15432"}]}}}`
		w.WriteHeader(201)
		say(map[string]string{"Id": id("9")})
	case p == "containers/nova-db-shop/json":
		if c.things[id("9")] == "" {
			w.WriteHeader(404)
		} else {
			_, _ = io.WriteString(w, c.things[id("9")])
		}
	case len(parts) == 3 && parts[2] == "archive":
		c.archive = map[string]*tar.Header{}
		t := tar.NewReader(r.Body)
		for h, err := t.Next(); err == nil; h, err = t.Next() {
			c.archive[h.Name] = h
			b, _ := io.ReadAll(t)
			c.inside += string(b)
		}
	case len(parts) == 3 && parts[2] == "start" && parts[0] == "containers":
		w.WriteHeader(c.start)
		if c.start != 204 {
			say(map[string]string{"message": "driver failed: Bind for 127.0.0.1:15432 failed: port is already allocated"})
		}
	case len(parts) == 2 && r.Method == http.MethodDelete:
		delete(c.things, parts[1])
		w.WriteHeader(204)
	case len(parts) == 3 && parts[2] == "exec":
		var x struct{ Cmd, Env []string }
		_ = json.NewDecoder(r.Body).Decode(&x)
		c.execs, c.envs = append(c.execs, x.Cmd), append(c.envs, x.Env...)
		say(map[string]string{"Id": fmt.Sprintf("%064x", len(c.execs))})
	case parts[0] == "exec" && parts[2] == "json":
		n := c.codes[parts[1]]
		x := map[string]any{"Running": n < 0, "ExitCode": n}
		if n < 0 {
			x["ExitCode"] = nil
		}
		say(x)
	case parts[0] == "exec":
		var n int
		_, _ = fmt.Sscanf(parts[1], "%x", &n)
		cmd := c.execs[n-1]
		if cmd[2] == endNumber {
			for k, v := range c.codes {
				if v < 0 {
					c.codes[k] = 137
				}
			}
			return true
		}
		c.codes[parts[1]] = -1
		conn, rw, _ := http.NewResponseController(w).Hijack()
		_, _ = rw.WriteString("HTTP/1.1 101 UPGRADED\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
		_ = rw.Flush()
		go func() {
			defer conn.Close()
			_, _ = conn.Write(frame(2, "77\n"))
			code := c.run(cmd[4:], bufio.NewReader(conn), frames(conn, 1), frames(conn, 2))
			c.mu.Lock()
			if c.codes[parts[1]] < 0 && code >= 0 {
				c.codes[parts[1]] = code
			}
			c.mu.Unlock()
		}()
	default:
		return false
	}
	return true
}

func (c *cellar) installs(t *testing.T, cl *client, in api.DbInstallIn) (steps []api.DbStep, err error) {
	t.Helper()
	call, err := rpc.Open(t.Context(), cl.dial, cl.request(api.OpDbInstall, in))
	if err != nil {
		t.Fatal(err)
	}
	defer call.Close()
	for {
		m, err := call.Recv()
		if errors.Is(err, io.EOF) {
			return steps, nil
		} else if err != nil {
			return steps, err
		}
		var s api.DbStep
		_ = json.Unmarshal(m.Message, &s)
		steps = append(steps, s)
	}
}

func TestDBS03_T06_UnfittingValues(t *testing.T) {
	c := newCellar(t)
	cl := serve(t, c.b)
	for what, change := range map[string]func(*api.DbInstallIn){
		"kind": func(i *api.DbInstallIn) { i.Kind = "oracle" }, "version": func(i *api.DbInstallIn) { i.Version = "18@sha256:aa" },
		"name": func(i *api.DbInstallIn) { i.Name = "../x" }, "option": func(i *api.DbInstallIn) { i.Name = "-x" }, "capitals": func(i *api.DbInstallIn) { i.Name = "Shop" },
		"port": func(i *api.DbInstallIn) { i.Port = 22 }, "size": func(i *api.DbInstallIn) { i.Size = "huge" }, "much": func(i *api.DbInstallIn) { i.MemoryMB = 1 << 30 },
		"database": func(i *api.DbInstallIn) { i.Database = `x"; DROP` }, "own": func(i *api.DbInstallIn) { i.Database = "postgres" }, "user": func(i *api.DbInstallIn) { i.User = "postgres" },
		"password": func(i *api.DbInstallIn) { i.Password = "short" }, "quote": func(i *api.DbInstallIn) { i.AdminPassword = boss + "'" }, "project": func(i *api.DbInstallIn) { i.Project = "a b" },
		"engine": func(i *api.DbInstallIn) { i.Engine = "/run/x" }, "words": func(i *api.DbInstallIn) { i.Kind, i.Version = recipe.Valkey, "9" }, // a database where there are none
	} {
		in := wish()
		change(&in)
		if _, err := c.installs(t, cl, in); fault.From(err).Code != "INVALID" {
			t.Errorf("%s: %v", what, err)
		}
	}
	in := wish()
	in.MemoryMB = 100
	if _, err := c.installs(t, cl, in); fault.From(err).Code != "DBS-03-E1" {
		t.Error(err)
	}
	// There is no field for an address, an image or an argument.
	for _, k := range []string{"address", "hostIp", "image", "args", "env", "mounts"} {
		b, _ := json.Marshal(wish())
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		m[k] = "0.0.0.0"
		refused(cl, api.OpDbInstall, m, "INVALID")
	}
	here := api.Ref{Engine: api.Docker, ID: id("a"), Name: "web"}
	refused(cl, api.OpDbRemove, api.DbRemoveIn{Engine: api.Docker, Name: "../web"}, "INVALID")
	refused(cl, api.OpDbRemove, api.DbRemoveIn{Engine: api.Docker}, "INVALID")
	refused(cl, api.OpDbDump, api.DbDumpIn{Ref: here, Access: recipe.Access{User: "a"}, Database: "x"}, "DBS-NOT-A-DATABASE")
	refused(cl, api.OpDbLoad, api.DbLoadIn{Ref: here, Access: recipe.Access{User: "a"}, To: "x"}, "DBS-NOT-A-DATABASE")
	if p := c.posts(); len(p) > 0 {
		t.Errorf("the engine was asked: %q", p)
	}
}

func TestDBS03_T01_Install(t *testing.T) {
	c := newCellar(t)
	cl := serve(t, c.b)
	steps, err := c.installs(t, cl, wish())
	if err != nil {
		t.Fatal(err)
	}
	last := steps[len(steps)-1].Installed
	image := "docker.io/library/postgres@sha256:" + id("f")
	if last == nil || last.ID != id("9") || last.Image != image || last.Version != "18.1" || last.Volume != "nova-db-shop" || last.Admin != "postgres" {
		t.Errorf("%+v", last)
	}
	if !slices.ContainsFunc(steps, func(s api.DbStep) bool { return s.Step == "pull" && s.Done == 101 && s.Total == 200 }) {
		t.Errorf("%+v", steps)
	}
	var b struct {
		Image      string
		Env, Cmd   []string
		HostConfig struct {
			PortBindings                 map[string][]map[string]string
			CapAdd, CapDrop, SecurityOpt []string
			Memory, PidsLimit            int64
			RestartPolicy                map[string]any
			LogConfig                    struct{ Config map[string]string }
			Mounts                       []map[string]string
			Binds                        []string
		}
		StopTimeout int
	}
	if err := json.Unmarshal(c.body, &b); err != nil {
		t.Fatal(err)
	}
	h := b.HostConfig
	if b.Image != image || h.Memory != 512<<20 || h.PidsLimit != 1024 || !slices.Equal(h.CapDrop, []string{"ALL"}) || !slices.Equal(h.SecurityOpt, []string{"no-new-privileges"}) || h.RestartPolicy["Name"] != "unless-stopped" ||
		h.LogConfig.Config["max-size"] == "" || b.StopTimeout != 120 || len(h.Mounts) != 1 || h.Mounts[0]["Source"] != "nova-db-shop" || h.Mounts[0]["Target"] != "/var/lib/postgresql" || h.Mounts[0]["Type"] != "volume" {
		t.Errorf("%s", c.body)
	}
	if !maps.Equal(h.PortBindings["5432/tcp"][0], map[string]string{"HostIp": "127.0.0.1", "HostPort": "15432"}) || len(h.PortBindings) != 1 {
		t.Errorf("%v", h.PortBindings)
	}
	// The passwords are only where nobody sees them by looking.
	seen := string(c.body) + strings.Join(c.requests, "\n") + fmt.Sprint(c.volumes, c.execs)
	if strings.Contains(seen, boss) || strings.Contains(seen, word) {
		t.Error("a password is visible")
	}
	if x := c.archive["etc/nova/password"]; x == nil || x.Mode != 0o400 || x.Uid != 0 || c.inside != boss {
		t.Errorf("%+v", c.archive)
	}
	if !slices.Contains(b.Env, "POSTGRES_PASSWORD_FILE=/etc/nova/password") {
		t.Error(b.Env)
	}
	if _, err := c.installs(t, cl, wish()); fault.From(err).Code != "DBS-NAME-TAKEN" {
		t.Error(err)
	}
}

// What NOVA builds has to pass the guard without any reason, for every kind.
func TestDBS03_GuardAcceptsEveryKind(t *testing.T) {
	for _, img := range recipe.Images {
		in := wish()
		in.Kind, in.Version, in.MemoryMB = img.Kind, img.Version, 1024
		if img.Port == 6379 {
			in.Database = ""
		}
		p, err := newPlan(in)
		if err != nil {
			t.Fatal(err)
		}
		for _, podman := range []bool{false, true} {
			b := p.body(img.Image+"@sha256:"+id("f"), podman)
			if err := p.allowed(b, podman); err != nil {
				t.Error(img.Kind, err, fault.From(err).Data)
			}
			if s := string(b); strings.Contains(s, boss) || strings.Contains(s, word) || strings.Contains(s, "0.0.0.0") {
				t.Error(s)
			}
			// The guard really looks: one more setting and it refuses.
			evil := bytes.Replace(b, []byte(`"CapDrop"`), []byte(`"Privileged":true,"CapDrop"`), 1)
			if p.allowed(evil, podman) == nil {
				t.Error("the guard did not look")
			}
		}
	}
	in := wish()
	in.Rules.Policy = guard.Strict()
	in.Rules.Policy.Registries = []string{"registry.example"}
	p, _ := newPlan(in)
	if err := p.allowed(p.body("docker.io/library/postgres@sha256:"+id("f"), false), false); fault.From(err).Code != "CTR-GUARD-REFUSED" {
		t.Error("the list of origins was passed by:", err)
	}
}

func TestDBS03_T03_FailureTakesBackOnlyItsOwn(t *testing.T) {
	c := newCellar(t)
	cl := serve(t, c.b)
	c.start = 500
	if _, err := c.installs(t, cl, wish()); fault.From(err).Code != "DBS-03-E2" {
		t.Error(err)
	}
	if len(c.volumes) != 0 || c.things[id("9")] != "" || len(c.things) != 3 {
		t.Errorf("%v %d", c.volumes, len(c.things))
	}
	// Data of an earlier one are never touched.
	c.volumes["nova-db-shop"] = map[string]string{api.LabelDatabase: "shop", api.LabelMade: "earlier"}
	if _, err := c.installs(t, cl, wish()); fault.From(err).Code != "DBS-DATA-LEFT" {
		t.Error(err)
	}
	// Also not if they appear between looking and creating.
	delete(c.volumes, "nova-db-shop")
	c.more = func(w http.ResponseWriter, r *http.Request, p string) bool {
		if p == "volumes/create" {
			c.volumes["nova-db-shop"] = map[string]string{api.LabelMade: "somebody else"}
		}
		return c.answer(w, r, p)
	}
	if _, err := c.installs(t, cl, wish()); fault.From(err).Code != "DBS-NAME-TAKEN" {
		t.Error(err)
	}
	if len(c.volumes) != 1 {
		t.Error("the volume of somebody else was removed")
	}
	// If the account fails, nothing stays, and the words hold no password.
	delete(c.volumes, "nova-db-shop")
	c.more, c.start = c.answer, 204
	c.run = func(argv []string, _ io.Reader, _, bad io.Writer) int {
		if argv[0] == "psql" {
			_, _ = io.WriteString(bad, "ERROR near "+boss)
			return 3
		}
		return 0
	}
	_, err := c.installs(t, cl, wish())
	if f := fault.From(err); f.Code != "DBS-ACCOUNT" || strings.Contains(f.Detail, boss) || !strings.Contains(f.Detail, "ERROR near") {
		t.Error(err)
	}
	if len(c.volumes) != 0 || len(c.things) != 3 {
		t.Errorf("%v %d", c.volumes, len(c.things))
	}
}

func TestDBS03_T09_Remove(t *testing.T) {
	c := newCellar(t)
	cl := serve(t, c.b)
	c.things[id("9")] = `{"Id":"` + id("9") + `","Name":"/nova-db-shop","Config":{"Labels":{}},"HostConfig":{}}`
	in := api.DbRemoveIn{Engine: api.Docker, Name: "shop", Data: true}
	refused(cl, api.OpDbRemove, in, "DBS-NOT-OURS") // only its name looks like one of NOVA
	c.things[id("9")] = strings.Replace(c.things[id("9")], `"Labels":{}`, `"Labels":{"app.nova.database":"shop"}`, 1)
	c.volumes["nova-db-shop"] = map[string]string{}
	refused(cl, api.OpDbRemove, in, "DBS-NOT-OURS") // the volume is not, so nothing is touched
	if len(c.posts()) != 0 || c.things[id("9")] == "" {
		t.Error("something was changed before the refusal")
	}
	c.volumes["nova-db-shop"] = map[string]string{api.LabelDatabase: "shop"}
	in.Data = false
	if out := must[api.DbRemoved](cl, api.OpDbRemove, in); !out.Container || out.Data || len(c.volumes) != 1 {
		t.Error(out, c.volumes)
	}
	in.Data = true
	if out := must[api.DbRemoved](cl, api.OpDbRemove, in); out.Container || !out.Data || len(c.volumes) != 0 {
		t.Error(out, c.volumes)
	}
	for _, in.Data = range []bool{true, false} { // again: nothing is there, and that is no error
		if out := must[api.DbRemoved](cl, api.OpDbRemove, in); out.Container || out.Data {
			t.Error(out)
		}
	}
}

const base = `{"Id":"%ID%","Name":"/db","State":{"Status":"running"},"Config":{"Image":"mysql:8.4","Env":["MYSQL_VERSION=8.4.7","MYSQL_ROOT_PASSWORD=hidden-word"],"Labels":{"com.docker.compose.project":"shop"}},"HostConfig":{},
"Mounts":[{"Type":"volume","Name":"shop_db","Destination":"/var/lib/mysql","RW":true}],"NetworkSettings":{"Ports":{"3306/tcp":[{"HostIp":"0.0.0.0","HostPort":"3306"}]},"Networks":{"x":{"IPAddress":"172.18.0.2"}}}}`

func TestDBS01_T01_Look(t *testing.T) {
	c := newCellar(t)
	c.things[id("d")] = strings.Replace(base, "%ID%", id("d"), 1)
	cl := serve(t, c.b)
	l := must[[]api.DbFound](cl, api.OpDbLook, api.DbLookIn{Engine: api.Docker})
	if len(l) != 1 {
		t.Fatalf("%+v", l)
	}
	x := l[0]
	if x.Kind != "mysql" || x.Version != "8.4.7" || x.Project != "shop" || x.Installed != "" || x.Ports[0].Address != "0.0.0.0" || x.Inner[0] != "172.18.0.2" || x.Mounts[0].Name != "shop_db" || !slices.Equal(x.Access, []string{"MYSQL_ROOT_PASSWORD"}) {
		t.Errorf("%+v", x)
	}
	if b, _ := json.Marshal(l); strings.Contains(string(b), "hidden-word") {
		t.Error("a value is shown")
	}
	if !x.Running {
		t.Error("it runs")
	}
	// A stopped one shows how it will be reached.
	for bindings, want := range map[string]string{
		`{"3306/tcp":[{"HostIp":"","HostPort":"3307"}]}`:          "0.0.0.0:3307",
		`{"3306/tcp":[{"HostIp":"127.0.0.1","HostPort":"3307"}]}`: "127.0.0.1:3307",
		`{}`: "",
	} {
		c.mu.Lock()
		c.things[id("d")] = `{"Id":"` + id("d") + `","Name":"/db","State":{"Status":"exited"},"Config":{"Image":"mysql:8.4","Env":["MYSQL_VERSION=8.4.7"],"ExposedPorts":{"3306/tcp":{}}},"HostConfig":{"PortBindings":` + bindings + `},"NetworkSettings":{"Ports":{},"Networks":{"x":{"IPAddress":""}}}}`
		c.mu.Unlock()
		l := must[[]api.DbFound](cl, api.OpDbLook, api.DbLookIn{Engine: api.Docker})
		if len(l) != 1 || l[0].Running || len(l[0].Inner) != 0 {
			t.Fatalf("%+v", l)
		}
		got := ""
		for _, p := range l[0].Ports {
			got += p.Address + ":" + strconv.Itoa(p.Port)
		}
		if got != want {
			t.Errorf("%s: %q", bindings, got)
		}
	}
	if o := must[[]api.DbOffer](cl, api.OpDbOffer, nothing{}); len(o) != len(recipe.Images) {
		t.Error(o)
	}
	at := func(s string) map[string]string {
		d, _ := time.Parse(time.DateOnly, s)
		m := map[string]string{}
		for _, o := range offer(d) {
			m[o.Kind+o.Version] = o.Support
		}
		return m
	}
	if m := at("2028-01-01"); m["postgresql16"] != "ending" || m["postgresql17"] != "supported" || m["mariadb11.8"] != "ending" || m["redis8"] != "supported" {
		t.Error(m)
	}
	if m := at("2029-01-01"); m["postgresql16"] != "ended" {
		t.Error(m)
	}
}

func TestBKP08_CopyAndItsEnd(t *testing.T) {
	c := newCellar(t)
	c.things[id("d")] = strings.Replace(base, "%ID%", id("d"), 1)
	cl := serve(t, c.b)
	here := api.Ref{Engine: api.Docker, ID: id("d"), Name: "db"}
	in := api.DbDumpIn{Ref: here, Access: recipe.Access{User: "root", Password: "it's a secret"}, Database: "shop"}
	dump := func() (string, error) {
		call, err := rpc.Open(t.Context(), cl.dial, cl.request(api.OpDbDump, in))
		if err != nil {
			t.Fatal(err)
		}
		defer call.Close()
		b, err := io.ReadAll(call.Reader())
		return string(b), err
	}
	text, code := "INSERT …\n-- Dump completed on 2026-12-30\n", 0
	c.run = func(argv []string, _ io.Reader, out, bad io.Writer) int {
		_, _ = io.WriteString(out, text)
		_, _ = io.WriteString(bad, "mysqldump: it's a secret "+strings.Repeat("x", 3000))
		return code
	}
	if s, err := dump(); err != nil || s != text {
		t.Error(s, err)
	}
	if a := strings.Join(c.execs[0], " "); strings.Contains(a, "secret") || !strings.HasSuffix(a, "-- shop") || !slices.Contains(c.envs, "MYSQL_PWD=it's a secret") {
		t.Error(a, c.envs)
	}
	code = 2 // everything arrived, and still it failed
	if _, err := dump(); fault.From(err).Code != "DBS-DUMP" || strings.Contains(fault.From(err).Detail, "secret") || len(fault.From(err).Detail) > 1100 {
		t.Error(err)
	}
	code, text = 0, "INSERT …"
	if _, err := dump(); fault.From(err).Code != "DBS-DUMP" {
		t.Error("half a copy passed as a whole one:", err)
	}

	// A caller who goes away ends the program in the container.
	begun := make(chan struct{})
	c.run = func(_ []string, in io.Reader, out, _ io.Writer) int {
		_, _ = io.WriteString(out, "x")
		close(begun)
		_, _ = io.Copy(io.Discard, in)
		return -1 // it would go on
	}
	ctx, cancel := context.WithCancel(t.Context())
	call, err := rpc.Open(ctx, cl.dial, cl.request(api.OpDbDump, in))
	if err != nil {
		t.Fatal(err)
	}
	<-begun
	cancel()
	call.Close()
	for i := 0; ; i++ {
		c.mu.Lock()
		last := c.execs[len(c.execs)-1]
		c.mu.Unlock()
		if last[2] == endNumber && last[4] == "77" {
			break
		} else if i > 100 {
			t.Fatalf("the program goes on: %q", last)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestBKP08_T01_ReadBeside(t *testing.T) {
	c := newCellar(t)
	c.things[id("d")] = strings.Replace(base, "%ID%", id("d"), 1)
	cl := serve(t, c.b)
	in := api.DbLoadIn{Ref: api.Ref{Engine: api.Docker, ID: id("d"), Name: "db"}, Access: recipe.Access{User: "root", Password: "secret"}, To: "shop_beside", Like: "shop"}
	var there, dropped, read bool
	c.run = func(argv []string, r io.Reader, out, _ io.Writer) int {
		b, _ := io.ReadAll(r)
		switch s := string(b); {
		case strings.HasPrefix(s, "SELECT 1"):
			if there {
				_, _ = io.WriteString(out, "1\n")
			}
		case strings.HasPrefix(s, "SET @s"):
			there = true
		case strings.HasPrefix(s, "DROP"):
			there, dropped = false, true
		default:
			read = true
		}
		return 0
	}
	load := func(text string, whole bool) error {
		there, dropped, read = false, false, false
		call, err := rpc.Open(t.Context(), cl.dial, cl.request(api.OpDbLoad, in))
		if err != nil {
			t.Fatal(err)
		}
		defer call.Close()
		if _, err := call.Recv(); err != nil {
			return err
		}
		_, _ = call.Write([]byte(text))
		if whole {
			_ = call.CloseSend()
		} else {
			_ = call.Send("a message where bytes were expected")
		}
		_, err = call.Result()
		return err
	}
	if err := load("x\n-- Dump completed\n", true); err != nil || !there || dropped || !read {
		t.Error(err, there, dropped, read)
	}
	if err := load("x\n", true); fault.From(err).Code != "DBS-LOAD" || !dropped {
		t.Error("half a copy was kept:", err)
	}
	if err := load("x\n-- Dump completed\n", false); err == nil || !dropped {
		t.Error("a broken stream was kept:", err)
	}
	there = true
	if err := func() error { _, err := do[any](cl, api.OpDbLoad, in); return err }(); fault.From(err).Code != "DBS-EXISTS" {
		t.Error(err)
	}
	if !there {
		t.Error("the present database was dropped")
	}
	for _, bad := range []string{"", "mysql", "Shop", "a b", "-x"} {
		x := in
		x.To = bad
		refused(cl, api.OpDbLoad, x, "INVALID")
	}
}
