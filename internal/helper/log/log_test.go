package logs

import (
	"testing"

	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	"github.com/nova-desktop/nova/internal/ops"
)

func TestLOG02_T05_OnlyKnownSources(t *testing.T) {
	r := ops.New("helper")
	Register(r)
	if n := r.Names(); len(n) != 2 || n[0] != logapi.OpFollow || n[1] != logapi.OpSources {
		t.Error(n)
	}
	good := []logapi.FollowIn{{Kind: "service", Name: "ssh.service"}, {Kind: "service", Name: `dev-disk-by\x2duuid.swap`}, {Kind: "service", Name: "getty@tty1.service"}, {Kind: "kernel"},
		{Kind: "file", Name: "nginx/access.log"}, {Kind: "file", Name: "nginx/shop.example.com-error.log"}, {Kind: "file", Name: "postgresql/postgresql-16-main.log"}}
	for _, x := range good {
		if err := check(x); err != nil {
			t.Errorf("%+v: %v", x, err)
		}
	}
	bad := []logapi.FollowIn{{}, {Kind: "path", Name: "/etc/shadow"}, {Kind: "kernel", Name: "x"},
		{Kind: "service", Name: "*.service"}, {Kind: "service", Name: "ss?.service"}, {Kind: "service", Name: "[a-z]sh.service"}, {Kind: "service", Name: "--file=/etc/shadow.service"}, {Kind: "service", Name: "ssh"},
		{Kind: "service", Name: "ssh.service\n--all"}, {Kind: "service", Name: "a b.service"}, {Kind: "service", Name: "../x.service"},
		{Kind: "file", Name: "/etc/shadow"}, {Kind: "file", Name: "nginx/../../../etc/shadow"}, {Kind: "file", Name: "nginx/a/b/access.log"}, {Kind: "file", Name: "nginx/.access.log"}, {Kind: "file", Name: "nginx/access.log\n"}, {Kind: "file", Name: "nginx"}, {Kind: "file", Name: "nginx/"}, {Kind: "file", Name: "mail/shadow"},
		{Kind: "service", Name: "ssh.service", Place: logapi.Place{Lines: -1}}, {Kind: "service", Name: "ssh.service", Place: logapi.Place{Lines: 1 << 30}}}
	for _, x := range bad {
		if check(x) == nil {
			t.Errorf("%+v was accepted", x)
		}
	}
}
