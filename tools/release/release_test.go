package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// root moves to the folder of the project, where the tool is run.
func root(t *testing.T) {
	t.Helper()
	t.Chdir("../..")
}

// TestINS03_PlanIsMadeFromTheManifest: what the script announces and what the
// removal deletes cannot differ.
func TestINS03_PlanIsMadeFromTheManifest(t *testing.T) {
	root(t)
	want, err := planLines()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile("packaging/install.sh")
	if err != nil {
		t.Fatal(err)
	}
	_, s, _ := strings.Cut(string(b), "# plan from packaging/manifest.json\n")
	s, _, _ = strings.Cut(s, "# end of plan")
	if got := strings.ReplaceAll(strings.TrimSpace(s), "\n  ", "\n"); got != strings.Join(want, "\n") {
		t.Fatalf("packaging/install.sh shows\n%s\nbut the manifest says\n%s", got, strings.Join(want, "\n"))
	}
	if lines := strings.Split(strings.TrimSpace(string(b)), "\n"); lines[len(lines)-1] != `main "$@"` {
		t.Fatal("the last line has to be the only call, so that half a script does nothing")
	}
}

// TestAccountsAndUnitsMatchTheManifest compares the lists that systemd reads.
func TestAccountsAndUnitsMatchTheManifest(t *testing.T) {
	root(t)
	b, err := os.ReadFile("packaging/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	m := string(b)
	users, err := os.ReadFile("packaging/sysusers.conf")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for l := range strings.Lines(string(users)) {
		if f := strings.Fields(l); len(f) > 1 && f[0] == "u" {
			n++
			if !strings.Contains(m, `"name": "`+f[1]+`"`) {
				t.Errorf("the account %s is not in the manifest", f[1])
			}
		}
	}
	if n != strings.Count(m, `"purpose"`)-strings.Count(m, `"port"`) {
		t.Error("the manifest names accounts that are not created")
	}
	units, _ := filepath.Glob("packaging/systemd/*")
	stop, _ := os.ReadFile("packaging/scripts/stop.sh")
	for _, u := range units {
		b, _ := os.ReadFile(u)
		name := filepath.Base(u)
		if on := strings.Contains(string(b), "[Install]"); on != strings.Contains(m, `"`+name+`"`) {
			t.Errorf("%s: switched on by itself: %v, but the manifest differs", name, on)
		} else if on && !strings.Contains(string(stop), name) {
			t.Errorf("%s is not switched off by the removal", name)
		}
	}
}

func TestKeysStayOutsideOfTheProject(t *testing.T) {
	root(t)
	if err := outside("tools/release/x"); err == nil {
		t.Fatal("a key inside of the project is accepted")
	}
	if err := outside(t.TempDir()); err != nil {
		t.Fatal(err)
	}
}

// TestDevelopmentBuildIsRefused builds a tiny program in both ways.
func TestDevelopmentBuildIsRefused(t *testing.T) {
	d, files := t.TempDir(), t.TempDir()
	write := func(p, text string) {
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(files, "index.js"), `wish("iam.dev-sign-in")`)
	src := filepath.Join(d, "main.go")
	build := func(names string, args ...string) error {
		write(src, "package main\nfunc main() { println("+names+") }\n")
		out := filepath.Join(d, "p")
		if err := command([]string{"GO111MODULE=off"}, "go", append(append([]string{"build"}, args...), "-o", out, src)...); err != nil {
			t.Fatal(err)
		}
		return noDevelopment(out, files)
	}
	if err := build(`"iam.dev-sign-in"`); err != nil {
		t.Fatalf("the interface alone may name it: %v", err)
	}
	if err := build(`"iam.dev-confirm"`); err == nil {
		t.Fatal("a server with a development action passed")
	}
	if err := build(`"fine"`, "-tags", "novadev"); err == nil {
		t.Fatal("the tag was not seen")
	}
}
