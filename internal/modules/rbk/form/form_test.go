package form

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var hostile = []string{
	"plain", "two words", "it's", `a"b`, "$(touch HIT)", "`touch HIT`", "; touch HIT", "&& touch HIT", "| touch HIT", "> HIT", "$HOME", "${HOME}", "*", "?", "[a-z]", "{a,b}", "a!b", "!!", "!1",
	`\`, `\\`, `a\`, `\'`, `'\''; touch HIT; '`, `'"'"'`, `"; touch HIT; "`, `'; touch HIT #`, `\'; touch HIT #`, `\\'; touch HIT #`, "#x", "a#b", "~", "~root", "=ls", "a=b", "%1", "^a^b", "(x)", "a&", "<(touch HIT)",
	"''", "'''", `''\''`, `$'\x41'`, `a''b`, "ünïcödé 漢字 🙂", " lead", "trail ", "   ", "{{other}}", "$(", "a;b", "x[$(touch HIT)]", "-$(x", "é'é\\é",
}

func shells(t *testing.T) (out [][]string) {
	t.Helper()
	for _, s := range [][]string{{"/bin/sh", "-c"}, {"/bin/bash", "-c"}, {"/bin/bash", "-O", "histexpand", "-c"}, {"/usr/bin/zsh", "-c"}, {"/bin/zsh", "-c"}, {"/bin/zsh", "-o", "rcquotes", "-o", "extendedglob", "-c"}, {"/usr/bin/fish", "--no-config", "-c"}, {"/bin/dash", "-c"}} {
		if _, err := os.Stat(s[0]); err == nil {
			if exec.Command(s[0], append(s[1:], "true")...).Run() == nil {
				out = append(out, s)
			}
		}
	}
	return out
}

// Whatever a value contains, every shell hands exactly this text to the
// program, and nothing else happens (RBK-R2).
func TestRBK02_Hostile(t *testing.T) {
	d := t.TempDir()
	show := "show"
	type form struct {
		command string
		want    func(v string) string
	}
	forms := []form{
		{show + " {{x}}", func(v string) string { return "<" + v + ">" }},
		{show + " --name={{x}} end", func(v string) string { return "<--name=" + v + "><end>" }},
		{show + " -- {{x}}", func(v string) string { return "<--><" + v + ">" }},
		{show + " a{{x}}b.c", func(v string) string { return "<a" + v + "b.c>" }},
		{show + ` "quoted "{{x}}" text"`, func(v string) string { return "<quoted " + v + " text>" }},
		{show + " {{x}} {{x}}; true && " + show + " {{x}}", func(v string) string { return "<" + v + "><" + v + "><" + v + ">" }},
	}
	list := []Blank{{Name: "x", Kind: Text}}
	all := shells(t)
	if len(all) == 0 {
		t.Skip("no shells")
	}
	var lines, want []string
	for _, f := range forms {
		for _, v := range hostile {
			o, err := Fill(f.command, list, map[string]string{"x": v})
			if err != nil {
				if v[0] == '-' {
					continue
				}
				t.Fatalf("%q with %q: %v", f.command, v, err)
			}
			lines, want = append(lines, o.Line+"; printf '\\n'"), append(want, f.want(v))
		}
	}
	for _, s := range all {
		define := "show() { for a in \"$@\"; do printf '<%s>' \"$a\"; done; }\n"
		if strings.HasSuffix(s[0], "fish") {
			define = "function show; for a in $argv; printf '<%s>' \"$a\"; end; end\n"
		}
		c := exec.Command(s[0], append(s[1:len(s):len(s)], define+strings.Join(lines, "\n"))...)
		c.Dir = d
		c.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + d, "LC_ALL=C.UTF-8"}
		out, err := c.Output()
		got := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
		if err != nil || len(got) != len(want) {
			t.Errorf("%v: %v, %d lines of %d", s, err, len(got), len(want))
			continue
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("%v: %s\n got %q\nwant %q", s, lines[i], got[i], want[i])
			}
		}
	}
	if _, err := os.Stat(filepath.Join(d, "HIT")); err == nil {
		t.Fatal("a value became a command")
	}
}

// An interactive bash also has history expansion; the line is typed there.
func TestRBK02_Interactive(t *testing.T) {
	d := t.TempDir()
	text, want := "echo first\n", ""
	for _, v := range hostile {
		o, err := Fill("echo {{x}} >> out", []Blank{{Name: "x", Kind: Text}}, map[string]string{"x": v})
		if err == nil {
			text, want = text+o.Line+"\n", want+v+"\n"
		}
	}
	c := exec.Command("/bin/bash", "--norc", "--noprofile", "-i")
	c.Dir, c.Stdin = d, strings.NewReader(text+"exit\n")
	c.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + d, "LC_ALL=C.UTF-8", "HISTFILE="}
	_ = c.Run()
	if b, _ := os.ReadFile(d + "/out"); string(b) != want {
		t.Errorf("%q\nwant %q", b, want)
	}
	if _, err := os.Stat(d + "/HIT"); err == nil {
		t.Fatal("a value became a command")
	}
}

func TestRBK02_T05_Values(t *testing.T) {
	try := func(command, kind, v string, options ...string) error {
		_, err := Fill(command, []Blank{{Name: "x", Kind: kind, Options: options}}, map[string]string{"x": v})
		return err
	}
	for _, x := range []struct {
		command, kind, v string
		ok               bool
	}{
		{"ls {{x}}", Text, "a\nb", false}, {"ls {{x}}", Text, "a\rb", false}, {"ls {{x}}", Text, "a\x1b[2J", false}, {"ls {{x}}", Text, "a\x00b", false}, {"ls {{x}}", Text, "a\u202eb", false},
		{"ls {{x}}", Text, "a\u200bb", false}, {"ls {{x}}", Text, "a\u2028b", false}, {"ls {{x}}", Text, "a\xffb", false}, {"ls {{x}}", Text, "\x85", false}, {"ls {{x}}", Text, "", false}, {"ls {{x}}", Text, strings.Repeat("a", most+1), false},
		{"ls {{x}}", Text, "-rf", false}, {"ls --a={{x}}", Text, "-rf", true}, {"ls -- {{x}}", Text, "-rf", true}, {"kill {{x}}", Number, "-1", false}, {"head --lines={{x}}", Number, "-1", true},
		{"ls {{x}}", Number, "1;2", false}, {"ls {{x}}", Number, "12.5", true}, {"ls {{x}}", File, "-rf", true}, {"ls {{x}}", File, "~/a", false}, {"cat < {{x}}", File, "/dev/tcp/1.2.3.4/5", false},
		{"cat < {{x}}", File, "/dev/./tcp/1.2.3.4/5", false}, {"docker logs {{x}}", Container, "a b", false}, {"docker logs {{x}}", Container, "web-1", true}, {"systemctl status {{x}}", Service, "-H", false}, {"systemctl status {{x}}", Service, "a@b.service", true},
		{"ls {{x}}", Service, "$(id)", false},
	} {
		if err := try(x.command, x.kind, x.v); (err == nil) != x.ok {
			t.Errorf("%s %s %q: %v", x.command, x.kind, x.v, err)
		}
	}
	if try("ls {{x}}", Choice, "c", "a", "b") == nil || try("ls {{x}}", Choice, "b", "a", "b") != nil {
		t.Error("choice")
	}
	if _, err := Fill("ls {{x}}", []Blank{{Name: "x", Kind: Text}}, map[string]string{"x": "a", "y": "b"}); err == nil {
		t.Error("a value for no blank")
	}
	o, err := Fill("curl -H \"X: \"{{key}}", []Blank{{Name: "key", Kind: Secret}}, map[string]string{"key": "s3cret'x"})
	if err != nil || strings.Contains(o.Line, "s3cret") || o.Line != `curl -H "X: ""$NOVA_IN_KEY"` || o.Env["NOVA_IN_KEY"] != "s3cret'x" {
		t.Errorf("%+v %v", o, err)
	}
	o, _ = Fill("ls {{x}}", []Blank{{Name: "x", Kind: Text}}, map[string]string{"x": "it's"})
	if len(o.Quotes) != 1 || len(o.Special) != 0 {
		t.Errorf("%+v", o)
	}
}

// Places in which no form of quoting would be safe.
func TestRBK02_Places(t *testing.T) {
	kind := func(k string) []Blank { return []Blank{{Name: "x", Kind: k}} }
	for _, c := range []string{
		`echo "{{x}}"`, `echo '{{x}}'`, "echo `ls {{x}}`", "echo ${a:-{{x}}}", "echo ${{x}}", "echo $((1+{{x}}))", "((a={{x}}))", `echo \{{x}}`, "echo $'{{x}}'", `echo $"{{x}}"`,
		"{{x}}", "{{x}} a", "a; {{x}}", "a | {{x}}", "a && {{x}}", "$({{x}})", "FOO=1 {{x}}", "if {{x}}; then a; fi", "! {{x}}", "a $(b; {{x}})", "( {{x}} )", "sudo {{x}}", "sudo -n {{x}}", "sudo -u {{x}} ls", "env A=1 {{x}}", "timeout 5 {{x}}", "sudo -u ana {{x}}", "flock /tmp/l {{x}}", "sudo env {{x}}", "sudo nice -n 5 {{x}}",
		"eval {{x}}", "sh -c {{x}}", "bash -c 'a' {{x}}", "/bin/bash -c {{x}}", "sudo sh -c {{x}}", "ssh host {{x}}", "su - ana -c {{x}}", "docker exec web sh -c {{x}}", "[[ {{x}} -eq 1 ]]", "[ {{x}} -eq 1 ]", "let a={{x}}", "declare {{x}}", "trap {{x}} EXIT", "xargs {{x}}", "find . -exec sh -c {{x}} +",
		"perl {{x}}", "make {{x}}", "sed {{x}} file", "awk {{x}}", "psql -c {{x}}", "scp a host:{{x}}", "watch {{x}}", "echo a # {{x}}", "cat << {{x}}", "echo {{x}}{{x}}", "echo {{x}}(a)", "echo 'a'{{x}}", "echo {{x}}'a'", "echo > {{x}}", "echo 2> {{x}}",
		"echo {{x}} 'open", `echo {{x}} "open`, "echo {{x}} $(open", "echo {{x}} )", "echo {{y}}", "echo {{x}}\nls", "echo {{x}}\u202e",
	} {
		if err := Check(c, kind(Text)); err == nil {
			t.Errorf("accepted: %s", c)
		}
	}
	for _, c := range []string{"echo {{x}}", "a | grep {{x}} | wc -l", `echo "a $(grep {{x}} f) b"`, "FOO={{x}} ls", "sudo ls {{x}}", "sudo -n ls {{x}}", "sudo -u ana ls {{x}}", "timeout 5 ls {{x}}", "flock /tmp/l ls {{x}}", "git commit -m {{x}}", "for i in 1 2; do echo {{x}}; done", "echo a 2>&1 | grep -v {{x}}", "find . -name {{x}}", "docker exec web ls {{x}}", "echo a#b {{x}}"} {
		if err := Check(c, kind(Text)); err != nil {
			t.Errorf("refused: %s: %v", c, err)
		}
	}
	for c, k := range map[string]string{"sed -n 1,5p {{x}}": File, "awk '{print $1}' {{x}}": File, "echo a > {{x}}": File, "ssh -p {{x}} host": Number, "sudo sh -c 'ls' {{x}}": Number, "scp {{x}} host:": File} {
		if err := Check(c, kind(k)); err != nil {
			t.Errorf("refused: %s: %v", c, err)
		}
	}
	for c, k := range map[string]string{"bash {{x}}": File, "perl -n a {{x}}": File, "scp a host:{{x}}": File} {
		if err := Check(c, kind(k)); err == nil {
			t.Errorf("accepted: %s", c)
		}
	}
	if Check("echo a", kind(Text)) == nil || Check("echo {{x}}", nil) == nil {
		t.Error("blanks and command do not fit together")
	}
	for _, b := range []Blank{{Name: "X", Kind: Text}, {Name: "x", Kind: "other"}, {Name: "x", Kind: Choice}, {Name: "x", Kind: Secret, Default: "a"}, {Name: "x", Kind: Number, Default: "a"}} {
		if Check("echo {{x}}", []Blank{b}) == nil {
			t.Errorf("accepted: %+v", b)
		}
	}
}

func FuzzFill(f *testing.F) {
	for _, v := range hostile {
		f.Add("echo {{x}}", v)
	}
	f.Fuzz(func(t *testing.T, command, v string) {
		o, err := Fill(command, []Blank{{Name: "x", Kind: Text}}, map[string]string{"x": v})
		if err == nil && !Visible(o.Line) {
			t.Fatalf("%q", o.Line)
		}
	})
}
