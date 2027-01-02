package svc

import (
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/svc/unitfile"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
	"github.com/nova-desktop/nova/internal/redact"
)

func TestSVC06_FormIntoText(t *testing.T) {
	text := "# mine\n[Service]\nMemoryMax=100M\nEnvironment=A=b\n"
	for _, x := range []struct {
		text string
		set  map[string]string
		want string
	}{
		{"", map[string]string{"Restart": "always"}, "[Service]\nRestart=always\n"},
		{text, map[string]string{"MemoryMax": "200M"}, "# mine\n[Service]\nEnvironment=A=b\nMemoryMax=200M\n"},
		{text, map[string]string{"MemoryMax": ""}, "# mine\n[Service]\nEnvironment=A=b\n"},
		{text, map[string]string{"StartLimitBurst": "4"}, text + "\n[Unit]\nStartLimitBurst=4\n"},
		{"[Service]\nMemoryMax=100M\n", map[string]string{"MemoryMax": ""}, ""},
	} {
		got, err := With(x.text, x.set)
		if err != nil || got != x.want {
			t.Errorf("%v: %q, %v", x.set, got, err)
		}
		if _, p := unitfile.Check(got, unitfile.Rules{Section: "Service"}); p != nil {
			t.Error(p)
		}
	}
	for k, v := range map[string]string{"ExecStart": "/bin/sh", "MemoryMax": "much", "Restart": "on\nExecStart=/bin/sh", "Nice": "-99"} {
		if got, err := With("", map[string]string{k: v}); err == nil {
			t.Errorf("%s=%s became %q", k, v, got)
		}
	}
}

func TestSVC06_DifferenceHidesValues(t *testing.T) {
	d := strings.Join(difference("[Service]\nNice=1\n", "[Service]\nNice=2\nEnvironment=DB_PASSWORD=hunter2secret\n"), "|")
	if d != "- Nice=1|+ Nice=2|+ Environment=DB_PASSWORD=…" {
		t.Error(d)
	}
	// A new value is a change, every name on a line counts, and no value shows,
	// however it is quoted.
	for _, x := range []struct{ before, after, want string }{
		{"Environment=DB_PASSWORD=hunter2old", "Environment=DB_PASSWORD=hunter2new", "- Environment=DB_PASSWORD=…|+ Environment=DB_PASSWORD=…"},
		{"Environment=A=hunter2a", "Environment=A=hunter2a \"B=hunter2 with space\" 'C=hunter2c'", "+ Environment=B=…|+ Environment=C=…"},
		{"Environment=A=hunter2a \\\n  B=hunter2b", "Environment=", "- Environment=A=…|- Environment=B=…|+ Environment="},
		{"Environment=A=hunter2a", "Environment=A=hunter2a", ""},
	} {
		if d := strings.Join(difference("[Service]\n"+x.before+"\n", "[Service]\n"+x.after+"\n"), "|"); d != x.want {
			t.Errorf("%s: %s", x.after, d)
		}
	}
	if d := strings.Join(difference("", "[Service]\nExecStart=/opt/x --password=hunter2secret\n"), "|"); strings.Contains(d, "hunter2") {
		t.Error(d)
	}
}

func TestSVC04_SecretsAreCovered(t *testing.T) {
	got := cover(redact.New(nil), "[Service]\nEnvironment=\"API_TOKEN=abc123\" MODE=fast\nExecStart=/bin/x\n")
	if strings.Contains(got, "abc123") || !strings.Contains(got, "MODE=fast") || !strings.Contains(got, "API_TOKEN=[hidden]") {
		t.Error(got)
	}
}

// SVC07-T: known causes are recognised, also in the order that matters.
func TestSVC07_Causes(t *testing.T) {
	for _, x := range []struct {
		u     units.Unit
		lines []string
		id    string
		says  string
	}{
		{units.Unit{ExitCode: 1}, []string{"start", "Error: listen EADDRINUSE: address already in use :::3000"}, "port", "3000"},
		{units.Unit{ExitCode: 1}, []string{"nginx: [emerg] bind() to 0.0.0.0:80 failed (98: Address already in use)"}, "port", "80"},
		{units.Unit{ExitCode: 1}, []string{"open /etc/app/conf.yml: no such file or directory"}, "missing", "/etc/app/conf.yml"},
		{units.Unit{ExitCode: 1}, []string{"EACCES: permission denied, open '/var/log/app/x.log'"}, "right", "/var/log/app/x.log"},
		{units.Unit{ExitCode: 1}, []string{"connect ECONNREFUSED 127.0.0.1:5432"}, "other", "did not answer"},
		{units.Unit{ExitCode: 1}, []string{"write: no space left on device"}, "disk", "full"},
		{units.Unit{ExitCode: 9, ExitSignal: true, Result: "oom-kill"}, nil, "memory", "memory"},
		{units.Unit{ExitCode: 203}, []string{"address already in use"}, "missing", "not found"},
		{units.Unit{ExitCode: 217}, nil, "missing", "account"},
		{units.Unit{ExitCode: 11, ExitSignal: true}, nil, "crash", "crashed"},
		{units.Unit{Result: "dependency"}, nil, "other", "needs"},
		{units.Unit{ExitCode: 3}, []string{"bye"}, "unknown", "code 3"},
	} {
		c := diagnose(&x.u, x.lines)
		if c.ID != x.id || !strings.Contains(c.Text, x.says) || c.Next == "" {
			t.Errorf("%v: %+v", x.lines, c)
		}
	}
}

func TestSVC07_OneBehindMany(t *testing.T) {
	at := time.Now()
	l := map[string]*units.Unit{
		"db.service":  {Name: "db.service", Ended: at},
		"app.service": {Name: "app.service", Ended: at.Add(time.Second), Requires: []string{"db.service"}, Result: "dependency"},
		"web.service": {Name: "web.service", Ended: at.Add(2 * time.Second), Requires: []string{"app.service"}, Result: "dependency"},
		"own.service": {Name: "own.service", Ended: at},
		"x.service":   {Name: "x.service", Ended: at, BindsTo: []string{"y.service"}},
		"y.service":   {Name: "y.service", Ended: at, BindsTo: []string{"x.service"}},
	}
	r := roots(l)
	if r["app.service"] != "db.service" || r["web.service"] != "db.service" || r["own.service"] != "" || r["db.service"] != "" {
		t.Error(r)
	}
	if r["x.service"] != "" && r["y.service"] != "" {
		t.Error("two services that need each other have both disappeared", r)
	}
}

func TestSVC09_Times(t *testing.T) {
	for s, want := range map[string]string{"every day at 3:00": "*-*-* 03:00:00", "0 3 * * 1": "Mon *-*-* 03:00:00", "Mon..Fri 05:30": "", "monthly": ""} {
		l, err := rules(s)
		if err != nil || len(l) != 1 || want != "" && l[0] != want {
			t.Errorf("%s: %v %v", s, l, err)
			continue
		}
		if len(upcoming(l, 5)) != 5 {
			t.Error(s, "has no five runs")
		}
	}
	_, err := rules("25:00")
	if f := fault.From(err); f == nil || f.Code != "SVC-09-E1" || f.Message != "“25:00” is not a time." || !strings.Contains(f.Next, "every day at 3:00") {
		t.Errorf("%+v", f)
	}
	if _, err := rules("@reboot"); err == nil {
		t.Error("the start of the server is not a time")
	}
	l := []Timer{{Unit: "fstrim.timer", Name: "fstrim", On: true, Next: []string{"2027-01-02T03:00:00Z"}}, {Unit: "my-backup.timer", Name: "my-backup", On: true, Next: []string{"2027-01-02T03:10:00Z"}}, {Unit: "small.timer", Name: "small", On: true, Next: []string{"2027-01-02T03:10:00Z"}}}
	markNear(l)
	if len(l[0].Near) != 1 || len(l[1].Near) != 1 || len(l[2].Near) != 0 {
		t.Errorf("%+v", l)
	}
}

func TestSVC05_Words(t *testing.T) {
	for want, x := range map[string]struct {
		command []string
		dir     string
	}{"shop": {[]string{"/usr/bin/node", "server.js"}, "/home/kim/shop"}, "my-worker": {[]string{"/usr/bin/python3", "/home/kim/My Worker.py"}, ""}, "caddy": {[]string{"/usr/bin/caddy", "run"}, ""}, "gunicorn": {[]string{"/bin/sh", "-c", "exec gunicorn app:app | cat"}, "/srv/x"}} {
		if got := named(x.command, x.dir); got != want {
			t.Errorf("%v: %s", x.command, got)
		}
	}
	if f := detached([]string{"/usr/sbin/nginx"}); f.Code != "SVC-05-E2" || !strings.Contains(f.Next, "daemon off;") {
		t.Errorf("%+v", f)
	}
	if f := detached([]string{"/opt/own"}); !strings.Contains(f.Next, "foreground") {
		t.Errorf("%+v", f)
	}
	for _, w := range []string{"a b", "it's", `say "x"`, `back\slash's`, "plain", ""} {
		if l, closed := unitfile.Words(quote(w)); !closed || len(l) != 1 || l[0] != w {
			t.Errorf("%q came back as %q", w, l)
		}
	}
}
