package broker

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
)

// These tests need root and a real engine with the image busybox:
//
//	tools/vm testroot ./internal/broker/
func real(t *testing.T) *client {
	t.Helper()
	if _, err := os.Stat("/run/docker.sock"); err != nil || os.Getuid() != 0 {
		t.Skip("no engine")
	}
	if exec.Command("/usr/bin/docker", "image", "inspect", "busybox").Run() != nil {
		t.Skip("no image busybox")
	}
	return serve(t, here())
}

func run(t *testing.T, name string, args ...string) api.Ref {
	t.Helper()
	name = "ctr-test-" + name
	_ = exec.Command("/usr/bin/docker", "rm", "-f", name).Run()
	out, err := exec.Command("/usr/bin/docker", append([]string{"run", "-d", "--name", name}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("%v %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("/usr/bin/docker", "rm", "-f", name).Run() })
	l := strings.Fields(string(out))
	return api.Ref{Engine: api.Docker, ID: l[len(l)-1], Name: name}
}

func one(t *testing.T, c *client, r api.Ref) api.Container {
	t.Helper()
	l := must[api.ListOut](c, api.OpList, api.ListIn{Engine: r.Engine, IDs: []string{r.ID}, Rules: rules})
	if len(l.Containers) != 1 {
		t.Fatal("not found")
	}
	return l.Containers[0]
}

func TestRealCTR01_CTR04_Lifecycle(t *testing.T) {
	c := real(t)
	for _, e := range must[[]api.Engine](c, api.OpLook, nothing{}) {
		t.Logf("%+v", e)
	}
	r := run(t, "life", "-p", "127.0.0.1:18099:80", "-e", "DB_PASSWORD=correct-horse", "busybox", "sleep", "600")
	call, err := rpc.Open(context.Background(), c.dial, c.request(api.OpEvents, map[string]string{"engine": api.Docker}))
	if err != nil {
		t.Fatal(err)
	}
	defer call.Close()
	if _, err := call.Recv(); err != nil {
		t.Fatal(err)
	}
	two, before := 1, time.Now()
	for _, x := range []struct{ verb, status string }{{"pause", "paused"}, {"unpause", "running"}, {"stop", "exited"}, {"start", "running"}, {"restart", "running"}} {
		start := time.Now()
		must[api.ActOut](c, api.OpAct, api.ActIn{Ref: r, Verb: x.verb, TimeoutSec: &two, Rules: rules})
		t.Log(x.verb, time.Since(start))
		if s := one(t, c, r).Status; s != x.status {
			t.Errorf("%s: %s", x.verb, s)
		}
	}
	seen := ""
	for strings.Count(seen, "start") < 2 {
		m, err := call.Recv()
		if err != nil {
			t.Fatal(err)
		}
		var e api.Event
		_ = json.Unmarshal(m.Message, &e)
		if e.ID == r.ID && (e.Action != "kill" && e.Action != "die") {
			seen += e.Action + " "
		}
	}
	t.Log(seen)
	past, err := rpc.Open(context.Background(), c.dial, c.request(api.OpEvents, api.EventsIn{Engine: api.Docker, Since: before.UnixNano()}))
	if err != nil {
		t.Fatal(err)
	}
	defer past.Close()
	old := ""
	for {
		m, err := past.Recv()
		if err != nil {
			break
		}
		var e api.Event
		if _ = json.Unmarshal(m.Message, &e); e.ID == r.ID && e.Action == "stop" {
			old += e.Action + " "
		}
	}
	if old != "stop stop " {
		t.Error("past events: ", old)
	}
	start := time.Now()
	d := must[api.Details](c, api.OpInspect, api.InspectIn{Ref: r, Rules: rules, Raw: true})
	took := time.Since(start)
	b, _ := json.Marshal(d)
	if strings.Contains(string(b), "correct-horse") || took > 300*time.Millisecond {
		t.Error("the password is visible, or slow: ", took)
	}
	t.Log("inspect", took, "findings", d.Findings)
	for _, f := range d.Findings {
		if f.Rule == "unknown" {
			t.Errorf("a setting of an ordinary container is unknown: %+v", f)
		}
	}
	if len(d.Ports) != 1 || d.Ports[0].Port != 18099 {
		t.Errorf("%+v", d.Ports)
	}
}

func TestRealCTR27_T02_DangerousContainers(t *testing.T) {
	c := real(t)
	for name, x := range map[string]struct {
		rule string
		args []string
	}{
		"priv":   {"privileged", []string{"--privileged"}},
		"sock":   {"engine-socket", []string{"-v", "/var/run/docker.sock:/s"}},
		"root":   {"engine-socket", []string{"-v", "/:/host"}}, // the socket lies inside
		"etc":    {"host-folder", []string{"-v", "/etc:/host"}},
		"net":    {"host-network", []string{"--network", "host"}},
		"pid":    {"host-programs", []string{"--pid", "host"}},
		"cap":    {"kernel-rights", []string{"--cap-add", "SYS_ADMIN"}},
		"dev":    {"devices", []string{"--device", "/dev/kmsg"}},
		"nosec":  {"filters-off", []string{"--security-opt", "seccomp=unconfined"}},
		"sysctl": {"kernel-settings", []string{"--sysctl", "net.ipv4.ip_forward=1"}},
	} {
		r := run(t, name, append(x.args, "busybox", "sleep", "600")...)
		one := one(t, c, r)
		has := false
		for _, f := range one.Findings {
			has = has || string(f.Rule) == x.rule
		}
		if !has {
			t.Errorf("%s: %+v", name, one.Findings)
		}
		refused(c, api.OpAct, api.ActIn{Ref: r, Verb: "restart", Rules: rules}, "CTR-GUARD-REFUSED")
		zero := 0
		must[api.ActOut](c, api.OpAct, api.ActIn{Ref: r, Verb: "stop", TimeoutSec: &zero, Rules: rules})
	}
}

func TestRealCTR07_Logs(t *testing.T) {
	c := real(t)
	r := run(t, "logs", "busybox", "sh", "-c", `echo one; echo two >&2; head -c 100000 /dev/zero | tr '\0' x; echo; printf 'bad \377\n'; echo; printf 'no end'`)
	time.Sleep(time.Second)
	_, l, err := readLogs(t, c, api.LogsIn{Ref: r})
	if err != nil || len(l) != 6 {
		t.Fatalf("%d lines, %v", len(l), err)
	}
	long := 0
	for _, x := range l {
		if strings.HasPrefix(x.Text, "xxx") {
			long = len(x.Text) + x.Cut
		}
	}
	if long != 100000 {
		t.Errorf("long line %d", long)
	}
	tty := run(t, "tty", "-t", "busybox", "echo", "terminal")
	time.Sleep(500 * time.Millisecond)
	if _, l, err := readLogs(t, c, api.LogsIn{Ref: tty}); err != nil || len(l) != 1 || l[0].Text != "terminal" {
		t.Errorf("%+v %v", l, err)
	}
	none := run(t, "none", "--log-driver", "none", "busybox", "echo", "x")
	if _, _, err := readLogs(t, c, api.LogsIn{Ref: none}); fault.From(err).Code != "CTR-07-E1" {
		t.Error(err)
	}
	// 10,000 lines in a second can be followed (CTR-07-T08).
	many := run(t, "many", "busybox", "sh", "-c", `i=0; while [ $i -lt 100000 ]; do echo "$i GET /products HTTP/1.1 200 5123"; i=$((i+1)); done`)
	_ = exec.Command("/usr/bin/docker", "wait", many.Name).Run()
	start := time.Now()
	_, l, err = readLogs(t, c, api.LogsIn{Ref: many})
	t.Logf("%d lines in %v", len(l), time.Since(start))
	if err != nil || len(l) != 100000 || time.Since(start) > 10*time.Second {
		t.Error(err)
	}
}

// gone removes what a test made under this name.
func gone(t *testing.T, names ...string) {
	t.Helper()
	clean := func() {
		for _, n := range names {
			out, _ := exec.Command("/usr/bin/docker", "ps", "-aq", "--filter", "name="+n).Output()
			for _, id := range strings.Fields(string(out)) {
				_ = exec.Command("/usr/bin/docker", "rm", "-f", id).Run()
			}
			_ = exec.Command("/usr/bin/docker", "volume", "rm", n).Run()
		}
	}
	clean()
	t.Cleanup(clean)
}

func dockerSays(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("/usr/bin/docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %v: %s", args, out)
	}
	return strings.TrimSpace(string(out))
}

func TestRealCTR05_CTR10_CTR11_MakeChangeRemove(t *testing.T) {
	c := real(t)
	gone(t, "ctr-test-make", "ctr-test-fresh")
	p := api.Plan{Name: "ctr-test-make", Image: "busybox", Command: []string{"sh", "-c", "mkdir -p /www; echo hi > /www/index.html; httpd -f -p 80 -h /www"}, Restart: api.RestartStopped, Memory: 64 << 20, CPUs: 0.5, StopSec: 1,
		Variables: []api.PlanVariable{{Name: "API_KEY", Value: "correct-horse"}},
		Ports:     []api.PlanPort{{Inside: 80, Protocol: "tcp", Reach: api.ReachServer, Port: 18098}},
		Mounts:    []api.PlanMount{{Kind: "volume", Source: "ctr-test-make", Target: "/data"}},
		Check:     api.PlanCheck{Kind: api.CheckWeb, Port: 80, EverySec: 5}}
	out := must[api.MakeOut](c, api.OpMake, api.MakeIn{Engine: api.Docker, Plan: p, Project: "p1", Rules: rules, Watched: true, Hidden: []string{"API_KEY"}})
	healthy := func(r api.Ref) {
		t.Helper()
		for range 60 {
			if one(t, c, r).Health == "healthy" {
				return
			}
			time.Sleep(250 * time.Millisecond)
		}
		t.Fatal("not healthy: ", dockerSays(t, "inspect", "-f", "{{json .State.Health}}", r.ID))
	}
	healthy(out.Ref)
	for _, f := range one(t, c, out.Ref).Findings {
		if f.Others == 3 {
			t.Errorf("%+v", f)
		}
	}
	// A made container reads back as the same plan, so nothing would change.
	now := must[api.PlanOut](c, api.OpPlan, api.PlanIn{Ref: out.Ref, Rules: rules}).Plan
	dry := must[api.ReplaceOut](c, api.OpReplace, api.ReplaceIn{Ref: out.Ref, Plan: now, Project: "p1", Rules: rules, Dry: true})
	if len(dry.Diffs) != 0 || dry.Verdict != "" || now.Check.Kind != api.CheckWeb {
		t.Errorf("%+v %+v", dry, now)
	}
	dockerSays(t, "exec", out.ID, "sh", "-c", "echo old > /kept; mkdir -p /new; echo a > /new/a; echo b > /data/b")
	h := must[api.HoldsOut](c, api.OpHolds, out.Ref)
	if h.Files < 2 || h.Inside <= 0 || len(h.Volumes) != 1 || h.Volumes[0].Size <= 0 || !h.Running {
		t.Errorf("%+v", h)
	}
	now.Memory, now.Mounts = 96<<20, append(now.Mounts, api.PlanMount{Kind: "volume", Source: "ctr-test-fresh", Target: "/new", Fill: true})
	re := must[api.ReplaceOut](c, api.OpReplace, api.ReplaceIn{Ref: out.Ref, Plan: now, Project: "p1", Rules: rules, Watched: true})
	healthy(re.Ref)
	if s := dockerSays(t, "exec", re.ID, "sh", "-c", "cat /new/a /data/b; echo $API_KEY; ls /kept 2>/dev/null || true"); s != "a\nb\ncorrect-horse" {
		t.Errorf("%q", s)
	}
	t.Logf("%+v", re.Diffs)
	// What cannot start brings the old one back.
	bad := must[api.PlanOut](c, api.OpPlan, api.PlanIn{Ref: re.Ref, Rules: rules}).Plan
	bad.Command = []string{"/no-such-program"}
	refused(c, api.OpReplace, api.ReplaceIn{Ref: re.Ref, Plan: bad, Project: "p1", Rules: rules, Watched: true}, "CTR-NOT-STARTED")
	healthy(re.Ref)
	// The way back.
	back := must[api.SwapOut](c, api.OpSwap, api.SwapIn{Now: re.Ref, Old: re.Old, Name: p.Name, Policy: re.Policy, Start: true, Drop: true, Rules: rules})
	if back.ID != out.ID {
		t.Errorf("%+v", back)
	}
	healthy(out.Ref)
	if s := dockerSays(t, "inspect", "-f", "{{.HostConfig.RestartPolicy.Name}}", out.ID); s != "unless-stopped" {
		t.Error(s)
	}
	mem := int64(80 << 20)
	if l := must[api.LimitsOut](c, api.OpLimits, api.LimitsIn{Ref: out.Ref, Memory: &mem, Rules: rules}); l.After.Memory != mem {
		t.Errorf("%+v", l)
	}
	r := must[api.RemoveOut](c, api.OpRemove, api.RemoveIn{Ref: out.Ref, Stop: true})
	if len(r.Kept) != 1 || dockerSays(t, "volume", "inspect", "-f", "{{.Name}}", "ctr-test-make") != "ctr-test-make" {
		t.Errorf("%+v", r)
	}
}

func TestRealCTR10_NamelessVolume(t *testing.T) {
	c := real(t)
	gone(t, "ctr-test-anon")
	r := run(t, "anon", "-v", "/data", "--hostname", "box", "--stop-timeout", "1", "busybox", "sleep", "600")
	dockerSays(t, "exec", r.ID, "sh", "-c", "echo here > /data/x")
	vol := dockerSays(t, "inspect", "-f", "{{(index .Mounts 0).Name}}", r.ID)
	p := must[api.PlanOut](c, api.OpPlan, api.PlanIn{Ref: r, Rules: rules}).Plan
	if p.Hostname != "box" {
		t.Errorf("%+v", p)
	}
	p.Variables = append(p.Variables, api.PlanVariable{Name: "NEW", Value: "1"})
	re := must[api.ReplaceOut](c, api.OpReplace, api.ReplaceIn{Ref: r, Plan: p, Rules: rules, Who: api.Who{Admin: true}})
	if s := dockerSays(t, "exec", re.ID, "sh", "-c", "cat /data/x; hostname; echo $NEW"); s != "here\nbox\n1" {
		t.Error(s)
	}
	must[api.RemoveOut](c, api.OpRemove, api.RemoveIn{Ref: re.Old})
	if len(must[api.RemoveOut](c, api.OpRemove, api.RemoveIn{Ref: re.Ref, Stop: true, Volumes: []string{vol}}).Removed) != 1 {
		t.Error("the volume was not removed")
	}
}

func TestRealCTR25_Try(t *testing.T) {
	c := real(t)
	r := run(t, "try", "busybox", "sh", "-c", "mkdir /w; echo ok > /w/index.html; httpd -f -p 8080 -h /w")
	time.Sleep(time.Second)
	try := func(k api.PlanCheck, n int) (good int, last api.TryStep) {
		t.Helper()
		call, err := rpc.Open(context.Background(), c.dial, c.request(api.OpTry, api.TryIn{Ref: r, Check: k, Times: n}))
		if err != nil {
			t.Fatal(err)
		}
		defer call.Close()
		for {
			m, err := call.Recv()
			if err != nil {
				return good, last
			}
			if _ = json.Unmarshal(m.Message, &last); last.Good && !last.Over {
				good++
			}
			if !last.Over {
				t.Log(last)
			}
		}
	}
	for _, k := range []api.PlanCheck{{Kind: api.CheckWeb, Port: 8080}, {Kind: api.CheckPort, Port: 8080}, {Kind: api.CheckCommand, Command: "test -f /w/index.html"}} {
		if n, last := try(k, 3); n != 3 || !last.Good {
			t.Errorf("%+v: %d %+v", k, n, last)
		}
	}
	for why, k := range map[string]api.PlanCheck{"host": {Kind: api.CheckWeb, Port: 8080, Path: "/absent"}, "refused": {Kind: api.CheckWeb, Port: 81}, "no-tool": {Kind: api.CheckCommand, Command: "no-such-tool"}} {
		if n, last := try(k, 2); n != 0 || last.Why != why {
			t.Errorf("%s: %d %+v", why, n, last)
		}
	}
	if n, last := try(api.PlanCheck{Kind: api.CheckPort, Port: 81}, 1); n != 0 || last.Why != "refused" {
		t.Errorf("%+v", last)
	}
}

func TestRealCTR08_Shell(t *testing.T) {
	c := real(t)
	r := run(t, "shell", "busybox", "sleep", "600")
	open := func(in api.ShellIn) (*rpc.Call, func() string, func(string)) {
		t.Helper()
		in.Cols, in.Rows, in.Rules = 80, 24, rules
		call, err := rpc.Open(context.Background(), c.dial, c.request(api.OpShell, in))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(call.Close)
		at := uint64(0)
		next := func() string {
			m, err := call.Recv()
			if err != nil {
				return "end: " + err.Error()
			}
			if m.Data[0] == 1 {
				return string(m.Data[1:])
			}
			return string(m.Data[9:])
		}
		typed := func(s string) {
			h := make([]byte, 9)
			for i := range 8 {
				h[8-i] = byte(at >> (8 * i))
			}
			at += uint64(len(s))
			if _, err := call.Write(append(h, s...)); err != nil {
				t.Fatal(err)
			}
		}
		return call, next, typed
	}
	until := func(next func() string, want string) {
		t.Helper()
		all := ""
		for range 100 {
			s := next()
			if all += s; strings.Contains(all, want) {
				return
			}
			if strings.HasPrefix(s, "end: ") {
				break
			}
		}
		t.Fatalf("%q did not come: %q", want, all)
	}
	begin := time.Now()
	call, next, typed := open(api.ShellIn{Ref: r})
	until(next, `"attached"`)
	t.Log("open after", time.Since(begin))
	typed("echo $((40+2)); stty size\n")
	until(next, "42")
	until(next, "24 80")
	typed("sleep 500\n")
	time.Sleep(300 * time.Millisecond)
	call.Close()
	for i := 0; ; i++ {
		if !strings.Contains(dockerSays(t, "top", r.ID), "sleep 500") {
			break
		}
		if i > 20 {
			t.Fatal("the shell stayed behind: ", dockerSays(t, "top", r.ID))
		}
		time.Sleep(250 * time.Millisecond)
	}
	_, next, typed = open(api.ShellIn{Ref: r, Root: true})
	typed("exit 3\n")
	until(next, `"exitCode":3`)
	_, next, _ = open(api.ShellIn{Ref: r})
	until(next, `"attached"`)
	dockerSays(t, "kill", r.ID)
	until(next, `"reason":"container"`)
}
