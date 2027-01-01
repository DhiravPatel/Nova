package relocate

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func write(t testing.TB, p, text string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

func TestText(t *testing.T) {
	m := mover{from: "/b/app", to: "/new"}
	for in, want := range map[string]string{
		"/b/app": "/new", "x=/b/app/bin:/b/app": "x=/new/bin:/new", "/b/apple /b/app-2 /b/app.old": "/b/apple /b/app-2 /b/app.old",
		"/x/b/app": "/x/b/app", `"file:///b/app/x"`: `"file:///new/x"`, "'/b/app'": "'/new'", "nothing": "nothing",
	} {
		if got := string(m.text([]byte(in))); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

func TestShebang(t *testing.T) {
	short := mover{from: "/b/app", to: "/new"}
	long := mover{from: "/b/app", to: "/" + strings.Repeat("n", 130)}
	for _, c := range []struct {
		m        mover
		in, want string
	}{
		{short, "#!/b/app/.venv/bin/python -E\nimport x\n#/b/app", "#!/new/.venv/bin/python -E\nimport x\n#/b/app"},
		{short, "#!/usr/bin/env python\n/b/app", "#!/usr/bin/env python\n/b/app"},
		{short, "\x7fELF/b/app", "\x7fELF/b/app"},
		{short, "#!/bin/sh\n'''exec' \"/b/app/bin/python\" \"$0\" \"$@\"\n' '''\nx", "#!/bin/sh\n'''exec' \"/new/bin/python\" \"$0\" \"$@\"\n' '''\nx"},
		{long, "#!/b/app/bin/python\nx", "#!/bin/sh\n'''exec' \"" + long.to + "/bin/python\" \"$0\" \"$@\"\n' '''\nx"},
	} {
		if got := string(c.m.shebang([]byte(c.in))); got != c.want {
			t.Errorf("%q: %q", c.in, got)
		}
	}
}

func TestRelocateStaysInside(t *testing.T) {
	top := t.TempDir()
	dir, out := filepath.Join(top, "in"), filepath.Join(top, "out")
	write(t, out+"/victim", "#!/b/app/x\n", 0o755)
	write(t, out+"/lib/python3.12/site-packages/a.pth", "/b/app\n", 0o644)
	write(t, dir+"/v/pyvenv.cfg", "home = /b/rt/bin\nversion = 3.12.1\n", 0o644)
	write(t, dir+"/v/bin/run", "#!/b/app/v/bin/python\n", 0o755)
	for _, l := range [][2]string{{out + "/victim", dir + "/v/bin/evil"}, {out + "/lib", dir + "/v/lib"}, {"python3", dir + "/v/bin/python"}} {
		if err := os.Symlink(l[0], l[1]); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := Relocate(dir, "/b/app", "/new/app"); err != nil {
			t.Fatal(err)
		}
		if err := Relocate(dir, "/b/rt", "/new/rt"); err != nil {
			t.Fatal(err)
		}
	}
	for p, want := range map[string]string{
		out + "/victim": "#!/b/app/x\n", out + "/lib/python3.12/site-packages/a.pth": "/b/app\n",
		dir + "/v/bin/run": "#!/new/app/v/bin/python\n", dir + "/v/pyvenv.cfg": "home = /new/rt/bin\nversion = 3.12.1\n",
	} {
		if b, _ := os.ReadFile(p); string(b) != want {
			t.Errorf("%s: %q", p, b)
		}
	}
	for n, want := range map[string]string{"python3": "/new/rt/bin/python3", "python3.12": "/new/rt/bin/python3", "python": "python3"} {
		if got, _ := os.Readlink(dir + "/v/bin/" + n); got != want {
			t.Errorf("%s leads to %q", n, got)
		}
	}
	if st, _ := os.Stat(dir + "/v/bin/run"); st.Mode().Perm() != 0o755 {
		t.Error(st.Mode())
	}
	for _, bad := range []string{"relative", "/", "/a b", "/a'b", "/a\nb", "/a$b"} {
		if Relocate(dir, "/b/app", bad) == nil {
			t.Errorf("%q passed", bad)
		}
	}
}

// TestRealPython moves a real environment, as the Builder and the worker do.
func TestRealPython(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no Python here")
	}
	top, _ := filepath.EvalSymlinks(t.TempDir())
	one, two := filepath.Join(top, "one"), filepath.Join(top, "two")
	write(t, one+"/pkg.py", "print('module runs')\n", 0o644)
	if b, err := exec.Command(py, "-I", "-m", "venv", one+"/.venv").CombinedOutput(); err != nil {
		t.Skipf("no venv here: %s", b)
	}
	run := func(name string, args ...string) string {
		t.Helper()
		b, err := exec.Command(name, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", name, err, b)
		}
		return strings.TrimSpace(string(b))
	}
	site := run(one+"/.venv/bin/python", "-c", "import sysconfig;print(sysconfig.get_path('purelib'))")
	write(t, site+"/own.pth", one+"\n", 0o644)
	home := run(one+"/.venv/bin/python", "-c", "import sys;print(sys._home or sys.base_prefix+'/bin')")
	link, err := os.Readlink(one + "/.venv/bin/python3")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.IsAbs(link) { // the archive leaves it out
		home = filepath.Dir(link)
		_ = os.Remove(one + "/.venv/bin/python3")
	}
	if err := os.Rename(one, two); err != nil {
		t.Fatal(err)
	}
	if err := Relocate(two, one, two); err != nil {
		t.Fatal(err)
	}
	if err := Relocate(two, home, home); err != nil {
		t.Fatal(err)
	}
	if got := run(two+"/.venv/bin/python3", "-c", "import sys;print(sys.prefix)"); got != two+"/.venv" {
		t.Error(got)
	}
	if got := run(two+"/.venv/bin/python3", "-m", "pkg"); got != "module runs" {
		t.Error(got)
	}
	if got := run("/bin/sh", "-c", ". "+two+"/.venv/bin/activate && command -v python3"); got != two+"/.venv/bin/python3" {
		t.Error(got)
	}
	if got := run(two+"/.venv/bin/pip", "--version"); !strings.Contains(got, two+"/.venv/") {
		t.Error(got)
	}
	b, _ := exec.Command("grep", "-rIl", one, two+"/.venv/bin", two+"/.venv/pyvenv.cfg").Output()
	if len(b) > 0 {
		t.Errorf("the old place is still named in\n%s", b)
	}
}
