package prj_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/modules/prj"
	. "github.com/nova-desktop/nova/internal/modules/prj/prjtest"
)

// TestPRJ01_RealTemplates makes, starts, asks and removes every template with
// real runtimes, real downloads and, where there is one, the person's own
// systemd. It needs the network: NOVA_REAL=1, in the Linux machine.
func TestPRJ01_RealTemplates(t *testing.T) {
	if os.Getenv("NOVA_REAL") == "" {
		t.Skip("needs the network")
	}
	b := start(t, Options{Real: true})
	for _, x := range []struct{ id, says string }{{"static", "<title>"}, {"node-service", ""}, {"react", "/src/main.tsx"}, {"nextjs", "<html"}, {"python-service", ""}, {"empty", ""}} {
		t.Run(x.id, func(t *testing.T) {
			from := time.Now()
			id, j := b.make(M{"template": x.id, "name": "t-" + x.id, "anyway": true})
			if j.State != "succeeded" {
				t.Fatalf("%s: %v %v", j.Step, j.Error, j.Error.Data)
			}
			v := b.get(id)
			t.Logf("%s after %v, state %s", x.id, time.Since(from).Round(100*time.Millisecond), v.State)
			if x.id == "empty" {
				if v.State != "ready" {
					t.Error(v.State)
				}
			} else {
				port := v.Ports[0].Port
				code, text := page(port)
				t.Logf("port %d answers %d, %d bytes, listens beyond this server: %v, unit %s", port, code, len(text), v.Ports[0].Open, v.Parts[0].Now.Unit)
				if code != 200 || !strings.Contains(text, x.says) || v.State != "running" || v.Ports[0].Open {
					t.Errorf("%d %.300s", code, text)
				}
				if u := v.Parts[0].Now.Unit; u != "" {
					o, _ := exec.Command("systemctl", "--user", "show", u, "-p", "MemoryCurrent", "-p", "MemoryMax", "-p", "TasksCurrent").Output()
					t.Logf("%s", strings.ReplaceAll(string(o), "\n", " "))
				}
			}
			if o, err := exec.Command("git", "-C", v.Dir.Display(), "status", "--porcelain").Output(); err != nil || strings.Contains(string(o), "node_modules") || strings.Contains(string(o), ".venv") {
				t.Errorf("%v %s", err, o)
			}
			adm := b.As("Administrator").Confirmed()
			j = b.Job(adm, "projects.delete", M{"project": id, "name": v.Name, "folder": true}, v.Name)
			var g prj.Gone
			_ = json.Unmarshal(j.Result, &g)
			if j.State != "succeeded" || len(g.Stayed) != 0 {
				t.Errorf("%+v %+v", j.Error, g)
			}
			if x.id != "empty" {
				if code, _ := page(v.Ports[0].Port); code != 0 {
					t.Error("still answers")
				}
			}
		})
	}
}
