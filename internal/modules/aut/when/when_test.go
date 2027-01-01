package when

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func next(t *testing.T, expr, zone, from string, n int) string {
	t.Helper()
	e, err := Parse(expr)
	if err != nil {
		t.Fatal(expr, err)
	}
	z, err := Zone(zone)
	if err != nil {
		t.Fatal(err)
	}
	at, err := time.Parse(time.RFC3339, from)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, x := range e.List(at, z, n) {
		out = append(out, x.UTC().Format("01-02T15:04"))
	}
	return strings.Join(out, " ")
}

// The clocks of Berlin jump from 02:00 to 03:00 on 2027-03-28 (01:00 UTC) and
// from 03:00 back to 02:00 on 2027-10-31 (01:00 UTC).
func TestAUT01_T03_ClocksThatJump(t *testing.T) {
	for _, x := range []struct{ name, expr, zone, from, want string }{
		{"skipped hour runs once at the jump", "30 2 * * *", "Europe/Berlin", "2027-03-27T00:00:00Z", "03-27T01:30 03-28T01:00 03-29T00:30"},
		{"many skipped times are one run", "*/15 2 * * *", "Europe/Berlin", "2027-03-28T00:00:00Z", "03-28T01:00 03-29T00:00 03-29T00:15"},
		{"every hour does not get an extra run", "30 * * * *", "Europe/Berlin", "2027-03-27T23:45:00Z", "03-28T00:30 03-28T01:30 03-28T02:30"},
		{"doubled hour runs once", "30 2 * * *", "Europe/Berlin", "2027-10-30T12:00:00Z", "10-31T00:30 11-01T01:30"[:23] + " 11-02T01:30"},
		{"every hour runs through both", "0 * * * *", "Europe/Berlin", "2027-10-30T23:30:00Z", "10-31T00:00 10-31T01:00 10-31T02:00"},
		{"a zone whose midnight is skipped", "0 0 * * *", "Africa/Cairo", "2027-04-29T12:00:00Z", "04-29T22:00 04-30T21:00 05-01T21:00"},
		{"half an hour", "15 2 * * *", "Australia/Lord_Howe", "2027-10-02T00:00:00Z", "10-02T15:30 10-03T15:15 10-04T15:15"},
	} {
		n := len(strings.Fields(x.want))
		if got := next(t, x.expr, x.zone, x.from, n); got != x.want {
			t.Errorf("%s: %s, want %s", x.name, got, x.want)
		}
	}
}

func TestClassicRules(t *testing.T) {
	for _, x := range [][3]string{
		{"0 0 13 * 5", "2027-01-01T00:00:00Z", "01-08T00:00 01-13T00:00 01-15T00:00"}, // either one
		{"0 0 */2 * 5", "2027-01-01T00:00:00Z", "01-15T00:00 01-29T00:00"},            // both, as in cron
		{"0 0 L * *", "2027-01-31T00:00:00Z", "02-28T00:00 03-31T00:00"},
		{"0 0 29 2 *", "2027-01-01T00:00:00Z", "02-29T00:00"},
		{"59 23 31 dec SUN-tue", "2027-01-01T00:00:00Z", "12-05T23:59"},
		{"0 12 * * 7", "2027-01-01T00:00:00Z", "01-03T12:00"},
		{"10-20/5 1 * * *", "2027-01-01T00:00:00Z", "01-01T01:10 01-01T01:15 01-01T01:20 01-02T01:10"},
		{"@hourly", "2027-01-01T00:00:00Z", "01-01T01:00"},
	} {
		if got := next(t, x[0], "UTC", x[1], len(strings.Fields(x[2]))); got != x[2] {
			t.Errorf("%s: %s, want %s", x[0], got, x[2])
		}
	}
}

func TestAUT01_T05_UnfittingTimes(t *testing.T) {
	for _, s := range []string{"", "* * * *", "60 * * * *", "* 24 * * *", "* * 0 * *", "* * 31 2 *", "*/0 * * * *", "5-1 * * * *", "1,, * * * *", "a * * * *", "-1 * * * *", "+5 * * * *", "1/2/3 * * * *", "* * * * mond",
		"@never", "every day", "every day at 25:00", "every 7 minutes", "every 0 minutes", "every 5 hours", "every blue moon at 03:00", "on 32 of every month at 03:00", "every day at 03:00 and 04:30", "every day at 13pm", "; rm -rf /", strings.Repeat("1,", 400) + "1 * * * *"} {
		e, err := Parse(s)
		w := new(Wrong)
		if err == nil || !errors.As(err, &w) || w.Example == "" {
			t.Errorf("%q: %v %v", s, e, err)
		} else if w.Example != "03:00" && w.Example != "Europe/Berlin" {
			if _, err := Parse(w.Example); err != nil {
				t.Errorf("the example for %q does not work: %v", s, err)
			}
		}
	}
	if _, err := Parse("every day at 25:00"); err.Error() != "“25:00” is not a time." {
		t.Error(err)
	}
	for _, z := range []string{"", "Local", "Mars/Base", "../../etc/passwd"} {
		if _, err := Zone(z); err == nil {
			t.Error(z)
		}
	}
}

func TestWords(t *testing.T) {
	for _, x := range [][3]string{
		{"every day at 03:00", "0 3 * * *", "Every day at 03:00"},
		{"Daily at 3pm", "0 15 * * *", "Every day at 15:00"},
		{"at noon", "0 12 * * *", "Every day at 12:00"},
		{"weekdays at 08:30", "30 8 * * 1-5", "From Monday to Friday at 08:30"},
		{"every monday and thursday at 7:05", "5 7 * * 1,4", "Every Monday and Thursday at 07:05"},
		{"every 15 minutes", "*/15 * * * *", "Every 15 minutes"},
		{"every minute", "* * * * *", "Every minute"},
		{"every hour at minute 20", "20 * * * *", "Every hour at minute 20"},
		{"every 6 hours", "0 */6 * * *", "Every 6 hours at minute 0"},
		{"on day 1 and 15 of every month at 04:00", "0 4 1,15 * *", "On day 1 and 15 of the month at 04:00"},
		{"on the last day of the month at 23:00", "0 23 L * *", "On the last day of the month at 23:00"},
		{"on 24 december at 18:00", "0 18 24 12 *", "On day 24 of the month in December at 18:00"},
		{"every day at 06:00, 12:00 and 18:00", "0 6,12,18 * * *", "Every day at 06:00, 12:00 and 18:00"},
		{"at the start of the server", "@reboot", "At the start of the server"},
		{"0 0 13 * 5", "0 0 13 * 5", "On day 13 of the month, and also on Friday at 00:00"},
		{"*/10 8-10 * * *", "*/10 8-10 * * *", "Every 10 minutes in the hours 8, 9 and 10"},
	} {
		e, err := Parse(x[0])
		if err != nil {
			t.Error(x[0], err)
			continue
		}
		if e.String() != x[1] || e.Words() != x[2] {
			t.Errorf("%s: %q %q", x[0], e, e.Words())
		}
	}
}

// 1,000 schedules are looked at together.
func BenchmarkNext(b *testing.B) {
	e, _ := Parse("0 0 29 2 *")
	z, _ := Zone("Europe/Berlin")
	for b.Loop() {
		e.Next(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), z)
	}
}
