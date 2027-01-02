package col

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	trmod "github.com/nova-desktop/nova/internal/modules/trm"
	"github.com/nova-desktop/nova/internal/rpc"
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
	os.Exit(m.Run())
}

// seen collects what one view receives.
type seen struct {
	mu    sync.Mutex
	text  strings.Builder
	infos string
	err   error
	done  bool
}

func read(s *rpc.Call) *seen {
	x := &seen{}
	go func() {
		for {
			f, err := s.Recv()
			x.mu.Lock()
			if err != nil {
				x.err, x.done = err, true
				x.mu.Unlock()
				return
			}
			switch {
			case len(f.Data) > 9 && f.Data[0] == keep.KBytes:
				x.text.Write(f.Data[9:])
			case len(f.Data) > 1 && f.Data[0] == keep.KJSON:
				x.infos += string(f.Data[1:])
			}
			x.mu.Unlock()
		}
	}()
	return x
}

func (x *seen) has(t *testing.T, s string) {
	t.Helper()
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		x.mu.Lock()
		ok := strings.Contains(x.text.String(), s)
		x.mu.Unlock()
		if ok {
			return
		}
	}
	t.Fatalf("%q did not come: %q %v", s, x.all(), x.err)
}

// told waits for a message beside the output.
func (x *seen) told(t *testing.T, s string) {
	t.Helper()
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		x.mu.Lock()
		ok := strings.Contains(x.infos, s)
		x.mu.Unlock()
		if ok {
			return
		}
	}
	t.Fatalf("%s was not told", s)
}

func (x *seen) all() string { x.mu.Lock(); defer x.mu.Unlock(); return x.text.String() }

func (x *seen) ends(t *testing.T, what string) {
	t.Helper()
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		x.mu.Lock()
		ok := x.done
		x.mu.Unlock()
		if ok {
			return
		}
	}
	t.Fatal("still open: " + what)
}

func input(s *rpc.Call, at uint64, text string) uint64 {
	_, _ = s.Write(append(binary.BigEndian.AppendUint64([]byte{0}, at), text...))
	return at + uint64(len(text))
}

func TestCOL02_T01_T03_T04_Share(t *testing.T) {
	d, err := os.MkdirTemp("/tmp", "ct")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	t.Setenv("NOVA_DEV_ROOT", d)
	b := newBench(t, trmod.Register)
	worker.Register(b.Worker)
	sam, kim, max, leo := b.who("sam", "Developer", ""), b.who("kim", "Developer", "a"), b.who("max", "Viewer", "a"), b.who("leo", "Developer", "b")
	var shell keep.Info
	sam.Do("terminal.open", obj{"shell": "/bin/sh", "folder": "/tmp", "cols": 80, "rows": 24}, "", &shell)
	t.Cleanup(func() { _, _ = sam.Try("terminal.end", obj{"id": shell.ID, "name": "x"}, "x") })
	own := sam.Stream("terminal.attach", obj{"id": shell.ID, "client": "own", "cols": 80, "rows": 24, "visible": true})
	mine := read(own)
	at := input(own, 0, "echo before''-share\n")
	mine.has(t, "before-share")

	in := func(people []obj, minutes int) obj {
		return obj{"shell": shell.ID, "people": people, "minutes": minutes}
	}
	both := []obj{{"person": "kim", "may": "type"}, {"person": "max", "may": "watch"}}
	sam.Refused("share.start", in(both, 60), "share", "IDENTITY")
	sam = sam.Confirmed()
	sam.Refused("share.start", in(both, 60), "", "CONFIRM")
	for _, x := range []obj{in(nil, 60), in(both, 1), in(both, 1000), in([]obj{{"person": "nobody", "may": "watch"}}, 60), in([]obj{{"person": "kim", "may": "own"}}, 60), in([]obj{{"person": "sam", "may": "watch"}}, 60)} {
		sam = sam.Confirmed()
		sam.Refused("share.start", x, "share", "INVALID")
	}
	max.Confirmed().Refused("share.start", in(both, 60), "share", "NO-PERMISSION")
	kim.Confirmed().Refused("share.start", in([]obj{{"person": "max", "may": "watch"}}, 60), "share", "NOT-FOUND") // not their shell
	sam = sam.Confirmed()
	var s Share
	sam.Do("share.start", in(both, 60), "share", &s)
	if n := b.notes("kim"); !strings.Contains(n, "Sam shares a terminal with you") || !strings.Contains(n, "watch and type") {
		t.Errorf("%q", n)
	}
	// Nobody else learns of it.
	for a, in := range map[string]obj{"share.watch": {}, "share.attach": {"client": "x"}} {
		for _, id := range []string{s.ID, "nothing"} {
			in["id"] = id
			if _, err := leo.Stream(a, in).Recv(); err == nil || !strings.Contains(err.Error(), "NOT-FOUND") {
				t.Error(a, err)
			}
		}
	}
	leo.Refused("share.end", obj{"id": s.ID}, "", "NOT-FOUND")
	kim.Refused("share.end", obj{"id": s.ID}, "", "NOT-FOUND")

	// A view that asks for everything does not get what was there before.
	ks := kim.Stream("share.attach", obj{"id": s.ID, "client": "k", "from": uint64(1) << 40, "cols": 20, "rows": 5, "visible": true, "size": "mine", "take": true})
	ms := max.Stream("share.attach", obj{"id": s.ID, "client": "m", "from": 0, "visible": true})
	kimSees, maxSees := read(ks), read(ms)
	time.Sleep(300 * time.Millisecond)

	// The owner does not look: nobody types for them.
	kat := input(ks, 0, "echo kim''-early\n")
	kimSees.told(t, fmt.Sprintf(`"inputAt":%d`, kat)) // it was dropped before anybody looks
	// Now they look.
	w := sam.Stream("share.watch", obj{"id": s.ID})
	if _, err := w.Recv(); err != nil {
		t.Fatal(err)
	}
	input(ms, 0, "echo max''-types\n")
	input(own, at, "echo owner''-types\n")
	kimSees.has(t, "owner-types")
	maxSees.has(t, "owner-types")
	// What was dropped is over: it does not come later, and new input counts on.
	input(ks, 0, "echo kim''-early\n")
	input(ks, kat, "echo kim''-types; stty size\n")
	mine.has(t, "kim-types")
	maxSees.has(t, "kim-types")
	mine.has(t, "24 80")
	if a := mine.all(); strings.Contains(a, "kim-early") || strings.Contains(a, "max-types") {
		t.Errorf("input that is not allowed arrived: %q", a)
	}
	if a := kimSees.all() + maxSees.all(); strings.Contains(a, "before-share") {
		t.Errorf("sees what was before: %q", a)
	}
	kimSees.mu.Lock()
	if i := kimSees.infos; strings.Contains(i, `"folder":"/`) || strings.Contains(i, `"pid":`+string(mustJSON(shell.Pid))) {
		t.Errorf("tells about the machine: %s", i)
	}
	kimSees.mu.Unlock()
	// Taking somebody out counts at once.
	sam.Do("share.remove", obj{"id": s.ID, "person": "max"}, "", nil)
	maxSees.ends(t, "the view of Max")
	// So does the sign-out of the owner.
	sam.SignOut()
	kimSees.ends(t, "the view of Kim")
	l, err := b.Audit.Query(context.Background(), `WHERE action = 'share.over' ORDER BY seq DESC LIMIT 1`)
	if err != nil || len(l) != 1 {
		t.Fatal(l, err)
	}
	if d := string(l[0].Detail); !strings.Contains(d, `"session"`) || !strings.Contains(d, "Kim") || strings.Contains(d, "kim-types") {
		t.Error(d)
	}
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

func TestCOL02_T02_Ground(t *testing.T) {
	b := newBench(t)
	b.who("sam", "Developer", "a")
	b.who("kim", "Developer", "a")
	ctx := context.Background()
	p, _ := b.ForPerson(ctx, "sam", "share.start", "COL-02")
	if _, err := b.m.invited(p, []Invite{{"kim", typing}}, true); err == nil || !strings.Contains(err.Error(), "raised rights") {
		t.Error("a raised shell can be typed in", err)
	}
	if _, err := b.m.invited(p, []Invite{{"kim", watching}}, true); err != nil {
		t.Error(err)
	}
	s := &share{id: "x", owner: "sam", until: time.Now().Add(time.Hour), people: map[string]*member{}, over: make(chan struct{})}
	if why := b.m.ground(ctx, s); why != "" {
		t.Error(why)
	}
	s.until = time.Now()
	if why := b.m.ground(ctx, s); why != "time" {
		t.Error(why)
	}
	s.until = time.Now().Add(time.Hour)
	b.who("sam", "Viewer", "a")
	if why := b.m.ground(ctx, s); why != "right" {
		t.Error(why)
	}
}
