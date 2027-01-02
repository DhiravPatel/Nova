package sec

import (
	"os"
	"os/exec"
	"slices"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/helper/alone"
	"github.com/nova-desktop/nova/internal/helper/sec/secapi"
	"github.com/nova-desktop/nova/internal/ops"
)

// With the real program of sudo, in a copy of /etc:
// tools/vm testroot ./internal/helper/sec/ -test.run SEC12
func TestSEC12_T07_TheRealRules(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root")
	}
	alone.Run(t)
	if err := os.WriteFile("/etc/sudoers.d/nvsec", []byte("User_Alias NVS = nvgone, %nvgroup\nCmnd_Alias EDIT = /usr/bin/vim /etc/hosts, sudoedit /srv/x\nNVS ALL = (root) NOPASSWD: EDIT, !/usr/bin/su\n#4242 ALL=(postgres) /usr/bin/psql\n"), 0o440); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("/usr/sbin/visudo", "-c").CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	h := &helper{system: here()}
	begin := time.Now()
	out, err := h.accounts(&ops.Call{Context: t.Context()}, struct{}{})
	if err != nil || out.RulesProblem != "" {
		t.Fatal(out.RulesProblem, err)
	}
	if d := time.Since(begin); d > 2*time.Second {
		t.Errorf("it took %s", d)
	}
	var seen []string
	for _, r := range out.Rules {
		if !slices.Contains(r.Files, "/etc/sudoers.d/nvsec") {
			continue
		}
		seen = append(seen, r.Kind+" "+r.Name)
		if !r.Missing {
			t.Errorf("%+v", r)
		}
		if r.Name == "#4242" {
			if r.Root || r.Free || r.As[0] != "postgres" {
				t.Errorf("%+v", r)
			}
		} else if !r.Root || r.All || !r.Free || r.Commands[0].Root != "starts" {
			t.Errorf("%+v", r)
		}
	}
	if !slices.Equal(seen, []string{"user nvgone", "group nvgroup", "user #4242"}) {
		t.Errorf("%v", seen)
	}
	if i := slices.IndexFunc(out.Accounts, func(a secapi.Account) bool { return a.Name == "root" }); i < 0 || out.Accounts[i].Running == 0 {
		t.Errorf("root: %+v", out.Accounts)
	}
}
