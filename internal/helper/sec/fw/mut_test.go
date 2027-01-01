package fw

import (
	"math/rand"
	"slices"
	"testing"
	"time"
)

// Damaged rules neither stop the program nor keep it busy.
func TestSEC02_DamagedRulesets(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	for _, name := range []string{"own.json", "firewalld.json"} {
		whole := load(t, name)
		for range 400 {
			b := slices.Clone(whole)
			for range 1 + rnd.Intn(4) {
				from, n, to := rnd.Intn(len(b)), rnd.Intn(30), rnd.Intn(len(b))
				copy(b[to:], slices.Clone(b[from:min(len(b), from+n)]))
			}
			start := time.Now()
			r := &Rules{}
			if r.Ruleset(b, nil) == nil {
				exam(r).Door("tcp", 5432, nil)
			}
			if d := time.Since(start); d > time.Second {
				t.Fatalf("%s took %v", name, d)
			}
		}
	}
}
