package when

import (
	"fmt"
	"math/bits"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const example = "every day at 03:00"

var (
	days   = []string{"sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"}
	months = []string{"january", "february", "march", "april", "may", "june", "july", "august", "september", "october", "november", "december"}
	clock  = regexp.MustCompile(`^(\d{1,2})(?:[:.](\d{1,2}))?\s*(am|pm)?$`)
	spread = regexp.MustCompile(`^every (?:(\d{1,3}) )?(minute|hour)s?$`)
	nth    = regexp.MustCompile(`^(\d{1,2})(?:st|nd|rd|th|\.)?$`)
)

// Clock reads a time of the day.
func Clock(s string) (h, m int, err error) {
	s = strings.ToLower(strings.TrimSpace(s))
	switch s {
	case "noon":
		return 12, 0, nil
	case "midnight":
		return 0, 0, nil
	}
	f := clock.FindStringSubmatch(s)
	if f == nil {
		return 0, 0, wrong("03:00", "“%s” is not a time.", s)
	}
	h, _ = strconv.Atoi(f[1])
	m, _ = strconv.Atoi(f[2])
	if f[3] != "" {
		if h < 1 || h > 12 {
			return 0, 0, wrong("03:00", "“%s” is not a time.", s)
		}
		if h %= 12; f[3] == "pm" {
			h += 12
		}
	}
	if h > 23 || m > 59 {
		return 0, 0, wrong("03:00", "“%s” is not a time.", s)
	}
	return h, m, nil
}

func items(s string) []string {
	out := strings.Split(strings.ReplaceAll(strings.ReplaceAll(s, ", and ", ","), " and ", ","), ",")
	for i := range out {
		out[i] = strings.TrimSpace(out[i])
	}
	return out
}

func fromWords(s string) (*Expr, error) {
	unknown := func() error { return wrong(example, "“%s” was not understood as a time.", s) }
	switch strings.TrimPrefix(s, "at ") {
	case "the start of the server", "start of the server", "server start", "with the server":
		return Parse("@reboot")
	}
	head, at, timed := strings.Cut(s, " at ")
	if x, ok := strings.CutPrefix(s, "at "); ok && !timed {
		head, at, timed = "every day", x, true
	}
	if f := spread.FindStringSubmatch(head); f != nil {
		n := 1
		if f[1] != "" {
			n, _ = strconv.Atoi(f[1])
		}
		if f[2] == "minute" {
			if n < 1 || n > 30 || 60%n != 0 || timed {
				return nil, wrong("every 15 minutes", "Only steps that fit evenly into an hour are possible, such as 5, 10, 15, 20 or 30 minutes.")
			}
			return Classic(every(n) + " * * * *")
		}
		minute := 0
		if timed {
			at = strings.TrimPrefix(strings.TrimPrefix(at, "minute "), ":")
			var err error
			if minute, err = strconv.Atoi(at); err != nil || minute < 0 || minute > 59 {
				return nil, wrong("every hour at minute 20", "“%s” is not a minute.", at)
			}
		}
		if n < 1 || n > 12 || 24%n != 0 {
			return nil, wrong("every 6 hours", "Only steps that fit evenly into a day are possible, such as 2, 3, 4, 6, 8 or 12 hours.")
		}
		return Classic(strconv.Itoa(minute) + " " + every(n) + " * * *")
	}
	if !timed {
		if head == "daily" || head == "every day" {
			return nil, wrong(example, "The time of the day is missing.")
		}
		return nil, unknown()
	}
	var hours, minutes []string
	for _, x := range items(at) {
		h, m, err := Clock(x)
		if err != nil {
			return nil, err
		}
		if t := strconv.Itoa(h); !slices.Contains(hours, t) {
			hours = append(hours, t)
		}
		if t := strconv.Itoa(m); !slices.Contains(minutes, t) {
			minutes = append(minutes, t)
		}
	}
	if len(minutes) > 1 {
		return nil, wrong("every day at 03:30 and 15:30", "Several times need the same minute. Make a second schedule for the other one.")
	}
	day, month, weekday, err := dates(head)
	if err != nil {
		return nil, err
	}
	if day == "" {
		return nil, unknown()
	}
	return Classic(strings.Join([]string{minutes[0], strings.Join(hours, ","), day, month, weekday}, " "))
}

func every(n int) string {
	if n == 1 {
		return "*"
	}
	return "*/" + strconv.Itoa(n)
}

// dates reads the part before the time of the day.
func dates(s string) (day, month, weekday string, err error) {
	switch s {
	case "every day", "daily", "each day":
		return "*", "*", "*", nil
	case "weekdays", "every weekday", "on weekdays", "every working day":
		return "*", "*", "1-5", nil
	case "weekends", "every weekend", "on weekends":
		return "*", "*", "0,6", nil
	}
	s = strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(s, "every "), "on "), "the ")
	var l []string
	if from, to, ok := strings.Cut(strings.TrimPrefix(s, "from "), " to "); ok { // from monday to friday
		name := func(x string) int {
			return slices.IndexFunc(days, func(d string) bool { return x == d || x == d[:3] })
		}
		if a, b := name(from), name(to); a >= 0 && b >= 0 {
			for l = []string{strconv.Itoa(a)}; a != b; l = append(l, strconv.Itoa(a)) {
				a = (a + 1) % 7
			}
			return "*", "*", strings.Join(l, ","), nil
		}
	}
	for _, x := range items(s) {
		i := slices.IndexFunc(days, func(d string) bool { return x == d || x == d+"s" || x == d[:3] })
		if i < 0 {
			l = nil
			break
		}
		l = append(l, strconv.Itoa(i))
	}
	if l != nil {
		return "*", "*", strings.Join(l, ","), nil
	}
	for _, end := range []string{" of every month", " of the month", " of each month", " every month"} {
		x, ok := strings.CutSuffix(s, end)
		if !ok {
			continue
		}
		x = strings.TrimPrefix(x, "day ")
		switch x {
		case "last day":
			return "L", "*", "*", nil
		case "first day":
			return "1", "*", "*", nil
		}
		for _, d := range items(x) {
			f := nth.FindStringSubmatch(d)
			if f == nil {
				return "", "", "", wrong("on day 1 of every month at 03:00", "“%s” is not a day of a month.", d)
			}
			l = append(l, f[1])
		}
		return strings.Join(l, ","), "*", "*", nil
	}
	if a, b, ok := strings.Cut(s, " "); ok { // 24 december, december 24
		for _, p := range [][2]string{{a, b}, {b, a}} {
			i := slices.IndexFunc(months, func(m string) bool { return p[1] == m || p[1] == m[:3] })
			if f := nth.FindStringSubmatch(p[0]); f != nil && i >= 0 {
				return f[1], strconv.Itoa(i + 1), "*", nil
			}
		}
	}
	return "", "", "", nil
}

func list(set uint64, name func(int) string) string {
	var l []string
	for ; set != 0; set &= set - 1 {
		l = append(l, name(bits.TrailingZeros64(set)))
	}
	if len(l) < 2 {
		return strings.Join(l, "")
	}
	return strings.Join(l[:len(l)-1], ", ") + " and " + l[len(l)-1]
}

func title(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

// step returns n if the set is exactly every n-th of size values from 0.
func step(set uint64, size int) int {
	n := size
	if x := set &^ 1; set&1 != 0 && x != 0 {
		n = bits.TrailingZeros64(x)
	}
	var want uint64
	for i := 0; i < size; i += n {
		want |= 1 << i
	}
	if n < size && size%n == 0 && want == set {
		return n
	}
	return 0
}

// Words says it for people.
func (e *Expr) Words() string {
	if e.Start {
		return "At the start of the server"
	}
	number := strconv.Itoa
	times := ""
	single := bits.OnesCount64(e.minute) == 1
	minute := bits.TrailingZeros64(e.minute)
	everyMinutes, everyHours := step(e.minute, 60), step(e.hour, 24)
	switch {
	case e.hour == everyHour && everyMinutes == 1:
		times = "every minute"
	case e.hour == everyHour && everyMinutes > 0:
		times = fmt.Sprintf("every %d minutes", everyMinutes)
	case e.hour == everyHour && single:
		times = fmt.Sprintf("every hour at minute %d", minute)
	case single && everyHours > 1 && bits.OnesCount64(e.hour) > 2:
		times = fmt.Sprintf("every %d hours at minute %d", everyHours, minute)
	case bits.OnesCount64(e.minute)*bits.OnesCount64(e.hour) <= 6:
		var l []string
		for h := range 24 {
			for m := range 60 {
				if e.hour&(1<<h) != 0 && e.minute&(1<<m) != 0 {
					l = append(l, fmt.Sprintf("%02d:%02d", h, m))
				}
			}
		}
		times = "at " + l[0]
		if len(l) > 1 {
			times = "at " + strings.Join(l[:len(l)-1], ", ") + " and " + l[len(l)-1]
		}
	case e.hour == everyHour:
		times = "every hour at the minutes " + list(e.minute, number)
	default:
		at := "at the minutes " + list(e.minute, number)
		if everyMinutes == 1 {
			at = "every minute"
		} else if everyMinutes > 0 {
			at = fmt.Sprintf("every %d minutes", everyMinutes)
		}
		times = at + " in the hours " + list(e.hour, number)
	}
	allDays, allWeekdays := e.day == (1<<32-1)&^1, e.weekday == 1<<7-1
	weekday := func(i int) string { return title(days[i]) }
	on, either := "", " and only on "
	if !e.dayStar && !e.weekdayStar {
		either = ", and also on "
	}
	switch {
	case e.last:
		on = "on the last day of the month"
	case !allDays:
		on = "on day " + list(e.day, number) + " of the month"
	}
	switch {
	case allWeekdays:
	case e.weekday == 0b0111110 && on == "":
		on = "from Monday to Friday"
	case on == "":
		on = "every " + list(e.weekday, weekday)
	default:
		on += either + list(e.weekday, weekday)
	}
	if e.month != (1<<13-1)&^1 {
		on = strings.TrimSpace(on + " in " + list(e.month, func(i int) string { return title(months[i-1]) }))
	}
	if on == "" {
		if strings.HasPrefix(times, "at ") {
			return "Every day " + times
		}
		return title(times)
	}
	if strings.HasPrefix(times, "at ") {
		return title(on) + " " + times
	}
	return title(times) + ", " + on
}

// Written is the rule in the form that a person can change and send back: in
// words if exactly the same rule is read from them, otherwise the classic form.
func (e *Expr) Written() string {
	if w := e.Words(); w != "" {
		if x, err := Parse(w); err == nil {
			a, b := *x, *e
			a.text, b.text = "", ""
			if a == b {
				return w
			}
		}
	}
	return e.text
}
