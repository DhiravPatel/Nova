package gate

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/release/hook"
)

func TestDEP03_MessageOfACodeHost(t *testing.T) {
	f := newFake(t)
	c := open(t, f)
	const id = "abcdefgh12345678"
	at := []string{FieldSite + ": s7", FieldAddress + ": 192.0.2.7", "Host: shop.example", "X-GitHub-Event: push", "X-Hub-Signature-256: sha256=00", "Content-Type: application/json", "Cookie: a=b", "Authorization: Bearer x"}
	next := func() core.Wish {
		t.Helper()
		select {
		case w := <-f.wishes:
			return w
		case <-time.After(5 * time.Second):
			t.Fatal("Core was not asked")
		}
		return core.Wish{}
	}
	r, body := c.do("POST", entrance.HookPath+id, `{"a":1}`, at...)
	if r.StatusCode != 204 || body != "" {
		t.Fatal(r.StatusCode, body)
	}
	w := next()
	var in hook.In
	if err := json.Unmarshal(w.Input, &in); err != nil || w.Action != hook.Action || w.Token != "" || w.Meta.IP.String() != "192.0.2.7" || w.Meta.Host != "shop.example" || in.ID != id || string(in.Body) != `{"a":1}` || in.Headers != (hook.Headers{Type: "application/json", GitHub: "push", Signature: "sha256=00"}) {
		t.Fatalf("%v %+v %+v", err, w, in)
	}
	for _, x := range []string{"x", "", "UPPERCASE123", id + "/sub", "../../check"} {
		if r, _ := c.do("POST", entrance.HookPath+x, "", at...); r.StatusCode != 204 {
			t.Errorf("%q: %d", x, r.StatusCode) // says as little as a good one
		}
	}
	if r, _ := c.do("GET", entrance.HookPath+id, "", at...); r.StatusCode != 404 {
		t.Error("GET:", r.StatusCode)
	}
	if r, _ := c.do("POST", entrance.HookPath+id, strings.Repeat("a", hook.MaxBody), at...); r.StatusCode != 204 || len(next().Input) < hook.MaxBody {
		t.Error("the largest message:", r.StatusCode)
	}
	if r, _ := c.do("POST", entrance.HookPath+id, strings.Repeat("a", hook.MaxBody+1), at...); r.StatusCode != 413 {
		t.Error("too large:", r.StatusCode)
	}
	select {
	case w := <-f.wishes:
		t.Errorf("Core was asked about %+v", w.Action)
	default:
	}
	// Many of one address, whether the ids are good or not.
	busy := 0
	for range 100 {
		if r, _ := c.do("POST", entrance.HookPath+"x", "", at...); r.StatusCode == 429 && r.Header.Get("Retry-After") != "" {
			busy++
		}
	}
	if busy < 20 {
		t.Errorf("%d of 100 were refused", busy)
	}
	if r, _ := c.do("POST", entrance.HookPath+"x", "", replace(at, FieldAddress, "192.0.2.8")...); r.StatusCode != 204 {
		t.Error("another address:", r.StatusCode)
	}
}

func TestDEP07_T05_WaysAreCounted(t *testing.T) {
	c := testCounter(nil)
	for i := range 10 {
		h := request()
		h.port = 3000 + i%2
		if i == 1 {
			h.status = 502
		}
		if i == 9 {
			h.port = 0
		}
		c.add(h)
	}
	b, _ := c.take()
	c.back(b)
	b, _ = c.take()
	got := map[int][2]int64{}
	for _, w := range b.Ways {
		got[w.Port] = [2]int64{w.Requests, w.Failed}
		if w.Site != "s1" || w.At%60 != 0 || w.Times[1] != w.Requests {
			t.Errorf("%+v", w)
		}
	}
	if len(got) != 3 || got[3000] != [2]int64{5, 0} || got[3001] != [2]int64{4, 1} || got[0] != [2]int64{1, 0} {
		t.Error(got)
	}
}
