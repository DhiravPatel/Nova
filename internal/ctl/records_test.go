package ctl

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/bkp"
	"github.com/nova-desktop/nova/internal/modules/bkp/copies"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/setup"
)

type console struct {
	t        *testing.T
	d        paths.Dirs
	out, bad bytes.Buffer
}

func (c *console) run(in string, args ...string) int {
	c.out.Reset()
	c.bad.Reset()
	return run(&Env{Context: context.Background(), Dirs: c.d, Version: "test", In: strings.NewReader(in), Out: &c.out, ErrOut: &c.bad}, append([]string{"records"}, args...))
}

func (c *console) kernel() *core.Kernel {
	c.t.Helper()
	k, err := core.New(c.t.Context(), core.Options{Dirs: c.d, Key: make([]byte, 64)})
	if err == nil {
		err = bkp.Register(k)
	}
	if err == nil {
		err = k.Setting(core.SettingDef{Key: "mon.measuring-interval", Kind: core.Int, Default: 5, Min: 1, Max: 60})
	}
	if err != nil {
		c.t.Fatal(err)
	}
	return k
}

// The whole way on the console while Core cannot start.
func TestBKP14_T08_RestoreOnTheConsole(t *testing.T) {
	c := &console{t: t, d: paths.Dev(t.TempDir())}
	if err := setup.Run(c.d); err != nil {
		t.Fatal(err)
	}
	old := recordsWork
	defer func() { recordsWork = old }()
	tried := 0
	recordsWork = func(e *Env, in io.Reader, args ...string) ([]byte, error) {
		var out bytes.Buffer
		err := copies.Work(e, c.d, args, in, &out, func(context.Context, string) error { tried++; return nil })
		return out.Bytes(), err
	}
	if n := c.run("", "list"); n != 0 || !strings.Contains(c.out.String(), "no copies yet") {
		t.Fatal(n, c.out.String(), c.bad.String())
	}
	if n := c.run("", "restore"); n != 1 || !strings.Contains(c.bad.String(), "no sound copy") {
		t.Fatal(n, c.bad.String())
	}
	k := c.kernel()
	copier, _ := core.Use[bkp.Copier](k, "bkp.records")
	if err := copies.MarkKey(t.Context(), k.Records, c.d); err != nil {
		t.Fatal(err)
	}
	var made []copies.Copy
	for range 2 {
		x, err := copier.CopyRecords(t.Context(), copies.Nightly)
		if err != nil {
			t.Fatal(err)
		}
		made = append(made, x)
	}
	_ = k.Audit.System(t.Context(), "x.later", "BKP-14", core.Object{}, nil)
	_ = k.Close()

	// The newest copy is damaged as well: the one before is taken.
	if err := os.Truncate(filepath.Join(copies.Dir(c.d), made[1].Name), 9000); err != nil {
		t.Fatal(err)
	}
	if n := c.run("", "check"); n != 1 || !strings.Contains(c.bad.String(), "is damaged") {
		t.Fatal(n, c.bad.String())
	}
	if n := c.run("no\n", "restore"); n != 0 || !strings.Contains(c.out.String(), "Nothing was changed") || !strings.Contains(c.out.String(), "does not have: 1.") {
		t.Fatal(n, c.out.String(), c.bad.String())
	}
	if err := os.WriteFile(c.d.Records(), []byte("rubbish"), 0o600); err != nil {
		t.Fatal(err)
	}
	if n := c.run("restore\n", "restore"); n != 0 || !strings.Contains(c.out.String(), "damaged or missing") || !strings.Contains(c.bad.String(), made[1].Name) || tried != 2 {
		t.Fatal(n, c.out.String(), c.bad.String(), tried)
	}
	t.Log(c.out.String())
	name := regexp.MustCompile(`copies/(set-aside-\S+)`).FindStringSubmatch(c.out.String())
	if name == nil {
		t.Fatal("the way back is not said")
	}
	if b, _ := os.ReadFile(filepath.Join(copies.Dir(c.d), name[1], "records.db")); string(b) != "rubbish" {
		t.Fatal("the damaged file is gone")
	}
	_ = c.kernel().Close()
	if n := c.run("", "list"); n != 0 || strings.Count(c.out.String(), "--copy ") != 3 {
		t.Fatal(c.out.String())
	}
	// Rubbish does not come back.
	if n := c.run("restore\n", "restore", "--copy", name[1]); n != 1 || !strings.Contains(c.bad.String(), "nothing was changed") {
		t.Fatal(n, c.bad.String())
	}
	// A file from another place, with another key.
	other := filepath.Join(t.TempDir(), "brought.db")
	b, _ := os.ReadFile(filepath.Join(copies.Dir(c.d), made[0].Name))
	_ = os.WriteFile(other, b, 0o600)
	_ = os.WriteFile(c.d.MasterKey(), make([]byte, 32), 0o600)
	if n := c.run("restore\n", "restore", "--file", other); n != 0 || !strings.Contains(c.out.String(), "different master key") {
		t.Fatal(n, c.out.String(), c.bad.String())
	}
	for _, a := range [][]string{{}, {"fly"}, {"restore", "--copy", "a", "--file", "b"}, {"list", "more"}} {
		if n := c.run("", a...); n != 2 {
			t.Error(a, n)
		}
	}
	if os.Geteuid() != 0 {
		c.d.Dev = false
		if n := c.run("", "restore", "--yes"); n != 1 || !strings.Contains(c.bad.String(), "ROOT-ONLY") {
			t.Fatal(n, c.bad.String())
		}
	}
}
