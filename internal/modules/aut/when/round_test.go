package when

import (
	"fmt"
	"math/rand/v2"
	"testing"
)

// The form shows the words of a stored rule and sends them back.
func TestWordsCanBeReadAgain(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // repeatable on purpose
	pick := func(low, high int) string {
		switch r.IntN(6) {
		case 0, 1:
			return "*"
		case 2:
			return fmt.Sprintf("*/%d", 2+r.IntN(20))
		case 3:
			a := low + r.IntN(high-low)
			return fmt.Sprintf("%d-%d", a, a+1+r.IntN(high-a))
		case 4:
			return fmt.Sprintf("%d,%d", low+r.IntN(high-low), low+r.IntN(high-low))
		}
		return fmt.Sprint(low + r.IntN(high-low+1))
	}
	words := 0
	for range 20_000 {
		s := pick(0, 59) + " " + pick(0, 23) + " " + pick(1, 31) + " " + pick(1, 12) + " " + pick(0, 6)
		e, err := Parse(s)
		if err != nil {
			continue
		}
		again, err := Parse(e.Written())
		if err != nil || again.minute != e.minute || again.hour != e.hour || again.day != e.day || again.month != e.month || again.weekday != e.weekday || again.dayStar != e.dayStar || again.weekdayStar != e.weekdayStar {
			t.Fatalf("%s became %q: %v", s, e.Written(), err)
		}
		if e.Written() != e.text {
			words++
		}
	}
	t.Log(words, "in words")
	for _, s := range []string{"0 3 * * *", "*/15 * * * *", "30 8 * * 1", "0 0 1 * *", "@reboot", "0 9 * * 1-5", "0 4 L * *"} {
		e, err := Parse(s)
		if err != nil {
			t.Fatal(err)
		}
		if e.Written() != e.Words() {
			t.Errorf("%s is shown as %q and not as %q", s, e.Written(), e.Words())
		}
	}
}
