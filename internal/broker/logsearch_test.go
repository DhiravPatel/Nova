package broker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	"github.com/nova-desktop/nova/internal/logline"
	"github.com/nova-desktop/nova/internal/logline/scan"
	"github.com/nova-desktop/nova/internal/rpc"
)

func searchLogs(t *testing.T, c *client, in api.LogSearchIn) (hits []logline.Raw, last scan.Part) {
	t.Helper()
	in.Ref, in.Seconds = ref("a", "web"), 20
	call, err := rpc.Open(context.Background(), c.dial, c.request(api.OpLogSearch, in))
	if err != nil {
		t.Fatal(err)
	}
	defer call.Close()
	for {
		f, err := call.Recv()
		if errors.Is(err, io.EOF) {
			return hits, last
		}
		if err != nil {
			t.Fatal(err)
		}
		last = scan.Part{}
		if err := json.Unmarshal(f.Message, &last); err != nil {
			t.Fatal(err)
		}
		hits = append(hits, last.Hits...)
	}
}

func TestLOG03_T01_Containers(t *testing.T) {
	f := newFake(t)
	for i := range 300 {
		out := byte(1)
		if i%100 == 0 {
			out = 2
		}
		f.logs = append(f.logs, frame(out, fmt.Sprintf("2026-01-02T03:04:%02d.00000000%dZ line %d\n", i/10, i%10/2, i))...)
	}
	f.logs = append(f.logs, frame(1, "2026-01-02T03:05:00.000000000Z the door is correct-horse\n")...)
	c := serve(t, f.b)
	h, p := searchLogs(t, c, api.LogSearchIn{Source: 4, Query: scan.Query{Words: []string{"line 12"}}})
	if len(h) != 11 || p.Source != 4 || !p.Done || h[0].Text != "line 129" {
		t.Errorf("%d %+v", len(h), p)
	}
	// A secret that only the container knows cannot be searched.
	if h, _ = searchLogs(t, c, api.LogSearchIn{Query: scan.Query{Words: []string{"correct-horse"}}}); len(h) != 0 {
		t.Errorf("%+v", h)
	}
	if h, _ = searchLogs(t, c, api.LogSearchIn{Query: scan.Query{Words: []string{"door"}}}); len(h) != 1 || strings.Contains(h[0].Text, "horse") {
		t.Errorf("%+v", h)
	}
	h, _ = searchLogs(t, c, api.LogSearchIn{Query: scan.Query{Words: []string{"line 151"}}})
	a := must[logapi.AroundOut](c, api.OpLogAround, api.LogAroundIn{Ref: ref("a", "web"), Pos: h[0].Pos, Before: 3, Behind: 2})
	if len(a.Lines) != 6 || a.At != 3 || a.Lines[0].Text != "line 148" || a.Lines[5].Text != "line 153" {
		t.Errorf("%+v", a)
	}
	refused(c, api.OpLogAround, api.LogAroundIn{Ref: ref("a", "web"), Pos: "../x"}, "INVALID")
	refused(c, api.OpLogAround, api.LogAroundIn{Ref: ref("a", "web"), Pos: "5.0"}, "NOT-FOUND")
	refused(c, api.OpLogAround, api.LogAroundIn{Ref: ref("a", "web"), Pos: "5.0", Before: 101}, "INVALID")
}
