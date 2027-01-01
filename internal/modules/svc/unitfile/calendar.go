package unitfile

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Calendar is a time of systemd (OnCalendar=), exact to the second.
type Calendar struct {
	weekdays uint8 // 0 is Monday; 0 means all
	years    *span // nil means all
	months   uint16
	days     uint32 // 1 to 31
	fromEnd  bool   // days count from the end of the month
	hours    uint32
	minutes  uint64
	seconds  uint64
	zone     *time.Location
	text     string
}

type span struct{ l [][3]int } // from, to, step

func (s *span) has(y int) bool {
	return slices.ContainsFunc(s.l, func(x [3]int) bool { return y >= x[0] && y <= x[1] && (y-x[0])%x[2] == 0 })
}

var errCalendar = errors.New("unitfile: this is not a time")

var shorts = map[string]string{"minutely": "*-*-* *:*:00", "hourly": "*-*-* *:00:00", "daily": "*-*-* 00:00:00", "monthly": "*-*-01 00:00:00", "weekly": "Mon *-*-* 00:00:00",
	"yearly": "*-01-01 00:00:00", "annually": "*-01-01 00:00:00", "quarterly": "*-01,04,07,10-01 00:00:00", "semiannually": "*-01,07-01 00:00:00"}

var weekdays = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}

func (c *Calendar) String() string { return c.text }

// set reads "*", "5", "1..5", "0/15", "1..10/2" and lists of them.
func set(s string, lo, hi int) (uint64, error) {
	var out uint64
	for x := range strings.SplitSeq(s, ",") {
		body, stepText, stepped := strings.Cut(x, "/")
		step := 1
		if stepped {
			n, err := strconv.Atoi(stepText)
			if err != nil || n < 1 {
				return 0, errCalendar
			}
			step = n
		}
		from, to := lo, hi
		if body != "*" {
			a, b, ranged := strings.Cut(body, "..")
			n, err := number(a)
			if err != nil {
				return 0, err
			}
			from = n
			switch {
			case ranged:
				if to, err = number(b); err != nil {
					return 0, err
				}
			case !stepped:
				to = n
			}
		}
		if from < lo || to > hi || from > to {
			return 0, errCalendar
		}
		for i := from; i <= to; i += step {
			out |= 1 << i
		}
	}
	return out, nil
}

func number(s string) (int, error) {
	if s == "" || len(s) > 4 || strings.Trim(s, "0123456789") != "" {
		return 0, errCalendar
	}
	return strconv.Atoi(s)
}

// ParseCalendar reads a time of systemd. Parts of seconds are not supported.
func ParseCalendar(s string) (*Calendar, error) {
	c := &Calendar{text: strings.Join(strings.Fields(s), " "), months: 1<<13 - 2, days: 1<<32 - 2, hours: 0, minutes: 0, seconds: 1}
	f := strings.Fields(s)
	if len(f) == 0 {
		return nil, errCalendar
	}
	if x := shorts[strings.ToLower(f[0])]; x != "" {
		f = append(strings.Fields(x), f[1:]...)
	}
	if n := len(f); n > 1 {
		if last := f[n-1]; last == "UTC" || strings.Contains(last, "/") && last[0] >= 'A' && last[0] <= 'Z' {
			z, err := time.LoadLocation(last)
			if err != nil {
				return nil, errCalendar
			}
			c.zone, f = z, f[:n-1]
		}
	}
	if l := strings.ToLower(f[0]); l[0] >= 'a' && l[0] <= 'z' {
		for x := range strings.SplitSeq(strings.TrimSuffix(l, ","), ",") {
			a, b, ranged := strings.Cut(x, "..")
			if !ranged {
				a, b, ranged = strings.Cut(x, "-") // an older form
			}
			day := func(n string) int {
				return slices.IndexFunc(weekdays, func(w string) bool {
					return n == w || n == strings.ToLower(fullDays[slices.Index(weekdays, w)])
				})
			}
			i, j := day(a), day(a)
			if ranged {
				j = day(b)
			}
			if i < 0 || j < 0 {
				return nil, errCalendar
			}
			for ; ; i = (i + 1) % 7 {
				c.weekdays |= 1 << i
				if i == j {
					break
				}
			}
		}
		f = f[1:]
	}
	if c.weekdays == 1<<7-1 {
		c.weekdays = 0
	}
	clock := ""
	if len(f) > 0 && !strings.Contains(f[0], ":") {
		if err := c.date(f[0]); err != nil {
			return nil, err
		}
		f = f[1:]
	}
	if len(f) > 0 {
		clock, f = f[0], f[1:]
	}
	if len(f) > 0 {
		return nil, errCalendar
	}
	if clock == "" {
		c.hours, c.minutes = 1, 1
		return c, nil
	}
	p := strings.Split(clock, ":")
	if len(p) < 2 || len(p) > 3 {
		return nil, errCalendar
	}
	h, err := set(p[0], 0, 23)
	if err != nil {
		return nil, err
	}
	c.hours = uint32(h)
	if c.minutes, err = set(p[1], 0, 59); err != nil {
		return nil, err
	}
	if len(p) == 3 {
		c.seconds, err = set(p[2], 0, 59)
	}
	return c, err
}

var fullDays = []string{"Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday"}

func (c *Calendar) date(s string) error {
	day := ""
	if i := strings.IndexByte(s, '~'); i >= 0 {
		s, day, c.fromEnd = s[:i], s[i+1:], true
	}
	p := strings.Split(s, "-")
	if day != "" {
		p = append(p, day)
	}
	year := "*"
	switch len(p) {
	case 3:
		year, p = p[0], p[1:]
	case 2:
	default:
		return errCalendar
	}
	if year != "*" {
		c.years = &span{}
		for x := range strings.SplitSeq(year, ",") {
			body, st, stepped := strings.Cut(x, "/")
			a, b, ranged := strings.Cut(body, "..")
			from, err := number(a)
			if err != nil || from < 1970 {
				return errCalendar
			}
			to, step := from, 1
			if stepped {
				to = 2199
				if step, err = strconv.Atoi(st); err != nil || step < 1 {
					return errCalendar
				}
			}
			if ranged {
				if to, err = number(b); err != nil || to < from {
					return errCalendar
				}
			}
			c.years.l = append(c.years.l, [3]int{from, to, step})
		}
	}
	m, err := set(p[0], 1, 12)
	if err != nil {
		return err
	}
	d, err := set(p[1], 1, 31)
	c.months, c.days = uint16(m), uint32(d)
	return err
}

// Next is the first moment after t, or zero if there is none. Times that a
// change of the clock leaves out are skipped as systemd does.
func (c *Calendar) Next(t time.Time, zone *time.Location) time.Time {
	if c.zone != nil {
		zone = c.zone
	}
	l := t.In(zone)
	y, mo, d := l.Date()
	for range 366 * 30 {
		day := time.Date(y, mo, d, 12, 0, 0, 0, zone)
		y, mo, d = day.Date()
		if c.years != nil && !slices.ContainsFunc(c.years.l, func(x [3]int) bool { return x[1] >= y }) {
			return time.Time{}
		}
		if c.fits(day) {
			for h := range 24 {
				if c.hours&(1<<h) == 0 {
					continue
				}
				for m := range 60 {
					if c.minutes&(1<<m) == 0 {
						continue
					}
					for s := range 60 {
						if c.seconds&(1<<s) == 0 {
							continue
						}
						x := time.Date(y, mo, d, h, m, s, 0, zone)
						if x.Hour() == h && x.Minute() == m && x.After(t) {
							return x
						}
					}
				}
			}
		}
		d++
	}
	return time.Time{}
}

func (c *Calendar) fits(day time.Time) bool {
	y, m, d := day.Date()
	if c.years != nil && !c.years.has(y) || c.months&(1<<m) == 0 || c.weekdays != 0 && c.weekdays&(1<<((int(day.Weekday())+6)%7)) == 0 {
		return false
	}
	if c.fromEnd {
		d = time.Date(y, m+1, 0, 12, 0, 0, 0, time.UTC).Day() - d + 1
	}
	return c.days&(1<<d) != 0
}

// Classic is the same rule in the five fields of cron, if it has one.
func (c *Calendar) Classic() (string, bool) {
	if c.years != nil || c.zone != nil || c.seconds != 1 || c.weekdays != 0 && c.days != 1<<32-2 || c.fromEnd && c.days != 1<<1 {
		return "", false
	}
	list := func(set uint64, lo, hi int) string {
		var l []string
		for i := lo; i <= hi; i++ {
			if set&(1<<i) != 0 {
				l = append(l, strconv.Itoa(i))
			}
		}
		if len(l) == hi-lo+1 {
			return "*"
		}
		return strings.Join(l, ",")
	}
	day := list(uint64(c.days), 1, 31)
	if c.fromEnd {
		day = "L"
	}
	var week uint64
	for i := range 7 {
		if c.weekdays&(1<<i) != 0 {
			week |= 1 << ((i + 1) % 7)
		}
	}
	w := "*"
	if week != 0 {
		w = list(week, 0, 6)
	}
	return strings.Join([]string{list(c.minutes, 0, 59), list(uint64(c.hours), 0, 23), day, list(uint64(c.months), 1, 12), w}, " "), true
}
