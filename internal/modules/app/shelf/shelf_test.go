package shelf

import (
	"strings"
	"testing"
)

func TestAPP01_T01_TheListOfNOVA(t *testing.T) {
	l, err := Built()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range l.Entries {
		for _, v := range e.Versions {
			s, err := e.Look(v.Compose)
			if err != nil {
				t.Fatalf("%s %s: %v", e.ID, v.Version, err)
			}
			for _, x := range s.Services {
				if !strings.Contains(x.Image, "@sha256:") {
					t.Errorf("%s: %s has no digest", e.ID, x.Name)
				}
				for k, val := range x.Env {
					if strings.Contains(strings.ToUpper(k), "PASSWORD") && !strings.Contains(val, "xxxx") && val != "1" {
						t.Errorf("%s: %s has a password in its file", e.ID, k)
					}
				}
			}
		}
		if e.Checked == nil {
			t.Errorf("%s was never tried", e.ID)
		}
	}
}

func entry() Entry {
	return Entry{ID: "wiki", Name: "Wiki", Web: Web{"web", 80}, Secrets: []Secret{{"DB_PASSWORD", 32}}}
}

const digest = "@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

const good = `services:
  web:
    image: example/wiki:1.2` + digest + `
    restart: unless-stopped
    mem_limit: 128m
    environment:
      DB: ${DB_PASSWORD}
      URL: ${NOVA_URL}
    volumes:
      - data:/data
    healthcheck:
      test: ["CMD", "true"]
volumes:
  data: {}
`

func TestAPP02_T01_HostileDescriptions(t *testing.T) {
	e := entry()
	if _, err := e.Look(good); err != nil {
		t.Fatal(err)
	}
	with := func(line string) string {
		return strings.Replace(good, "    mem_limit: 128m\n", "    mem_limit: 128m\n"+line+"\n", 1)
	}
	for name, x := range map[string]struct{ text, right string }{
		"privileged":     {with("    privileged: true"), "server"},
		"capability":     {with("    cap_add: [NET_ADMIN]"), "server"},
		"device":         {with("    devices: [/dev/sda]"), "devices"},
		"host network":   {with("    network_mode: host"), "network"},
		"host pid":       {with("    pid: host"), "server"},
		"ipc":            {with("    ipc: host"), "server"},
		"userns":         {with("    userns_mode: host"), "server"},
		"security":       {with("    security_opt: [\"seccomp:unconfined\"]"), "server"},
		"cgroup":         {with("    cgroup_parent: /x"), "server"},
		"sysctl":         {with("    sysctls: {net.ipv4.ip_forward: 1}"), "server"},
		"group":          {with("    group_add: [docker]"), "server"},
		"port":           {with("    ports: [\"5432:5432\"]"), "network"},
		"own name":       {with("    container_name: nginx"), ""},
		"names":          {with("    extra_hosts: [\"bank.example:10.0.0.1\"]"), "network"},
		"engine":         {strings.Replace(good, "data:/data", "/var/run/docker.sock:/var/run/docker.sock", 1), "engine"},
		"folder":         {strings.Replace(good, "data:/data", "/etc:/data", 1), "files"},
		"folder beside":  {strings.Replace(good, "data:/data", "./x:/data", 1), ""},
		"nameless":       {strings.Replace(good, "- data:/data", "- /data", 1), ""},
		"foreign volume": {strings.Replace(good, "data: {}", "data: {external: true}", 1), "files"},
		"other name":     {strings.Replace(good, "data: {}", "data: {name: shop_data}", 1), "files"},
		"bind by driver": {strings.Replace(good, "data: {}", "data: {driver: local, driver_opts: {type: none, o: bind, device: /}}", 1), "files"},
		"foreign net":    {good + "networks:\n  default: {name: shop_default, external: true}\n", "network"},
		"no digest":      {strings.Replace(good, digest, "", 1), ""},
		"no version":     {strings.Replace(good, ":1.2@", "@", 1), ""},
		"build":          {strings.Replace(good, "image: example/wiki:1.2"+digest, "build: .", 1), ""},
		"no memory":      {strings.Replace(good, "    mem_limit: 128m\n", "", 1), ""},
		"no restart":     {strings.Replace(good, "    restart: unless-stopped\n", "", 1), ""},
		"unknown value":  {strings.Replace(good, "${NOVA_URL}", "${SOMETHING}", 1), ""},
		"slow check":     {strings.Replace(good, `test: ["CMD", "true"]`, `{test: ["CMD", "true"], start_period: 10m}`, 1), ""},
		"no page":        {strings.Replace(good, "  web:\n", "  other:\n", 1), ""},
		"profile":        {with("    profiles: [debug]"), ""},
		"no yaml":        {"a: [", ""},
		"empty":          {"", ""},
		"large":          {good + strings.Repeat("#", MaxFile), ""},
	} {
		_, err := e.Look(x.text)
		p, ok := err.(*Problem) //nolint:errorlint // the plain type
		if err == nil || !ok {
			t.Errorf("%s: %v", name, err)
		} else if p.Right != x.right {
			t.Errorf("%s: right %q, %v", name, p.Right, p)
		}
	}
}

func TestAPP01_ListIsChecked(t *testing.T) {
	make := func(change func(*Entry)) error {
		l, err := Built()
		if err != nil {
			t.Fatal(err)
		}
		l.Entries = l.Entries[:1]
		change(&l.Entries[0])
		return l.Check()
	}
	if err := make(func(*Entry) {}); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Entry){
		"identity":      func(e *Entry) { e.ID = "../x" },
		"purpose":       func(e *Entry) { e.Purpose = "the best notes" },
		"turned text":   func(e *Entry) { e.Name = "Me\u202emos" },
		"line in text":  func(e *Entry) { e.Name = "a\nb" },
		"icon":          func(e *Entry) { e.Icon = "https://x/y.svg" },
		"link":          func(e *Entry) { e.Home = "javascript:alert(1)" },
		"path":          func(e *Entry) { e.Account.Path = "//evil.example" },
		"account":       func(e *Entry) { e.Account = Account{Kind: Generated, User: "admin", Secret: "NOT_THERE", Text: "x"} },
		"known default": func(e *Entry) { e.Account.User = "admin" },
		"short secret":  func(e *Entry) { e.Secrets = []Secret{{"A_B", 4}} },
		"own variable":  func(e *Entry) { e.Secrets = []Secret{{"NOVA_URL", 40}} },
		"version":       func(e *Entry) { e.Versions[0].Version = "1/2" },
		"way":           func(e *Entry) { e.Versions[0].After = "0.1" },
		"twice":         func(e *Entry) { e.Versions = append(e.Versions, e.Versions[0]) },
		"file":          func(e *Entry) { e.Versions[0].Compose += "\n    privileged: true" },
		"right":         func(e *Entry) { e.Wants = []string{"everything"} },
	} {
		if make(change) == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestAPP03_T02_Way(t *testing.T) {
	e := Entry{Versions: []Version{{Version: "6.1", After: "5"}, {Version: "6.0", After: "5"}, {Version: "5", After: "4.2"}, {Version: "4.2"}, {Version: "4"}}}
	for _, x := range []struct{ from, to, want string }{{"5", "6.1", "6.1"}, {"4.2", "6.1", "5 6.1"}, {"4", "6.1", "4.2 5 6.1"}, {"6.0", "6.1", "6.1"}, {"6.1", "6.0", ""}, {"5", "7", ""}} {
		l, err := e.Way(x.from, x.to)
		if got := strings.Join(l, " "); got != x.want || (err == nil) != (x.want != "") {
			t.Errorf("%s to %s: %q %v", x.from, x.to, got, err)
		}
	}
	for _, x := range [][2]string{{"1.9", "1.10"}, {"v1.2", "1.3"}, {"2.0-rc1", "2.0-rc2"}, {"1.2", "1.2.1"}, {"26.9.0", "26.12.0"}} {
		if Compare(x[0], x[1]) >= 0 || Compare(x[1], x[0]) <= 0 {
			t.Errorf("%v", x)
		}
	}
}

func TestAPP03_T01_Merge(t *testing.T) {
	base := "a\nb\nc\nd\ne\n"
	for _, x := range []struct {
		mine, theirs, want string
		conflicts          int
	}{
		{base, "a\nB\nc\nd\ne\n", "a\nB\nc\nd\ne\n", 0},
		{"a\nb\nc\nd\nE\n", "a\nB\nc\nd\ne\n", "a\nB\nc\nd\nE\n", 0},
		{"a\nb\nx\nc\nd\ne\n", "a\nb\nc\nd\ne\nf\n", "a\nb\nx\nc\nd\ne\nf\n", 0},
		{"a\nc\nd\ne\n", "a\nb\nc\nD\ne\n", "a\nc\nD\ne\n", 0},
		{"a\nmine\nc\nd\ne\n", "a\ntheirs\nc\nd\ne\n", "a\ntheirs\nc\nd\ne\n", 1},
		{"a\nsame\nc\nd\ne\n", "a\nsame\nc\nd\nE\n", "a\nsame\nc\nd\nE\n", 0},
		{"", base + "f\n", base + "f\n", 1},
	} {
		got, c := Merge(base, x.mine, x.theirs)
		if got != x.want || len(c) != x.conflicts {
			t.Errorf("%q + %q = %q %+v", x.mine, x.theirs, got, c)
		}
	}
	_, c := Merge(base, "a\nmine\nc\nd\ne\n", "a\ntheirs\nc\nd\ne\n")
	if c[0].Line != 2 || c[0].Base[0] != "b" || c[0].Mine[0] != "mine" || c[0].Theirs[0] != "theirs" {
		t.Errorf("%+v", c)
	}
}
