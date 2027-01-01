package prm

import (
	"context"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nova-desktop/nova/internal/accounts"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/prm/prmapi"
	"github.com/nova-desktop/nova/internal/ops"
)

type fake struct {
	h    *helper
	fs   fstest.MapFS
	said [][]string
	full map[string][]string
}

func start() *fake {
	x := &fake{full: map[string][]string{"robin": {"group:sudo"}}, fs: fstest.MapFS{
		"etc/passwd": {Data: []byte("root:x:0:0::/root:/bin/bash\ndaemon:x:1:1::/:/usr/sbin/nologin\nnova-core:x:1500:1500::/var:/bin/bash\nrobin:x:1000:1000::/home/robin:/bin/bash\nkim:x:1001:1001::/home/kim:/bin/bash\nclosed:x:1002:1002::/home/closed:/usr/sbin/nologin\ntoor:x:0:0::/root:/bin/bash\n")},
		"etc/shadow": {Data: []byte("root:*:1:0:99999:7:::\ndaemon:*:1:0:99999:7:::\nnova-core:!:1::::::\nrobin:$y$a:1:0:99999:7:::\nkim:$y$b:1:0:99999:7:::\nclosed:!:1:0:99999:7::3:\n")},
		"etc/group":  {Data: []byte("root:x:0:\nsudo:x:27:robin\nshadow:x:42:\nadm:x:4:kim\nnova-share:x:900:kim\nteam:x:2000:\nold:x:2001:kim\ndocker:x:110:\n")},
		"etc/shells": {Data: []byte("/bin/bash\n")}, "home/left": {Mode: 0o755 | 1<<31},
	}}
	x.h = &helper{sys: accounts.Reader{FS: x.fs}, full: func(context.Context, accounts.Reader) (map[string][]string, error) { return x.full, nil }}
	x.h.run = func(_ context.Context, argv ...string) error {
		x.said = append(x.said, argv)
		if argv[0] == useradd {
			n := argv[len(argv)-1]
			x.fs["etc/passwd"].Data = append(x.fs["etc/passwd"].Data, []byte(n+":x:1010:1010::/home/"+n+":/bin/bash\n")...)
		}
		return nil
	}
	return x
}

func (x *fake) expire(name, day string) {
	l := strings.Split(string(x.fs["etc/shadow"].Data), "\n")
	for i := range l {
		if f := strings.Split(l[i], ":"); f[0] == name {
			f[7] = day
			l[i] = strings.Join(f, ":")
		}
	}
	x.fs["etc/shadow"].Data = []byte(strings.Join(l, "\n"))
}

func (x *fake) took() (s []string) {
	for _, a := range x.said {
		s = append(s, strings.Join(a, " "))
	}
	x.said = nil
	return s
}

func ask() *ops.Call {
	return &ops.Call{Context: context.Background(), Log: slog.New(slog.DiscardHandler)}
}

func refused(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil || fault.From(err).Code != code {
		t.Errorf("%v, wanted %s", err, code)
	}
}

func TestPRM01_CreateOnlyOrdinaryAccounts(t *testing.T) {
	x := start()
	for _, n := range []string{"", "root", "Sam", "-sam", "sam;id", "sam sam", "../sam", "nova", "nova-helper", "sam\n", "1sam", strings.Repeat("a", 32), "sám", "--root"} {
		_, err := x.h.create(ask(), prmapi.CreateIn{Name: n})
		refused(t, err, "INVALID")
	}
	for _, n := range []string{"kim", "team", "left", "daemon"} { // an account, a group, a folder, the system
		_, err := x.h.create(ask(), prmapi.CreateIn{Name: n})
		refused(t, err, "PRM-01-E2")
	}
	for _, n := range []string{"Sam:x", "Sam,1", "Sam\nroot:x", strings.Repeat("x", 61)} {
		_, err := x.h.create(ask(), prmapi.CreateIn{Name: "sam", Full: n})
		refused(t, err, "INVALID")
	}
	if len(x.said) > 0 {
		t.Fatal(x.said)
	}
	out, err := x.h.create(ask(), prmapi.CreateIn{Name: "sam", Full: "Sam Example"})
	if err != nil || out.Home != "/home/sam" {
		t.Fatal(out, err)
	}
	if s := x.said[0]; !slices.Equal(s, []string{useradd, "--create-home", "--shell", "/bin/bash", "--comment", "Sam Example", "--", "sam"}) {
		t.Error(s)
	}
}

func TestPRM09_LockAndUnlock(t *testing.T) {
	x := start()
	for _, n := range []string{"root", "toor", "daemon", "nova-core"} {
		_, err := x.h.lock(ask(), prmapi.LockIn{Account: n})
		refused(t, err, "PRM-02-E2")
		_, err = x.h.unlock(ask(), prmapi.UnlockIn{Account: n})
		refused(t, err, "PRM-02-E2")
		_, err = x.h.groups(ask(), prmapi.GroupsIn{Account: n, Groups: []string{"team"}, Strong: true})
		refused(t, err, "PRM-02-E2")
	}
	_, err := x.h.lock(ask(), prmapi.LockIn{Account: "ghost"})
	refused(t, err, "INVALID")
	// The last account that can repair the server stays open.
	_, err = x.h.lock(ask(), prmapi.LockIn{Account: "robin"})
	refused(t, err, "PRM-LAST-ADMIN-ACCOUNT")
	x.full["kim"] = []string{"group:docker"}
	x.expire("kim", "1")
	_, err = x.h.lock(ask(), prmapi.LockIn{Account: "robin"})
	refused(t, err, "PRM-LAST-ADMIN-ACCOUNT") // the other one is locked itself
	x.expire("kim", "")
	if len(x.said) > 0 {
		t.Fatal(x.said)
	}
	if out, err := x.h.lock(ask(), prmapi.LockIn{Account: "robin"}); err != nil || !out.Locked || !slices.Equal(x.took(), []string{"/usr/sbin/usermod --expiredate 1 -- robin"}) {
		t.Error(out, err)
	}
	// An end that the account had before comes back.
	later := int(time.Now().Unix()/86400) + 30
	x.expire("kim", strconv.Itoa(later))
	out, err := x.h.lock(ask(), prmapi.LockIn{Account: "kim"})
	if err != nil || out.Until != later {
		t.Fatal(out, err)
	}
	x.took()
	x.expire("kim", "1")
	if out, err := x.h.lock(ask(), prmapi.LockIn{Account: "kim"}); err != nil || !out.Locked || len(x.said) > 0 {
		t.Error("twice", out, err)
	}
	if _, err := x.h.unlock(ask(), prmapi.UnlockIn{Account: "kim", Until: later}); err != nil || !slices.Equal(x.took(), []string{"/usr/sbin/usermod --expiredate " + strconv.Itoa(later) + " -- kim"}) {
		t.Error(err)
	}
	// What somebody else has ended is neither locked nor opened by NOVA.
	if out, err := x.h.lock(ask(), prmapi.LockIn{Account: "closed"}); err != nil || out.Locked {
		t.Error(out, err)
	}
	if _, err := x.h.unlock(ask(), prmapi.UnlockIn{Account: "closed"}); err != nil {
		t.Error(err)
	}
	if len(x.said) > 0 {
		t.Error(x.said)
	}
}

func TestPRM02_Groups(t *testing.T) {
	x := start()
	set := func(strong bool, g ...string) (prmapi.Groups, error) {
		return x.h.groups(ask(), prmapi.GroupsIn{Account: "kim", Groups: g, Strong: strong})
	}
	for _, g := range []string{"shadow", "root", "ghost", "team,sudo"} {
		_, err := set(true, g)
		refused(t, err, "INVALID")
	}
	_, err := set(false, "docker")
	refused(t, err, "PRM-GROUP-STRONG")
	if len(x.said) > 0 {
		t.Fatal(x.said)
	}
	// What the account has of the system may stay; NOVA's own group always does.
	if out, err := set(false, "adm", "team"); err != nil || !slices.Equal(out.Groups, []string{"adm", "nova-share", "team"}) || !slices.Equal(x.took(), []string{"/usr/sbin/usermod --groups adm,nova-share,team -- kim"}) {
		t.Error(out, err)
	}
	// The last way to full control is not taken away.
	_, err = x.h.groups(ask(), prmapi.GroupsIn{Account: "robin"})
	refused(t, err, "PRM-LAST-ADMIN-ACCOUNT")
	// A rule for raising rights makes an ordinary group strong: taken back.
	x.h.full = func(context.Context, accounts.Reader) (map[string][]string, error) {
		if len(x.said) == 1 {
			return map[string][]string{"kim": {"sudo"}}, nil
		}
		return map[string][]string{}, nil
	}
	_, err = set(false, "adm", "old", "team")
	refused(t, err, "PRM-GROUP-STRONG")
	if s := x.took(); len(s) != 2 || s[1] != "/usr/sbin/usermod --groups adm,nova-share,old -- kim" {
		t.Error(s)
	}
}
