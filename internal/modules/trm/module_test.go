package trm

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	worker "github.com/nova-desktop/nova/internal/worker/trm"
	"github.com/nova-desktop/nova/internal/worker/trm/keep"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "keeper" {
		if keep.Run(context.Background(), os.Stdin, os.Stdout) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	if os.Getenv("SHELL") == "" {
		os.Setenv("SHELL", "/bin/sh")
	}
	os.Exit(m.Run())
}

func kit(t *testing.T, dir string) *coretest.Kit {
	t.Helper()
	d, err := os.MkdirTemp("/tmp", "mt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	t.Setenv("NOVA_DEV_ROOT", d)
	return kitIn(t, dir)
}

func kitIn(t *testing.T, dir string) *coretest.Kit {
	k := coretest.NewIn(t, dir, Register)
	worker.Register(k.Worker)
	t.Cleanup(func() {
		var l ListOut
		b, err := k.As("Developer").Try("terminal.list", struct{}{}, "")
		if err == nil && json.Unmarshal(b, &l) == nil {
			for _, i := range l.Shells {
				_, _ = k.As("Developer").Try("terminal.end", EndIn{ID: i.ID, Name: "x"}, "x")
			}
		}
	})
	return k
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 400 {
		if ok() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("waited in vain for " + what)
}

func names(k *coretest.Kit) (out []string) {
	l, _, _ := k.Events.Since(context.Background(), 0, 500)
	for _, e := range l {
		out = append(out, e.Name)
	}
	return out
}

func count(k *coretest.Kit, name string) (n int) {
	for _, x := range names(k) {
		if x == name {
			n++
		}
	}
	return n
}

func TestTRM01_T01_T11_OpenAttachEnd(t *testing.T) {
	k := kit(t, t.TempDir())
	dev := k.As("Developer")
	var i keep.Info
	dev.Do("terminal.open", OpenIn{Shell: "/bin/sh", Folder: "/tmp", Cols: 80, Rows: 24}, "", &i)
	s := dev.Stream("terminal.attach", worker.AttachIn{ID: i.ID, Client: "c", Cols: 80, Rows: 24, Visible: true})
	_, _ = s.Write(append(binary.BigEndian.AppendUint64([]byte{0}, 0), "echo a secret w''ord; exit 5\n"...))
	var out strings.Builder
	var last keep.Info
	for {
		f, err := s.Recv()
		if err != nil {
			break
		}
		if f.Data[0] == keep.KBytes {
			out.Write(f.Data[9:])
		}
		var m keep.Message
		if f.Data[0] == keep.KJSON && json.Unmarshal(f.Data[1:], &m) == nil && m.Info != nil {
			last = *m.Info
		}
	}
	if !strings.Contains(out.String(), "a secret word") || last.State != keep.Ended || *last.ExitCode != 5 {
		t.Fatalf("%q %+v", out.String(), last)
	}
	until(t, "the event", func() bool { return count(k, "terminal.closed") == 1 })
	rows, err := k.Audit.Query(context.Background(), "ORDER BY seq")
	if err != nil {
		t.Fatal(err)
	}
	all, _ := json.Marshal(rows)
	if strings.Contains(string(all), "secret") || !strings.Contains(string(all), `"folder":"/`) || !strings.Contains(string(all), "terminal.ended") {
		t.Fatalf("%s", all)
	}
	time.Sleep(300 * time.Millisecond)
	if n := count(k, "terminal.closed"); n != 1 {
		t.Fatalf("%d events for one end", n)
	}
}

func TestTRM01_T08_Rights(t *testing.T) {
	k := kit(t, t.TempDir())
	op := k.As("Operator")
	for _, a := range []string{"terminal.open", "terminal.list", "terminal.choices"} {
		op.Refused(a, struct{}{}, "", "NO-PERMISSION")
	}
	var i keep.Info
	k.As("Developer").Do("terminal.open", OpenIn{Shell: "/bin/sh"}, "", &i)
	k.As("Owner").Refused("terminal.end", EndIn{ID: i.ID, Name: "sh"}, "sh", "NOT-FOUND")
	k.As("Developer").Refused("terminal.end", EndIn{ID: i.ID, Name: "sh"}, "", "CONFIRM")
}

func TestTRM06_T06_UnfittingValues(t *testing.T) {
	k := kit(t, t.TempDir())
	dev := k.As("Developer")
	ask, size := "sometimes", 40
	dev.Refused("terminal.setPrefs", Prefs{AskBeforePasting: &ask}, "", "INVALID")
	dev.Refused("terminal.setPrefs", Prefs{FontSize: &size}, "", "INVALID")
	ask, size = "always", 18
	yes := true
	dev.Do("terminal.setPrefs", Prefs{&ask, &yes, &size}, "", nil)
	var c ChoicesOut
	dev.Do("terminal.choices", struct{}{}, "", &c)
	if *c.Prefs.AskBeforePasting != "always" || !*c.Prefs.CopyOnSelect || *c.Prefs.FontSize != 18 || c.Limit != 32 || c.Home == "" {
		t.Fatalf("%+v", c)
	}
	for _, v := range []int{0, 721} {
		if _, err := k.Settings.Set(context.Background(), "x", "", setKeep, v); err == nil {
			t.Fatal("accepted", v)
		}
	}
	dev.Refused("terminal.open", OpenIn{Name: "a\x1b[31m"}, "", "INVALID")
}

// Ending a session detaches the shell and leaves its program running.
func TestTRM03_T01_SignOutDetaches(t *testing.T) {
	k := kit(t, t.TempDir())
	dev := k.As("Developer")
	var i keep.Info
	dev.Do("terminal.open", OpenIn{Shell: "/bin/sh"}, "", &i)
	s := dev.Stream("terminal.attach", worker.AttachIn{ID: i.ID, Client: "c", Visible: true})
	if _, err := s.Recv(); err != nil {
		t.Fatal(err)
	}
	dev.SignOut()
	for {
		if _, err := s.Recv(); err != nil {
			break
		}
	}
	until(t, "detached", func() bool { return count(k, "terminal.detached") == 1 })
	if count(k, "terminal.closed") != 0 {
		t.Fatal("the shell was ended")
	}
}

// Core is started again while a shell runs and still tells of its end.
func TestTRM03_T01_CoreRestart(t *testing.T) {
	dir := t.TempDir()
	k := kit(t, dir)
	var i keep.Info
	k.As("Developer").Do("terminal.open", OpenIn{Shell: "/bin/sh"}, "", &i)
	_ = k.Close()
	var id atomic.Value
	k2 := coretest.NewIn(t, dir, func(k *core.Kernel) error {
		k.On("terminal.closed", func(_ context.Context, e core.Event) { id.Store(e.Object.ID) })
		return Register(k)
	})
	worker.Register(k2.Worker)
	k2.As("Developer")
	m := &module{k: k2.Kernel, watched: map[string]bool{}}
	_ = m.resume(context.Background()) // the first attempt may have come before the test person existed
	if s, err := keep.ReadInfo(fmt.Sprintf("%s/state/shells/%s", os.Getenv("NOVA_DEV_ROOT"), i.ID)); err != nil {
		t.Fatal(err)
	} else if _, err := keep.Ask(context.Background(), s.Sock, keep.Request{Op: "end"}); err != nil {
		t.Fatal(err)
	}
	until(t, "the event", func() bool { return id.Load() == i.ID })
}

type fakeProjects struct{}

func (fakeProjects) ShellOf(c *core.Ctx, p string) (string, map[string]string, error) {
	return "/tmp", map[string]string{"SHOP": "42", "LD-BAD": "x"}, nil
}

func TestTRM01_T12_Project(t *testing.T) {
	k := kit(t, t.TempDir())
	k.Provide("prj.shell", fakeProjects{})
	dev := k.As("Developer")
	var i keep.Info
	dev.Do("terminal.open", OpenIn{Shell: "/bin/sh", Project: "p1"}, "", &i)
	if i.Project != "p1" || !strings.HasSuffix(i.Folder, "/tmp") {
		t.Fatalf("%+v", i)
	}
	s := dev.Stream("terminal.attach", worker.AttachIn{ID: i.ID, Client: "c", Visible: true})
	_, _ = s.Write(append(binary.BigEndian.AppendUint64([]byte{0}, 0), "echo =$SHOP=\n"...))
	readUntil(t, s, "=42=")
}

func readUntil(t *testing.T, s *rpc.Call, text string) {
	t.Helper()
	w := time.AfterFunc(20*time.Second, s.Close)
	defer w.Stop()
	var out strings.Builder
	for !strings.Contains(out.String(), text) {
		f, err := s.Recv()
		if err != nil {
			t.Fatalf("no %q in %q: %v", text, out.String(), err)
		}
		if f.Data != nil && f.Data[0] == keep.KBytes {
			out.Write(f.Data[9:])
		}
	}
}

func TestTRM02_CloseAndReturn(t *testing.T) {
	k := kit(t, t.TempDir())
	dev := k.As("Developer")
	var i keep.Info
	dev.Do("terminal.open", OpenIn{Shell: "/bin/sh"}, "", &i)
	dev.Do("terminal.close", IDIn{i.ID}, "", &i)
	if i.EndsAt == nil || time.Until(*i.EndsAt) < 9*time.Minute {
		t.Fatalf("%+v", i)
	}
	s := dev.Stream("terminal.attach", worker.AttachIn{ID: i.ID, Client: "c", Visible: true})
	if _, err := s.Recv(); err != nil {
		t.Fatal(err)
	}
	var l ListOut
	dev.Do("terminal.list", struct{}{}, "", &l)
	if len(l.Shells) != 1 || l.Shells[0].EndsAt != nil || l.Shells[0].Viewers != 1 {
		t.Fatalf("%+v", l)
	}
	dev.Do("terminal.rename", NameIn{i.ID, "build"}, "", &i)
	if i.Name != "build" {
		t.Fatalf("%+v", i)
	}
}

func TestTRM06_T10_Picture(t *testing.T) {
	k := kit(t, t.TempDir())
	dev := k.As("Developer")
	dir := t.TempDir()
	var i keep.Info
	dev.Do("terminal.open", OpenIn{Shell: "/bin/sh", Folder: safefs.Name(dir)}, "", &i)
	s := dev.Stream("terminal.picture", worker.PictureIn{ID: i.ID, Type: "image/png"})
	_, _ = s.Write([]byte("pixels"))
	_ = s.CloseSend()
	f, err := s.Recv()
	if err != nil {
		t.Fatal(err)
	}
	var o worker.PictureOut
	_ = json.Unmarshal(f.Message, &o)
	if b, err := os.ReadFile(string(o.Path)); err != nil || string(b) != "pixels" {
		t.Fatal(string(b), err)
	}
	until(t, "the event", func() bool { return count(k, "file.created") == 1 })
}

func TestTRM02_Arrangements(t *testing.T) {
	k := kit(t, t.TempDir())
	dev := k.As("Developer")
	leaf := func(f string) *Part { return &Part{Folder: safefs.Name(f)} }
	a := Arrangement{Name: "shop", Tabs: []Part{{Split: "right", Ratio: 0.5, A: leaf("/srv/a"), B: leaf("/srv/b\xff")}}}
	dev.Do("terminal.arrangement.save", a, "", nil)
	dev.Do("terminal.arrangement.save", a, "", nil) // again with the same name
	var l []Arrangement
	k.As("Owner").Do("terminal.arrangements", struct{}{}, "", &l)
	if len(l) != 0 {
		t.Fatal("seen by another person")
	}
	k.As("Owner").Refused("terminal.arrangement.remove", ArrangementIn{"shop"}, "", "NOT-FOUND")
	dev.Do("terminal.arrangements", struct{}{}, "", &l)
	if len(l) != 1 || l[0].Tabs[0].B.Folder != "/srv/b\xff" {
		t.Fatalf("%+v", l)
	}
	many := Part{}
	for range 16 {
		p := many
		many = Part{Split: "below", Ratio: 0.5, A: &p, B: &Part{}}
	}
	dev.Refused("terminal.arrangement.save", Arrangement{"many", []Part{many}}, "", "INVALID")
	dev.Refused("terminal.arrangement.save", Arrangement{"bad", []Part{{Split: "left", Ratio: 0.5, A: &Part{}, B: &Part{}}}}, "", "INVALID")
	var gone Arrangement
	dev.Do("terminal.arrangement.remove", ArrangementIn{"shop"}, "", &gone)
	dev.Do("terminal.arrangement.save", gone, "", nil)
	k.As("Operator").Refused("terminal.arrangements", struct{}{}, "", "NO-PERMISSION")
}
