package cron

import (
	"errors"
	"strings"
	"testing"
)

const table = "# m h dom mon dow command\r\n" +
	"MAILTO=\"ops@example.org\"\n" +
	"PATH=/opt/bin:/usr/bin\n\n" +
	"0 3 * * * /opt/backup.sh >/dev/null 2>&1\n" +
	"\t*/5 * * * *\t cd /srv && ./poll  --all\n" +
	"PATH = /bin\n" +
	"@daily date +\\%F >> /tmp/x\n" +
	"5 4 * * 1 mail -s hi me%Hello,%%Bye\n" +
	"#0 1 * * * old\n" +
	"what is this\n" +
	"1 2 3 4\n" +
	"0 1 * * * last without an end"

func TestAUT02_T01_ReadsATable(t *testing.T) {
	l := Parse(table, false)
	if len(l) != 7 {
		t.Fatalf("%d entries: %+v", len(l), l)
	}
	if e := l[0]; e.Line != 5 || e.When != "0 3 * * *" || !e.Silent || e.Env["PATH"] != "/opt/bin:/usr/bin" || e.Env["MAILTO"] != "ops@example.org" || Audible(e.Command) != "/opt/backup.sh" {
		t.Errorf("%+v", e)
	}
	if e := l[1]; e.When != "*/5 * * * *" || e.Command != "cd /srv && ./poll  --all" || e.Silent {
		t.Errorf("%+v", e)
	}
	if e := l[2]; e.When != "@daily" || e.Command != "date +%F >> /tmp/x" || e.Env["PATH"] != "/bin" || l[0].Env["PATH"] == "/bin" {
		t.Errorf("%+v", e)
	}
	if e := l[3]; e.Command != "mail -s hi me" || e.Input != "Hello,\n\nBye" {
		t.Errorf("%+v", e)
	}
	// T02: shown as it is.
	if !l[5].Odd || l[5].Text != "1 2 3 4" {
		t.Errorf("%+v", l[5])
	}
}

func TestReadsTheTableOfTheSystem(t *testing.T) {
	l := Parse("17 * * * * root cd / && run-parts --report /etc/cron.hourly\n* * * * * ;rm x\n", true)
	if l[0].Account != "root" || l[0].Command != "cd / && run-parts --report /etc/cron.hourly" || !l[1].Odd {
		t.Fatalf("%+v", l)
	}
}

func TestWhatIsSilent(t *testing.T) {
	for c, want := range map[string]string{
		"a >/dev/null 2>&1": "a", "a > /dev/null 2> /dev/null": "a", "a &>/dev/null": "a", "a >& /dev/null": "a", "a >> /dev/null 2>&1": "a",
		"a 2>&1": "a 2>&1", "a >/dev/null": "a >/dev/null", "a 2>/dev/null": "a 2>/dev/null", "a >/dev/null 2>&1 && b": "a >/dev/null 2>&1 && b",
	} {
		if got := Audible(c); got != want {
			t.Errorf("%q: %q", c, got)
		}
	}
}

// Taking a line and giving it back leaves every byte of the table as it was.
func TestAUT02_T08_GivesEveryLineBack(t *testing.T) {
	for _, e := range Parse(table, false) {
		took, err := Take(table, Print(table), e.Line, e.Text, "abc1", "2027-01-01")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(took, "\n") != strings.Count(table, "\n")+1 {
			t.Fatalf("%q", took)
		}
		// The old line must be a remark for cron.
		for _, x := range Parse(took, false) {
			if x.Line == e.Line+1 && (x.Taken != "abc1" || x.Text != e.Text || x.Command != e.Command) {
				t.Fatalf("%+v", x)
			}
		}
		again, err := Take(took, "old print", e.Line, e.Text, "abc1", "2027-01-01")
		if err != nil || again != took {
			t.Fatal("a second attempt changes something", err)
		}
		back, appended := Give(took, "abc1", e.Text)
		if back != table || appended {
			t.Fatalf("%q\n%q", back, table)
		}
		if twice, _ := Give(back, "abc1", e.Text); twice != table {
			t.Fatalf("given back twice: %q", twice)
		}
	}
}

func TestAUT02_NothingIsLostIfSomebodyElseEdits(t *testing.T) {
	if _, err := Take(table, Print(table+"\n"), 5, strings.Split(table, "\n")[4], "abc1", "x"); !errors.Is(err, ErrChanged) {
		t.Fatal(err)
	}
	if _, err := Take(table, Print(table), 5, "another line", "abc1", "x"); !errors.Is(err, ErrChanged) {
		t.Fatal(err)
	}
	for _, id := range []string{"", "a#b", "a\nb", "../x"} {
		if _, err := Take(table, Print(table), 5, strings.Split(table, "\n")[4], id, "x"); err == nil {
			t.Error(id)
		}
	}
	// The remark was deleted by hand: the line comes back at the end.
	back, appended := Give("0 1 * * * x", "abc1", "0 3 * * * y")
	if back != "0 1 * * * x\n0 3 * * * y\n" || !appended {
		t.Fatalf("%q", back)
	}
	// Two taken lines do not disturb each other.
	a, _ := Take(table, Print(table), 5, strings.Split(table, "\n")[4], "one", "x")
	b, err := Take(a, Print(a), 7, strings.Split(a, "\n")[6], "two", "x")
	if err != nil {
		t.Fatal(err)
	}
	c, _ := Give(b, "one", "")
	if d, _ := Give(c, "two", ""); d != table {
		t.Fatalf("%q", d)
	}
}

func FuzzTakeAndGive(f *testing.F) {
	f.Add(table, 5)
	f.Fuzz(func(t *testing.T, s string, line int) {
		l := strings.Split(s, "\n")
		if line < 1 || line > len(l) || strings.Contains(s, "#nova:") || strings.Contains(s, remark) {
			return
		}
		took, err := Take(s, Print(s), line, l[line-1], "id", "now")
		if err != nil {
			t.Fatal(err)
		}
		if back, _ := Give(took, "id", l[line-1]); back != s {
			t.Fatalf("%q became %q", s, back)
		}
	})
}
