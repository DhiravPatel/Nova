package core_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
)

type target struct {
	Name string `json:"name"`
}

func (t target) Object() core.Object { return core.Object{Kind: "thing", ID: t.Name, Name: t.Name} }

func sample(ran *atomic.Int32) func(*core.Kernel) error {
	return func(k *core.Kernel) error {
		do := func(c *core.Ctx, in target) (string, error) {
			ran.Add(1)
			c.Note("fact", 7)
			if in.Name == "bad" {
				return "", fault.Spec("FIL-08-E1")
			}
			return "did " + in.Name, nil
		}
		core.Handle(k, core.Action{Name: "t.view", Feature: "FIL-01"}, do)
		core.Handle(k, core.Action{Name: "t.change", Feature: "FIL-08"}, do)
		core.Handle(k, core.Action{Name: "t.disrupt", Feature: "FIL-08", Risk: core.Disrupt}, do)
		core.Handle(k, core.Action{Name: "t.destroy", Feature: "FIL-09"}, do)
		core.Handle(k, core.Action{Name: "t.critical", Feature: "FIL-09", Risk: core.Critical}, do)
		core.Handle(k, core.Action{Name: "t.local", Feature: "INS-05", Permission: core.Local, Risk: core.Change}, do)
		core.Handle(k, core.Action{Name: "t.worker", Feature: "FIL-08"}, func(c *core.Ctx, in target) (string, error) {
			return core.Call[string](c, c.Worker(), "w.do", in)
		})
		core.Handle(k, core.Action{Name: "t.job", Feature: "FIL-07"}, func(c *core.Ctx, in target) (core.JobInfo, error) {
			return k.Jobs.Start(c, core.JobSpec{Kind: "t.job", Title: "Copy " + in.Name, Locks: []string{in.Name}, CanStop: true}, func(j *core.Job) (any, error) {
				if in.Name == "slow" {
					<-j.Done()
					return nil, j.Err()
				}
				j.Logf("line")
				j.Progress(1, 1, "files")
				return "ok", nil
			})
		})
		core.Stream(k, core.Action{Name: "t.stream", Feature: "LOG-02"}, func(c *core.Ctx, _ struct{}, s *rpc.Stream) error {
			_ = s.Send("hello")
			<-c.Done()
			return c.Err()
		})
		k.EventsNeed("FIL", "files.read")
		return nil
	}
}

func TestGatesInOrder(t *testing.T) {
	var ran atomic.Int32
	k := coretest.New(t, sample(&ran))
	dev, op := k.As("Developer"), k.As("Operator")
	x := target{"x"}

	dev.Do("t.view", x, "", nil)
	dev.Do("t.change", x, "", nil)
	op.Refused("t.change", x, "", "NO-PERMISSION")
	dev.Refused("t.disrupt", x, "", "CONFIRM")
	dev.Refused("t.disrupt", x, "y", "CONFIRM")
	dev.Do("t.disrupt", x, "x", nil)
	if f := dev.Refused("t.destroy", x, "", "CONFIRM"); f.Data["typed"] != true {
		t.Error("a loss must ask for the typed name")
	}
	dev.Refused("t.destroy", x, "x", "IDENTITY")
	dev.Refused("t.local", x, "", "NOT-FOUND")
	dev.Refused("t.nothing", x, "", "NOT-FOUND")
	dev.Refused("t.view", map[string]any{"name": "x", "extra": 1}, "", "INVALID")
	before := ran.Load()
	dev.Confirmed().Do("t.destroy", x, "x", nil)
	dev.Do("t.critical", x, "x", nil)
	dev.Refused("t.critical", x, "x", "IDENTITY") // a critical action uses the check up
	if ran.Load() != before+2 {
		t.Fatal("ran", ran.Load(), before)
	}
	dev.SignOut()
	dev.Refused("t.view", x, "", "SIGNED-OUT")
}

func TestAuditIntentThenResultAndChain(t *testing.T) {
	var ran atomic.Int32
	k := coretest.New(t, sample(&ran))
	k.As("Developer").Do("t.view", target{"v"}, "", nil)
	k.As("Developer").Do("t.change", target{"a"}, "", nil)
	k.As("Developer").Refused("t.change", target{"bad"}, "", "FIL-08-E1")
	k.As("Viewer").Refused("t.change", target{"b"}, "", "NO-PERMISSION")
	l, err := k.Audit.Query(t.Context(), "ORDER BY seq")
	if err != nil {
		t.Fatal(err)
	}
	got := ""
	for _, e := range l {
		got += e.Phase + ":" + e.Object.Name + " "
	}
	if got != "intent:a done:a intent:bad failed:bad refused:b " {
		t.Fatal(got)
	}
	if string(l[1].Detail) != `{"fact":7}` {
		t.Error(string(l[1].Detail))
	}
	if broken, n, err := k.Audit.Verify(t.Context()); broken != 0 || n != 5 || err != nil {
		t.Fatal(broken, n, err)
	}
	for _, q := range []string{`UPDATE audit SET person='x' WHERE seq=2`, `DELETE FROM audit WHERE seq=2`} {
		if _, err := k.Records.Exec(t.Context(), q); err == nil {
			t.Error("the database allowed:", q)
		}
	}
	// Someone with direct access to the file removes the guard and a row.
	err = k.Tx(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DROP TRIGGER audit_no_delete`); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM audit WHERE seq=2`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if broken, _, _ := k.Audit.Verify(t.Context()); broken != 3 {
		t.Error("a removed row was not noticed", broken)
	}
}

func TestDangerousActionNeedsAudit(t *testing.T) {
	var ran atomic.Int32
	k := coretest.New(t, sample(&ran))
	if _, err := k.Records.Exec(t.Context(), `CREATE TRIGGER full BEFORE INSERT ON audit BEGIN SELECT RAISE(ABORT,'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	k.As("Developer").Refused("t.disrupt", target{"x"}, "x", "AUDIT")
	if ran.Load() != 0 {
		t.Fatal("ran without a trace")
	}
}

func TestRepetitionIsHarmless(t *testing.T) {
	var ran atomic.Int32
	k := coretest.New(t, sample(&ran))
	k.As("Developer")
	w := core.Wish{Token: "Developer", Action: "t.change", Input: json.RawMessage(`{"name":"x"}`), Idem: "1"}
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if _, err := k.Do(context.Background(), w); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if ran.Load() != 1 {
		t.Fatalf("ran %d times", ran.Load())
	}
	w.Input = json.RawMessage(`{"name":"y"}`)
	if _, err := k.Do(t.Context(), w); fault.From(err).Code != "IDEM" {
		t.Fatal(err)
	}
}

func TestWorkerGetsTicket(t *testing.T) {
	var ran atomic.Int32
	k := coretest.New(t, sample(&ran))
	ops.Handle(k.Worker, "w.do", func(c *ops.Call, in target) (string, error) {
		if c.Claims.Account != coretest.Account || c.Claims.Person != "Developer" {
			t.Errorf("%+v", c.Claims)
		}
		return in.Name, nil
	})
	var s string
	k.As("Developer").Do("t.worker", target{"x"}, "", &s)
	if s != "x" {
		t.Fatal(s)
	}
}

func TestStreamEndsWithSessionAndRight(t *testing.T) {
	var ran atomic.Int32
	k := coretest.New(t, sample(&ran))
	for name, end := range map[string]struct {
		role string
		do   func(coretest.Caller)
		code string
	}{
		"session": {"Developer", coretest.Caller.SignOut, "SIGNED-OUT"},
		"right":   {"Operator", func(c coretest.Caller) { c.SetRole("Guest") }, "WITHDRAWN"},
	} {
		c := k.As(end.role)
		s := c.Stream("t.stream", struct{}{})
		if _, err := s.Recv(); err != nil {
			t.Fatal(name, err)
		}
		start := time.Now()
		end.do(c)
		if _, err := s.Recv(); fault.From(err).Code != end.code {
			t.Fatal(name, err)
		}
		if time.Since(start) > time.Second {
			t.Error(name, "took longer than a second")
		}
	}
}

func TestEventsContinueAfterABreak(t *testing.T) {
	var ran atomic.Int32
	k := coretest.New(t, sample(&ran))
	s := k.As("Developer").Stream("events", struct{}{})
	time.Sleep(50 * time.Millisecond)
	k.Emit("file.trashed", core.Object{Kind: "file", Name: "a"}, nil)
	k.EmitTo("Somebody", "file.trashed", core.Object{Name: "private"}, nil)
	k.Emit("container.state-changed", core.Object{Name: "hidden, no permission named"}, nil)
	k.Emit("file.trashed", core.Object{Name: "b"}, nil)
	for _, want := range []string{"a", "b"} {
		f, err := s.Recv()
		if err != nil {
			t.Fatal(err)
		}
		var e core.EventMessage
		if err := json.Unmarshal(f.Message, &e); err != nil || e.Object.Name != want || e.Seq == 0 {
			t.Fatal(string(f.Message), err)
		}
	}
	l, complete, err := k.Events.Since(t.Context(), 0, 10)
	if err != nil || !complete || len(l) != 4 {
		t.Fatal(len(l), complete, err)
	}
	if _, err := k.Volatile.Exec(t.Context(), `DELETE FROM events WHERE id < 3`); err != nil {
		t.Fatal(err)
	}
	if _, complete, _ := k.Events.Since(t.Context(), 0, 10); complete {
		t.Error("the gap was not noticed")
	}
}

func TestJobs(t *testing.T) {
	var ran atomic.Int32
	dir := t.TempDir()
	k := coretest.NewIn(t, dir, sample(&ran))
	dev := k.As("Developer")
	var j core.JobInfo
	dev.Do("t.job", target{"quick"}, "", &j)
	if j = k.WaitJob(j.ID); j.State != "succeeded" || string(j.Result) != `"ok"` {
		t.Fatalf("%+v", j)
	}
	var slow core.JobInfo
	dev.Do("t.job", target{"slow"}, "", &slow)
	dev.Refused("t.job", target{"slow"}, "", "BUSY")
	k.As("Guest").Refused("jobs.get", map[string]string{"id": slow.ID}, "", "NOT-FOUND")
	dev.Do("jobs.stop", map[string]string{"id": slow.ID}, "", nil)
	if s := k.WaitJob(slow.ID); s.State != "stopped" {
		t.Fatalf("%+v", s)
	}
	dev.Do("t.job", target{"slow"}, "", &slow)
	if err := k.Kernel.Close(); err != nil {
		t.Fatal(err)
	}
	k2 := coretest.NewIn(t, dir, sample(&ran))
	if s, err := k2.Jobs.Get(t.Context(), slow.ID); err != nil || s.State != "interrupted" {
		t.Fatalf("%+v %v", s, err)
	}
}

func TestSettings(t *testing.T) {
	k := coretest.New(t, func(k *core.Kernel) error {
		return errors.Join(
			k.Setting(core.SettingDef{Key: "ins.keep-data-after-removal", Kind: core.Int, Default: 30, Min: 0, Max: 365}),
			k.Setting(core.SettingDef{Key: "ins.installation-channel", Kind: core.Choice, Default: "stable", Options: []string{"stable", "early"}}))
	})
	const key = "ins.keep-data-after-removal"
	if _, err := k.Settings.Set(t.Context(), "p", "", key, float64(40)); err != nil || k.Settings.Int(key) != 40 {
		t.Fatal(err)
	}
	for _, bad := range []any{366, -1, 1.5, "7", true} {
		if _, err := k.Settings.Set(t.Context(), "p", "", key, bad); err == nil {
			t.Error("accepted", bad)
		}
	}
	if _, err := k.Settings.Set(t.Context(), "p", "", key, nil); err != nil || k.Settings.Int(key) != 30 {
		t.Fatal(err)
	}
}

func TestCriticalStreamUsesTheCheckUp(t *testing.T) {
	k := coretest.New(t, func(k *core.Kernel) error {
		core.Stream(k, core.Action{Name: "t.critical-stream", Feature: "FIL-09", Risk: core.Critical, NoConfirm: true}, func(c *core.Ctx, _ struct{}, s *rpc.Stream) error {
			_ = s.Send("open")
			<-c.Done()
			return c.Err()
		})
		return nil
	})
	dev := k.As("Developer").Confirmed()
	if _, err := dev.Stream("t.critical-stream", struct{}{}).Recv(); err != nil {
		t.Fatal(err)
	}
	// The first one is still open; the same check must not open a second one.
	if _, err := dev.Stream("t.critical-stream", struct{}{}).Recv(); fault.From(err).Code != "IDENTITY" {
		t.Fatal("one check opened two critical streams", err)
	}
}

func TestBackgroundWorkWaitsForAllModules(t *testing.T) {
	var ready, early atomic.Bool
	ran := make(chan struct{}, 3)
	look := func() {
		if !ready.Load() {
			early.Store(true)
		}
		ran <- struct{}{}
	}
	coretest.New(t, func(k *core.Kernel) error {
		k.Go(func(context.Context) { look() })
		k.On("file.*", func(context.Context, core.Event) { look() })
		k.OnStart(func(context.Context) error {
			k.Go(func(context.Context) { look() })
			k.Emit("file.trashed", core.Object{}, nil)
			return nil
		})
		return nil
	}, func(k *core.Kernel) error {
		k.OnStart(func(context.Context) error { time.Sleep(50 * time.Millisecond); ready.Store(true); return nil })
		return nil
	})
	for range 3 {
		select {
		case <-ran:
		case <-time.After(5 * time.Second):
			t.Fatal("background work did not begin")
		}
	}
	if early.Load() {
		t.Fatal("background work began before all modules had started")
	}
}
