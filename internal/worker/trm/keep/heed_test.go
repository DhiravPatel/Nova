package keep

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/worker/trm/marks"
	"github.com/nova-desktop/nova/internal/worker/trm/past"
)

func (v *view) taken() {
	v.s.t.Helper()
	v.wait("the message that another view took over", func() bool { return v.took && v.gone })
}

func (v *view) all() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return string(v.out)
}

func (s *shell) wait(what string, ok func(Info) bool) Info {
	s.t.Helper()
	var i Info
	for range 200 {
		var err error
		if i, err = Ask(context.Background(), s.sock, Request{Op: "info"}); err != nil {
			i, _ = ReadInfo(s.dir)
		}
		if ok(i) {
			return i
		}
		time.Sleep(25 * time.Millisecond)
	}
	s.t.Fatalf("waited in vain for %s: %+v last %+v rang %+v raised %+v", what, i, i.Last, i.Rang, i.Raised)
	return i
}

// reporting is a shell that reports its commands as the scripts do, without
// needing a modern bash on every machine.
const reporting = `m() { printf '\033]7733;w0rd;%s\007' "$1"; }
m "P;/srv/shop"; printf '$ '; m B
while IFS= read -r l; do
  case "$l" in
    " "*) m "C;=;${last}";;
    *) last="$l"; m "C;+;$l";;
  esac
  eval "$l"; m "D;$?"; m "P;/srv/shop"; printf '$ '; m B
done`

func reports(c *Config) { c.Word = "w0rd" }

func TestTRM14_T01_FinishedAndFailed(t *testing.T) {
	s := open(t, reporting, reports)
	s.wait("marks", func(i Info) bool { return i.Marks })
	s.ask(Request{Op: "bell", Bell: &Bell{Finished: true, Outside: true}})
	s.ask(Request{Op: "type", Text: "sleep 0.3", Tag: "x1"})
	i := s.wait("the ring", func(i Info) bool { return i.Rang != nil })
	if r := i.Rang; r.Why != "finished" || r.Program != "sleep" || r.Ms < 250 || !r.Outside || r.Seen || i.Bell != nil || i.Last.Tag != "x1" || i.Last.Code != 0 {
		t.Fatalf("%+v %+v", i.Rang, i.Last)
	}
	s.ask(Request{Op: "bell", Bell: &Bell{Failed: true}})
	s.ask(Request{Op: "type", Text: "true"})
	s.wait("the end", func(i Info) bool { return i.Last.N == 2 })
	s.ask(Request{Op: "bell", Bell: &Bell{Failed: true}})
	s.ask(Request{Op: "type", Text: "(exit 7)"})
	if i = s.wait("the second ring", func(i Info) bool { return i.Rang.N == 2 }); i.Rang.Why != "failed" || i.Rang.Code != 7 {
		t.Fatalf("%+v", i.Rang)
	}
}

func TestTRM14_T02_WithoutReports(t *testing.T) {
	s := open(t, "")
	for _, b := range []Bell{{Finished: true}, {Failed: true}} {
		if _, err := Ask(context.Background(), s.sock, Request{Op: "bell", Bell: &b}); err == nil || !strings.Contains(err.Error(), NoMarks) {
			t.Fatal(err)
		}
	}
	s.ask(Request{Op: "bell", Bell: &Bell{Text: "ready now"}})
	c := s.attach(Request{Visible: true})
	c.typ("printf 'rea\\033[1mdy \\033[0m'; sleep 0.2; echo now\n")
	if i := s.wait("the text", func(i Info) bool { return i.Rang != nil }); i.Rang.Why != "text" || !i.Rang.Seen {
		t.Fatalf("%+v", i.Rang)
	}
	s.ask(Request{Op: "bell", Bell: &Bell{SilentMs: 300}})
	c.typ("printf 'Continue? '; sleep 2\n")
	if i := s.wait("silence", func(i Info) bool { return i.Rang.N == 2 }); i.Rang.Why != "silent" || !i.Rang.Asks {
		t.Fatalf("%+v", i.Rang)
	}
}

// TRM-R5: what is merely printed cannot pretend to be a report of the shell.
func TestTRMR5_ImitatedMarks(t *testing.T) {
	s := open(t, reporting, reports)
	s.wait("marks", func(i Info) bool { return i.Marks })
	s.ask(Request{Op: "bell", Bell: &Bell{Finished: true}})
	s.ask(Request{Op: "type", Text: `printf '\033]7733;;D;0\007\033]7733;other;D;0\007\033]133;D;0\007'; sleep 0.5`})
	time.Sleep(200 * time.Millisecond)
	if i := s.ask(Request{Op: "info"}); i.Rang != nil || i.Last != nil {
		t.Fatalf("%+v %+v", i.Rang, i.Last)
	}
	s.wait("the real end", func(i Info) bool { return i.Rang != nil })
}

func TestTRM08_T01_Remembered(t *testing.T) {
	key := bytes.Repeat([]byte{1}, 32)
	dir := t.TempDir()
	s := open(t, reporting, reports, func(c *Config) {
		c.Person, c.Project = "ann", "shop"
		c.Past = &Past{dir, key}
	})
	s.wait("marks", func(i Info) bool { return i.Marks })
	for n, l := range []string{"true one", "false two", "export PASSWORD=zebra"} {
		s.ask(Request{Op: "type", Text: l})
		s.wait(l, func(i Info) bool { return i.Last != nil && i.Last.N == n+1 })
	}
	c := s.attach(Request{Visible: true})
	c.typ(" echo kept out\n")
	s.wait("the fourth", func(i Info) bool { return i.Last.N == 4 })
	time.Sleep(50 * time.Millisecond)
	b, _ := past.Open(dir, key, "ann")
	var l []past.Entry
	_ = b.Each(func(e past.Entry) bool { l = append(l, e); return true })
	if len(l) != 2 || l[0].Command != "false two" || l[0].Code != 1 || l[1].Command != "true one" || l[1].Folder != "/srv/shop" || l[1].Project != "shop" || l[1].At == 0 {
		t.Fatalf("%+v", l)
	}
}

func TestRBK02_TypedOnlyAtThePrompt(t *testing.T) {
	s := open(t, reporting, reports)
	s.wait("marks", func(i Info) bool { return i.Marks })
	for _, bad := range []string{"", "a\nb", "a\x1b[201~b", "a\x03", "a\rb", "a\u0085b"} {
		if _, err := Ask(context.Background(), s.sock, Request{Op: "type", Text: bad}); err == nil {
			t.Fatalf("typed: %q", bad)
		}
	}
	s.ask(Request{Op: "type", Text: "sleep 1"})
	if _, err := Ask(context.Background(), s.sock, Request{Op: "type", Text: "rm x"}); err == nil || !strings.Contains(err.Error(), IsBusy) {
		t.Fatal(err)
	}
}

func TestTRM13_StartAction(t *testing.T) {
	s := open(t, reporting, reports, func(c *Config) { c.Start = "echo be''gun" })
	s.wait("the start", func(i Info) bool { return i.Last != nil && i.Last.N == 1 })
	p := open(t, "", func(c *Config) { c.Start = "echo be''gun" })
	c := p.attach(Request{Visible: true})
	c.until("begun")
}

func TestTRM04_T01_TakeOverAndWatch(t *testing.T) {
	s := open(t, "")
	a := s.attach(Request{Client: "a", Visible: true, Cols: 100, Rows: 30})
	a.typ("echo fi''rst\n")
	a.until("first")
	// Watch as well, without changing the size.
	b := s.attach(Request{Client: "b", Visible: true, Cols: 40, Rows: 10, Size: FitKeep})
	b.until("first")
	if i := s.wait("two views", func(i Info) bool { return i.Viewers == 2 }); i.Cols != 100 || i.Rows != 30 {
		t.Fatalf("%dx%d", i.Cols, i.Rows)
	}
	// Both type, and everything arrives.
	a.typ("echo from''A\n")
	b.typ("echo from''B\n")
	a.until("fromA")
	a.until("fromB")
	// The smallest, then this window.
	m := ""
	_ = b.c.WriteJSON(Control{Size: &m})
	s.wait("the smallest size", func(i Info) bool { return i.Cols == 40 })
	m = FitMine
	_ = a.c.WriteJSON(Control{Size: &m})
	s.wait("the size of a", func(i Info) bool { return i.Cols == 100 })
	// Take over: both others are told and closed.
	c := s.attach(Request{Client: "c", Visible: true, Cols: 90, Rows: 20, Take: true, Size: FitMine})
	for _, v := range []*view{a, b} {
		v.taken()
	}
	if i := s.wait("one view", func(i Info) bool { return i.Viewers == 1 }); i.Cols != 90 {
		t.Fatal(i.Cols)
	}
	c.typ("echo st''ill\n")
	c.until("still")
}

func TestTRM09_T02_TimeOfAnElevatedShell(t *testing.T) {
	raised := func(d time.Duration) func(*Config) {
		return func(c *Config) {
			reports(c)
			now := time.Now()
			c.Raised = &Raised{Until: now.Add(d), Last: now.Add(time.Hour)}
		}
	}
	// Nothing runs: it ends at once.
	s := open(t, reporting, raised(700*time.Millisecond))
	if i := s.wait("the end", func(i Info) bool { return i.State == Ended }); i.Reason != ByTime {
		t.Fatalf("%+v", i)
	}
	// A program runs: it finishes, what was typed ahead does not.
	s = open(t, reporting, raised(900*time.Millisecond))
	s.wait("marks", func(i Info) bool { return i.Marks })
	s.ask(Request{Op: "type", Text: "sleep 2; echo do''ne"})
	c := s.attach(Request{Visible: true})
	i := s.wait("the time", func(i Info) bool { return i.Raised.Over })
	if !i.Busy || i.Program != "sleep" || i.State != Running {
		t.Fatalf("%+v", i)
	}
	c.typ("echo in''truder\n")
	c.until("done")
	s.wait("the end", func(i Info) bool { return i.State == Ended })
	if strings.Contains(c.all(), "intruder") {
		t.Fatal("a command began after the end of the time")
	}
	// Extended meanwhile: it goes on.
	s = open(t, reporting, raised(500*time.Millisecond))
	s.wait("marks", func(i Info) bool { return i.Marks })
	s.ask(Request{Op: "type", Text: "sleep 1.2"})
	s.wait("the time", func(i Info) bool { return i.Raised.Over })
	later := time.Now().Add(time.Minute)
	s.ask(Request{Op: "extend", Until: &later})
	s.wait("the next prompt", func(i Info) bool { return i.Last != nil })
	s.ask(Request{Op: "type", Text: "true"})
	s.wait("another command", func(i Info) bool { return i.Last.N == 2 && i.State == Running })
	never := time.Now().Add(100 * time.Hour)
	if i := s.ask(Request{Op: "extend", Until: &never}); i.Raised.Until.After(i.Raised.Last) {
		t.Fatal("longer than systemd allows")
	}
}

func TestTRM16_T02_PolitelyAndAtOnce(t *testing.T) {
	s := open(t, `trap '' HUP; echo ready; while :; do sleep 0.1; done`)
	c := s.attach(Request{Visible: true})
	c.until("ready")
	s.ask(Request{Op: "end", Polite: true})
	time.Sleep(700 * time.Millisecond)
	if i := s.ask(Request{Op: "info"}); i.State != Running {
		t.Fatal("it was killed")
	}
	s.ask(Request{Op: "end", Now: true})
	if i := s.wait("the end", func(i Info) bool { return i.State == Ended }); i.Reason != ByPerson {
		t.Fatal(i.Reason)
	}
}

// The scripts themselves, where the shells are installed.
func TestTRM08_RealShells(t *testing.T) {
	for _, name := range []string{"bash", "zsh", "fish"} {
		t.Run(name, func(t *testing.T) { realShell(t, name) })
	}
}

func realShell(t *testing.T, name string) {
	exe, err := exec.LookPath(name)
	if err != nil {
		t.Skip("not installed")
	}
	if name == "bash" {
		if b, _ := exec.Command(exe, "-c", "echo $((BASH_VERSINFO[0]*100+BASH_VERSINFO[1]))").Output(); len(b) < 4 || string(b) < "404" {
			t.Skip("too old: " + string(b))
		}
	}
	dir, key := t.TempDir(), bytes.Repeat([]byte{1}, 32)
	s := open(t, "", func(c *Config) {
		c.Shell, c.Args, c.Word, c.Person = exe, []string{"-" + name}, "w0rd", "ann"
		c.Past = &Past{dir, key}
		c.Env = append(c.Env, "HISTFILE="+c.Dir+"/old", "HISTCONTROL=ignoreboth", "HISTSIZE=100")
		ok := false
		if c.Args, c.Env, ok = marks.Prepare(exe, c.Word, c.Dir, c.Args, c.Env); !ok {
			t.Fatal("not prepared")
		}
	})
	s.wait("marks", func(i Info) bool { return i.Marks })
	c := s.attach(Request{Visible: true})
	run := func(l string, n int) Info {
		c.typ(l + "\r")
		return s.wait(fmt.Sprintf("%q", l), func(i Info) bool { return i.Last != nil && i.Last.N == n })
	}
	run("cd /usr/bin", 1)
	run(`printf '%s\n' "a;b\\c" | cat`, 2)
	if i := run("sh -c 'exit 3'", 3); i.Last.Code != 3 {
		t.Fatalf("%+v", i.Last)
	}
	run(" echo hidden", 4)
	run("true again", 5)
	run("true again", 6)
	time.Sleep(50 * time.Millisecond)
	b, _ := past.Open(dir, key, "ann")
	var l []string
	_ = b.Each(func(e past.Entry) bool { l = append(l, e.Command+"@"+e.Folder); return true })
	got := strings.Join(l, "\n")
	t.Log(got)
	if strings.Contains(got, "hidden") || !strings.Contains(got, `printf '%s\n' "a;b\\c" | cat@/usr/bin`) || strings.Count(got, "true again") != 2 {
		t.Fatalf("history:\n%s", got)
	}
}
