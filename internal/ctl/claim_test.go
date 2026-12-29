package ctl

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/diag"
	"github.com/nova-desktop/nova/internal/modules/ins"
	"github.com/nova-desktop/nova/internal/paths"
)

func TestINS07_TunnelCommand(t *testing.T) {
	for _, c := range []struct {
		in   ins.CodeIn
		want string
	}{
		{ins.CodeIn{Account: "robin", Address: "203.0.113.20", SSHPort: 22}, "ssh -N -L 8443:localhost:8443 -L 8444:localhost:8444 robin@203.0.113.20"},
		{ins.CodeIn{Account: "robin", Address: "2001:db8::1", SSHPort: 2222}, "ssh -N -L 8443:localhost:8443 -L 8444:localhost:8444 -p 2222 robin@2001:db8::1"},
		{ins.CodeIn{}, "ssh -N -L 8443:localhost:8443 -L 8444:localhost:8444 YOUR-ACCOUNT@ADDRESS-OF-THIS-SERVER"},
	} {
		if got := tunnel(c.in); got != c.want {
			t.Errorf("%s, wanted %s", got, c.want)
		}
	}
}

func TestIAM10_CoreIsAway(t *testing.T) {
	var out, bad bytes.Buffer
	e := &Env{Context: context.Background(), Dirs: paths.Dev(t.TempDir()), In: strings.NewReader("x\n"), Out: &out, ErrOut: &bad}
	if n := run(e, []string{"recover"}); n != 1 || !strings.Contains(bad.String(), "nothing was changed") || !strings.Contains(bad.String(), "nova doctor") {
		t.Fatal(n, bad.String())
	}
	bad.Reset()
	if n := run(e, []string{"claim-code"}); n != 1 || !strings.Contains(bad.String(), "nothing was changed") {
		t.Fatal(n, bad.String())
	}
	if n := run(e, []string{"doctor"}); n != 1 || !strings.Contains(out.String(), "BROKEN") {
		t.Fatal(n, out.String())
	}
	if n := run(e, []string{"fly"}); n != 2 {
		t.Fatal(n)
	}
	if os.Geteuid() != 0 {
		e.Dirs.Dev = false
		bad.Reset()
		for _, c := range []string{"claim-code", "recover", "status"} {
			if n := run(e, []string{c}); n != 1 || !strings.Contains(bad.String(), "ROOT-ONLY") {
				t.Fatal(c, n, bad.String())
			}
		}
	}
}

// Every finding of the doctor has words, on the console and on the page.
func TestINS12_EveryFindingHasWords(t *testing.T) {
	var page struct {
		Found map[string]map[string]string `json:"found"`
	}
	b, err := os.ReadFile("../../web/src/apps/welcome/en.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &page); err != nil {
		t.Fatal(err)
	}
	var keys []string
	for k := range words {
		keys = append(keys, k)
		if page.Found[k]["is"] == "" || (words[k][1] == "") != (page.Found[k]["fix"] == "") {
			t.Errorf("%s: the page says %v", k, page.Found[k])
		}
	}
	src, err := os.ReadFile("../diag/diag.go")
	if err != nil {
		t.Fatal(err)
	}
	found := regexp.MustCompile(`Finding(?:: | = |, .* = [^\n]*, )"([a-z-]+)"`).FindAllStringSubmatch(string(src), -1)
	if len(found) < 10 {
		t.Fatal("the marks were not found in the source")
	}
	for _, f := range found {
		if !slices.ContainsFunc(keys, func(k string) bool { return strings.HasSuffix(k, "/"+f[1]) }) && page.Found["address/"+f[1]] == nil {
			t.Errorf("%s has no words", f[1])
		}
	}
	if got := say("%[missing]v and %[port]v", diag.Link{Data: map[string]any{"missing": []string{"core", "helper"}, "port": 1}}); got != "core, helper and 1" {
		t.Error(got)
	}
}
