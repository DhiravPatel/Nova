package svc

import (
	"context"
	"os"
	"os/signal"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/worker/run/unit"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == "part" {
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

func TestSplit(t *testing.T) {
	d := t.TempDir()
	_ = os.WriteFile(filepath.Join(d, "run.sh"), []byte("#!/bin/sh\n"), 0o755) //nolint:gosec // it has to run
	_ = os.WriteFile(filepath.Join(d, "x.py"), nil, 0o644)                     //nolint:gosec // a test
	for text, want := range map[string][]string{
		"sh -c true":         {"/bin/sh", "-c", "true"},
		`./run.sh "a b" 'c'`: {d + "/run.sh", "a b", "c"},
		"sh '$HOME|x'":       {"/bin/sh", "$HOME|x"},
		"sh a > b":           {"/bin/sh", "-c", "exec sh a > b"},
		"PORT=3 sh":          {"/bin/sh", "-c", "PORT=3 sh"},
		"a && b":             {"/bin/sh", "-c", "a && b"},
		"sh $X":              {"/bin/sh", "-c", "exec sh $X"},
	} {
		w, err := Split(Line{Text: text, Dir: d})
		if err == nil && len(w.Command) > 0 && strings.HasSuffix(w.Command[0], "/sh") {
			w.Command[0] = "/bin/sh"
		}
		if err != nil || !reflect.DeepEqual(w.Command, want) {
			t.Errorf("%s: %q %v", text, w.Command, err)
		}
	}
	for _, text := range []string{"", "none-such-program x", "./x.py", "./none", "a\nb", "a\x00b"} {
		if w, err := Split(Line{Text: text, Dir: d}); err == nil {
			t.Errorf("%q gave %q", text, w.Command)
		}
	}
	if _, err := Split(Line{Text: "./run.sh"}); err == nil || !strings.Contains(err.Error(), "folder") {
		t.Error(err)
	}
}

func TestSVC05_Trial(t *testing.T) {
	self, _ := os.Executable()
	d := t.TempDir()
	m := &Module{Units: &unit.Units{Root: filepath.Join(d, "u"), Program: []string{self, "part"}, Plain: true, Memory: filepath.Join(d, "m")}, Long: 2 * time.Second}
	id := strings.Repeat("a", 24)
	try := func(line string) Tried {
		t.Helper()
		o, err := m.try(t.Context(), Trial{ID: id, Title: "x", Command: []string{"/bin/sh", "-c", line}, Dir: d, Env: map[string]string{"API_TOKEN": "planted-value", "A": "1"}})
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	if o := try(`echo "$A $HOME $SHLVL $NOVA_TEST $API_TOKEN"; exec sleep 30`); !o.Alive || o.Left || len(o.Lines) != 1 || strings.Contains(o.Lines[0], "planted") || !strings.HasPrefix(o.Lines[0], "1 /") {
		t.Errorf("%+v", o)
	}
	if o := try("echo no such table >&2; exit 3"); o.Alive || o.Left || o.Code != 3 || o.Lines[0] != "no such table" {
		t.Errorf("%+v", o)
	}
	if o := try("sleep 30 & exit 0"); runtime.GOOS == "linux" && (o.Alive || !o.Left) { // only there are descendants counted
		t.Errorf("%+v", o)
	}
	if o := try("true"); o.Alive || o.Left || o.Code != 0 {
		t.Errorf("%+v", o)
	}
	if len(m.Units.List("")) != 0 {
		t.Error("a trial left something behind")
	}
}
