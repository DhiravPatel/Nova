package svc

import (
	"os"
	"testing"
)

func TestRunningPrograms(t *testing.T) {
	t.Setenv("SHOP_SECRET", "planted-value")
	p, env, ok := read(os.Getpid())
	_ = env
	if !ok || p.Dir == "" || len(p.Command) == 0 {
		t.Fatal(p, ok)
	}
	if _, err := take(Take{Pid: p.Pid, Began: "1", Vars: []string{"HOME"}}); err == nil {
		t.Error("another program with the same number was read")
	}
	if o, err := take(Take{Pid: p.Pid, Began: p.Began, Vars: []string{"PATH"}}); err != nil || len(o.Env) > 1 {
		t.Error(o, err)
	}
	if o, err := take(Take{Pid: 1, Began: "1"}); err == nil {
		t.Error(o)
	}
	if _, err := programs(); err != nil {
		t.Error(err)
	}
}
