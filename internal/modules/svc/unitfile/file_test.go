package unitfile

import (
	"math/rand/v2"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/modules/aut/when"
)

func TestSVC06_E1_Check(t *testing.T) {
	for _, x := range []struct{ text, want, allowed string }{
		{"[Unit]\nDescription=x\n\n[Service]\n# why\nRestart=always-on\n", `Line 6: "always-on" is not allowed here.`, "on-failure"},
		{"[Service]\nRestrat=always", `Line 2: "Restrat" is not a known setting in this section.`, "Perhaps Restart."},
		{"[Service]\nMemoryMax=lots", `Line 2: "lots" is not allowed here.`, "512M"},
		{"[Service]\nNice=40", `"40"`, "from -20 to 19"},
		{"Restart=always", "before the first section", "[Service]"},
		{"[Service]\nnonsense", "is not a setting", "equals sign"},
		{"[Timer]\nOnBootSec=1", `"[Timer]" is not used here`, "[Service]"},
		{"[Service]\nWorkingDirectory=srv/x", `"srv/x"`, "slash"},
		{"[Service]\nWorkingDirectory=/srv/../etc", `"/srv/../etc"`, "slash"},
		{"[Service]\nEnvironment=\"A=1", "", "quotation marks"},
		{"[Service]\nEnvironment=1A=2", `"1A"`, "NAME=value"},
		// What leads past the account, or reads files with full rights.
		{"[Service]\nEnvironmentFile=/etc/shadow", "is not changed by NOVA", "sudo"},
		{"[Service]\nLoadCredential=a:/etc/shadow", "is not changed by NOVA", "sudo"},
		{"[Service]\nAmbientCapabilities=CAP_SYS_ADMIN", "is not changed by NOVA", "sudo"},
		{"[Service]\nBindPaths=/etc:/tmp/x", "is not changed by NOVA", "sudo"},
		{"[Service]\nSupplementaryGroups=docker", "is not changed by NOVA", "sudo"},
		{"[Service]\nGroup=root", "is not changed by NOVA", "sudo"},
		{"[Unit]\nFailureAction=poweroff", "is not changed by NOVA", "sudo"},
		{"[Service]\nExecStart=+/bin/sh", `"+/bin/sh"`, "complete path"},
		{"[Service]\nExecStart=-+/bin/sh", `"-+/bin/sh"`, "complete path"},
		{"[Service]\nExecStart=!!/bin/sh", "is not allowed", "complete path"},
		{"[Service]\nUser=root", `"root" is not allowed here`, "never root"},
		{"[Service]\nDescription=\\\n[Service]", "cannot go on", ""},
		{"[Service]\nEnvironment=A=\\\\\nExecStart=+/bin/sh", "cannot go on", "one line"}, // two backslashes
		{"[Service]\nEnvironment=\\x4cD_PRELOAD=/x", "", "backslash"},
		{"[Service]\nEnvironment=L\"D_PRELOAD\"=/x", "", "NAME=value"},
		{"[Unit]\n\u00a0[Service]\nFailureAction=poweroff", "", ""},
		{"[Service]\nRestart=al\x00ways", "cannot be shown", ""},
	} {
		_, p := Check(x.text, Rules{Section: "Service", Account: func(n string) bool { return n == "kim" }})
		if p == nil || !strings.Contains(p.Error(), x.want) || !strings.Contains(p.Allowed, x.allowed) {
			t.Errorf("%q: %v", x.text, p)
		}
	}
	good := "[Unit]\nAfter=postgresql.service\n[Service]\nRestart=always\nRestartSec=5min 20s\nMemoryMax=infinity\nMemoryHigh=40%\nTasksMax=infinity\nLimitNOFILE=1024:4096\nEnvironment=\"A=1 2\" B=3\nExecStart=\nExecStart=/usr/bin/node /srv/x.js\nUser=kim\nCPUQuota=50%\nProtectSystem=strict\nUMask=0027\nSuccessExitStatus=143 SIGTERM\n"
	if _, p := Check(good, Rules{Section: "Service", Account: func(n string) bool { return n == "kim" }}); p != nil {
		t.Error(p, p.Allowed)
	}
	for _, x := range []string{"ExecStart=/bin/sh", "ExecStartPre=/bin/sh", "User=kim", "Environment=LD_PRELOAD=/tmp/x.so", `Environment=A=1 "PATH=/tmp"`, "Environment=NODE_OPTIONS=-r"} {
		if _, p := Check("[Service]\n"+x, Rules{Section: "Service", Root: true}); p == nil || !strings.Contains(p.Allowed, "sudo") {
			t.Errorf("%s: %v", x, p)
		}
	}
}

func TestSVC04_Merge(t *testing.T) {
	l := Merge([]File{
		{"/usr/lib/a.service", "[Unit]\nDescription=A\nAfter=x.service\n[Service]\nExecStart=/bin/a \\\n  one \\\n# no\n  two\nRestart=no\nEnvironment=A=1\n"},
		{"/etc/a.service.d/10.conf", "[Service]\nExecStart=\nExecStart=/bin/b\nRestart=always\n"},
		{"/etc/a.service.d/90-nova.conf", "[Service]\nEnvironment=B=2\nRestart=on-failure\n"},
	})
	if s, _ := Value(l, "Service", "Restart"); s.Value != "on-failure" || s.Path != "/etc/a.service.d/90-nova.conf" || s.N != 3 {
		t.Error(s)
	}
	if v := Values(l, "Service", "ExecStart"); len(v) != 1 || v[0] != "/bin/b" {
		t.Error(v)
	}
	if v := Values(l, "Service", "Environment"); len(v) != 2 {
		t.Error(v)
	}
	over := map[string]string{}
	for _, s := range l {
		if s.Over != "" {
			over[s.Key+"="+s.Value] = s.Over
		}
	}
	if over["ExecStart=/bin/a one two"] != "/etc/a.service.d/10.conf" || over["Restart=no"] != "/etc/a.service.d/10.conf" || over["Restart=always"] != "/etc/a.service.d/90-nova.conf" || len(over) != 3 {
		t.Error(over)
	}
	// Any empty time of a timer clears them all.
	l = Merge([]File{{"a", "[Timer]\nOnBootSec=1min\nOnUnitActiveSec=1h\n"}, {"b", "[Timer]\nOnCalendar=\nOnCalendar=daily\n"}})
	if len(Values(l, "Timer", "OnBootSec"))+len(Values(l, "Timer", "OnUnitActiveSec")) != 0 || len(Values(l, "Timer", "OnCalendar")) != 1 {
		t.Error(l)
	}
}

func TestQuoting(t *testing.T) {
	for _, s := range []string{"", "a", "a b", `a"b`, `a\b`, "50%", "$HOME", "${X}", "a;b", "'", "#x", `\`, "tab\tx"} {
		for _, f := range []func(string) string{Arg, Plain} {
			w, ok := Words(f(s))
			if len(w) != 1 || !ok {
				t.Fatalf("%q became %q", s, w)
			}
			got := strings.ReplaceAll(w[0], "%%", "%")
			if strings.Contains(f(s), "$$") {
				got = strings.ReplaceAll(got, "$$", "$")
			}
			if got != s {
				t.Errorf("%q became %q and then %q", s, f(s), got)
			}
		}
	}
}

func at(s string) time.Time { t, _ := time.ParseInLocation("2006-01-02 15:04:05", s, berlin); return t }

var berlin, _ = time.LoadLocation("Europe/Berlin")

func TestSVC09_Calendar(t *testing.T) {
	now := at("2026-03-28 12:00:00") // the night of the change to summer time follows
	for _, x := range []struct{ rule, next, classic string }{
		{"daily", "2026-03-29 00:00:00", "0 0 * * *"}, {"*-*-* 06,18:00", "2026-03-28 18:00:00", "0 6,18 * * *"}, {"Mon..Fri *-*-* 08:30:00", "2026-03-30 08:30:00", "30 8 * * 1,2,3,4,5"},
		{"*-*-* 00/6:00:00", "2026-03-28 18:00:00", "0 0,6,12,18 * * *"}, {"*:0/15", "2026-03-28 12:15:00", "0,15,30,45 * * * *"}, {"Sun *-*-* 03:10:00", "2026-03-29 03:10:00", "10 3 * * 0"},
		{"*-*~01 04:00:00", "2026-03-31 04:00:00", "0 4 L * *"}, {"2027-02-03", "2027-02-03 00:00:00", ""}, {"*-02-29 00:00:00", "2028-02-29 00:00:00", "0 0 29 2 *"}, {"weekly", "2026-03-30 00:00:00", "0 0 * * 1"},
		{"*-*-* 02:30:00", "2026-03-30 02:30:00", "30 2 * * *"}, {"Sat,Sun 12:00", "2026-03-29 12:00:00", "0 12 * * 0,6"}, {"2020-01-01 00:00:00", "", ""}, {"Mon *-*-1..7 00:00:00", "2026-04-06 00:00:00", ""},
		{"*-*-* 10:00:00 UTC", "2026-03-28 11:00:00+1", ""}, {"*-*-* 12:00:30", "2026-03-28 12:00:30", ""},
	} {
		c, err := ParseCalendar(x.rule)
		if err != nil {
			t.Error(x.rule, err)
			continue
		}
		got := c.Next(now, berlin)
		if x.rule == "*-*-* 10:00:00 UTC" {
			if got.UTC().Hour() != 10 || !got.After(now) {
				t.Error(got)
			}
			continue
		}
		if x.next == "" && !got.IsZero() || x.next != "" && !got.Equal(at(x.next)) {
			t.Error(x.rule, got)
		}
		if cl, ok := c.Classic(); ok != (x.classic != "") || cl != x.classic {
			t.Error(x.rule, cl)
		}
	}
	for _, s := range []string{"", "25:00", "24:00", "*-13-01", "Foo", "*-*-* 1:2:3:4", "12:60", "*-*-* 03:00 x", "5..1:00", "*/0:00", "Mon..Xxx 1:00", "1:00 /", "*-*-* ;rm", "99999999999999999999:00"} {
		if c, err := ParseCalendar(s); err == nil {
			t.Errorf("%q was read as %v", s, c)
		}
	}
	// Reading both notations gives the same moments.
	r := rand.New(rand.NewPCG(1, 2))
	pick := func(lo, hi int) string {
		if r.IntN(3) == 0 {
			return "*"
		}
		return strconv.Itoa(lo + r.IntN(hi-lo+1))
	}
	for range 3000 {
		rule := pick(0, 59) + " " + pick(0, 23) + " " + pick(1, 31) + " " + pick(1, 12) + " " + pick(0, 6)
		e, err := when.Classic(rule)
		if err != nil {
			continue
		}
		want := e.Next(now.Add(time.Hour*24*300), time.UTC)
		var got time.Time
		for _, l := range e.Calendar() {
			c, err := ParseCalendar(l)
			if err != nil {
				t.Fatal(rule, l, err)
			}
			if n := c.Next(now.Add(time.Hour*24*300), time.UTC); got.IsZero() || !n.IsZero() && n.Before(got) {
				got = n
			}
		}
		if !got.Equal(want) {
			t.Fatal(rule, e.Calendar(), got, want)
		}
	}
}

// The system's own reading is the measure.
func TestCalendarLikeSystemd(t *testing.T) {
	p, err := exec.LookPath("systemd-analyze")
	if err != nil {
		t.Skip("only where systemd is")
	}
	for _, rule := range []string{"daily", "Mon..Fri *-*-* 06,18:00:00", "*-*~03 04:00:00", "*-*-* 00/7:05/20:00", "Sat,Mon *-02,03-10..20 01:00:00", "2028/2-01-01 00:00:00", "quarterly", "*-*-31 23:59:59"} {
		out, err := exec.Command(p, "calendar", "--iterations=5", "--base-time=2026-03-28 12:00:00 UTC", rule).CombinedOutput()
		if err != nil {
			t.Fatal(err, string(out))
		}
		c, err := ParseCalendar(rule)
		if err != nil {
			t.Fatal(rule, err)
		}
		now := time.Date(2026, 3, 28, 12, 0, 0, 0, time.UTC)
		for range 5 {
			now = c.Next(now, time.Local)
			if s := now.Local().Format("2006-01-02 15:04:05"); !strings.Contains(string(out), s) {
				t.Errorf("%s: %s is not in\n%s", rule, s, out)
			}
		}
	}
}

func FuzzCheck(f *testing.F) {
	f.Add("[Service]\nRestart=always\\\n x\nEnvironment=\"A")
	f.Add("[Timer]\nOnCalendar=Mon..Fri *-*~1/2 1:2:3 UTC")
	f.Fuzz(func(t *testing.T, s string) {
		for _, sec := range []string{"Service", "Timer"} {
			l, p := Check(s, Rules{Section: sec, Root: true})
			for _, x := range l {
				if p == nil && (strings.HasPrefix(x.Key, "Exec") || strings.ContainsAny(x.Value, "\n\r\x00")) {
					t.Fatal(x)
				}
			}
		}
	})
}
