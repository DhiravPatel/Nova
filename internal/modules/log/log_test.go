package logs_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	"github.com/nova-desktop/nova/internal/logline"
	logs "github.com/nova-desktop/nova/internal/modules/log"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
)

const base = int64(1_700_000_000_000_000_000)

func raw(i int, text string) logline.Raw {
	return logline.Raw{At: base + int64(i)*1e6, Text: text, From: "app[1]"}
}

// kit has a helper whose journal is lines, followed by what comes from more.
func kit(t *testing.T, lines func(in logapi.FollowIn) []logline.Raw, more chan []logline.Raw) *coretest.Kit {
	k := coretest.New(t, logs.Register)
	ops.Handle(k.Helper, logapi.OpSources, func(*ops.Call, struct{}) ([]logapi.Source, error) {
		return []logapi.Source{{Kind: logapi.Kernel}, {Kind: logapi.Service, Name: "app.service"}}, nil
	})
	ops.Stream(k.Helper, logapi.OpFollow, func(c *ops.Call, in logapi.FollowIn, s *rpc.Stream) error {
		if in.Name != "app.service" {
			return fault.NotFound()
		}
		l := slices.DeleteFunc(lines(in), func(r logline.Raw) bool { return r.At < in.Since })
		if in.Lines > 0 && len(l) > in.Lines {
			l = l[len(l)-in.Lines:]
		}
		for len(l) > 400 {
			if err := s.Send(logline.Batch{Lines: l[:400]}); err != nil {
				return err
			}
			l = l[400:]
		}
		if err := s.Send(logline.Batch{Lines: l, Live: true}); err != nil {
			return err
		}
		for in.Limit == 0 {
			select {
			case l, ok := <-more:
				if !ok {
					return nil
				}
				if err := s.Send(logline.Batch{Lines: l}); err != nil {
					return err
				}
			case <-c.Done():
				return nil
			}
		}
		return nil
	})
	return k
}

func next(t *testing.T, c *rpc.Call) logs.Message {
	t.Helper()
	f, err := c.Recv()
	if err != nil {
		t.Fatal(err)
	}
	var m logs.Message
	if err := json.Unmarshal(f.Message, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func many(n int) []logline.Raw {
	var l []logline.Raw
	for i := range n {
		l = append(l, raw(i, fmt.Sprintf("line %d", i)))
	}
	return l
}

var app = map[string]any{"kind": "service", "name": "app.service"}

func with(m map[string]any, kv ...any) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		out[k] = v
	}
	for i := 0; i < len(kv); i += 2 {
		out[kv[i].(string)] = kv[i+1]
	}
	return out
}

func TestLOG02_T01_LastLinesThenLive(t *testing.T) {
	more := make(chan []logline.Raw)
	k := kit(t, func(logapi.FollowIn) []logline.Raw { return many(700) }, more)
	c := k.As("Viewer").Stream("logs.follow", app)
	m := next(t, c)
	if !m.Live || len(m.Entries) != 500 || m.Entries[499].Text != "line 699" || m.Sources[0] != "app.service" || m.Seq != (base+699*1e6)/1000 {
		t.Fatalf("%d entries, live %v, seq %d", len(m.Entries), m.Live, m.Seq)
	}
	start := time.Now()
	more <- []logline.Raw{raw(800, "\x1b[31mERROR\x1b[0m token=ghp_0123456789abcdefghijABCDEFGHIJ012345")}
	m = next(t, c)
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Errorf("delay %v", d) // LOG-02-T07
	}
	if e := m.Entries[0]; e.Level != "error" || strings.Contains(e.Text, "ghp_0") || !strings.Contains(e.Text, "[hidden") || strings.Contains(e.Text, "\x1b") {
		t.Errorf("%+v", e)
	}
}

func TestLOG02_T02_ContinuesWithoutLoss(t *testing.T) {
	k := kit(t, func(logapi.FollowIn) []logline.Raw { return many(9000) }, nil)
	c := k.As("Viewer")
	first := next(t, c.Stream("logs.follow", with(app, "lines", 5)))
	last := first.Entries[4]
	// The kernel hands the number on as c.After.
	call := c.StreamAfter("logs.follow", app, first.Seq-3000*1000)
	var got []logs.Entry
	for {
		m := next(t, call)
		got = append(got, m.Entries...)
		if len(got) <= 500 && !m.Resumed {
			t.Error("the first message does not say that the gap was filled")
		}
		if m.Live {
			break
		}
	}
	// One second is read twice; the identities are the same.
	if len(got) < 3000 || len(got) > 4002 || got[len(got)-1].ID != last.ID {
		t.Errorf("%d entries", len(got))
	}
	// Too much was missed: a gap and then a fresh beginning.
	k2 := kit(t, func(logapi.FollowIn) []logline.Raw { return many(20_000) }, nil)
	call = k2.As("Viewer").StreamAfter("logs.follow", app, base/1000)
	f, err := call.Recv()
	if err != nil || !strings.Contains(string(f.Message), `"gap":true`) {
		t.Fatalf("%s %v", f.Message, err)
	}
	if m := next(t, call); !m.Live || len(m.Entries) != 500 {
		t.Errorf("%d", len(m.Entries))
	}
}

func TestLOG02_T05_UnfittingValuesAndRights(t *testing.T) {
	k := kit(t, func(logapi.FollowIn) []logline.Raw { return nil }, nil)
	for _, in := range []map[string]any{with(app, "speed", "half"), with(app, "levels", []string{"loud"}), with(app, "lines", 50_001), with(app, "since", "yesterday"), with(app, "kind", "x"), {"kind": "path", "path": "/etc/shadow", "more": 1}} {
		if _, err := k.As("Viewer").Stream("logs.follow", in).Recv(); fault.From(err).Code != "INVALID" {
			t.Errorf("%v: %v", in, err)
		}
	}
	if _, err := k.As("Guest").Stream("logs.follow", app).Recv(); fault.From(err).Code != "NO-PERMISSION" {
		t.Error(err)
	}
}

func TestLOG02_T05_ASampleKeepsErrorsAndCounts(t *testing.T) {
	const lines = 30_000
	for _, speed := range []string{"sample", "all"} {
		more := make(chan []logline.Raw)
		k := kit(t, func(logapi.FollowIn) []logline.Raw { return nil }, more)
		c := k.As("Viewer").Stream("logs.follow", with(app, "speed", speed))
		next(t, c)
		go func() {
			for i := 0; i < lines; i += 500 {
				var l []logline.Raw
				for j := i; j < i+500; j++ {
					text := "ok"
					if j%100 == 0 {
						text = "ERROR it broke"
					}
					l = append(l, raw(j, text))
				}
				more <- l
			}
			close(more)
		}()
		shown, skipped, errs := 0, 0, 0
		start := time.Now()
		for {
			f, err := c.Recv()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			var m logs.Message
			_ = json.Unmarshal(f.Message, &m)
			for _, e := range m.Entries {
				if e.Skipped > 0 {
					skipped += e.Skipped
					continue
				}
				shown++
				if e.Level == "error" {
					errs++
				}
			}
		}
		took := time.Since(start)
		t.Logf("%s: %d shown, %d counted, %d errors in %v", speed, shown, skipped, errs, took)
		if shown+skipped != lines || errs != lines/100 {
			t.Error("lines were lost")
		}
		if speed == "all" && skipped != 0 || speed == "sample" && skipped == 0 && took < 5*time.Second {
			t.Error("wrong part left out")
		}
	}
}

func TestLOG10_T01_FiltersCannotGuessSecrets(t *testing.T) {
	k := kit(t, func(logapi.FollowIn) []logline.Raw {
		return []logline.Raw{raw(1, "password=correct-horse-77"), raw(2, "Hello World"), raw(3, "WARN low")}
	}, nil)
	c := k.As("Viewer")
	if m := next(t, c.Stream("logs.follow", with(app, "text", "correct-horse"))); len(m.Entries) != 0 || m.Looked != 3 {
		t.Errorf("%+v", m)
	}
	if m := next(t, c.Stream("logs.follow", with(app, "text", "hello w"))); len(m.Entries) != 1 {
		t.Errorf("%+v", m)
	}
	if m := next(t, c.Stream("logs.follow", with(app, "levels", []string{"warning"}))); len(m.Entries) != 1 || m.Entries[0].Text != "WARN low" {
		t.Errorf("%+v", m)
	}
	var h struct {
		Finds []struct{ Source, Kind string }
	}
	k.As("Owner").Do("logs.hiding", struct{}{}, "", &h)
	if len(h.Finds) != 1 || h.Finds[0].Source != "app.service" {
		t.Errorf("%+v", h)
	}
}

func TestLOG10_T02_OwnPatterns(t *testing.T) {
	k := kit(t, func(logapi.FollowIn) []logline.Raw {
		l := many(300)
		for i := range l {
			if i%10 < 4 {
				l[i].Text = "GET /shop"
			}
		}
		return append(l, raw(301, "customer KD-4711-X paid"))
	}, nil)
	// The sample of this server comes from other services; here the examples
	// that are built in are used.
	o := k.As("Owner")
	f := o.Refused("logs.hiding.add", map[string]string{"name": "too much", "expr": "e"}, "", "INVALID")
	if f.Data["field"] != "expr" {
		t.Error(f)
	}
	f = o.Refused("logs.hiding.add", map[string]string{"name": "too much", "expr": "[a-z]{4}"}, "", "LOG-10-E1")
	if !strings.HasPrefix(f.Message, "This pattern would hide ") || !strings.HasSuffix(f.Message, " percent of all lines.") {
		t.Error(f.Message)
	}
	for _, x := range []string{"(", "a*", ".*"} {
		o.Refused("logs.hiding.add", map[string]string{"name": "bad", "expr": x}, "", "INVALID")
	}
	k.As("Developer").Refused("logs.hiding.add", map[string]string{"name": "Customer", "expr": `KD-\d+-X`}, "", "NO-PERMISSION")
	var p struct{ ID string }
	o.Do("logs.hiding.add", map[string]string{"name": "Customer", "expr": `KD-\d+-X`}, "", &p)
	last := func() string {
		m := next(t, k.As("Viewer").Stream("logs.follow", app))
		return m.Entries[len(m.Entries)-1].Text
	}
	if s := last(); strings.Contains(s, "4711") {
		t.Error(s)
	}
	o.Do("logs.hiding.remove", map[string]string{"id": p.ID}, "", nil)
	if s := last(); !strings.Contains(s, "4711") {
		t.Error(s)
	}
}
