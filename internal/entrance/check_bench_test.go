package entrance

import "testing"

func BenchmarkCheckMany(b *testing.B) {
	s := &State{Version: 1, Oldest: TLS12, Sites: []Site{{ID: "big", Names: []string{"big.example"}, Headers: HeadersOff, Redirects: many(MaxRedirects)}}}
	for b.Loop() {
		if err := Check(s, Rules{}); err != nil {
			b.Fatal(err)
		}
	}
}
