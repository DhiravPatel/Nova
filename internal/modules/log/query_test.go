package logs_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/nova-desktop/nova/internal/logline"
	logs "github.com/nova-desktop/nova/internal/modules/log"
	"github.com/nova-desktop/nova/internal/rpc"
)

func pump(ctx context.Context, next func() (logline.Raw, error), s *rpc.Stream) error {
	return logline.Pump(ctx, next, func(b logline.Batch) error { return s.Send(b) })
}

func TestLOG03_Words(t *testing.T) {
	for text, want := range map[string]string{
		`Timeout payment`:          `{"words":["timeout","payment"]}`,
		`"connection refused" -ok`: `{"words":["connection refused"],"not":["ok"]}`,
		`-"not this"`:              `{"not":["not this"]}`,
		`status:500 duration>=2.5 size<10 bytes>5 n<=7`: `{"fields":[{"name":"status","op":"=","value":"500"},{"name":"duration","op":"]","value":"2.5"},{"name":"size","op":"\u003c","value":"10"},{"name":"bytes","op":"\u003e","value":"5"},{"name":"n","op":"[","value":"7"}]}`,
		`user:"Anna B" -status:200`:                     `{"fields":[{"name":"user","op":"=","value":"Anna B"},{"name":"status","op":"!","value":"200"}]}`,
		`/time(d )?out/ x`:                              `{"words":["x"],"expr":"time(d )?out"}`,
		`/api\/v1/`:                                     `{"expr":"api/v1"}`,
		`/api/v1/users`:                                 `{"words":["/api/v1/users"]}`,
		`http://x.example 10:00 Foo::bar a<b -> -`:      `{"words":["http://x.example","10:00","foo::bar","a\u003cb","-"],"not":["\u003e"]}`,
		``: `{}`,
	} {
		q, err := logs.Parse(text)
		b, _ := json.Marshal(q)
		if err != nil || string(b) != want {
			t.Errorf("%s:\n %s %v\n %s", text, b, err, want)
		}
	}
	for _, text := range []string{"/(/", "-/x/", "/a/ /b/", "-a>5"} {
		if q, err := logs.Parse(text); err == nil {
			t.Errorf("%s: %+v", text, q)
		}
	}
}
