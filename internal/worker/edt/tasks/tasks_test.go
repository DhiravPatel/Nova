package tasks

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/edt/trouble"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "part" {
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
		err := unit.Run(ctx, os.Args[2])
		stop()
		if err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func folder(t testing.TB, files map[string]string) safefs.Name {
	t.Helper()
	d, _ := filepath.EvalSymlinks(t.TempDir())
	for p, s := range files {
		_ = os.MkdirAll(filepath.Dir(filepath.Join(d, p)), 0o755)
		if err := os.WriteFile(filepath.Join(d, p), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return safefs.Name(d)
}

func TestEDT18_FindsTasksOfProjects(t *testing.T) {
	d := folder(t, map[string]string{
		"package.json":            `{"scripts":{"dev":"vite","test":"vitest run","we'ird x":"a","-x":"no","build:all":"tsc -b"}}`,
		"pnpm-lock.yaml":          "",
		"api/package.json":        `{"scripts":{"start":"node a.js"}}`,
		"node_modules/x/Makefile": "no:\n",
		"Makefile":                "X := 1\n.PHONY: all\n## Make everything\nall: a.o\n\techo\nclean: ## Remove it\na.o: a.c\n%.o: x\n",
		"justfile":                "set shell := [\"x\"]\n# Ship it\ndeploy env='a':\n  x\nneeds arg:\n  x\n_hidden:\n  x\n",
		"Taskfile.yml":            "version: 3\nvars:\n  A: 1\ntasks:\n  lint:\n    cmds: [x]\n  secret:\n    internal: true\n  db:up:\n    cmds: [x]\n",
		"pyproject.toml":          "[tool.poe.tasks]\nserve = \"uvicorn app:x\"\n[tool.poe.tasks.long]\ncmd = \"x\"\n[tool.pytest.ini_options]\n",
		"uv.lock":                 "",
		"py/manage.py":            "",
		"php/composer.json":       `{"scripts":{"post-install-cmd":"x","cs":["a","b"]}}`,
		"rs/Cargo.toml":           "",
		"go/go.mod":               "module x",
		"deno/deno.jsonc":         "{ // tasks\n\"tasks\": {\"go\": {\"command\": \"deno run a.ts\"},},}",
		".vscode/tasks.json":      `{"tasks":[{"label":"Deploy docs","type":"shell","command":"make","args":["docs","a b"],"options":{"cwd":"${workspaceFolder}/web"}},{"label":"bad","command":"x ${input:y}"},{"label":"out","command":"x","options":{"cwd":"../.."}}]}`,
	})
	out, err := Find(t.Context(), d)
	if err != nil || out.Partial {
		t.Fatal(err, out.Partial)
	}
	got := map[string]Task{}
	for _, x := range out.Tasks {
		got[x.Dir+"|"+x.From+"|"+x.Name] = x
	}
	for k, w := range map[string]string{
		"|package.json|dev": "pnpm run dev start true", "|package.json|test": "pnpm run test test false", "|package.json|we'ird x": `pnpm run 'we'\''ird x' other false`,
		"|package.json|build:all": "pnpm run build:all build false", "api|package.json|start": "pnpm run start start false",
		"|Makefile|all": "make all build false", "|Makefile|clean": "make clean other false", "|justfile|deploy": "just deploy other false",
		"|Taskfile.yml|lint": "task lint check false", "|Taskfile.yml|db:up": "task db:up other false", "|pyproject.toml|serve": "uv run poe serve start true",
		"|pyproject.toml|long": "uv run poe long other false", "|pytest|test": "uv run python -m pytest test false", "py|manage.py|runserver": "python manage.py runserver start true",
		"php|composer.json|cs": "composer run-script cs other false", "rs|Cargo.toml|test": "cargo test test false", "go|go.mod|vet": "go vet ./... check false",
		"deno|deno.jsonc|go": "deno task go other false", "web|.vscode/tasks.json|Deploy docs": "make docs 'a b' other false",
	} {
		x, ok := got[k]
		if s := fmt.Sprintf("%s %s %v", x.Command, x.Group, x.Server); !ok || s != w {
			t.Errorf("%s: %q, want %q", k, s, w)
		}
	}
	if got["|Makefile|all"].Does != "Make everything" || got["|Makefile|clean"].Does != "Remove it" || got["|justfile|deploy"].Does != "Ship it" {
		t.Error("the remarks are missing")
	}
	for k := range got {
		for _, bad := range []string{"-x", "a.o", "needs", "_hidden", "secret", "post-", "|bad", "|out", "node_modules", "set"} {
			if strings.Contains(k, bad) {
				t.Error("unexpected", k)
			}
		}
	}
}

func module(t testing.TB) *Module {
	exe, _ := os.Executable()
	d, _ := filepath.EvalSymlinks(t.TempDir())
	return &Module{Units: &unit.Units{Root: d, Program: []string{exe, "part"}, Plain: true}, Home: d}
}

var ref = Ref{"abcdefgh", "0123456789ab"}

func follow(t testing.TB, m *Module, in FollowIn) (lines string, problems []trouble.Problem, last State, all []News) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	err := m.Follow(ctx, in, func(n News) error {
		all = append(all, n)
		for _, l := range n.Lines {
			if l.S != "n" {
				lines += l.T + "\n"
			}
		}
		problems = append(problems, n.Problems...)
		if n.State != nil {
			last = *n.State
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return lines, problems, last, all
}

func TestEDT18_T01_RunsAndFindsProblems(t *testing.T) {
	d := folder(t, map[string]string{".env": "TOKEN=topsecret123\n", "sub/a": ""})
	m := module(t)
	_, err := m.Start(t.Context(), StartIn{Ref: ref, Dir: d, Sub: "sub", Name: "test", Command: `pwd; printf '\033[31ma.go:3:1: undefined: x\033[0m\n' >&2; echo $TOKEN; echo http://localhost:4321/; exit 2`})
	if err != nil {
		t.Fatal(err)
	}
	lines, problems, last, all := follow(t, m, FollowIn{Ref: ref, Dir: d, Sub: "sub"})
	if !strings.Contains(lines, string(d)+"/sub\n") || strings.Contains(lines, "topsecret") || strings.Contains(lines, "\x1b") {
		t.Error(lines)
	}
	if len(problems) != 1 || problems[0].Path != "sub/a.go" || problems[0].Line != 3 {
		t.Errorf("%+v", problems)
	}
	if last.Running() || last.Code != 2 || last.Reason != unit.ByCrash || last.Name != "test" {
		t.Errorf("%+v", last)
	}
	serves := 0
	for _, n := range all {
		serves = max(serves, n.Serves)
	}
	if serves != 4321 {
		t.Error("the address was not noticed")
	}
	// Who comes back later sees the same problems and only the new lines.
	lines, problems, _, _ = follow(t, m, FollowIn{Ref: ref, Dir: d, Sub: "sub", After: 1 << 40})
	if lines != "" || len(problems) != 1 {
		t.Error(lines, problems)
	}
	l, err := m.States(ref.Project)
	if err != nil || len(l) != 1 || l[0].Task != ref.Task {
		t.Error(l, err)
	}
}

func TestEDT18_T04_EndlessTaskIsStopped(t *testing.T) {
	d := folder(t, nil)
	m := module(t)
	in := StartIn{Ref: ref, Dir: d, Name: "dev", Command: "sleep 60"}
	if s, err := m.Start(t.Context(), in); err != nil || !s.Running() {
		t.Fatal(s, err)
	}
	if _, err := m.Start(t.Context(), in); fault.From(err).Code != "EDT-TASK-RUNS" {
		t.Fatal(err)
	}
	time.AfterFunc(300*time.Millisecond, func() { _, _ = m.Stop(context.Background(), ref) })
	_, _, last, _ := follow(t, m, FollowIn{Ref: ref, Dir: d})
	if last.Running() || last.Reason != unit.ByStop {
		t.Fatalf("%+v", last)
	}
}

func TestEDT18_T06_HostileValues(t *testing.T) {
	d := folder(t, map[string]string{"a": ""})
	m := module(t)
	good := StartIn{Ref: ref, Dir: d, Name: "x", Command: "true"}
	for name, change := range map[string]func(*StartIn){
		"project": func(in *StartIn) { in.Project = "../../x" }, "task": func(in *StartIn) { in.Task = "0123456789AB" }, "empty": func(in *StartIn) { in.Command = " " },
		"lines": func(in *StartIn) { in.Command = "a\nb" }, "zero": func(in *StartIn) { in.Command = "a\x00" }, "sub": func(in *StartIn) { in.Sub = "../x" }, "abs": func(in *StartIn) { in.Sub = "/etc" },
		"none": func(in *StartIn) { in.Sub = "nothing" }, "dir": func(in *StartIn) { in.Dir = "relative" }, "name": func(in *StartIn) { in.Name = strings.Repeat("x", 301) },
	} {
		in := good
		change(&in)
		if _, err := m.Start(t.Context(), in); err == nil {
			t.Error(name)
		}
	}
	if l, err := m.States("x-"); err == nil || l == nil {
		t.Error(l, err)
	}
}

func TestEDT18_T05_PortIsTaken(t *testing.T) {
	for l, want := range map[string]int{"Error: listen EADDRINUSE: address already in use :::3000": 3000, "Error: listen EADDRINUSE: address already in use 127.0.0.1:8080": 8080, "Port 5173 is in use, trying another one...": 5173, "listening on port 3000": 0, "OSError: [Errno 98] Address already in use": 0, "listen tcp :8081: bind: address already in use": 8081} {
		if got := wanted(l); got != want {
			t.Errorf("%s: %d", l, got)
		}
	}
}

func TestEDT18_RepeatOnChanges(t *testing.T) {
	d := folder(t, map[string]string{"a.go": "1", "node_modules/x.js": "1", "coverage/x": "1"})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	time.AfterFunc(200*time.Millisecond, func() {
		_ = os.WriteFile(string(d)+"/node_modules/x.js", []byte("22"), 0o644)
		_ = os.WriteFile(string(d)+"/coverage/x", []byte("22"), 0o644)
	})
	time.AfterFunc(500*time.Millisecond, func() { _ = os.WriteFile(string(d)+"/a.go", []byte("22"), 0o644) })
	enough := errors.New("enough")
	got := safefs.Name("")
	if err := Changes(ctx, d, 50*time.Millisecond, func(p safefs.Name) error { got = p; return enough }); !errors.Is(err, enough) || got != "a.go" {
		t.Fatal(got, err)
	}
}

// Only Linux tells which program listens.
func TestEDT18_T04_ServerIsRecognisedByItsPort(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("needs /proc")
	}
	m := module(t)
	m.Units.Plain = os.Getuid() == 0
	d := folder(t, nil)
	if _, err := m.Start(t.Context(), StartIn{Ref: ref, Dir: d, Name: "web", Command: "python3 -m http.server 18734 --bind 127.0.0.1 & wait"}); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = m.Stop(context.Background(), ref) }()
	for end := time.Now().Add(15 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if s := m.state(ref); len(s.Ports) == 1 && s.Ports[0] == 18734 {
			return
		} else if time.Now().After(end) {
			t.Fatalf("%+v", s)
		}
	}
}
