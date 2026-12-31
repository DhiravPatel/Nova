package plans

import (
	"fmt"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

func (k Keep) check() error {
	for name, n := range map[string]int{"hourly": k.Hourly, "daily": k.Daily, "weekly": k.Weekly, "monthly": k.Monthly, "yearly": k.Yearly} {
		if n < 0 || n > 1000 {
			return fault.Invalid("keep", "Choose a number from 0 to 1000 for "+name+" copies.")
		}
	}
	if k.AtLeast < 1 || k.AtLeast > 100 {
		return fault.Invalid("keep", "At least one copy always stays, and at most 100 do so without a rule.")
	}
	if k.Hourly+k.Daily+k.Weekly+k.Monthly+k.Yearly == 0 {
		return fault.Invalid("keep", "Choose how many copies stay.")
	}
	return nil
}

// span is how long the oldest copy stays.
func (k Keep) span() time.Duration {
	const day = 24 * time.Hour
	return max(time.Duration(k.Hourly)*time.Hour, time.Duration(k.Daily)*day, time.Duration(k.Weekly)*7*day, time.Duration(k.Monthly)*31*day, time.Duration(k.Yearly)*366*day)
}

// Fate of a copy under a rule.
type Fate struct {
	ID    string `json:"id"`
	At    string `json:"at"`
	Stays bool   `json:"stays"`
	// Why: hourly, daily, weekly, monthly, yearly, least, until, protected,
	// unproven (no newer copy has been proven good), or rule for one that goes.
	Why string `json:"why"`
}

// fates decides about the copies of one plan. l may be in any order. Only good
// copies count for the numbers. The newest copy of each hour, day and so on
// stands for it, in the time of the server.
func fates(l []*Copy, k Keep, now time.Time) []Fate {
	l = slices.Clone(l)
	slices.SortFunc(l, func(a, b *Copy) int { return -compare(a.At, b.At) })
	why := map[string]string{}
	stay := func(c *Copy, reason string) {
		if why[c.ID] == "" {
			why[c.ID] = reason
		}
	}
	own := func(c *Copy) bool { return c.Until != "" }
	n := 0
	for _, c := range l {
		if c.good() && !own(c) && n < k.AtLeast {
			stay(c, "least")
			n++
		}
	}
	for _, r := range []struct {
		name string
		n    int
		of   func(time.Time) string
	}{
		{"hourly", k.Hourly, func(t time.Time) string { return t.Format("2006-01-02 15") }},
		{"daily", k.Daily, func(t time.Time) string { return t.Format("2006-01-02") }},
		{"weekly", k.Weekly, func(t time.Time) string { y, w := t.ISOWeek(); return fmt.Sprint(y, "-", w) }},
		{"monthly", k.Monthly, func(t time.Time) string { return t.Format("2006-01") }},
		{"yearly", k.Yearly, func(t time.Time) string { return t.Format("2006") }},
	} {
		seen := map[string]bool{}
		for _, c := range l {
			if !c.good() || own(c) || len(seen) == r.n {
				continue
			}
			if key := r.of(core.ParseTime(c.At).Local()); !seen[key] {
				seen[key] = true
				stay(c, r.name)
			}
		}
	}
	proven := false // a newer copy was read back from a target
	out := []Fate{}
	for _, c := range l {
		switch {
		case c.Protect != "":
			why[c.ID] = "protected"
		case own(c) && core.ParseTime(c.Until).After(now):
			why[c.ID] = "until"
		case why[c.ID] == "" && c.good() && !proven:
			why[c.ID] = "unproven"
		}
		w := why[c.ID]
		out = append(out, Fate{ID: c.ID, At: c.At, Stays: w != "", Why: orRule(w)})
		if c.good() && slices.ContainsFunc(c.Held, func(h Held) bool { return h.State == "there" && h.CheckedAt != "" }) {
			proven = true
		}
	}
	return out
}

func orRule(s string) string {
	if s == "" {
		return "rule"
	}
	return s
}

func compare(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// next is the moment after t at which the plan is due. A change of the clock
// neither skips nor doubles a day.
func (p *Plan) next(t time.Time) time.Time {
	t = t.Local()
	if p.Every == "hour" {
		n := time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), p.At%60, 0, 0, t.Location())
		for !n.After(t) {
			n = n.Add(time.Hour)
		}
		return n
	}
	for d := 0; ; d++ {
		n := time.Date(t.Year(), t.Month(), t.Day()+d, p.At/60, p.At%60, 0, 0, t.Location())
		if n.After(t) && (p.Every != "week" || int(n.Weekday()) == p.Weekday) {
			return n
		}
	}
}

// period is the time between two copies.
func (p *Plan) period() time.Duration {
	switch p.Every {
	case "hour":
		return time.Hour
	case "week":
		return 7 * 24 * time.Hour
	}
	return 24 * time.Hour
}

// nextTest is the night after the first copy, and then as often as chosen.
func (p *Plan) testAfter(t time.Time) time.Time {
	d := map[string]int{"week": 7, "month": 30, "quarter": 91}[p.Test]
	if d == 0 {
		return time.Time{}
	}
	return t.AddDate(0, 0, d)
}
