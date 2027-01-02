package sec

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/accounts"
	"github.com/nova-desktop/nova/internal/helper/sec/secapi"
	"github.com/nova-desktop/nova/internal/ops"
)

// A spec as cvtsudoers 1.9.15 writes it; accounts_linux_test.go checks the
// real program.
func spec(who string, options string, commands ...string) string {
	l := []string{}
	for _, c := range commands {
		not := ""
		if strings.HasPrefix(c, "!") {
			c, not = c[1:], `,"negated":true`
		}
		b, _ := json.Marshal(c)
		l = append(l, `{"command":`+string(b)+not+`}`)
	}
	return `{"User_List":[` + who + `],"Host_List":[{"hostname":"ALL"}],"Cmnd_Specs":[{"runasusers":[{"username":"ALL"}],"Options":[` + options + `],"Commands":[` + strings.Join(l, ",") + `]}]}`
}

func scratch(t *testing.T, sudo string, err error) *helper {
	t.Helper()
	root := t.TempDir()
	for f, s := range map[string]string{
		"etc/passwd": "root:x:0:0:root:/root:/bin/bash\ntoor:x:0:0::/root:/bin/sh\nwww-data:x:33:33::/var/www:/usr/sbin/nologin\ngames:x:5:60::/usr/games:/bin/sh\nubuntu:x:1000:1000:Ubuntu:/home/ubuntu:/bin/bash\n" +
			"robin:x:1001:1001:Robin,,,:/home/robin:/bin/bash\nsam:x:1002:1002::/home/sam:/bin/bash\nopen::1003:1003::/home/open:/bin/bash\nnova-core:x:990:990::/:/usr/sbin/nologin\n",
		"etc/shadow":                   "root:*:19000:0:99999:7:::\nubuntu:!:19000:0:99999:7:::\nrobin:$y$secret-hash:18000:0:99999:7:::\nsam::19000:0:99999:7::1:\ngames:*:1:::::20:\n",
		"etc/group":                    "root:x:0:\nsudo:x:27:ubuntu\ndocker:x:999:sam\nrobin:x:1001:\nubuntu:x:1000:\n",
		"etc/hostname":                 "box\n",
		"etc/sudoers":                  "Defaults env_reset\nUser_Alias OPS = robin, %docker\nroot ALL=(ALL:ALL) ALL\n%sudo   ALL=(ALL:ALL) ALL\nOPS ALL = /usr/bin/less\n@includedir /etc/sudoers.d\n",
		"etc/sudoers.d/90-cloud":       "ubuntu ALL=(ALL) NOPASSWD:ALL\n",
		"etc/sudoers.d/ignored.backup": "evil ALL=(ALL) ALL\n",
		"etc/login.defs":               "UID_MIN 1000\nUID_MAX 60000\n",
	} {
		p := filepath.Join(root, f)
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(s), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	sys := accounts.Reader{FS: os.DirFS(root)}
	return &helper{system: &system{root: root, sys: sys, now: time.Now,
		run: func(_ context.Context, _ string, argv ...string) (string, error) {
			if argv[0] != cvtsudoers {
				t.Errorf("ran %v", argv)
			}
			return sudo, err
		},
		full: func(context.Context) (map[string][]string, error) {
			return map[string][]string{"ubuntu": {"group:sudo"}}, nil
		}}}
}

func TestSEC12_T01_AccountsInWords(t *testing.T) {
	user := func(n string) string { return `{"username":"` + n + `"}` }
	sudo := "cvtsudoers: a warning\n" + `{"User_Specs":[` + strings.Join([]string{
		spec(user("root"), "", "ALL"),
		spec(`{"usergroup":"sudo"}`, "", "ALL"),
		spec(user("ubuntu"), `{"authenticate":false}`, "ALL"),
		spec(user("robin"), "", "/usr/bin/less", "!/bin/su"),
		spec(user("sam"), "", "/usr/bin/systemctl restart web.service"),
		spec(user("gone"), "", "ALL"),
		spec(`{"usergroup":"vanished"}`, "", "/bin/true"),
	}, ",") + `]}`
	h := scratch(t, sudo, nil)
	out, err := h.accounts(&ops.Call{Context: t.Context()}, struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	find := func(n string) secapi.Account {
		i := slices.IndexFunc(out.Accounts, func(a secapi.Account) bool { return a.Name == n })
		if i < 0 {
			t.Fatalf("no account %s", n)
		}
		return out.Accounts[i]
	}
	if a := find("toor"); a.Kind != secapi.KindRoot || !slices.Contains(a.Strong, "uid") {
		t.Errorf("%+v", a)
	}
	if a := find("games"); a.Kind != secapi.KindService || !a.Login || a.Password != "none" || !a.Ended {
		t.Errorf("%+v", a)
	}
	if a := find("ubuntu"); a.Standard != "Ubuntu" || a.Password != "none" {
		t.Errorf("%+v", a)
	}
	if a := find("robin"); a.Password != "set" || a.Changed == nil || a.Changed.Year() != 2019 || !slices.Contains(a.Strong, "sudo") {
		t.Errorf("%+v", a)
	}
	if a := find("sam"); a.Password != "empty" || !a.Locked || !slices.Contains(a.Strong, "group:docker") || slices.Contains(a.Strong, "sudo") {
		t.Errorf("%+v", a)
	}
	if a := find("open"); a.Password != "empty" {
		t.Errorf("%+v", a)
	}
	if b, _ := json.Marshal(out); strings.Contains(string(b), "secret-hash") {
		t.Error("a digest of a password left the helper")
	}
	r := out.Rules
	if len(r) != 7 || !r[2].Free || !r[2].All || r[2].Files[0] != "/etc/sudoers.d/90-cloud" {
		t.Fatalf("%+v", r)
	}
	if x := r[3]; x.All || !x.Root || x.Commands[0].Root != "starts" || !x.Commands[1].Except || len(x.Files) != 1 {
		t.Errorf("%+v", x)
	}
	if x := r[4]; x.Root || x.Commands[0].Root != "" {
		t.Errorf("%+v", x)
	}
	if !r[5].Missing || !r[6].Missing || r[1].Missing || len(out.Files) != 2 {
		t.Errorf("SEC-12-E1: %+v %v", r[5:], out.Files)
	}
}

// Rules that cannot be read are never shown as “no rules”.
func TestSEC12_E1_UnreadableRules(t *testing.T) {
	for _, h := range []*helper{scratch(t, "", errors.New("syntax error")), scratch(t, "nothing", nil), scratch(t, "{\"User_Specs\": 7}", nil)} {
		out, err := h.accounts(&ops.Call{Context: t.Context()}, struct{}{})
		if err != nil || out.RulesProblem == "" || len(out.Accounts) == 0 {
			t.Errorf("%+v %v", out.RulesProblem, err)
		}
	}
}

func TestSEC12_T12_HarmlessLookingCommands(t *testing.T) {
	h := scratch(t, "", nil)
	all, _ := h.sys.All()
	mine := filepath.Join(h.root, "opt")
	_ = os.MkdirAll(mine, 0o777)
	_ = os.Chmod(mine, 0o777)
	for text, want := range map[string]string{
		"/usr/bin/vim /etc/hosts": "starts", "/usr/bin/find": "starts", "/usr/bin/python3.12 /srv/x.py": "starts", "/usr/bin/tar": "starts", "/usr/bin/tee": "writes", "/usr/bin/cp a /etc/sudoers": "writes",
		"/usr/bin/": "folder", "/usr/local/bin/*": "pattern", "^/usr/bin/.*$": "pattern", "sudoedit /etc/hosts": "edit", "sudoedit /srv/web/index.html": "", "/opt/deploy": "writable",
		"/usr/bin/systemctl": "starts", "/usr/bin/systemctl restart web": "", "/usr/bin/systemctl edit web": "starts", "/usr/bin/systemctl status web": "starts", "/usr/bin/apt-get update": "", "/usr/bin/apt-get install *": "starts",
		"/usr/sbin/reboot": "", "sha256:abc= /usr/bin/id": "", "/usr/bin/id *": "pattern", "": "pattern",
	} {
		if got := h.danger(text, []string{"robin"}, all); got != want {
			t.Errorf("%q = %q, want %q", text, got, want)
		}
	}
}
