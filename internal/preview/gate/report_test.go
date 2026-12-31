package gate

import (
	"encoding/json"
	"testing"
	"time"
)

// reportLine writes a request as nginx sends it.
func reportLine(t testing.TB, h hit) []byte {
	b, err := json.Marshal(struct {
		K string  `json:"k"`
		S string  `json:"s"`
		M string  `json:"m"`
		P string  `json:"p"`
		V string  `json:"v"`
		O string  `json:"o"`
		A string  `json:"a"`
		T float64 `json:"t"`
		D float64 `json:"d"`
		C int     `json:"c"`
		B int64   `json:"b"`
	}{h.key, h.site, "GET", h.path, h.visitor, h.origin, h.agent, float64(time.Now().Unix()), float64(h.tookMs) / 1000, h.status, h.bytes})
	if err != nil {
		t.Fatal(err)
	}
	return append([]byte("<190>Dec 30 19:00:00 host nova: "), b...)
}

func FuzzReport(f *testing.F) {
	c := testCounter(nil)
	f.Add(reportLine(f, request()))
	f.Add([]byte(`{"user_id":"` + webKey + ` s1 - x","ts":1,"request":{"remote_ip":"::1","method":"GET","uri":"/%"},"duration":1e7,"size":9223372036854775807,"status":200}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		c.line(b)
		c.line(b)
		got, _ := c.take()
		for _, m := range got.Minutes {
			if m.Bytes < 0 || m.People+m.Robots != 2 {
				t.Fatalf("%+v", m)
			}
		}
	})
}
