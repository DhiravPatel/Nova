// Package when turns the times of a schedule, in words or in the classic form
// of five fields, into moments. The awkward hours are decided here once: a
// time that is skipped in spring counts at the next possible moment, and one
// that comes twice in autumn counts the first time. Jobs of every hour simply
// follow the clock that never jumps.
package when

import (
	"fmt"
	"math/bits"
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // servers without zones exist
)

// Expr is a rule of repetition.
type Expr struct {
	// Start: with the start of the server, at no time of the day.
	Start bool

	minute  uint64
	hour    uint64
	day     uint64 // 1 to 31
	month   uint64
	weekday uint64 // 0 is Sunday
	last    bool   // the last day of the month
	// A field that begins with a star is no restriction for the old rule
	// that a day fits if either the date or the weekday does.
	dayStar, weekdayStar bool
	text                 string
}

// Wrong is a mistake in a time, with an example of what would be right.
type Wrong struct{ Text, Example string }

func (w *Wrong) Error() string { return w.Text }

func wrong(example, format string, a ...any) error { return &Wrong{fmt.Sprintf(format, a...), example} }

const usual = "0 3 * * *"

var (
	monthNames   = []string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"}
	weekdayNames = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}
	short        = map[string]string{"@yearly": "0 0 1 1 *", "@annually": "0 0 1 1 *", "@monthly": "0 0 1 * *", "@weekly": "0 0 * * 0", "@daily": "0 0 * * *", "@midnight": "0 0 * * *", "@hourly": "0 * * * *"}
)

// Parse reads both forms.
func Parse(s string) (*Expr, error) {
	s = strings.Join(strings.Fields(s), " ")
	switch {
	case s == "":
		return nil, wrong(usual, "A time is missing.")
	case len(s) > 300:
		return nil, wrong(usual, "This is too long for a time.")
	case s == "@reboot":
		return &Expr{Start: true, text: s}, nil
	case s[0] == '@':
		x, ok := short[strings.ToLower(s)]
		if !ok {
			return nil, wrong("@daily", "“%s” is not known.", s)
		}
		return Classic(x)
	case s[0] >= '0' && s[0] <= '9' || s[0] == '*':
		return Classic(s)
	}
	return fromWords(strings.ToLower(s))
}

// Classic reads the five fields alone, as they stand in a table of cron.
func Classic(s string) (*Expr, error) {
	f := strings.Fields(s)
	if len(f) != 5 {
		return nil, wrong(usual, "The classic form has five fields: minute, hour, day, month and weekday. This has %d.", len(f))
	}
	e := &Expr{text: strings.Join(f, " "), dayStar: f[2][0] == '*', weekdayStar: f[4][0] == '*'}
	var err error
	if e.minute, err = field(f[0], "minute", 0, 59, nil); err != nil {
		return nil, err
	}
	if e.hour, err = field(f[1], "hour", 0, 23, nil); err != nil {
		return nil, err
	}
	if strings.EqualFold(f[2], "l") {
		e.last = true
	} else if e.day, err = field(f[2], "day", 1, 31, nil); err != nil {
		return nil, err
	}
	if e.month, err = field(f[3], "month", 1, 12, monthNames); err != nil {
		return nil, err
	}
	if e.weekday, err = field(f[4], "weekday", 0, 7, weekdayNames); err != nil {
		return nil, err
	}
	if e.weekday&(1<<7) != 0 { // Sunday has two numbers
		e.weekday = e.weekday&^(1<<7) | 1
	}
	if e.Next(time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC), time.UTC).IsZero() {
		return nil, wrong(usual, "This day never comes.")
	}
	return e, nil
}

func field(s, name string, low, high int, names []string) (set uint64, err error) {
	bad := func() error { return wrong(usual, "“%s” does not fit the field for the %s.", s, name) }
	number := func(x string) (int, bool) {
		if i := slices.Index(names, strings.ToLower(x)); i >= 0 {
			return i + low, true
		}
		if x == "" || len(x) > 2 || strings.Trim(x, "0123456789") != "" {
			return 0, false
		}
		n, _ := strconv.Atoi(x)
		return n, n >= low && n <= high
	}
	for part := range strings.SplitSeq(s, ",") {
		span, by, stepped := strings.Cut(part, "/")
		step := 1
		if stepped {
			n, err := strconv.Atoi(by)
			if err != nil || n < 1 || n > high || strings.Trim(by, "0123456789") != "" {
				return 0, bad()
			}
			step = n
		}
		from, to := low, high
		if name == "weekday" {
			to = 6
		}
		if span != "*" {
			a, b, ranged := strings.Cut(span, "-")
			var ok bool
			if from, ok = number(a); !ok {
				return 0, bad()
			}
			to = from
			if ranged {
				if to, ok = number(b); !ok || to < from {
					return 0, bad()
				}
			} else if stepped {
				to = high
			}
		}
		for i := from; i <= to; i += step {
			set |= 1 << i
		}
	}
	return set, nil
}

func (e *Expr) String() string { return e.text }

const everyHour = 1<<24 - 1

func (e *Expr) fits(y int, m time.Month, d int, w time.Weekday) bool {
	if e.month&(1<<m) == 0 {
		return false
	}
	day := e.day&(1<<d) != 0 || e.last && d == time.Date(y, m+1, 0, 0, 0, 0, 0, time.UTC).Day()
	weekday := e.weekday&(1<<w) != 0
	if e.dayStar || e.weekdayStar {
		return day && weekday
	}
	return day || weekday
}

// Next is the first moment after t, or the zero time if there is none within
// many years.
func (e *Expr) Next(t time.Time, zone *time.Location) time.Time {
	if e.Start {
		return time.Time{}
	}
	here := t.In(zone)
	y, m, d := here.Date()
	for i := range 366 * 9 {
		// Noon in UTC: counting days must not depend on any clock.
		day := time.Date(y, m, d+i, 12, 0, 0, 0, time.UTC)
		yy, mm, dd := day.Date()
		if !e.fits(yy, mm, dd, day.Weekday()) {
			continue
		}
		if e.hour == everyHour {
			x := moment(yy, mm, dd, 0, 0, zone)
			end := moment(yy, mm, dd+1, 0, 0, zone)
			if !x.After(t) {
				x = t.Truncate(time.Minute).Add(time.Minute)
			}
			for ; x.Before(end); x = x.Add(time.Minute) {
				if e.minute&(1<<x.In(zone).Minute()) != 0 {
					return x
				}
			}
			continue
		}
		var best time.Time
		for h := range 24 {
			if e.hour&(1<<h) == 0 {
				continue
			}
			for set := e.minute; set != 0; set &= set - 1 {
				x := moment(yy, mm, dd, h, bits.TrailingZeros64(set), zone)
				if x.After(t) && (best.IsZero() || x.Before(best)) {
					best = x
				}
			}
			if !best.IsZero() {
				break
			}
		}
		if !best.IsZero() {
			return best
		}
	}
	return time.Time{}
}

// moment is when a clock on the wall shows this time: the first time if it
// does so twice, and the moment of the jump if it never does.
func moment(y int, m time.Month, d, h, min int, zone *time.Location) time.Time {
	t := time.Date(y, m, d, h, min, 0, 0, zone)
	want := time.Date(y, m, d, h, min, 0, 0, time.UTC)
	wall := func(x time.Time) time.Time {
		x = x.In(zone)
		return time.Date(x.Year(), x.Month(), x.Day(), x.Hour(), x.Minute(), x.Second(), 0, time.UTC)
	}
	start, end := t.ZoneBounds()
	if !wall(t).Equal(want) {
		// In the gap, which begins or ends this stretch of the zone.
		if !start.IsZero() && (end.IsZero() || t.Sub(start).Abs() < end.Sub(t).Abs()) {
			return start
		}
		return end
	}
	if !start.IsZero() {
		_, now := t.Zone()
		_, before := start.Add(-time.Second).In(zone).Zone()
		if x := t.Add(-time.Duration(before-now) * time.Second); before > now && x.Before(start) && wall(x).Equal(want) {
			return x
		}
	}
	return t
}

// List returns the next n moments.
func (e *Expr) List(t time.Time, zone *time.Location, n int) []time.Time {
	out := []time.Time{}
	for range n {
		if t = e.Next(t, zone); t.IsZero() {
			break
		}
		out = append(out, t)
	}
	return out
}

// Zone finds a time zone by its name.
func Zone(name string) (*time.Location, error) {
	if name == "" || name == "Local" {
		return nil, wrong("Europe/Berlin", "A time zone is missing.")
	}
	z, err := time.LoadLocation(name)
	if err != nil {
		return nil, wrong("Europe/Berlin", "“%s” is not a time zone.", name)
	}
	return z, nil
}

// Calendar is the same rule in the notation of systemd (OnCalendar=). There
// are two if a day may fit by its date or by its weekday. A rule for the start
// of the server has none.
func (e *Expr) Calendar() []string {
	if e.Start {
		return nil
	}
	part := func(set uint64, lo, hi int) string {
		var l []string
		for i := lo; i <= hi; i++ {
			if set&(1<<i) != 0 {
				l = append(l, fmt.Sprintf("%02d", i))
			}
		}
		if len(l) == hi-lo+1 {
			return "*"
		}
		return strings.Join(l, ",")
	}
	clock := part(e.hour, 0, 23) + ":" + part(e.minute, 0, 59) + ":00"
	month := part(e.month, 1, 12)
	date := "*-" + month + "-" + part(e.day, 1, 31)
	if e.last {
		date = "*-" + month + "~01"
	}
	week := ""
	if e.weekday != 1<<7-1 {
		var l []string
		for i, n := range weekdayNames {
			if e.weekday&(1<<i) != 0 {
				l = append(l, strings.ToUpper(n[:1])+n[1:])
			}
		}
		week = strings.Join(l, ",") + " "
	}
	if week != "" && !e.dayStar && !e.weekdayStar {
		return []string{week + "*-" + month + "-* " + clock, date + " " + clock}
	}
	return []string{week + date + " " + clock}
}
