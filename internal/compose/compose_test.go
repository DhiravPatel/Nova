package compose

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

func read(t *testing.T, in Input, text ...string) Result {
	t.Helper()
	if in.Name == "" {
		in.Name = "shop"
	}
	if in.Dir == "" {
		in.Dir = "/home/sam/shop"
	}
	for _, x := range text {
		in.Files = append(in.Files, File{"compose.yaml", x})
	}
	return Read(in)
}

func good(t *testing.T, r Result) *Stack {
	t.Helper()
	if r.Stack == nil {
		b, _ := json.MarshalIndent(r.Issues, "", " ")
		t.Fatalf("issues: %s", b)
	}
	return r.Stack
}

const shop = `# a shop
services:
  web:
    image: shop:1
    command: sh -c "echo 'a b' && serve --port 80"
    environment:
      - DB_PASSWORD=${DB_PASSWORD:?set it}
      - MODE=${MODE:-quiet}
      - PLAIN
    ports: ["8080:80", "127.0.0.1:9000-9001:90-91/udp", 443]
    volumes: ["./conf:/etc/shop:ro", "data:/data", /cache]
    depends_on: {db: {condition: service_healthy}}
  db:
    image: postgres:18
    healthcheck: {test: pg_isready, interval: 5s, retries: 3}
    volumes:
      - {type: volume, source: data2, target: /var/lib/postgresql}
    mem_limit: 256m
    restart: on-failure:3
volumes:
  data:
  data2: {name: pg}
`

func TestCTR21_T01_Read(t *testing.T) {
	s := good(t, read(t, Input{Values: map[string]string{"DB_PASSWORD": "pa$$", "PLAIN": "x"}, Secrets: map[string]bool{"DB_PASSWORD": true}}, shop))
	if s.Services[0].Name != "db" {
		t.Fatal("the database comes first")
	}
	w, d := s.Service("web"), s.Service("db")
	if got := *w.Command; !slices.Equal(got, []string{"sh", "-c", "echo 'a b' && serve --port 80"}) {
		t.Fatalf("%q", got)
	}
	if w.Env["DB_PASSWORD"] != "pa$$" || w.Env["MODE"] != "quiet" || w.Env["PLAIN"] != "x" || !slices.Equal(w.Hidden, []string{"DB_PASSWORD"}) {
		t.Fatalf("%v %v", w.Env, w.Hidden)
	}
	if want := (Port{"", "8080", 80, "tcp"}); len(w.Ports) != 4 || w.Ports[0] != want || w.Ports[2] != (Port{"127.0.0.1", "9001", 91, "udp"}) || w.Ports[3] != (Port{"", "", 443, "tcp"}) {
		t.Fatalf("%+v", w.Ports)
	}
	if w.Mounts[0] != (Mount{Kind: Bind, Source: "/home/sam/shop/conf", Target: "/etc/shop", ReadOnly: true}) || w.Mounts[2].Source != "" {
		t.Fatalf("%+v", w.Mounts)
	}
	if d.Memory != 256<<20 || d.Retries != 3 || d.Health.IntervalMs != 5000 || d.Health.Test[0] != "CMD-SHELL" || s.Volume("data2").Name != "pg" || s.Volume("data").Name != "shop_data" {
		t.Fatalf("%+v", d)
	}
	if len(s.Networks) != 1 || s.Networks[0].Name != "shop_default" {
		t.Fatalf("%+v", s.Networks)
	}
}

func TestCTR21_T02_MistakesWithTheirLine(t *testing.T) {
	for _, x := range []struct {
		text, code, word, suggest string
		line                      int
	}{
		{"services:\n  web:\n    image: a\n    port: ['80:80']\n", "unknown", "port", "ports", 4},
		{"services:\n  web:\n    image: a\n    volumes: [x:/d]\n", "missing", "x", "", 4},
		{"services:\n  web:\n    image: a\n    depends_on: [dbb]\n  db: {image: b}\n", "missing", "dbb", "db", 4},
		{"services:\n  web:\n    image: a\n   bad: 1\n", "form", "", "", 4},
		{"services:\n  web:\n    image: a\n    image: b\n", "twice", "image", "", 4},
		{"services:\n  web:\n    ports: ['x']\n    image: a\n", "port", "x", "", 3},
		{"services:\n  web:\n    command: a\n", "image", "web", "", 2},
		{"services:\n  a: {image: x, depends_on: [b]}\n  b: {image: x, depends_on: [a]}\n", "circle", "a", "", 2},
		{"services:\n  web:\n    image: a\n    labels: {app.nova.app: x}\n", "label", "app.nova.app", "", 4},
		{"services:\n  web:\n    image: a\n    container_name: nova-db-x\n", "name", "", "", 4},
		{"services:\n  web:\n    image: a\n    use_api_socket: true\n", "unsupported", "use_api_socket", "", 4},
		{"services:\n  web:\n    image: ${A\n", "variable", "", "", 3},
		{"services:\n  web:\n    build: {context: ../other}\n", "outside", "", "", 3},
		{"services: {}\n---\nservices: {}\n", "documents", "", "", 2},
		{"services:\n  web: {image: a}\nnetworks:\n  default: {driver_opts: {com.docker.network.bridge.name: eth0}}\n", "unsupported", "com.docker.network.bridge.name", "", 4},
	} {
		r := read(t, Input{}, x.text)
		i := slices.IndexFunc(r.Issues, func(i Issue) bool { return i.Code == x.code && i.Word == x.word })
		if r.Stack != nil || i < 0 || r.Issues[i].Line != x.line || r.Issues[i].Suggest != x.suggest {
			t.Errorf("%q: %+v", x.text, r.Issues)
		}
	}
	r := read(t, Input{}, "services:\n  web:\n    image: a\n    port: 1\n")
	if got := r.Issues[0].Message; got != `"port" is not known here. Did you mean "ports"?` {
		t.Error(got)
	}
}

func TestCTR21_T03_MissingVariables(t *testing.T) {
	r := read(t, Input{}, shop)
	m := r.Missing()
	if len(m) != 1 || m[0].Name != "DB_PASSWORD" || m[0].Line != 7 || !m[0].Needed || m[0].Hint != "set it" {
		t.Fatalf("%+v", m)
	}
	r = read(t, Input{Values: map[string]string{"E": "", "A": "1"}}, "services:\n  web:\n    image: a\n    environment: {A: '$A-$$B', B: '${E:-${A}x}', C: '${E-d}', D: '${A:+yes}', F: '${GONE}'}\n")
	e := good(t, r).Services[0].Env
	if e["A"] != "1-$B" || e["B"] != "1x" || e["C"] != "" || e["D"] != "yes" || e["F"] != "" {
		t.Fatalf("%v", e)
	}
	if m := r.Missing(); len(m) != 1 || m[0].Name != "GONE" {
		t.Fatalf("%+v", m)
	}
}

func TestProfilesAndSeveralFiles(t *testing.T) {
	a := "services:\n  web: {image: a, environment: [A=1, B=2], ports: ['1:1'], command: [x]}\n  tool: {image: t, profiles: [tools]}\n"
	b := "services:\n  web: {environment: {B: 3}, ports: ['2:2'], command: [y]}\n"
	r := read(t, Input{}, a, b)
	s := good(t, r)
	w := s.Service("web")
	if len(s.Services) != 1 || w.Env["A"] != "1" || w.Env["B"] != "3" || len(w.Ports) != 2 || (*w.Command)[0] != "y" || !slices.Equal(r.Profiles, []string{"tools"}) {
		t.Fatalf("%+v", s)
	}
	if s := good(t, read(t, Input{Profiles: []string{"tools"}}, a)); len(s.Services) != 2 {
		t.Fatal("the profile was not used")
	}
	if r := read(t, Input{Profiles: []string{"no"}}, a); r.Stack != nil {
		t.Fatal("an unknown profile was accepted")
	}
}

func TestFilesBeside(t *testing.T) {
	text := "services:\n  web:\n    image: a\n    env_file: [.env.web]\n    secrets: [key]\n    configs: [{source: c, target: /etc/c, mode: 0400}]\nsecrets:\n  key: {file: ./key.txt}\nconfigs:\n  c: {content: 'x=${X}'}\n"
	r := read(t, Input{}, text)
	if len(r.Beside) != 2 || r.Beside[0].Path != ".env.web" {
		t.Fatalf("%+v", r.Beside)
	}
	in := Input{Beside: map[string]string{".env.web": "# a\nexport A='b c'\nB=1 # one\n", "key.txt": "k"}, Values: map[string]string{"X": "1"}}
	w := good(t, read(t, in, text)).Services[0]
	if w.Env["A"] != "b c" || w.Env["B"] != "1" || len(w.Hidden) != 2 || w.Files[0] != (Given{Path: "/run/secrets/key", Content: "k", Mode: 0o444, Secret: true}) || w.Files[1].Mode != 0o400 || w.Files[1].Content != "x=1" {
		t.Fatalf("%+v", w)
	}
	in.Beside = map[string]string{".env.web": ""}
	if r := read(t, in, text); r.Stack != nil {
		t.Fatal("a missing file was not noticed")
	}
	if r := Read(Input{Name: "x", Files: []File{{"a", "services:\n  w: {image: a, volumes: ['./x:/y']}\n"}}}); r.Stack != nil || r.Issues[0].Code != "no-folder" {
		t.Fatalf("%+v", r.Issues)
	}
}

func TestSecretsNeverStayInTheOpenSilently(t *testing.T) {
	in := Input{Values: map[string]string{"P": "pw"}, Secrets: map[string]bool{"P": true}}
	r := read(t, in, "services:\n  a:\n    image: a\n    command: run --pw ${P}\n")
	if good(t, r); len(r.Issues) != 1 || r.Issues[0].Code != "secret-open" {
		t.Fatalf("%+v", r.Issues)
	}
	if r := read(t, in, "services:\n  a:\n    build: {context: ., args: {X: '${P}'}}\n"); r.Stack != nil || r.Issues[0].Code != "build-secret" {
		t.Fatalf("%+v", r.Issues)
	}
	for _, i := range r.Issues {
		if strings.Contains(i.Message, "pw") && i.Code != "secret-open" {
			t.Fatal("a value is in a message")
		}
	}
}

func TestHostileFiles(t *testing.T) {
	bomb := "a: &a [x,x,x,x,x,x,x,x,x]\n"
	for c := 'b'; c < 'k'; c++ {
		p := string(c - 1)
		bomb += string(c) + ": &" + string(c) + " [" + strings.Repeat("*"+p+",", 9) + "]\n"
	}
	begin := time.Now()
	if r := read(t, Input{}, bomb); r.Stack != nil || r.Issues[0].Code != "large" && r.Issues[0].Code != "form" {
		t.Fatalf("%+v", r.Issues)
	}
	for _, x := range []string{"", "[]", "a", "services: 1", "services: [a]", "services:\n  web: 1", "services:\n  web: {image: [a]}", "services:\n  web: {image: a, ports: 1, volumes: 2, environment: 3, networks: 4, healthcheck: 5, depends_on: 6, ulimits: 7, deploy: 8, build: {args: 9}, secrets: 1, logging: 1, devices: 1, env_file: {path: 1}}\nvolumes: 1\nnetworks: 2\nsecrets: 3", "services: {a: &a {image: x, <<: *a}}", "? [a]\n: b", "services:\n  a: {image: x, volumes: ['::']}", "services:\n  a: {image: \"\\0\"}", "\x00", "services:\n  a: {image: x, environment: {A: '${A:-${A:-${A'}}"} {
		if r := read(t, Input{}, x); r.Stack != nil || len(r.Issues) == 0 {
			t.Errorf("accepted: %q", x)
		}
	}
	if d := time.Since(begin); d > 3*time.Second {
		t.Errorf("took %s", d)
	}
}

func TestPrivatePorts(t *testing.T) {
	s := good(t, read(t, Input{Private: true}, "services:\n  a: {image: a, ports: ['80:80', '0.0.0.0:81:81']}\n"))
	if s.Services[0].Ports[0].Address != "127.0.0.1" || s.Services[0].Ports[1].Address != "0.0.0.0" {
		t.Fatalf("%+v", s.Services[0].Ports)
	}
}

func TestJoinReset(t *testing.T) {
	s := good(t, read(t, Input{}, "services:\n  a: {image: a, ports: ['80:80'], environment: {A: 1}}\n", "services:\n  a: {ports: !reset [], environment: !override {B: 2}}\n"))
	if a := s.Services[0]; len(a.Ports) != 0 || a.Env["A"] != "" || a.Env["B"] != "2" {
		t.Fatalf("%+v", a)
	}
}

func FuzzRead(f *testing.F) {
	f.Add(shop)
	f.Fuzz(func(t *testing.T, s string) { Read(Input{Name: "x", Dir: "/d", Files: []File{{"a", s}}}) })
}
