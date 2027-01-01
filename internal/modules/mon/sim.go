package mon

import (
	"math"
	"strings"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/mon/meter"
	"github.com/nova-desktop/nova/internal/modules/mon/procs"
	"os/user"
	"time"
)

// simPrograms is the list that belongs to the simulated machine.
type simPrograms struct {
	src meter.Source
	// Extra programs, for tests.
	Extra []procs.Program
}

func (s *simPrograms) Scan() ([]procs.Program, map[string]procs.Unit, error) {
	me, uid := "developer", uint32(1000)
	if u, err := user.Current(); err == nil {
		me = u.Username
	}
	t := s.src.Clock().Seconds()
	units := map[string]procs.Unit{}
	var out []procs.Program
	add := func(id, parent int, name, line, account, group string, cpu float64, mb uint64, age time.Duration) {
		u := procs.UnitOf(group)
		units[u.ID] = u
		p := procs.Program{ID: id, Start: uint64(id), Parent: parent, Name: name, Line: procs.Line([]byte(strings.ReplaceAll(line, " ", "\x00"))), Account: account, State: "sleeping",
			Threads: 1 + id%7, CPU: math.Round(cpu*(1+0.5*math.Sin(t/9+float64(id)))*10) / 10, Memory: mb<<20 + uint64(id%5)<<18, Read: -1, Write: -1,
			Started: core.FormatTime(time.Now().Add(-age).Truncate(time.Hour)), Group: u.ID, Vital: procs.Vital(id, name[0] == '[', name, u)}
		if account == me {
			p.UID = uid
			p.File, _, _ = strings.Cut(line, " ")
		}
		if p.CPU > 1 {
			p.State = "running"
		}
		out = append(out, p)
	}
	const h = time.Hour
	add(1, 0, "systemd", "/sbin/init", "root", "/init.scope", 0.1, 12, 90*h)
	add(2, 0, "[kthreadd]", "", "root", "/", 0, 0, 90*h)
	add(310, 1, "systemd-journal", "/usr/lib/systemd/systemd-journald", "root", "/system.slice/systemd-journald.service", 0.2, 32, 90*h)
	add(720, 1, "sshd", "sshd: /usr/sbin/sshd -D", "root", "/system.slice/ssh.service", 0, 8, 90*h)
	add(801, 1, "nginx", "nginx: master process /usr/sbin/nginx", "root", "/system.slice/nginx.service", 0, 6, 70*h)
	for i := range 4 {
		add(802+i, 801, "nginx", "nginx: worker process", "www-data", "/system.slice/nginx.service", 0.8, 14, 70*h)
	}
	add(900, 1, "postgres", "/usr/lib/postgresql/16/bin/postgres -D /var/lib/postgresql/16/main", "postgres", "/system.slice/postgresql.service", 1.4, 180, 60*h)
	for i := range 12 {
		add(901+i, 900, "postgres", "postgres: shop shop 10.0.0.4 idle", "postgres", "/system.slice/postgresql.service", 0.3, 24, 5*h)
	}
	add(1100, 1, "nova", "/usr/lib/nova/nova core", "nova-core", "/nova.slice/nova-core.service", 0.4, 38, 20*h)
	c := "/system.slice/docker-" + strings.Repeat("7c3f", 16) + ".scope"
	add(1500, 1, "redis-server", "redis-server *:6379", "999", c, 0.5, 44, 30*h)
	add(2000, 1, "bash", "-bash", me, "/user.slice/user-1000.slice/session-3.scope", 0, 5, 3*h)
	add(2050, 2000, "node", "/usr/bin/node server.js --port=3000 --api-key=secret", me, "/user.slice/user-1000.slice/session-3.scope", 6, 210, 2*h)
	add(2051, 2050, "node", "/usr/bin/node worker.js", me, "/user.slice/user-1000.slice/session-3.scope", 2, 96, 2*h)
	add(2100, 2000, "vim", "/usr/bin/vim notes.md", me, "/user.slice/user-1000.slice/session-3.scope", 0, 11, h)
	for _, p := range s.Extra {
		units[p.Group] = procs.Unit{ID: p.Group, Kind: "service", Name: strings.TrimPrefix(p.Group, "service:")}
		out = append(out, p)
	}
	return out, units, nil
}
