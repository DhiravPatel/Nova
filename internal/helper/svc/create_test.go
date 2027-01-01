package svc

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/modules/svc/unitfile"
)

func good() Create {
	return Create{Name: "shop", Title: "Mails of the shop", Command: []string{"/bin/sh", "-c", "true"}, Kind: NewAccount, Restart: "on-failure", Protect: "basic", Attempts: 5}
}

// What a hostile Core could send. Nothing here touches systemd.
func TestCreateRefuses(t *testing.T) {
	base := good()
	if err := base.fits(); err != nil {
		t.Fatal(err)
	}
	d := t.TempDir()
	loose := filepath.Join(d, "program")
	if err := os.WriteFile(loose, []byte("#!/bin/sh\n"), 0o755); err != nil { //nolint:gosec // it has to be executable
		t.Fatal(err)
	}
	plain := filepath.Join(d, "text")
	if err := os.WriteFile(plain, nil, 0o644); err != nil { //nolint:gosec // a test
		t.Fatal(err)
	}
	for name, f := range map[string]func(*Create){
		"path in the name": func(c *Create) { c.Name = "../ssh" }, "dot": func(c *Create) { c.Name = "a.service" }, "instance": func(c *Create) { c.Name = "a@b" }, "no name": func(c *Create) { c.Name = "" },
		"capital": func(c *Create) { c.Name = "A" }, "long": func(c *Create) { c.Name = strings.Repeat("a", 41) }, "line in the title": func(c *Create) { c.Title = "x\nExecStart=/bin/sh" }, "return in the title": func(c *Create) { c.Title = "x\rUser=root" },
		"no command": func(c *Create) { c.Command = nil }, "relative": func(c *Create) { c.Command = []string{"sh"} }, "prefix": func(c *Create) { c.Command = []string{"+/bin/sh"} }, "way up": func(c *Create) { c.Command = []string{"/bin/../bin/sh"} },
		"line in a word": func(c *Create) { c.Command = []string{"/bin/sh", "a\nUser=root"} }, "missing": func(c *Create) { c.Command = []string{"/bin/none-such"} }, "folder": func(c *Create) { c.Command = []string{"/bin"} }, "not executable": func(c *Create) { c.Command = []string{plain} },
		"folder missing": func(c *Create) { c.Dir = "/none-such" }, "folder is a file": func(c *Create) { c.Dir = plain }, "folder with a line": func(c *Create) { c.Dir = d + "\nUser=root" },
		"kind": func(c *Create) { c.Kind = "" }, "root as a person": func(c *Create) { c.Kind, c.Account = OwnAccount, "root" }, "root as a system account": func(c *Create) { c.Kind, c.Account = SystemAccount, "root" }, "nobody knows": func(c *Create) { c.Kind, c.Account = OwnAccount, "none-such" },
		"number": func(c *Create) { c.Kind, c.Account = OwnAccount, "0" }, "account with a line": func(c *Create) { c.Kind, c.Account = OwnAccount, "x\nUser=root" }, "named new": func(c *Create) { c.Account = "kim" }, "nova": func(c *Create) { c.Kind, c.Account = SystemAccount, "nova-core" },
		"root without a reason": func(c *Create) { c.Kind = RootAccount }, "root, loose program": func(c *Create) { c.Kind, c.Reason, c.Command = RootAccount, "because of ports", []string{loose} },
		"root, loose script": func(c *Create) {
			c.Kind, c.Reason, c.Command = RootAccount, "because of ports", []string{"/bin/sh", loose}
		},
		"root, loose folder": func(c *Create) { c.Kind, c.Reason, c.Dir = RootAccount, "because of ports", d },
		"root, loader": func(c *Create) {
			c.Kind, c.Reason, c.Env = RootAccount, "because of ports", map[string]string{"LD_PRELOAD": "/tmp/x"}
		},
		"reason with a line": func(c *Create) { c.Kind, c.Reason = RootAccount, "because\nExecStartPre=/bin/sh" }, "restart": func(c *Create) { c.Restart = "sometimes" }, "protect": func(c *Create) { c.Protect = "none" }, "attempts": func(c *Create) { c.Attempts = 0 },
		"variable": func(c *Create) { c.Env = map[string]string{"A B": ""} }, "zero": func(c *Create) { c.Env = map[string]string{"A": "a\x00b"} }, "by": func(c *Create) { c.By = "x\n[Service]" }, "project": func(c *Create) { c.Project = "x\n[Service]" },
	} {
		c := good()
		f(&c)
		if err := c.fits(); err == nil {
			t.Errorf("%s was accepted", name)
		} else if strings.Contains(err.Error(), "secret") {
			t.Error(err)
		}
	}
}

func TestDefinitionIsWhatWasAsked(t *testing.T) {
	c := good()
	c.Command = []string{"/bin/sh", "-c", `echo "50% of $HOME" \ ; # x`, "", "a b"}
	c.Title, c.Dir, c.Env, c.Protect, c.By = "100% %n", "/srv/a b", map[string]string{"SECRET": "s3cret"}, "strict", "Kim %h"
	for _, v := range []int{249, 255} {
		text := c.Text(v)
		l, p := unitfile.Parse(text)
		if p != nil {
			t.Fatal(p)
		}
		m := unitfile.Merge([]unitfile.File{{Path: "x", Text: text}})
		if len(m) != len(l) || strings.Contains(text, "s3cret") || strings.Contains(text, "RestartSteps") != (v >= 254) {
			t.Fatal(text)
		}
		s, _ := unitfile.Value(m, "Service", "ExecStart")
		w, ok := unitfile.Words(s.Value)
		if !ok || len(w) != len(c.Command) {
			t.Fatal(s, w)
		}
		for i := range w {
			if x := strings.NewReplacer("$$", "$", "%%", "%").Replace(w[i]); x != c.Command[i] {
				t.Errorf("%q became %q", c.Command[i], x)
			}
		}
		if d, _ := unitfile.Value(m, "Unit", "Description"); d.Value != "100%% %%n" {
			t.Error(d)
		}
	}
	if e := string((&Create{Env: map[string]string{"B": "a\"b`c$d\\e\nf", "A": "1"}}).environment()); e != "A=\"1\"\nB=\"a\\\"b\\`c\\$d\\\\e\nf\"\n" {
		t.Errorf("%q", e)
	}
}

func TestSVC09_ClockText(t *testing.T) {
	yes := true
	for _, x := range []struct {
		in   Clock
		want string
	}{
		{Clock{Calendar: []string{"Mon..Fri  03:00"}}, "[Timer]\nOnCalendar=\nOnCalendar=Mon..Fri 03:00\n"}, {Clock{Every: 15, CatchUp: &yes}, "[Timer]\nOnCalendar=\nOnActiveSec=15min\nOnUnitActiveSec=15min\nPersistent=yes\n"},
		{Clock{AfterBoot: 5}, "[Timer]\nOnCalendar=\nOnBootSec=5min\n"}, {Clock{CatchUp: &yes}, "[Timer]\nPersistent=yes\n"}, {Clock{Reset: true}, ""},
	} {
		if s, err := x.in.Text(); err != nil || s != x.want {
			t.Errorf("%q %v", s, err)
		}
	}
	for _, c := range []Clock{{}, {Calendar: []string{"25:00"}}, {Calendar: []string{"03:00\nUnit=ssh.service"}}, {Calendar: []string{"daily"}, Every: 3}, {Every: -1}, {Every: mostMinutes + 1}, {Reset: true, Every: 1}, {AfterBoot: -5}} {
		if s, err := c.Text(); err == nil {
			t.Errorf("%+v gave %q", c, s)
		} else {
			t.Log(err)
		}
	}
}
