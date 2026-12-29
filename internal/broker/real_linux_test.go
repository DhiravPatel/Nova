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
