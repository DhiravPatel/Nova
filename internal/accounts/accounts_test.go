package accounts

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func reader(passwd, group, defs string) Reader {
	return Reader{FS: fstest.MapFS{"etc/passwd": {Data: []byte(passwd)}, "etc/group": {Data: []byte(group)}, "etc/login.defs": {Data: []byte(defs)}}}
}

func TestPRM02_T03_Usable(t *testing.T) {
	r := reader("root:x:0:0::/root:/bin/bash\ntoor:x:0:5::/:/bin/bash\nwheelie:x:1010:0::/:/bin/bash\nwww:x:33:33::/:/bin/bash\n"+
		"nova-core:x:1500:1500::/:/bin/bash\nrobin:x:1000:1000::/home/robin:/bin/bash\nbot:x:1001:1001::/:/usr/sbin/nologin\n"+
		"twice:x:1002:1002::/:/bin/bash\ntwice:x:1003:1003::/:/bin/bash\nalias:x:1004:1004::/:/bin/bash\nother:x:1004:1004::/:/bin/bash\n"+
		"broken:x:abc:1::/:/bin/bash\nshort:x:1005\nnobody:x:65534:65534::/:/bin/bash\n-rf:x:1006:1006::/:/bin/bash\n", "", "UID_MIN 100\nUID_MAX 99999\n")
	for name, want := range map[string]Why{"robin": Fine, "root": Root, "toor": Root, "wheelie": Root, "www": System, "nova-core": System, "nobody": System,
		"bot": NoShell, "twice": Missing, "alias": System, "broken": Missing, "short": Missing, "-rf": Malformed, "a b": Malformed, "": Malformed, "robin\n": Malformed} {
		if _, why, err := r.Usable(name); err != nil || why != want {
			t.Errorf("%q: %q %v, wanted %q", name, why, err, want)
		}
	}
	list, err := r.People()
	if err != nil || len(list) != 1 || list[0].Name != "robin" {
		t.Fatal(list, err)
	}
	if lo, hi := r.Range(); lo != 500 || hi != 65533 {
		t.Fatal(lo, hi)
	}
}

func TestPRM02_T15_StrongGroups(t *testing.T) {
	r := reader("", "sudo:x:27:robin\ndocker:x:110:kim,robin\nusers:x:100:kim\nlxd:x:120:\n", "")
	if got := r.FullControl(Account{Name: "robin", UID: 1000, GID: 1000}); !slices.Equal(got, []string{"group:sudo", "group:docker"}) {
		t.Fatal(got)
	}
	// The first group of an account is only in /etc/passwd.
	if got := r.FullControl(Account{Name: "sam", UID: 1002, GID: 120}); !slices.Equal(got, []string{"group:lxd"}) {
		t.Fatal(got)
	}
	if got := r.FullControl(Account{Name: "ki", UID: 1003, GID: 1003}); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestPRM02_WritableSystemFolder(t *testing.T) {
	dir := t.TempDir()
	cron := filepath.Join(dir, "etc/cron.d")
	if err := os.MkdirAll(cron, 0o755); err != nil {
		t.Fatal(err)
	}
	r := Reader{FS: os.DirFS(dir)}
	stranger := Account{Name: "x", UID: 54321, GID: 54321}
	if got := r.FullControl(stranger); len(got) != 0 {
		t.Fatal(got)
	}
	if err := os.Chmod(cron, 0o777); err != nil {
		t.Fatal(err)
	}
	if got := r.FullControl(stranger); !slices.Equal(got, []string{"owns:/etc/cron.d"}) {
		t.Fatal(got)
	}
	_ = os.Chmod(cron, 0o755)
	if got := r.FullControl(Account{Name: "me", UID: os.Getuid(), GID: 54321}); !slices.ContainsFunc(got, func(s string) bool { return strings.HasSuffix(s, "/etc/cron.d") }) {
		t.Fatal(got)
	}
}
