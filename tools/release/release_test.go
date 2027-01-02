package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/install"
	"github.com/nova-desktop/nova/internal/modules/app/shelf"
	"github.com/nova-desktop/nova/internal/updater"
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
	var lists install.Manifest
	if err := json.Unmarshal(b, &lists); err != nil {
		t.Fatal(err)
	}
	units, _ := filepath.Glob("packaging/systemd/*")
	stop, _ := os.ReadFile("packaging/scripts/stop.sh")
	for _, u := range units {
		b, _ := os.ReadFile(u)
		name := filepath.Base(u)
		// A unit that can be switched on is either switched on by the
		// installation or by a choice of a person, and the manifest says which.
		always, chosen := slices.Contains(lists.Units, name), slices.Contains(lists.Chosen, name)
		if always && chosen {
			t.Errorf("%s is switched on by the installation and by a choice", name)
		}
		if on := strings.Contains(string(b), "[Install]"); on != (always || chosen) {
			t.Errorf("%s: can be switched on: %v, but the manifest differs", name, on)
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

// The list of the App store is signed as a server accepts it.
func TestAPP01_StoreListIsSigned(t *testing.T) {
	dir := t.TempDir()
	if err := keygen([]string{"-out", dir}); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "store.json")
	if err := sign([]string{"-kind", "store", "-key", filepath.Join(dir, "notices.key"), "-in", "../../internal/modules/app/shelf", "-out", out}); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(out)
	pub, _ := os.ReadFile(filepath.Join(dir, "notices.pub"))
	key, err := updater.ParseKey(string(pub))
	if err != nil {
		t.Fatal(err)
	}
	var l shelf.List
	if err := updater.OpenStore(raw, key, &l); err != nil || l.Check() != nil || len(l.Entries) == 0 {
		t.Fatalf("%v %v %d", err, l.Check(), len(l.Entries))
	}
}
