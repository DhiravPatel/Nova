package procs

import (
	"strings"
	"testing"
)

func TestMON03_StatWithHostileName(t *testing.T) {
	s, ok := parseStat([]byte("42 (a) R (b c) ) S 7 42 42 0 -1 4194560 1 2 3 4 11 22 0 0 20 5 3 0 9999 1000 77 0"))
	if !ok || s.name != "a) R (b c) " || s.state != 'S' || s.parent != 7 || s.ticks != 33 || s.nice != 5 || s.threads != 3 || s.start != 9999 || s.rss != 77 || s.kernel {
		t.Fatalf("%+v %v", s, ok)
	}
	for _, b := range []string{"", "1 (x", "1 (x)", ") 1 (", "1 (x) S 1 2"} {
		if _, ok := parseStat([]byte(b)); ok {
			t.Errorf("%q was accepted", b)
		}
	}
}

func TestMON03_Units(t *testing.T) {
	id := strings.Repeat("ab12", 16)
	for path, want := range map[string]string{
		"/system.slice/nginx.service":                         "service:nginx.service",
		"/system.slice/system-getty.slice/getty@tty1.service": "service:getty@tty1.service",
		`/system.slice/dev\x2dtool.service/inner`:             "service:dev-tool.service",
		"/system.slice/docker-" + id + ".scope":               "container:" + id,
		"/docker/" + id:                                       "container:" + id,
		"/user.slice/user-1000.slice/user@1000.service/user.slice/libpod-" + id + ".scope/x": "container:" + id,
		"/user.slice/user-1000.slice/session-3.scope":                                        "session:1000",
		"/user.slice/user-1000.slice/user@1000.service/init.scope":                           "session:1000",
		"/user.slice/user-1000.slice/user@1000.service/app.slice/bot.service":                "personal:1000:bot.service",
		"/user.slice/user-1000.slice/user@1000.service/app.slice/run-u1.scope":               "session:1000",
		"/init.scope":                   "system",
		"/":                             "system",
		"/nova.slice/nova-core.service": "nova",
	} {
		if u := UnitOf(path); u.ID != want {
			t.Errorf("%s: %+v, expected %s", path, u, want)
		}
	}
}

// A person's own program may call itself like a vital one; the group decides.
func TestMON04_T04_VitalFollowsFromTheGroup(t *testing.T) {
	// Shells run in the service of the account's worker, but are not NOVA's.
	const worker = `/system.slice/system-nova\x2dworker.slice/nova-worker@anna.service`
	if !Vital(904, false, "nova", UnitOf(worker)) || !Vital(905, false, "nova-keeper", UnitOf(worker)) || UnitOf(worker).ID != "nova" {
		t.Error("the worker can be ended")
	}
	for _, c := range []struct {
		id     int
		kernel bool
		group  string
		want   bool
	}{{1, false, "/init.scope", true}, {77, true, "/", true}, {903, false, worker, false}, {500, false, "/system.slice/ssh.service", true}, {501, false, "/system.slice/dbus.service", true},
		{900, false, "/system.slice/nginx.service", false}, {901, false, "/user.slice/user-1000.slice/session-3.scope", false}, {902, false, "/nova.slice/nova-web.service", true}} {
		if got := Vital(c.id, c.kernel, "bash", UnitOf(c.group)); got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
	}
}

func TestMON03_SecretsInStartLines(t *testing.T) {
	for in, want := range map[string]string{
		"mysql|-uroot|-phunter2|shop":                       "mysql -uroot -p••• shop",
		"/usr/bin/app|--password=hunter2|--port=80":         "/usr/bin/app --password=••• --port=80",
		"app|--api-key|hunter2|run":                         "app --api-key ••• run",
		"app|--token|-v":                                    "app --token -v",
		"env|DB_PASSWORD=hunter2|node|x.js":                 "env DB_PASSWORD=••• node x.js",
		"psql|postgres://shop:hunter2@db:5432/shop":         "psql postgres://shop:•••@db:5432/shop",
		"curl|-H|Authorization: Bearer hunter2hunter2":      "curl -H Authorization: •••",
		"curl|https://x.org/a?token=hunter2&b=1":            "curl https://x.org/a?token=•••&b=1",
		"sh|-c|export PASSWORD=hunter2; run --secret=abc x": "sh -c export PASSWORD=•••; run --secret=••• x",
		"deploy|ghp_hunter2hunter2hunter2hunter2":           "deploy •••",
		"nginx: worker process|":                            "nginx: worker process",
		"grep|pass|file":                                    "grep pass file",
		"a\nb|\x1b[31m":                                     "a b  [31m",
	} {
		if got := Line([]byte(strings.ReplaceAll(in, "|", "\x00"))); got != want {
			t.Errorf("%q\n got %q\nwant %q", in, got, want)
		}
	}
}

func TestMON03_Tree(t *testing.T) {
	all := []Program{{ID: 1}, {ID: 5, Parent: 1}, {ID: 6, Parent: 5}, {ID: 7, Parent: 6}, {ID: 8, Parent: 1}, {ID: 9, Parent: 5}}
	got := Tree(all, 5)
	if len(got) != 4 || got[0].ID != 5 || got[3].ID != 7 {
		t.Fatalf("%+v", got)
	}
	if Tree(all, 99) != nil {
		t.Fatal("a program that does not exist")
	}
}
