package broker

import (
	"archive/tar"
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
)

const (
	appA    = "brkappaaaaaa"
	appB    = "brkappbbbbbb"
	relOne  = "brkrelone111"
	relTwo  = "brkreltwo222"
	project = "brkproject11"
	secret  = "Zeus-On_The.Hill/42"
)

type file2 struct {
	name, text string
	kind       byte
	link       string
}

func tarOf(l ...file2) []byte {
	var b bytes.Buffer
	t := tar.NewWriter(&b)
	for _, f := range l {
		if f.kind == 0 {
			f.kind = tar.TypeReg
		}
		h := &tar.Header{Typeflag: f.kind, Name: f.name, Linkname: f.link, Mode: 0o4755, Size: int64(len(f.text))}
		if f.kind == tar.TypeXGlobalHeader {
			h = &tar.Header{Typeflag: f.kind, Name: "pax_global_header", PAXRecords: map[string]string{"comment": "0123"}}
		}
		if err := t.WriteHeader(h); err != nil {
			panic(err)
		}
		_, _ = io.WriteString(t, f.text)
	}
	t.Close()
	return b.Bytes()
}

func plan1() release.Plan {
	return release.Plan{Style: release.Container, Method: release.File, File: "Dockerfile", Port: 8080, Runtimes: []release.Runtime{}, Steps: []release.Step{}, Kept: []release.Kept{}, Assets: []string{}}
}

func buildIn(tar []byte) release.ImageIn {
	return release.ImageIn{App: appA, Release: relOne, Plan: plan1(), Size: int64(len(tar)), MemoryMB: 128, Limit: time.Minute}
}

func runIn(app, env, rel, image string, port int) release.RunIn {
	return release.RunIn{UnitIn: release.UnitIn{App: app, Release: rel, Env: env}, Project: project, Image: image, Plan: plan1(), Port: port, Rules: rules}
}

// news carries out a streaming operation and collects what it says.
type news struct {
	all   []release.News
	lines []release.Line
	ends  []release.StepEnd
	built *release.Built
	raw   string
}

func (n *news) text() string {
	var b strings.Builder
	for _, l := range n.lines {
		b.WriteString(l.Step + ": " + l.Text + "\n")
	}
	return b.String()
}

func (n *news) last() release.StepEnd {
	if len(n.ends) == 0 {
		return release.StepEnd{}
	}
	return n.ends[len(n.ends)-1]
}

func streams(t *testing.T, c *client, op string, in any, body []byte) (*news, error) {
	t.Helper()
	call, err := rpc.Open(t.Context(), c.dial, c.request(op, in))
	if err != nil {
		t.Fatal(err)
	}
	defer call.Close()
	defer c.fence()
	if body != nil {
		go func() { _, _ = call.Write(body); _ = call.CloseSend() }()
	}
	n := &news{}
	for {
		m, err := call.Recv()
		if errors.Is(err, io.EOF) {
			return n, nil
		} else if err != nil {
			return n, err
		}
		n.raw += string(m.Message)
		var x release.News
		if err := json.Unmarshal(m.Message, &x); err != nil {
			t.Fatal(err)
		}
		n.all = append(n.all, x)
		n.lines = append(n.lines, x.Lines...)
		if x.End != nil {
			n.ends = append(n.ends, *x.End)
		}
		if x.Built != nil {
			n.built = x.Built
		}
	}
}

func wants(t *testing.T, err error, code string) *fault.Fault {
	t.Helper()
	f := fault.From(err)
	if err == nil || f.Code != code {
		t.Fatalf("%v (%s), expected %s", err, f.Detail, code)
	}
	return f
}

// yard is a fake engine for releases.
type yard struct {
	*fake
	images   map[string]string // name or fingerprint -> inspect
	volumes  map[string]map[string]string
	networks map[string]map[string]string
	bodies   map[string][]byte // of created containers by name
	kit      bool
	context  []byte
	query    url.Values
	build    func(w http.ResponseWriter, r *http.Request)
	output   string // of a container that somebody attaches to
	exit     string // its State then
	start    string // refusal of starting
	list     any
	df       any
	digests  any // answer of images/json
}

func newYard(t *testing.T) *yard {
	y := &yard{fake: newFake(t), images: map[string]string{}, volumes: map[string]map[string]string{}, networks: map[string]map[string]string{}, bodies: map[string][]byte{}, kit: true, exit: `"Status":"exited","ExitCode":0`}
	y.things = map[string]string{}
	y.own("1", tagOf(appA, relOne), tagOf(appA, relTwo))
	y.more = y.answer
	return y
}

func sha(c string) string { return "sha256:" + id(c) }

func (y *yard) own(c string, tags ...string) {
	b, _ := json.Marshal(map[string]any{"Id": sha(c), "RepoTags": tags, "Size": 5 << 20, "Config": map[string]any{"User": "app"}})
	for _, n := range append(tags, sha(c)) {
		y.images[n] = string(b)
	}
}

func (y *yard) answer(w http.ResponseWriter, r *http.Request, p string) bool {
	say := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	none := func() bool { w.WriteHeader(404); say(map[string]string{"message": "none"}); return true }
	parts := strings.Split(p, "/")
	switch {
	case p == "_ping":
		if y.kit {
			w.Header().Set("Builder-Version", "2")
		}
	case p == "session":
		conn, rw, _ := http.NewResponseController(w).Hijack()
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: h2c\r\n\r\n")
		_ = rw.Flush()
		go func() { _, _ = io.Copy(io.Discard, conn); conn.Close() }()
	case p == "build":
		y.query = r.URL.Query()
		y.context, _ = io.ReadAll(r.Body)
		y.build(w, r)
	case p == "images/create":
		name := r.FormValue("fromImage")
		if strings.Contains(name, "gone") {
			return none()
		}
		say(map[string]any{"status": "Downloading", "id": "a", "progressDetail": map[string]int{"current": 5 << 20, "total": 10 << 20}})
		y.own("2", name)
	case p == "images/json":
		say(y.digests)
	case parts[0] == "images" && parts[len(parts)-1] == "tag":
		y.images[r.FormValue("repo")+":"+r.FormValue("tag")] = y.images[parts[1]]
		w.WriteHeader(201)
	case parts[0] == "images" && r.Method == http.MethodDelete:
		delete(y.images, strings.TrimPrefix(p, "images/"))
	case parts[0] == "images":
		x, ok := y.images[strings.TrimSuffix(strings.TrimPrefix(p, "images/"), "/json")]
		if !ok {
			return none()
		}
		_, _ = io.WriteString(w, x)
	case p == "networks/create" || p == "volumes/create":
		var v struct {
			Name   string
			Labels map[string]string
		}
		_ = json.NewDecoder(r.Body).Decode(&v)
		m := y.networks
		if parts[0] == "volumes" {
			m = y.volumes
		}
		if m[v.Name] == nil {
			m[v.Name] = v.Labels
		}
		say(v)
	case p == "volumes":
		l := []any{}
		for n, x := range y.volumes {
			l = append(l, map[string]any{"Name": n, "Driver": "local", "Labels": x})
		}
		say(map[string]any{"Volumes": l})
	case len(parts) == 2 && (parts[0] == "networks" || parts[0] == "volumes"):
		m, driver := y.networks, "bridge"
		if parts[0] == "volumes" {
			m, driver = y.volumes, "local"
		}
		if m[parts[1]] == nil {
			return none()
		}
		if r.Method == http.MethodDelete {
			delete(m, parts[1])
			return true
		}
		say(map[string]any{"Driver": driver, "Labels": m[parts[1]]})
	case p == "system/df":
		say(y.df)
	case p == "containers/json" && y.list != nil:
		say(y.list)
	case p == "containers/create":
		name := r.FormValue("name")
		b, _ := io.ReadAll(r.Body)
		y.bodies[name] = b
		var x struct{ Labels map[string]string }
		_ = json.Unmarshal(b, &x)
		y.put(name, x.Labels, `"Status":"created"`)
		w.WriteHeader(201)
		say(map[string]string{"Id": id("9")})
	case len(parts) == 3 && parts[0] == "containers" && parts[2] == "json" && strings.HasPrefix(parts[1], "nova-"):
		if y.things[parts[1]] == "" {
			return none()
		}
		_, _ = io.WriteString(w, y.things[parts[1]])
	case len(parts) == 3 && parts[2] == "attach":
		out := y.output
		_ = http.NewResponseController(w).Flush()
		y.mu.Unlock()
		_, _ = io.WriteString(w, out)
		y.mu.Lock()
	case len(parts) == 3 && parts[2] == "start" && y.start != "":
		w.WriteHeader(500)
		say(map[string]string{"message": y.start})
	case len(parts) == 3 && parts[2] == "start":
		state := `"Status":"running","StartedAt":"2026-01-02T00:00:00Z"`
		if strings.Contains(y.things[id("9")], onceEnd) {
			state = y.exit
		}
		for k, v := range y.things {
			y.things[k] = strings.Replace(v, `"Status":"created"`, state, 1)
		}
		w.WriteHeader(204)
	case len(parts) == 3 && parts[2] == "stats":
		say(map[string]any{"memory_stats": map[string]any{"usage": 50 << 20, "stats": map[string]int{"inactive_file": 20 << 20}}})
	case len(parts) == 2 && parts[0] == "containers" && r.Method == http.MethodDelete:
		for k, v := range y.things {
			if v == y.things[parts[1]] && k != parts[1] {
				delete(y.things, k)
			}
		}
		delete(y.things, parts[1])
	default:
		return false
	}
	return true
}

func (y *yard) put(name string, labels map[string]string, state string) {
	l, _ := json.Marshal(labels)
	x := fmt.Sprintf(`{"Id":"%s","Name":"/%s","Created":"2026-01-01T00:00:00Z","State":{%s},"Config":{"Labels":%s,"Env":["DB=%s","PIN=1234","PATH=/bin"]},"HostConfig":{},"NetworkSettings":{"Ports":{"8080/tcp":[{"HostIp":"127.0.0.1","HostPort":"20001"}]}}}`, id("9"), name, state, l, secret)
	y.things[id("9")], y.things[name] = x, x
}

// ---- Hostile inputs ----------------------------------------------------------

func TestDEP05_T06_UnfittingValues(t *testing.T) {
	y := newYard(t)
	c := serve(t, y.b)
	src := tarOf(file2{name: "Dockerfile", text: "FROM scratch\n"})
	for what, change := range map[string]func(*release.ImageIn){
		"app": func(i *release.ImageIn) { i.App = "../../../x" }, "release": func(i *release.ImageIn) { i.Release = "a:b" }, "style": func(i *release.ImageIn) { i.Plan.Style = release.Folder }, "method": func(i *release.ImageIn) { i.Plan.Method, i.Plan.Image = release.Image, "x" },
		"memory": func(i *release.ImageIn) { i.MemoryMB = 0 }, "forever": func(i *release.ImageIn) { i.Limit = 3 * time.Hour }, "never": func(i *release.ImageIn) { i.Limit = 0 }, "size": func(i *release.ImageIn) { i.Size = -1 }, "huge": func(i *release.ImageIn) { i.Size = maxSource + 1 },
		"dir": func(i *release.ImageIn) { i.Plan.Dir = "../x" }, "file": func(i *release.ImageIn) { i.Plan.File = "/etc/passwd" },
		"kit": func(i *release.ImageIn) { i.Env = map[string]string{"BUILDKIT_SYNTAX": "evil/x"} }, "name": func(i *release.ImageIn) { i.Env = map[string]string{"A=B": "x"} },
	} {
		in := buildIn(src)
		change(&in)
		_, err := streams(t, c, release.OpImageBuild, in, src)
		if fault.From(err).Code != "INVALID" {
			t.Errorf("%s: %v", what, err)
		}
	}
	// DEP-R4: no secret becomes part of an image, also if Core sends one.
	for n, v := range map[string]string{"NPM_TOKEN": "x", "DB_PASSWORD": "abc", "PLAIN": "ghp_" + strings.Repeat("a1B2", 9)} {
		in := buildIn(src)
		in.Env = map[string]string{n: v}
		_, err := streams(t, c, release.OpImageBuild, in, src)
		wants(t, err, "DEP-BUILD-SECRET")
	}
	in := buildIn(src)
	in.Env = map[string]string{"NEXT_PUBLIC_MAPS_KEY": "abc"}
	if err := checkBuild(&in); err != nil {
		t.Error(err)
	}
	for what, change := range map[string]func(*release.RunIn){
		"app": func(i *release.RunIn) { i.App = "a" }, "env": func(i *release.RunIn) { i.Env = "Prod/.." }, "release": func(i *release.RunIn) { i.Release = "" }, "project": func(i *release.RunIn) { i.Project = "" },
		"name": func(i *release.RunIn) { i.Image = "busybox" }, "path": func(i *release.RunIn) { i.Image = "../containers/x@" + sha("a") }, "port": func(i *release.RunIn) { i.Port = 80 }, "inside": func(i *release.RunIn) { i.Plan.Port = 0 },
		"kept": func(i *release.RunIn) { i.Plan.Kept = []release.Kept{{Path: "/a/../../etc"}} }, "socket": func(i *release.RunIn) { i.Plan.Kept = []release.Kept{{Path: "a:/b"}} }, "variable": func(i *release.RunIn) { i.Values = map[string]string{"A B": "x"} }, "zero": func(i *release.RunIn) { i.Values = map[string]string{"A": "x\x00B=y"} },
		"much": func(i *release.RunIn) {
			i.Hand = &unit.Hand{Env: map[string]string{"A": strings.Repeat("x", unit.HandMax)}}
		},
	} {
		in := runIn(appA, "production", relOne, sha("1"), 20001)
		change(&in)
		if _, err := do[any](c, release.OpImageStart, in); fault.From(err).Code != "INVALID" {
			t.Errorf("%s: %v", what, err)
		}
		if what == "port" {
			continue // one command publishes none
		}
		_, err := streams(t, c, release.OpImageOnce, release.RunOnceIn{RunIn: in, Step: release.Step{ID: "db", Command: "true"}, Limit: time.Minute}, nil)
		if fault.From(err).Code != "INVALID" {
			t.Errorf("once %s: %v", what, err)
		}
	}
	files := runIn(appA, "production", relOne, sha("1"), 20001)
	files.Hand = &unit.Hand{Files: map[string]string{"CERT": secret}}
	if f := refused(c, release.OpImageStart, files, "DEP-SECRET-FILES"); strings.Contains(fmt.Sprint(f), secret) {
		t.Error("the value is in the fault")
	}
	for _, n := range []string{"", "a b", "-x", "../x", "x/../y", "x//y", "http://x/y", "x:tag/../../y", "x@sha256:12", "UPPER/x", "x\n", "nova/" + appB + ":" + relOne, "x?y=1", "x%2f..", strings.Repeat("a", 500)} {
		if _, err := streams(t, c, release.OpImageFetch, release.FetchImageIn{App: appA, Release: relOne, Image: n, Rules: rules}, nil); fault.From(err).Code != "INVALID" {
			t.Errorf("%q: %v", n, err)
		}
	}
	refused(c, release.OpImageRemove, release.ImageRemoveIn{App: appA, Release: relOne, Image: "nginx"}, "INVALID")
	refused(c, release.OpVolumes, release.KeptIn{App: appA, Env: "../x"}, "INVALID")
	refused(c, release.OpVolumes, release.KeptIn{App: appA}, "INVALID")
	refused(c, release.OpImageStop, release.UnitIn{App: appA, Release: relOne, Env: "x", Finish: 48 * time.Hour}, "INVALID")
	refused(c, release.OpImageStart, map[string]any{"privileged": true}, "INVALID")
	if p := y.posts(); len(p) > 0 {
		t.Errorf("the engine was asked: %q", p)
	}
}

func TestDEP05_HostileSource(t *testing.T) {
	docker := file2{name: "app/Dockerfile", text: "FROM scratch\n"}
	get := func(dir string, l ...file2) (*parcel, error) {
		b := tarOf(l...)
		return receive(bytes.NewReader(b), int64(len(b)), dir, "Dockerfile")
	}
	for what, l := range map[string][]file2{
		"up": {{name: "../x"}}, "deep": {{name: "a/../../x"}}, "root": {{name: "/etc/passwd"}}, "device": {{name: "d", kind: tar.TypeChar}}, "pipe": {{name: "p", kind: tar.TypeFifo}}, "second name": {{name: "h", kind: tar.TypeLink, link: "/etc/shadow"}},
		"twice": {{name: "a"}, {name: "./a"}}, "through a link": {{name: "l", kind: tar.TypeSymlink, link: "/etc"}, {name: "l/passwd"}}, "link over folder": {{name: "l", kind: tar.TypeDir}, {name: "l", kind: tar.TypeSymlink, link: "/"}},
		"below a file": {{name: "a"}, {name: "a/b"}},
	} {
		if _, err := get("app", append(l, docker)...); fault.From(err).Code != "DEP-SOURCE" {
			t.Errorf("%s: %v", what, err)
		}
	}
	_, err := get("app", file2{name: "app/Dockerfile", kind: tar.TypeSymlink, link: "/etc/passwd"})
	wants(t, err, "DEP-BUILD-FILE")
	_, err = get("other", docker)
	wants(t, err, "DEP-NO-BUILD-FILE")
	_, err = receive(strings.NewReader("abc"), 3, "", "Dockerfile")
	wants(t, err, "DEP-SOURCE")
	_, err = receive(strings.NewReader("abc"), 4, "", "Dockerfile")
	wants(t, err, "DEP-SOURCE")

	// Only the application's folder, without what is ignored and without
	// rights such as setuid.
	p, err := get("app", file2{kind: tar.TypeXGlobalHeader}, file2{name: "secret"}, file2{name: "app/", kind: tar.TypeDir}, file2{name: "app/.dockerignore", text: "\ufeff# comment\n*.log\n.env*\n!.env.example\nnode_modules/\nDockerfile\n"},
		file2{name: "app/.env", text: "x"}, file2{name: "app/.env.example"}, docker, file2{name: "app/a.log"}, file2{name: "app/sub/a.log"}, file2{name: "app/node_modules/x/y"}, file2{name: "app/l", kind: tar.TypeSymlink, link: "../../x"}, file2{name: "apple"})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	var out bytes.Buffer
	if err := p.pack(&out); err != nil {
		t.Fatal(err)
	}
	var names []string
	for r := tar.NewReader(&out); ; {
		h, err := r.Next()
		if err != nil {
			break
		}
		names = append(names, h.Name)
		if h.Mode&^0o777 != 0 {
			t.Error(h.Name, h.Mode)
		}
	}
	if want := []string{".dockerignore", ".env.example", "Dockerfile", "sub/a.log", "l"}; !slices.Equal(names, want) {
		t.Errorf("%q", names)
	}
}

func TestDEP05_IgnoreList(t *testing.T) {
	for _, x := range []struct {
		list, name string
		out        bool
	}{
		{"*.md", "a.md", true}, {"*.md", "d/a.md", false}, {"**/*.md", "d/e/a.md", true}, {"**/*.md", "a.md", true}, {"/d", "d/e/f", true}, {"d/", "d/x", true}, {"d", "dd", false},
		{"*\n!a", "a", false}, {"*\n!a", "b", true}, {"*\n!d/a", "d/a", false}, {"*\n!d/a", "d/b", true}, {"!a\na", "a", true}, {"a?c", "abc", true}, {"a?c", "a/c", false}, {"[ab]x", "bx", true}, {"[^ab]x", "bx", false},
		{"a.c", "abc", false}, {`\*x`, "*x", true}, {`\*x`, "yx", false}, {"d/**", "d/e/f", true}, {"**", "x/y", true}, {"(a|b)", "a", false}, {"# x", "# x", false}, {" a ", "a", true}, {"ä*", "äb", true}, {"^a", "^a", true}, {"./a", "a", true},
	} {
		l, err := ignoreList([]byte(x.list))
		if err != nil || isIgnored(l, x.name) != x.out {
			t.Errorf("%q %q: %v", x.list, x.name, err)
		}
	}
	for _, bad := range []string{"[", `a\`, "[z-a]"} {
		_, err := ignoreList([]byte(bad))
		wants(t, err, "DEP-IGNORE-LIST")
	}
}

func TestDEP05_ForeignFrontend(t *testing.T) {
	for _, ok := range []string{"FROM x", "# syntax=docker/dockerfile:1\nFROM x", "#syntax = docker.io/docker/dockerfile:1.7-labs\nFROM x", "FROM x\n# syntax=evil/x", "# hello\n\nFROM x"} {
		if err := foreignFrontend([]byte(ok)); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"# syntax=evil/x\nFROM x", "\ufeff#SYNTAX=evil", "#!/bin/x\n# syntax=evil/x", "// syntax=evil/x", ` {"syntax":"evil/x"}`, "# escape=`\n# syntax=docker/dockerfile.evil.example/x", "# syntax=docker/dockerfile:1/../x", "# syntax=evil/docker/dockerfile:1", "# syntax="} {
		wants(t, foreignFrontend([]byte(bad)), "DEP-BUILD-SYNTAX")
	}
}

// ---- BuildKit's messages -------------------------------------------------------

func pb(no int, v any) []byte {
	b := binary.AppendUvarint(nil, uint64(no)<<3)
	switch x := v.(type) {
	case int:
		return binary.AppendUvarint(b, uint64(x))
	case string:
		b[0] |= 2
		return append(binary.AppendUvarint(b, uint64(len(x))), x...)
	case []byte:
		return pb(no, string(x))
	}
	panic("kind")
}

func msg(parts ...[]byte) []byte { return slices.Concat(parts...) }

func TestDEP05_TraceReader(t *testing.T) {
	good := msg(pb(1, msg(pb(1, "sha256:a"), pb(2, "in"), pb(3, "[1/2] RUN x"), pb(4, 1), pb(5, pb(1, 7)), pb(6, ""), pb(7, "bad"), pb(99, 5))), pb(2, "skipped"), pb(3, msg(pb(1, "sha256:a"), pb(3, 2), pb(4, "hello\n"))))
	v, l, err := readTrace(good)
	if err != nil || len(v) != 1 || v[0] != (vertex{"sha256:a", "[1/2] RUN x", "bad", true, true, true}) || len(l) != 1 || !l[0].bad || string(l[0].text) != "hello\n" {
		t.Fatalf("%+v %+v %v", v, l, err)
	}
	for _, bad := range [][]byte{{0x0a}, {0x0a, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x01}, {0x0a, 5, 1}, {0x00, 1}, {0x0b}, {0x0f}, {0x80}, {0x09, 1}, bytes.Repeat([]byte{0xff}, 20)} {
		if _, err := fields(bad); err == nil {
			t.Errorf("%x was read", bad)
		}
	}
	// Whatever comes, it ends without a crash.
	r := rand.New(rand.NewPCG(1, 2))
	for range 50_000 {
		b := bytes.Clone(good)
		for range 1 + r.IntN(4) {
			b[r.IntN(len(b))] = byte(r.Uint32())
		}
		_, _, _ = readTrace(b[:r.IntN(len(b)+1)])
	}
}

func traces(w io.Writer, l ...[]byte) {
	for _, b := range l {
		_ = json.NewEncoder(w).Encode(map[string]string{"id": "moby.buildkit.trace", "aux": base64.StdEncoding.EncodeToString(b)})
	}
}

func step(digest, name string, more ...[]byte) []byte {
	return pb(1, msg(append([][]byte{pb(1, digest), pb(3, name), pb(5, "")}, more...)...))
}

func TestDEP05_T01_BuildWithBuildKit(t *testing.T) {
	y := newYard(t)
	c := serve(t, y.b)
	y.build = func(w http.ResponseWriter, _ *http.Request) {
		traces(w, step("i", "[internal] load metadata", pb(6, "")), step("a", "[1/2] FROM x", pb(4, 1), pb(6, "")), step("b", "[2/2] RUN npm ci"),
			pb(3, msg(pb(1, "b"), pb(3, 1), pb(4, "one\ntw"))), pb(3, msg(pb(1, "b"), pb(3, 1), pb(4, "o\n\x1b[31mred\x1b[0m API_TOKEN=abcdefghijkl\nno end"))), step("b", "[2/2] RUN npm ci", pb(6, "")))
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "moby.image.id", "aux": map[string]string{"ID": sha("1")}})
	}
	src := tarOf(file2{name: "Dockerfile", text: "FROM x\nRUN npm ci"})
	in := buildIn(src)
	in.Env = map[string]string{"MODE": "production"}
	in.Fresh = true
	n, err := streams(t, c, release.OpImageBuild, in, src)
	if err != nil {
		t.Fatal(err)
	}
	if n.built == nil || n.built.Image != sha("1") {
		t.Errorf("%+v", n.built)
	}
	text := n.text()
	for _, want := range []string{"cannot limit", "step-1: Unchanged", "step-2: [2/2] RUN npm ci\nstep-2: one\nstep-2: two\nstep-2: red ", "step-2: no end\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is missing in\n%s", want, text)
		}
	}
	if strings.Contains(n.raw, "abcdefghijkl") || strings.Contains(text, "internal") || strings.Contains(n.raw, `\u001b`) {
		t.Error(text)
	}
	q := y.query
	for k, want := range map[string]string{"version": "2", "networkmode": "default", "dockerfile": "Dockerfile", "t": "nova/" + appA + ":" + relOne, "nocache": "1", "ulimits": `[{"Hard":134217728,"Name":"data","Soft":134217728}]`,
		"labels": `{"app.nova.app":"` + appA + `","app.nova.release":"` + relOne + `"}`, "buildargs": `{"BUILDKIT_CACHE_MOUNT_NS":"` + appA + `","MODE":"production"}`} {
		if q.Get(k) != want {
			t.Errorf("%s: %q", k, q.Get(k))
		}
	}
	for k := range q {
		if !slices.Contains([]string{"version", "networkmode", "dockerfile", "t", "nocache", "pull", "ulimits", "labels", "buildargs", "rm", "forcerm", "session", "buildid"}, k) {
			t.Errorf("%s was asked for as well", k)
		}
	}
}

func TestCTR13_T02_FailuresOfABuild(t *testing.T) {
	src := tarOf(file2{name: "Dockerfile", text: "FROM x\nRUN npm test"})
	fails := func(err, said string) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, _ *http.Request) {
			traces(w, step("a", "[build 7/12] RUN npm test"), step("z", "[8/12] RUN other"), pb(3, msg(pb(1, "a"), pb(3, 2), pb(4, said))), step("a", "[build 7/12] RUN npm test", pb(6, ""), pb(7, err)), step("z", "[8/12] RUN other", pb(7, "context canceled")))
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err})
		}
	}
	old := steps
	defer func() { steps = old }()
	group := t.TempDir()
	for _, x := range []struct {
		code, reason, words string
		build               func(http.ResponseWriter, *http.Request)
	}{
		{"CTR-13-E1", "exit", "Step 7 of 12 failed: its command ended with the code 3.", fails("process did not complete successfully: exit code: 3", "assert\n")},
		{"DEP-05-E1", "memory", "The build was stopped, because it needed more than 128 MB.", fails("process did not complete successfully: exit code: 137", "Killed\n")},
		{"DEP-05-E1", "memory", "", fails("exit code: 1", "tail: out of memory\n")},
		{"DEP-BUILD-DISK", "disk", "", fails("exit code: 1", "write: no space left on device\n")},
	} {
		y := newYard(t)
		y.build = x.build
		n, err := streams(t, serve(t, y.b), release.OpImageBuild, buildIn(src), src)
		f := wants(t, err, x.code)
		if x.words != "" && f.Message != x.words {
			t.Error(f.Message)
		}
		if i := slices.IndexFunc(n.ends, func(e release.StepEnd) bool { return e.Reason == x.reason }); i < 0 || n.ends[i].Step != "step-1" || n.last().Reason != "stopped" || n.built != nil {
			t.Errorf("%s: %+v", x.code, n.ends)
		}
	}
	// One that hangs, and one whose programs need too much together.
	for _, x := range []struct {
		code, reason string
		grows        bool
	}{{"DEP-05-E2", "time", false}, {"DEP-05-E1", "memory", true}} {
		y := newYard(t)
		steps = func() []string { return nil }
		y.build = func(w http.ResponseWriter, r *http.Request) {
			traces(w, step("a", "[1/2] RUN sleep"))
			_ = http.NewResponseController(w).Flush()
			if x.grows {
				_ = os.WriteFile(filepath.Join(group, "memory.current"), []byte("200000000\n"), 0o600)
				_ = os.WriteFile(filepath.Join(group, "memory.stat"), []byte("anon 1\ninactive_file 1000\n"), 0o600)
			}
			y.mu.Unlock()
			<-r.Context().Done()
			y.mu.Lock()
		}
		if x.grows {
			first := true
			steps = func() []string {
				if first {
					first = false
					return nil
				}
				return []string{group}
			}
		}
		in := buildIn(src)
		in.Limit = 2 * time.Second
		began := time.Now()
		n, err := streams(t, serve(t, y.b), release.OpImageBuild, in, src)
		wants(t, err, x.code)
		if n.last().Reason != x.reason || n.last().Step != "step-1" || time.Since(began) > 8*time.Second {
			t.Errorf("%+v %v", n.ends, time.Since(began))
		}
		if !slices.ContainsFunc(y.posts(), func(s string) bool { return strings.Contains(s, "/build/cancel?id=") }) {
			t.Error("the engine was not told")
		}
	}
}

func TestDEP05_T01_ClassicBuilder(t *testing.T) {
	y := newYard(t)
	y.kit = false
	c := serve(t, y.b)
	src := tarOf(file2{name: "Dockerfile", text: "FROM x\nRUN npm ci"})
	out := []string{"Step 1/2 : FROM x\n", " ---> abc\n", "Step 2/2 : RUN npm ci\n", " ---> Running in 1\n", "hello\n", "\x1b[91mwarning\n\x1b[0m"}
	y.build = func(w http.ResponseWriter, _ *http.Request) {
		for _, s := range out {
			_ = json.NewEncoder(w).Encode(map[string]string{"stream": s})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"aux": map[string]string{"ID": sha("1")}})
	}
	n, err := streams(t, c, release.OpImageBuild, buildIn(src), src)
	if err != nil || n.built == nil || y.query.Get("memory") != "134217728" || y.query.Get("memswap") != "134217728" || y.query.Get("version") != "1" || strings.Contains(y.query.Get("buildargs"), "BUILDKIT") {
		t.Errorf("%v %v", err, y.query)
	}
	if i := slices.IndexFunc(n.lines, func(l release.Line) bool { return l.Text == "warning" }); i < 0 || !n.lines[i].Bad || n.lines[i].Step != "step-2" {
		t.Error(n.text())
	}
	y.build = func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"stream": out[2]})
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "The command '/bin/sh -c npm ci' returned a non-zero code: 137"})
	}
	n, err = streams(t, c, release.OpImageBuild, buildIn(src), src)
	wants(t, err, "DEP-05-E1")
	if n.last().Code != 137 || n.last().Reason != "memory" {
		t.Errorf("%+v", n.ends)
	}
}

// ---- Running ---------------------------------------------------------------

func TestDEP_R4_StartAndWhatIsSeen(t *testing.T) {
	y := newYard(t)
	c := serve(t, y.b)
	in := runIn(appA, "production", relOne, sha("1"), 20001)
	in.Plan.Kept = []release.Kept{{Path: "/data"}, {Path: "/up"}}
	in.Plan.Start = `node server.js --name "a b"`
	in.Values = map[string]string{"MODE": "live", "PORT": "1", "HOST": "0.0.0.0"}
	in.Hand = &unit.Hand{Env: map[string]string{"DB": secret, "PIN": "1234"}, Hide: []string{secret}}
	s := must[release.State](c, release.OpImageStart, in)
	if s.App != appA || s.Env != "production" || s.Release != relOne || s.Phase != unit.Ready || s.Port != 20001 || !slices.Equal(s.Listen, []int{20001}) || s.MemoryMB != 30 || s.Ref != id("9") || !s.Running() {
		t.Errorf("%+v", s)
	}
	name := "nova-" + appA + "-production-" + relOne
	var b struct {
		Image, StopSignal string
		Env, Cmd          []string
		Labels            map[string]string
		HostConfig        map[string]any
	}
	if err := json.Unmarshal(y.bodies[name], &b); err != nil {
		t.Fatal(err)
	}
	h, _ := json.Marshal(b.HostConfig)
	if want := `{"CapAdd":["CHOWN","DAC_OVERRIDE","FOWNER","KILL","NET_BIND_SERVICE","SETGID","SETUID"],"CapDrop":["ALL"],"LogConfig":{"Config":{"max-file":"3","max-size":"10m"},"Type":"json-file"},"Memory":536870912,"MemorySwap":536870912,"Mounts":[{"Source":"nova-` + appA + `-production-1","Target":"/data","Type":"volume"},{"Source":"nova-` + appA + `-production-2","Target":"/up","Type":"volume"}],"NetworkMode":"nova-` + appA + `","PidsLimit":1024,"PortBindings":{"8080/tcp":[{"HostIp":"127.0.0.1","HostPort":"20001"}]},"RestartPolicy":{"Name":"unless-stopped"},"SecurityOpt":["no-new-privileges"]}`; string(h) != want {
		t.Errorf("%s", h)
	}
	if !slices.Equal(b.Env, []string{"DB=" + secret, "HOST=0.0.0.0", "MODE=live", "PIN=1234", "PORT=8080"}) || b.Image != sha("1") || b.Labels[api.LabelHidden] != "DB,PIN" || !slices.Equal(b.Cmd, []string{in.Plan.Start}) || b.StopSignal != "SIGTERM" {
		t.Errorf("%s", y.bodies[name])
	}
	if strings.Contains(fmt.Sprint(b.Labels), secret) || y.volumes["nova-"+appA+"-production-1"][api.LabelProject] != project {
		t.Error(b.Labels, y.volumes)
	}
	// The same again gives its state and makes nothing.
	posts := len(y.posts())
	must[release.State](c, release.OpImageStart, in)
	if len(y.posts()) != posts {
		t.Error(y.posts()[posts:])
	}
	// Whoever looks at the container through NOVA sees no value, however short.
	r := api.Ref{Engine: api.Docker, ID: id("9"), Name: name}
	d := must[api.Details](c, api.OpInspect, api.InspectIn{Ref: r, Rules: rules, Raw: true})
	j, _ := json.Marshal(d)
	if strings.Contains(string(j), secret) || strings.Contains(string(j), "1234\"") || strings.Contains(string(j), "PIN=1234") {
		t.Errorf("%s", j)
	}
	if d.Release == nil || d.Release.App != appA {
		t.Error("the list does not tell that this belongs to a release")
	}
	refused(c, api.OpReveal, api.RevealIn{Ref: r, Variable: "PIN"}, "CTR-FROM-SECRETS")
	for _, v := range []string{"stop", "start", "restart", "pause"} {
		refused(c, api.OpAct, api.ActIn{Ref: r, Verb: v, Admin: true, Reason: true, Rules: rules}, "CTR-RELEASE")
	}
	// Another order of the kept folders, in the next release.
	next := in
	next.Release, next.Port, next.Plan.Kept = relTwo, 20002, []release.Kept{{Path: "/new"}, {Path: "/up"}, {Path: "/data"}}
	must[release.State](c, release.OpImageStart, next)
	b2 := string(y.bodies["nova-"+appA+"-production-"+relTwo])
	for _, want := range []string{`"nova-` + appA + `-production-1","Target":"/data"`, `"nova-` + appA + `-production-2","Target":"/up"`, `"nova-` + appA + `-production-3","Target":"/new"`} {
		if !strings.Contains(b2, want) {
			t.Error(b2)
		}
	}
}

func TestDEP01_WhatIsForeignStays(t *testing.T) {
	y := newYard(t)
	c := serve(t, y.b)
	in := runIn(appA, "production", relOne, sha("1"), 20001)
	name := thingOf(in.UnitIn)
	other := in
	other.App = appB
	refused(c, release.OpImageStart, other, "DEP-IMAGE-FOREIGN") // an image of another application
	in.Image = sha("e")
	refused(c, release.OpImageStart, in, "DEP-IMAGE-GONE")
	in.Image = sha("1")
	y.networks["nova-"+appA] = map[string]string{"by": "hand"}
	refused(c, release.OpImageStart, in, "DEP-NAME-TAKEN")
	delete(y.networks, "nova-"+appA)
	y.put(name, map[string]string{"by": "hand"}, `"Status":"running"`)
	refused(c, release.OpImageStart, in, "DEP-NAME-TAKEN")
	refused(c, release.OpImageStop, in.UnitIn, "DEP-NAME-TAKEN")
	clear(y.things)
	// A foreign volume is not taken, the next number is.
	y.volumes["nova-"+appA+"-production-1"] = map[string]string{"by": "hand"}
	in.Plan.Kept = []release.Kept{{Path: "/data"}}
	must[release.State](c, release.OpImageStart, in)
	if !strings.Contains(string(y.bodies[name]), "production-2") || len(y.volumes) != 2 {
		t.Errorf("%s", y.bodies[name])
	}
	y.list = []any{}
	must[any](c, release.OpVolumes, release.KeptIn{App: appA, Env: "production"})
	if len(y.volumes) != 1 || y.volumes["nova-"+appA+"-production-1"] == nil {
		t.Error(y.volumes)
	}
	y.volumes["nova-"+appA+"-production-2"] = map[string]string{api.LabelApp: appA, api.LabelEnv: "production"}
	y.list = []any{map[string]any{"Names": []string{"/x"}}}
	refused(c, release.OpVolumes, release.KeptIn{App: appA, Env: "production"}, "DEP-KEPT-USED")
	// Labels that came with an image make no release of a container.
	y.put("web", map[string]string{api.LabelApp: appA, api.LabelEnv: "production", api.LabelRelease: relOne}, `"Status":"running"`)
	y.list = []any{map[string]string{"Id": id("9")}}
	if l := must[[]release.State](c, release.OpImageStates, nothing{}); len(l) != 0 {
		t.Errorf("%+v", l)
	}
}

func TestDEP01_StartFails(t *testing.T) {
	y := newYard(t)
	c := serve(t, y.b)
	in := runIn(appA, "production", relOne, sha("1"), 20001)
	in.Hand = &unit.Hand{Env: map[string]string{"DB": secret}}
	y.start = "Bind for 127.0.0.1:20001 failed: port is already allocated"
	refused(c, release.OpImageStart, in, "DEP-PORT-TAKEN")
	y.start = "exec: \"" + base64.StdEncoding.EncodeToString([]byte(secret)) + "\": not found"
	if f := refused(c, release.OpImageStart, in, "DEP-NOT-STARTED"); !strings.Contains(f.Detail, "hidden") {
		t.Error(f.Detail)
	}
	if len(y.things) != 0 {
		t.Error("a container was left")
	}
	// The guard's list of origins does not refuse NOVA's own images, but
	// foreign ones when they are fetched.
	y.start = ""
	in.Rules.Policy.Registries = []string{"registry.example"}
	must[release.State](c, release.OpImageStart, in)
	_, err := streams(t, c, release.OpImageFetch, release.FetchImageIn{App: appA, Release: relOne, Image: "nginx", Rules: in.Rules}, nil)
	wants(t, err, "CTR-GUARD-REFUSED")
	if _, err := streams(t, c, release.OpImageFetch, release.FetchImageIn{App: appA, Release: relOne, Image: "registry.example/nginx", Rules: in.Rules}, nil); err != nil {
		t.Error(err)
	}
}

func TestDEP08_StatesAndStop(t *testing.T) {
	y := newYard(t)
	c := serve(t, y.b)
	u := release.UnitIn{App: appA, Env: "production", Release: relOne, Finish: 1500 * time.Millisecond}
	labels := map[string]string{api.LabelApp: appA, api.LabelEnv: "production", api.LabelRelease: relOne, api.LabelPort: "20001"}
	y.list = []any{map[string]string{"Id": id("9")}}
	for state, want := range map[string][2]string{
		`"Status":"running"`: {unit.Ready, ""}, `"Status":"running","Health":{"Status":"starting"}`: {unit.Starting, ""}, `"Status":"running","Health":{"Status":"healthy"}`: {unit.Ready, ""}, `"Status":"running","Health":{"Status":"unhealthy"}`: {unit.Starting, ""},
		`"Status":"restarting","ExitCode":3`: {unit.Waiting, unit.ByCrash}, `"Status":"exited","ExitCode":137,"OOMKilled":true`: {unit.Ended, unit.ByMemory}, `"Status":"exited","ExitCode":0`: {unit.Ended, unit.ByExit}, `"Status":"created","Error":"x"`: {unit.Ended, unit.ByStart}, `"Status":"paused"`: {unit.Starting, ""},
	} {
		y.put(thingOf(u), labels, state)
		l := must[[]release.State](c, release.OpImageStates, nothing{})
		if len(l) != 1 || l[0].Phase != want[0] || l[0].Reason != want[1] || l[0].Env != "production" || l[0].Port != 20001 {
			t.Errorf("%s: %+v", state, l)
		}
	}
	y.networks["nova-"+appA] = map[string]string{api.LabelApp: appA}
	s := must[release.State](c, release.OpImageStop, u)
	if s.Phase != unit.Ended || s.Reason != unit.ByStop || s.Running() || len(y.things) != 0 || len(y.networks) != 0 {
		t.Errorf("%+v", s)
	}
	if !slices.ContainsFunc(y.posts(), func(p string) bool { return strings.HasSuffix(p, "/stop?t=2") }) {
		t.Error(y.posts())
	}
	must[release.State](c, release.OpImageStop, u) // once more is no error
}

func TestDEP11_OneCommand(t *testing.T) {
	y := newYard(t)
	c := serve(t, y.b)
	in := release.RunOnceIn{RunIn: runIn(appA, "production", relOne, sha("1"), 0), Step: release.Step{ID: "database", Command: "npm run migrate"}, Limit: time.Minute}
	pem := "-----BEGIN X-----\nMIIabcdefgh12345678\n-----END X-----"
	in.Hand = &unit.Hand{Env: map[string]string{"DB": secret, "KEY": pem}, Hide: []string{"another-hidden-value"}}
	y.output = string(frame(1, "url "+secret+"\nb64 "+base64.StdEncoding.EncodeToString([]byte("x"+secret))+"\n")) + string(frame(2, "hex "+hex.EncodeToString([]byte(secret))+" "+url.QueryEscape(secret)+" another-hid")) + string(frame(2, "den-value\nMIIabcdefgh12345678")) +
		string(frame(1, strings.Repeat("y", 300_000)+secret))
	y.exit = `"Status":"exited","ExitCode":4`
	n, err := streams(t, c, release.OpImageOnce, in, nil)
	if err != nil || n.last().Step != "database" || n.last().Code != 4 || n.last().Reason != "exit" {
		t.Fatalf("%+v %v", n.ends, err)
	}
	for _, x := range []string{secret, hex.EncodeToString([]byte(secret)), url.QueryEscape(secret), "another-hidden", "MIIabcdefgh", base64.StdEncoding.EncodeToString([]byte("x" + secret))[4:20]} {
		if strings.Contains(n.raw, x) {
			t.Errorf("%q is in the news", x)
		}
	}
	if strings.Count(n.text(), "[hidden") < 6 {
		t.Error(n.text()[:500])
	}
	b := string(y.bodies[thingOf(in.UnitIn)+onceEnd])
	if strings.Contains(b, "PortBindings") || !strings.Contains(b, `"LogConfig":{"Type":"none"}`) || !strings.Contains(b, `"Cmd":["npm run migrate"]`) || !strings.Contains(b, `"no-new-privileges"`) {
		t.Error(b)
	}
	if len(y.things) != 0 {
		t.Error("the container was left")
	}
	y.exit = `"Status":"exited","ExitCode":137,"OOMKilled":true`
	if n, err := streams(t, c, release.OpImageOnce, in, nil); err != nil || n.last().Reason != "memory" {
		t.Errorf("%+v %v", n.ends, err)
	}
	y.exit = `"Status":"exited","ExitCode":137` // the engine missed it
	if n, err := streams(t, c, release.OpImageOnce, in, nil); err != nil || n.last().Reason != "memory" {
		t.Errorf("%+v %v", n.ends, err)
	}
	y.exit, in.Limit = `"Status":"running"`, time.Second
	if n, err := streams(t, c, release.OpImageOnce, in, nil); err != nil || n.last().Reason != "time" || len(y.things) != 0 {
		t.Errorf("%+v %v", n.ends, err)
	}
	y.start = "no such file: " + secret
	n, err = streams(t, c, release.OpImageOnce, in, nil)
	f := wants(t, err, "DEP-NOT-STARTED")
	if n.last().Reason != "start" || strings.Contains(n.raw+f.Detail, secret) {
		t.Errorf("%s %+v", n.raw, f)
	}
}

func TestDEP18_ImagesFetchRemoveCount(t *testing.T) {
	y := newYard(t)
	c := serve(t, y.b)
	in := release.FetchImageIn{App: appB, Release: relOne, Image: "nginx:1.27", Rules: rules}
	n, err := streams(t, c, release.OpImageFetch, in, nil)
	if err != nil || n.built == nil || n.built.Image != sha("2") || !strings.Contains(n.text(), "5 of 10 MB") {
		t.Fatalf("%v %s", err, n.text())
	}
	// Only NOVA's name is left; nothing new was fetched for one that is here.
	if y.images["docker.io/library/nginx:1.27"] != "" || y.images[tagOf(appB, relOne)] == "" {
		t.Error(y.images)
	}
	y.own("3", "docker.io/acme/shop:1")
	posts := len(y.posts())
	in.Image = "acme/shop:1"
	if n, err := streams(t, c, release.OpImageFetch, in, nil); err != nil || n.built.Image != sha("3") || y.images["docker.io/acme/shop:1"] == "" {
		t.Error(err)
	}
	if p := y.posts()[posts:]; len(p) != 1 || !strings.Contains(p[0], "/tag?") {
		t.Error(p)
	}
	in.Image = "gone"
	_, err = streams(t, c, release.OpImageFetch, in, nil)
	wants(t, err, "DEP-FETCH")

	gone := release.ImageRemoveIn{App: appA, Release: relOne, Image: sha("1")}
	y.list = []any{map[string]any{"ImageID": sha("1"), "Names": []string{"/x"}}}
	refused(c, release.OpImageRemove, gone, "DEP-IMAGE-USED")
	y.list = []any{map[string]any{"ImageID": sha("f"), "Labels": map[string]string{api.LabelApp: appA, api.LabelRelease: relOne, api.LabelEnv: "staging"}}}
	refused(c, release.OpImageRemove, gone, "DEP-IMAGE-USED")
	y.list = []any{}
	other := gone
	other.Image = sha("3")
	refused(c, release.OpImageRemove, other, "DEP-IMAGE-OTHER")
	must[any](c, release.OpImageRemove, gone)
	must[any](c, release.OpImageRemove, gone) // once more is no error
	if y.images[tagOf(appA, relOne)] != "" || y.images[tagOf(appA, relTwo)] == "" {
		t.Error("the wrong name was removed")
	}
	for _, r := range y.requests {
		if strings.HasPrefix(r, "DELETE") && strings.Contains(r, "force") && strings.Contains(r, "images") {
			t.Error(r)
		}
	}
	y.digests = []any{map[string]any{"RepoTags": []string{tagOf(appA, relOne)}, "Size": 100, "SharedSize": 60}, map[string]any{"RepoTags": []string{tagOf(appA, relTwo)}, "Size": 90, "SharedSize": 60}, map[string]any{"RepoTags": []string{"busybox:latest"}, "Size": 60, "SharedSize": 60}, map[string]any{"RepoTags": []string{tagOf(appB, relOne)}, "Size": 7, "SharedSize": -1}}
	y.df = map[string]any{"VolumeUsage": map[string]any{"Items": []any{map[string]any{"Labels": map[string]string{api.LabelApp: appA, api.LabelEnv: "production"}, "UsageData": map[string]int{"Size": 5}}, map[string]any{"Labels": map[string]string{api.LabelApp: appB, api.LabelEnv: "production"}, "UsageData": map[string]int{"Size": 50}}}}}
	u := must[release.Usage](c, release.OpImageUsage, release.AppIn{App: appA})
	if len(u.Releases) != 2 || u.Releases[relOne] != 40 || u.Releases[relTwo] != 30 || u.Total != 130 || u.Kept["production"] != 5 {
		t.Errorf("%+v", u)
	}
}
