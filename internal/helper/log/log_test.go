package logs

import (
	"slices"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	"github.com/nova-desktop/nova/internal/ops"
)

func TestLOG02_T05_OnlyKnownSources(t *testing.T) {
	r := ops.New("helper")
	Register(r)
	if n := r.Names(); !slices.Equal(n, []string{logapi.OpAround, logapi.OpFollow, logapi.OpLook, logapi.OpSearch, logapi.OpSources}) {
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

func TestLOG07_T06_OnlyPlacesOfLogs(t *testing.T) {
	for _, p := range []string{"/var/log/shop/app.log", "/var/log/syslog", "/srv/shop/logs/2026.txt", "/home/anna/shop/storage/logs/laravel-*.log", "/opt/x/error_log", "/srv/a/server.out", "/var/lib/x/log/current"} {
		if _, _, err := place(p); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	for _, p := range []string{"", "/", "app.log", "/etc/shadow", "/etc/x.log", "/root/app.log", "/usr/lib/x.log", "/proc/1/log", "/run/x.log", "/boot/x.log", "/tmp/x.log",
		"/var/log/../../etc/shadow.log", "/var/log//a.log", "/var/log/a.log/", "/var/log/wtmp", "/var/log/btmp", "/var/log/btmp.1", "/var/log/lastlog", "/var/log/audit/audit.log", "/var/log/journal/x.log", "/var/log/sudo-io/00/log",
		"/home/anna/.ssh/x.log", "/home/anna/.cache/x.log", "/home/anna/logs/.env", "/srv/shop/.env", "/srv/shop/logs/key.pem", "/srv/shop/logs/shop.sqlite", "/srv/shop/config.php", "/var/lib/nova/x.log", "/var/lib/docker/x.log", "/var/lib/postgresql/16/log/x.log",
		"/var/log/*/a.log", "/srv/*/logs/a.log", "/srv/shop/logs/*", "/srv/shop/logs/**.log", "/srv/shop/logs/a?.log", "/srv/shop/logs/[a].log", "/var/log/a\n.log", "/var/log/a\x00.log", "/var/log/\xff.log", "/srv/" + strings.Repeat("a", 2000) + ".log"} {
		if _, _, err := place(p); err == nil {
			t.Errorf("%q was accepted", p)
		}
	}
}

func TestLOG03_OnlyKnownTargets(t *testing.T) {
	for _, x := range []logapi.Target{{Kind: "journal"}, {Kind: "service", Name: "ssh.service", After: "s=ab12;i=1;b=c;m=1;t=6;x=9"}, {Kind: "added", Name: "/var/log/a.log", After: "12:400", Zone: "Europe/Berlin"}, {Kind: "file", Name: "nginx/access.log", Own: `^(?P<status>\d+)`}} {
		if err := checkTarget(x); err != nil {
			t.Errorf("%+v: %v", x, err)
		}
	}
	for _, x := range []logapi.Target{{}, {Kind: "path", Path: "/etc/shadow"}, {Kind: "program", Name: "x"}, {Kind: "journal", Name: "x"}, {Kind: "journal", After: "x --file=/etc/shadow"}, {Kind: "journal", After: "a\nb"}, {Kind: "added", Name: "/etc/shadow"},
		{Kind: "added", Name: "/var/log/a.log", After: "../x"}, {Kind: "added", Name: "/var/log/a.log", Zone: "../../etc/shadow"}, {Kind: "added", Name: "/var/log/a.log", Own: "("}, {Kind: "kernel", Format: "nonsense"}, {Kind: "kernel", Path: "/etc/shadow"}} {
		if checkTarget(x) == nil {
			t.Errorf("%+v was accepted", x)
		}
	}
}
