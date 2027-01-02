package trm

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/worker/trm/keep"
)

func rootByItself(t *testing.T) {
	t.Helper()
	if os.Getuid() == 0 {
		t.Skip("for an ordinary account with sudo")
	}
	if exec.Command(sudoExe, "-n", "/usr/bin/true").Run() != nil || exec.Command(runExe, "--version").Run() != nil {
		t.Skip("no sudo without a password, or no systemd")
	}
}

func active(id string) bool {
	return exec.Command("/usr/bin/systemctl", "is-active", "--quiet", unitOf(id)).Run() == nil
}

// The whole elevated shell with the real sudo and systemd: root in a unit of
// its own, commands reported, one at a time, and the end of everything in it
// when it is closed.
func TestTRM09_T01_RealRoot(t *testing.T) {
	rootByItself(t)
	b := newBench(t)
	i := b.open("ana", func(in *OpenIn) { in.Raised = &RaisedIn{Minutes: 5, Recorded: true} })
	t.Cleanup(func() { _ = exec.Command(sudoExe, "-n", "/usr/bin/systemctl", "stop", unitOf(i.ID)).Run() })
	if i.Raised == nil || !i.Raised.Recorded || time.Until(i.Raised.Until) > 5*time.Minute || time.Until(i.Raised.Last) > raisedMost+raisedGrace {
		t.Fatalf("%+v", i.Raised)
	}
	if _, err := call[OpenOut](b, "ana", "term.open", OpenIn{Limit: 9, Raised: &RaisedIn{Minutes: 5}}); code(err) != "TRM-09-ONE" {
		t.Fatal(err)
	}
	s := b.attach("ana", i.ID, nil)
	s.typ("echo i-am-$(id -u)-$(stty size | tr ' ' x); cat /proc/self/cgroup\n")
	s.until(t, "i-am-0-24x80")
	s.until(t, unitOf(i.ID))
	if trusted(paths.Small("marks")[0]) {
		// Started from a place that only root can change, with nova-keeper.
		s.typ("sh -c 'exit 5'\n")
		for s.last.Last == nil || s.last.Last.Code != 5 {
			if !s.step() {
				t.Fatalf("no marks: %v %+v", s.err, s.last)
			}
		}
		now, err := call[keep.Info](b, "ana", "term.extend", ExtendIn{i.ID, 60})
		if err != nil || time.Until(now.Raised.Until) < 59*time.Minute || now.Raised.Last != i.Raised.Last {
			t.Fatal(now, err)
		}
		t.Log("marks of root seen")
	}
	// A program that ignores everything and one in the background.
	mark := fmt.Sprintf("77%d", time.Now().UnixNano()%1e9)
	s.typ("(trap '' HUP TERM; nohup setsid sleep " + mark + " >/dev/null 2>&1 &) ; trap '' HUP TERM; echo st''arted; sleep " + mark + "\n")
	s.until(t, "started")
	left := func() bool { return exec.Command("/usr/bin/pgrep", "-f", "sleep "+mark).Run() == nil }
	if !left() {
		t.Fatal("the programs do not run")
	}
	l, err := call[ListOut](b, "ana", "term.list", struct{}{})
	if err != nil || l.Shells[0].Memory == 0 {
		t.Fatal(l, err)
	}
	now, err := call[keep.Info](b, "ana", "term.end", EndIn{ID: i.ID, Reason: keep.ByRights})
	if err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end) && (active(i.ID) || left()); time.Sleep(200 * time.Millisecond) {
	}
	if active(i.ID) || left() {
		t.Fatal("something of the elevated shell goes on")
	}
	wait(t, "the end", func() bool {
		now, err = call[keep.Info](b, "ana", "term.info", IDIn{i.ID})
		return err == nil && now.State == keep.Ended
	})
	if now.Reason != keep.ByRights {
		t.Fatalf("%+v", now)
	}
}

// The keeper is killed: the line is gone, and so is root.
func TestTRM09_KeeperKilled(t *testing.T) {
	rootByItself(t)
	b := newBench(t)
	i := b.open("ana", func(in *OpenIn) { in.Raised = &RaisedIn{Minutes: 5} })
	s := b.attach("ana", i.ID, nil)
	s.typ("echo up-$((40+2))\n")
	s.until(t, "up-42")
	raw, _ := os.ReadFile(b.root + "/" + i.ID + "/info.json")
	var whole keep.Info
	_ = json.Unmarshal(raw, &whole)
	if out, err := exec.Command("/usr/bin/kill", "-9", fmt.Sprint(whole.KeeperPid)).CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	for end := time.Now().Add(20 * time.Second); active(i.ID); time.Sleep(200 * time.Millisecond) {
		if time.Now().After(end) {
			_ = exec.Command(sudoExe, "-n", "/usr/bin/systemctl", "stop", unitOf(i.ID)).Run()
			t.Fatal("root goes on without NOVA")
		}
	}
}

func TestTRM09_Arguments(t *testing.T) {
	c := keep.Config{}
	c.ID, c.Account = "abcdefgh23456722", "ana"
	old := trusted
	defer func() { trusted = old }()
	trusted = func(string) bool { return true }
	c.Env = []string{"LANG=de_DE.UTF-8", "LD_PRELOAD=/tmp/x.so", "PATH=/home/ana/bin"}
	raise(&c, RaisedIn{Minutes: 500})
	all := strings.Join(c.Args, "\n")
	if strings.Contains(all, "LD_PRELOAD") || strings.Contains(all, "/home/ana") || !strings.Contains(all, "RuntimeMaxSec=7800") || !strings.Contains(all, "LANG=de_DE") || !strings.HasSuffix(all, "--\n/bin/sh\n-c\n"+guard) || c.Word == "" {
		t.Fatal(all)
	}
	if time.Until(c.Raised.Until) > raisedMost {
		t.Fatal(c.Raised)
	}
	trusted = func(string) bool { return false }
	c.Word = ""
	raise(&c, RaisedIn{Minutes: 5})
	if c.Word != "" {
		t.Fatal("root would run a program of somebody else")
	}
	if !onlyRoot("/usr/bin/env") || onlyRoot("relative") || onlyRoot("/tmp/x") {
		t.Fatal("onlyRoot")
	}
}
