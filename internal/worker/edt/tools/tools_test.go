package tools

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/edt/guest"
	"github.com/nova-desktop/nova/internal/worker/edt/guest/enter"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 2 {
		switch os.Args[1] {
		case "part":
			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
			err := unit.Run(ctx, os.Args[2])
			stop()
			if err != nil {
				os.Exit(1)
			}
			os.Exit(0)
		case enter.Role:
			_, _ = os.Stderr.WriteString(enter.Run(os.Args[2:]).Error())
			os.Exit(1)
		}
	}
	os.Exit(m.Run())
}

func module(t testing.TB) *Module {
	exe, _ := os.Executable()
	d, _ := filepath.EvalSymlinks(t.TempDir())
	u := &unit.Units{Root: d, Program: []string{exe, "part"}, Plain: true}
	t.Cleanup(func() {
		for end := time.Now().Add(10 * time.Second); len(u.List("")) > 0 && time.Now().Before(end); {
			time.Sleep(20 * time.Millisecond)
		}
	})
	return &Module{House: &guest.House{Units: u, Program: []string{exe, enter.Role}, Free: true}, Git: Default().Git}
}

func folder(t testing.TB, files map[string]string) string {
	t.Helper()
	d, _ := filepath.EvalSymlinks(t.TempDir())
	for p, s := range files {
		_ = os.MkdirAll(filepath.Dir(filepath.Join(d, p)), 0o755)
		mode := os.FileMode(0o644)
		if strings.HasPrefix(s, "#!") {
			mode = 0o755
		}
		if err := os.WriteFile(filepath.Join(d, p), []byte(s), mode); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

// A stand-in for prettier: it removes spaces at the beginning of lines.
const shrink = "#!/bin/sh\n[ \"$1\" = --stdin-filepath ] || exit 9\nsed 's/^  *//'\n"

func TestEDT08_T01_WholeAndChangedLines(t *testing.T) {
	m := module(t)
	d := folder(t, map[string]string{"package.json": `{"devDependencies":{"prettier":"3"}}`, "node_modules/.bin/prettier": shrink, "src/a.js": "  one\n  two\n  three\n"})
	in := FormatIn{Dir: safefs.Name(d), Path: "src/a.js", Text: "  one\n  two\n  three\n"}
	out, err := m.Format(t.Context(), in)
	if err != nil || out.Tool != "prettier" || out.Text != "one\ntwo\nthree\n" || out.Range != "all" {
		t.Fatalf("%+v %v", out, err)
	}
	for _, a := range [][]string{{"init", "-q"}, {"add", "src"}, {"-c", "user.name=a", "-c", "user.email=a@b", "-c", "commit.gpgsign=false", "commit", "-qm", "x"}} {
		c := exec.Command(m.Git, a...)
		c.Dir = d
		if b, err := c.CombinedOutput(); err != nil {
			t.Skip(string(b))
		}
	}
	in.Text = "  one\n  TWO\n  three\n  four\n"
	out, err = m.Format(t.Context(), in)
	if err != nil || out.Text != "  one\nTWO\n  three\nfour\n" || out.Range != "changed" {
		t.Fatalf("%+v %v", out, err)
	}
	in.Range = "all"
	if out, err = m.Format(t.Context(), in); err != nil || out.Text != "one\nTWO\nthree\nfour\n" {
		t.Fatalf("%+v %v", out, err)
	}
	if b, _ := os.ReadFile(d + "/src/a.js"); string(b) != "  one\n  two\n  three\n" {
		t.Fatal("the formatter must not touch the file")
	}
}

func TestEDT08_T02_SyntaxError(t *testing.T) {
	m := module(t)
	d := folder(t, map[string]string{"package.json": `{"devDependencies":{"prettier":"3"}}`, "node_modules/.bin/prettier": "#!/bin/sh\ncat >/dev/null\necho '[error] a.js: SyntaxError: Unexpected token (12:3)' >&2\nexit 2\n"})
	_, err := m.Format(t.Context(), FormatIn{Dir: safefs.Name(d), Path: "a.js", Text: "{"})
	f := fault.From(err)
	if f.Code != "EDT-08-E1" || f.Message != "The file cannot be formatted, because line 12 is incomplete." || f.Data["line"] != 12 {
		t.Fatalf("%+v", f)
	}
	for said, want := range map[string]any{"/p/a.go:7:2: expected '}'": 7, "error: cannot format -: Cannot parse: 9:0: x": 9, "error: Failed to parse a.py:3:4: Expected": 3, "error: this file\n --> /x/a.rs:5:1": 5, "nothing": nil} {
		if got := fault.From(syntax(said)).Data["line"]; got != want {
			t.Errorf("%s: %v", said, got)
		}
	}
}

func TestEDT08_T03_TwoToolsAreAsked(t *testing.T) {
	m := module(t)
	files := map[string]string{"package.json": `{"devDependencies":{"prettier":"3","@biomejs/biome":"2"}}`, "node_modules/.bin/prettier": shrink, "node_modules/.bin/biome": "#!/bin/sh\necho biome\n"}
	d := folder(t, files)
	in := FormatIn{Dir: safefs.Name(d), Path: "a.js", Text: " a\n"}
	out, err := m.Format(t.Context(), in)
	if err != nil || !slices.Equal(out.Choices, []string{"prettier", "biome"}) || out.Text != " a\n" {
		t.Fatalf("%+v %v", out, err)
	}
	in.Tool = "prettier"
	if out, err = m.Format(t.Context(), in); err != nil || out.Text != "a\n" {
		t.Fatalf("%+v %v", out, err)
	}
	// The project file decides.
	_ = os.WriteFile(d+"/biome.json", []byte("{}"), 0o644)
	in.Tool = ""
	if out, err = m.Format(t.Context(), in); err != nil || out.Tool != "biome" {
		t.Fatalf("%+v %v", out, err)
	}
	in.Path = "a.txt"
	if out, err = m.Format(t.Context(), in); err != nil || out.Tool != "" || len(out.Choices) != 0 {
		t.Fatalf("no style for this file: %+v %v", out, err)
	}
}

func TestEDT07_T02_MissingChecker(t *testing.T) {
	m := module(t)
	d := folder(t, map[string]string{"package.json": `{"devDependencies":{"prettier":"3","eslint":"9"}}`, "eslint.config.js": ""})
	if _, err := m.Format(t.Context(), FormatIn{Dir: safefs.Name(d), Path: "a.js", Text: "a"}); fault.From(err).Code != "EDT-07-E1" {
		t.Fatal(err)
	}
	out, err := m.Check(t.Context(), CheckIn{Dir: safefs.Name(d), Path: "a.js"})
	if err != nil || !slices.Equal(out.Missing, []string{"eslint"}) {
		t.Fatalf("%+v %v", out, err)
	}
}

func TestEDT07_Checkers(t *testing.T) {
	m := module(t)
	d := folder(t, map[string]string{"web/eslint.config.js": "", "web/tsconfig.json": "{}", "ruff.toml": "", "web/a.js": "😀 x\r\ny==1\r\n", "b.py": ""})
	w := func(p, s string) {
		_ = os.MkdirAll(filepath.Dir(d+"/"+p), 0o755)
		_ = os.WriteFile(d+"/"+p, []byte(s), 0o755)
	}
	w("web/node_modules/.bin/eslint", "#!/bin/sh\npwd >&2\ncat <<'X'\n[{\"filePath\":\""+d+"/web/a.js\",\"messages\":[{\"ruleId\":\"eqeqeq\",\"severity\":2,\"message\":\"Use ===\",\"line\":2,\"column\":2,\"endLine\":2,\"endColumn\":4,\"fix\":{\"range\":[7,9],\"text\":\"===\"}},{\"ruleId\":null,\"severity\":1,\"message\":\"ignored\"}]},{\"filePath\":\"/etc/passwd\",\"messages\":[{\"ruleId\":\"x\",\"severity\":2,\"message\":\"m\",\"line\":1}]}]\nX\nexit 1\n")
	w("node_modules/.bin/ruff", "#!/bin/sh\necho '[{\"code\":\"F401\",\"filename\":\""+d+"/b.py\",\"message\":\"unused\",\"location\":{\"row\":1,\"column\":8},\"end_location\":{\"row\":1,\"column\":10},\"fix\":{\"applicability\":\"safe\",\"edits\":[{\"content\":\"\",\"location\":{\"row\":1,\"column\":1},\"end_location\":{\"row\":2,\"column\":1}}]}}]'\nexit 1\n")
	out, err := m.Check(t.Context(), CheckIn{Dir: safefs.Name(d), Path: "web/a.js"})
	if err != nil || len(out.Problems) != 1 || len(out.Failed) != 0 {
		t.Fatalf("%+v %v", out, err)
	}
	if q := out.Problems[0]; q.Path != "web/a.js" || q.Severity != "error" || q.Fix[0] != (Fix{1, 1, 1, 3, "==="}) {
		t.Fatalf("%+v", q)
	}
	out, err = m.Check(t.Context(), CheckIn{Dir: safefs.Name(d)})
	if err != nil || len(out.Problems) != 1 || out.Problems[0].Code != "F401" || out.Problems[0].Fix[0] != (Fix{0, 0, 1, 0, ""}) {
		t.Fatalf("%+v %v", out, err)
	}
	w("node_modules/.bin/ruff", "#!/bin/sh\necho 'bad settings' >&2\nexit 2\n")
	out, _ = m.Check(t.Context(), CheckIn{Dir: safefs.Name(d)})
	if len(out.Failed) != 1 || !strings.Contains(out.Failed[0].Said, "bad settings") {
		t.Fatalf("%+v", out)
	}
}

func TestEDT08_T05_HostileValues(t *testing.T) {
	m := module(t)
	d := folder(t, map[string]string{"package.json": `{"devDependencies":{"prettier":"3"}}`, "node_modules/.bin/prettier": shrink})
	for _, in := range []FormatIn{{Path: "../a.js"}, {Path: "/etc/a.js"}, {Path: "-x.js"}, {Path: ""}, {Path: "a\n.js"}, {Path: "a.js", Tool: "/bin/sh"}, {Path: "a.js", Range: "x"}, {Path: "a.js", Text: strings.Repeat("x", textMax+1)}} {
		in.Dir = safefs.Name(d)
		if _, err := m.Format(t.Context(), in); err == nil {
			t.Errorf("%.60v", in)
		}
	}
	if _, err := m.Format(t.Context(), FormatIn{Dir: "relative", Path: "a.js"}); err == nil {
		t.Error("relative folder")
	}
}

func TestDifferences(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for range 3000 {
		mk := func() []string {
			l := make([]string, r.IntN(12))
			for i := range l {
				l[i] = fmt.Sprint(r.IntN(4), "\n")
			}
			return l
		}
		a, b := mk(), mk()
		var out []string
		at, bt := 0, 0
		for _, h := range differences(a, b) {
			if h.a0 < at || h.b0-bt != h.a0-at {
				t.Fatal("wrong order", a, b, differences(a, b))
			}
			out = append(append(out, a[at:h.a0]...), b[h.b0:h.b1]...)
			at, bt = h.a1, h.b1
		}
		if out = append(out, a[at:]...); !slices.Equal(out, b) {
			t.Fatal(a, b, out)
		}
	}
	if s := onlyChanged("a\n b\nc\n", "a\n b\n c\n", "a\nb\nc\n"); s != "a\n b\nc\n" {
		t.Error(s)
	}
}
