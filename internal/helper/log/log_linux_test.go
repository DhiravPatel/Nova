package logs

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	"github.com/nova-desktop/nova/internal/ops"
)

func TestLOG02_T01_LinksAreRefused(t *testing.T) {
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	k := known{dir: d}
	p := func(n string) string { return filepath.Join(d, n) }
	if err := os.WriteFile(p("ok"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := open(k, "ok")
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	_ = os.Symlink("/etc/shadow", p("link"))
	_ = os.Mkdir(p("dir"), 0o700)
	_ = exec.Command("mkfifo", p("pipe")).Run()
	for _, n := range []string{"link", "dir", "pipe", "absent"} {
		if f, err := open(k, n); err == nil {
			f.Close()
			t.Errorf("%s was opened", n)
		}
	}
	_ = os.Link(p("ok"), p("second"))
	if f, err := open(k, "ok"); err == nil {
		f.Close()
		t.Error("a file with two names was opened")
	}
	if err := os.Symlink(d, d+"-l"); err == nil {
		defer os.Remove(d + "-l")
		_ = os.Remove(p("second"))
		if f, err := open(known{dir: d + "-l"}, "ok"); err == nil {
			f.Close()
			t.Error("a folder behind a link was opened")
		}
	}
}

func TestLOG02_T01_Journal(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root")
	}
	from := time.Now().UnixNano()
	if err := exec.Command("/usr/bin/systemd-run", "--wait", "--quiet", "--unit=ctr-log-test", "/bin/sh", "-c", `echo hello; echo "<3>bad thing"; printf 'raw \377 end\n'; head -c 60000 /dev/zero | tr '\0' y; echo`).Run(); err != nil {
		t.Skip("no systemd: ", err)
	}
	_ = exec.Command("/usr/bin/journalctl", "--sync").Run()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := command(ctx, arguments(logapi.FollowIn{Kind: logapi.Service, Name: "ctr-log-test.service", Place: logapi.Place{Since: from, Lines: 100, Limit: 100}})...)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Wait() }()
	r := bufio.NewReader(out)
	seen := map[string]string{}
	long := 0
	for {
		l, err := entry(r)
		if err != nil {
			break
		}
		if strings.HasPrefix(l.Text, "yyy") {
			long += len(l.Text) + l.Cut
			continue
		}
		seen[l.Text] = l.Level
		if l.At == 0 || l.Pos == "" {
			t.Errorf("%+v", l)
		}
	}
	if _, ok := seen["hello"]; !ok || seen["bad thing"] != "error" || long != 60000 {
		t.Errorf("%.500v %d", seen, long)
	}
	if _, ok := seen["raw \xff end"]; !ok {
		t.Errorf("%.500q", seen)
	}
	l, err := sources(&ops.Call{Context: ctx})
	b, _ := json.Marshal(l)
	if err != nil || !strings.Contains(string(b), "ctr-log-test.service") {
		t.Errorf("%v %.500s", err, b)
	}
}
