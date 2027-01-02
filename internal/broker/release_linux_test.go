package broker

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
)

// These tests need root and a real engine that reaches Docker Hub:
//
//	tools/vm testroot ./internal/broker/ -test.run RealDEP
//
// Everything that they make has "brk" in its name and is removed again.

func cli(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("/usr/bin/docker", args...).CombinedOutput()
	if err != nil {
		t.Logf("docker %v: %s", args, out)
	}
	return strings.TrimSpace(string(out))
}

func sweep(t *testing.T) {
	for _, x := range []struct{ list, drop []string }{
		{[]string{"ps", "-aq", "--filter", "name=nova-brk"}, []string{"rm", "-fv"}}, {[]string{"network", "ls", "-q", "--filter", "name=nova-brk"}, []string{"network", "rm"}},
		{[]string{"volume", "ls", "-q", "--filter", "name=nova-brk"}, []string{"volume", "rm"}}, {[]string{"image", "ls", "--format", "{{.Repository}}:{{.Tag}}", "--filter", "reference=nova/brk*"}, []string{"image", "rm", "-f"}},
	} {
		if l := strings.Fields(cli(t, x.list...)); len(l) > 0 {
			cli(t, append(x.drop, l...)...)
		}
	}
}

// ownStates leaves out releases that an installed NOVA has on the same machine.
func ownStates(c *client) []release.State {
	return slices.DeleteFunc(must[[]release.State](c, release.OpImageStates, nothing{}), func(s release.State) bool { return !strings.HasPrefix(s.App, "brk") })
}

func realReleases(t *testing.T) *client {
	c := real(t)
	sweep(t)
	t.Cleanup(func() { sweep(t) })
	return c
}

// builders runs a test with BuildKit and with the classic builder.
func builders(t *testing.T, fn func(t *testing.T, kit bool)) {
	defer func() { onlyClassic = false }()
	for _, kit := range []bool{true, false} {
		onlyClassic = !kit
		t.Run(map[bool]string{true: "buildkit", false: "classic"}[kit], func(t *testing.T) { fn(t, kit) })
	}
}

func built(t *testing.T, c *client, in release.ImageIn, src []byte) string {
	t.Helper()
	n, err := streams(t, c, release.OpImageBuild, in, src)
	if err != nil || n.built == nil {
		t.Fatalf("%v\n%s", err, n.text())
	}
	return n.built.Image
}

func TestRealDEP05_T01_Build(t *testing.T) {
	c := realReleases(t)
	builders(t, func(t *testing.T, kit bool) {
		src := tarOf(file2{name: "app/", kind: '5'}, file2{name: "app/Dockerfile", text: "FROM alpine:3.20 AS one\nARG MODE\nRUN echo mode=$MODE; echo wrong >&2; ulimit -d\nRUN printf 'no end'\nFROM one\nCOPY . /src\n"},
			file2{name: "app/.dockerignore", text: ".env\n"}, file2{name: "app/.env", text: "KEY=1"}, file2{name: "app/a", text: "content"}, file2{name: "outside", text: "x"})
		in := buildIn(src)
		in.Plan.Dir, in.Env, in.Fresh = "app", map[string]string{"MODE": "brk"}, true
		n, err := streams(t, c, release.OpImageBuild, in, src)
		t.Log("\n" + n.text())
		if err != nil || n.built == nil {
			t.Fatal(err)
		}
		if !strings.Contains(n.text(), ": mode=brk\n") || !strings.Contains(n.text(), ": no end\n") || n.built.Bytes == 0 || !slices.ContainsFunc(n.lines, func(l release.Line) bool { return l.Bad && l.Text == "wrong" }) {
			t.Error("lines are missing")
		}
		if cli(t, "image", "inspect", "-f", `{{index .Config.Labels "app.nova.app"}} {{index .Config.Labels "app.nova.release"}}`, tagOf(appA, relOne)) != appA+" "+relOne {
			t.Error("the labels are missing")
		}
		once := release.RunOnceIn{RunIn: runIn(appA, "test", relOne, n.built.Image, 0), Step: release.Step{ID: "look", Command: "ls -a /src; id; grep Cap /proc/self/status; cat /sys/fs/cgroup/memory.max; mount | grep -c docker.sock; hostname -i"}, Limit: time.Minute}
		n, err = streams(t, c, release.OpImageOnce, once, nil)
		if err != nil || strings.Contains(n.text(), "look: .env") || !strings.Contains(n.text(), "look: a\n") || strings.Contains(n.text(), "outside") || !strings.Contains(n.text(), "look: 536870912\n") || !strings.Contains(n.text(), "CapBnd:\t00000000000004eb") {
			t.Errorf("%v\n%s", err, n.text())
		}
	})
}

func TestRealDEP05_T03_BuildsThatFail(t *testing.T) {
	c := realReleases(t)
	builders(t, func(t *testing.T, kit bool) {
		try := func(file string, change func(*release.ImageIn), code string) *news {
			t.Helper()
			src := tarOf(file2{name: "Dockerfile", text: file})
			in := buildIn(src)
			if change != nil {
				change(&in)
			}
			began := time.Now()
			n, err := streams(t, c, release.OpImageBuild, in, src)
			f := wants(t, err, code)
			t.Log(time.Since(began).Round(time.Millisecond), f.Message, f.Detail, n.ends)
			return n
		}
		if n := try("FROM busybox\nRUN echo reason-brk; exit 7\n", nil, "CTR-13-E1"); !strings.Contains(n.text(), "reason-brk\n") || !slices.ContainsFunc(n.ends, func(e release.StepEnd) bool { return e.Code == 7 && e.Reason == "exit" }) {
			t.Error(n.text())
		}
		try("FROM busybox\nRUNN x\n", nil, "DEP-BUILD-FAILED")
		n := try("FROM busybox\nRUN echo begun; sleep 7771\n", func(i *release.ImageIn) { i.Limit = 4 * time.Second }, "DEP-05-E2")
		if n.last().Reason != "time" || !strings.Contains(n.text(), "begun") {
			t.Error(n.text())
		}
		gone := func(what string) {
			t.Helper()
			for range 40 {
				if exec.Command("/usr/bin/pgrep", "-f", what).Run() != nil {
					return
				}
				time.Sleep(100 * time.Millisecond)
			}
			t.Error("the step still runs: " + what)
		}
		gone("sleep 7771")
		// One program that needs too much, then several that do so together.
		small := func(i *release.ImageIn) { i.MemoryMB, i.Limit = 100, 30*time.Second }
		try("FROM busybox\nRUN set -o pipefail; tail -c 400000000 /dev/zero | wc -c\n", small, "DEP-05-E1")
		if kit { // with the classic one the kernel ends only one of them, and the step goes on
			try("FROM busybox\nRUN for i in 1 2 3 4 5 6; do (x=$(head -c 30000000 /dev/zero | tr '\\0' a); echo ${#x}; sleep 7772) & done; wait; exit 9\n", small, "DEP-05-E1")
		}
		gone("sleep 7772")
		if kit { // the classic builder does not know these words
			for _, l := range []string{"--network=host", "--security=insecure"} {
				if n := try("FROM busybox\nRUN "+l+" true\n", nil, "DEP-BUILD-FAILED"); n.built != nil {
					t.Error(l)
				}
			}
			try("FROM busybox\nRUN --mount=type=secret,id=x,required=true cat /run/secrets/x\n", nil, "CTR-13-E1")
		}
	})
}

func get(address string) string {
	h := http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	for range 30 {
		res, err := h.Get("http://" + address)
		if err == nil {
			defer res.Body.Close()
			b := make([]byte, 200)
			n, _ := res.Body.Read(b)
			return fmt.Sprint(res.StatusCode, " ", string(b[:n]))
		}
		if strings.Contains(err.Error(), "refused") && !strings.HasPrefix(address, "127.") {
			return "refused"
		}
		time.Sleep(100 * time.Millisecond)
	}
	return "nothing"
}

func TestRealDEP08_TwoReleasesAndTwoApplications(t *testing.T) {
	c := realReleases(t)
	const docfile = "FROM busybox\nCOPY app.sh /app.sh\nRUN mkdir /data /up\nCMD [\"sh\",\"/app.sh\"]\n"
	const app = "trap 'sleep 1; echo bye-'$NAME' > /data/bye; exit 0' TERM\nhttpd -p $HOST:$PORT -h /data\necho \"secret $DB\"\nwhile :; do sleep 0.2; done\n"
	src := tarOf(file2{name: "Dockerfile", text: docfile}, file2{name: "app.sh", text: app})
	image := map[string]string{}
	for i, x := range [][2]string{{appA, relOne}, {appA, relTwo}, {appB, relOne}} {
		in := buildIn(src)
		in.App, in.Release = x[0], x[1]
		image[x[0]+x[1]] = built(t, c, in, src)
		_ = i
	}
	unitOf := func(app, env, rel string, port int) release.RunIn {
		in := runIn(app, env, rel, image[app+rel], port)
		in.Plan.Kept, in.Plan.MemoryMB = []release.Kept{{Path: "/data"}, {Path: "/up"}}, 64
		in.Values, in.Hand = map[string]string{"NAME": rel}, &unit.Hand{Env: map[string]string{"DB": secret, "PIN": "7391"}}
		return in
	}
	once := func(in release.RunIn, command string) *news {
		t.Helper()
		n, err := streams(t, c, release.OpImageOnce, release.RunOnceIn{RunIn: in, Step: release.Step{ID: "one", Command: command}, Limit: 20 * time.Second}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	one, two, other := unitOf(appA, "production", relOne, 28101), unitOf(appA, "production", relTwo, 28102), unitOf(appB, "production", relOne, 28103)
	n := once(one, "echo hello-brk > /data/index.html; echo $DB $PIN $NAME; exit 3")
	if n.last().Code != 3 || strings.Contains(n.raw, secret) || !strings.Contains(n.text(), relOne) {
		t.Error(n.raw)
	}
	s := must[release.State](c, release.OpImageStart, one)
	if s.Phase != unit.Ready || s.Port != 28101 || s.Ref == "" {
		t.Errorf("%+v", s)
	}
	if g := get("127.0.0.1:28101"); !strings.Contains(g, "hello-brk") {
		t.Error(g)
	}
	// Nobody else gets there: neither by the server's addresses nor from
	// another application.
	l, _ := net.InterfaceAddrs()
	tried := 0
	for _, a := range l {
		if ip := a.(*net.IPNet).IP; !ip.IsLoopback() && ip.To4() != nil {
			tried++
			if g := get(ip.String() + ":28101"); g != "refused" {
				t.Errorf("%s: %s", ip, g)
			}
		}
	}
	must[release.State](c, release.OpImageStart, other)
	inner := cli(t, "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", s.Ref)
	ask := "wget -T 3 -q -O - http://" + inner + ":8080/"
	if n := once(unitOf(appA, "production", relOne, 0), ask); !strings.Contains(n.text(), "hello-brk") {
		t.Error("the same application does not reach its own container: ", n.text())
	}
	if n := once(unitOf(appB, "production", relOne, 0), ask+"; wget -T 3 -q -O - http://"+thingOf(one.UnitIn)+":8080/; true"); strings.Contains(n.text(), "hello-brk") {
		t.Error("another application reaches it")
	}
	t.Log("addresses tried:", tried, "inner", inner)

	// The next release has the same kept folders, and another environment
	// with the same image its own.
	must[release.State](c, release.OpImageStart, two)
	if g := get("127.0.0.1:28102"); !strings.Contains(g, "hello-brk") {
		t.Error(g)
	}
	staging := unitOf(appA, "staging", relTwo, 28104)
	must[release.State](c, release.OpImageStart, staging)
	if g := get("127.0.0.1:28104"); strings.Contains(g, "hello") || !strings.HasPrefix(g, "404") {
		t.Error(g)
	}
	time.Sleep(300 * time.Millisecond)
	states := ownStates(c)
	if len(states) != 4 || !slices.ContainsFunc(states, func(s release.State) bool { return s.Env == "staging" && s.Release == relTwo && s.Port == 28104 }) {
		t.Errorf("%+v", states)
	}

	// What people see of it.
	r := api.Ref{Engine: api.Docker, ID: s.Ref, Name: thingOf(one.UnitIn)}
	d := must[api.Details](c, api.OpInspect, api.InspectIn{Ref: r, Rules: rules, Raw: true})
	j, _ := json.Marshal(d)
	if strings.Contains(string(j), secret) || strings.Contains(string(j), "7391") {
		t.Error("a secret is visible")
	}
	for _, f := range d.Findings {
		if f.Others.String() != "hint" {
			t.Errorf("%+v", f)
		}
	}
	h, lines, err := readLogs(t, c, api.LogsIn{Ref: r})
	if err != nil || len(lines) == 0 || len(h.Secrets.List) == 0 {
		t.Error(err, len(lines))
	}
	if x := cli(t, "exec", s.Ref, "sh", "-c", "grep -E 'NoNewPrivs|CapBnd' /proc/1/status; ls /var/run/docker.sock"); !strings.Contains(x, "NoNewPrivs:\t1") || !strings.Contains(x, "No such file") {
		t.Error(x)
	}
	refused(c, api.OpAct, api.ActIn{Ref: r, Verb: "stop", Rules: rules}, "CTR-RELEASE")

	// Going politely, one after the other; the image stays until the last.
	remove := release.ImageRemoveIn{App: appA, Release: relTwo, Image: image[appA+relTwo]}
	stop := func(in release.RunIn) release.State {
		t.Helper()
		u := in.UnitIn
		u.Finish = 10 * time.Second
		began := time.Now()
		s := must[release.State](c, release.OpImageStop, u)
		t.Log("stopped in", time.Since(began).Round(time.Millisecond), s.Code)
		if s.Phase != unit.Ended || time.Since(began) > 6*time.Second {
			t.Errorf("%+v", s)
		}
		return s
	}
	if s := stop(two); s.Code != 0 {
		t.Errorf("%+v", s)
	}
	if n := once(one, "cat /data/bye"); !strings.Contains(n.text(), "bye-"+relTwo) {
		t.Error("it was not given time to finish: ", n.text())
	}
	if f := refused(c, release.OpImageRemove, remove, "DEP-IMAGE-USED"); f.Data["container"] != thingOf(staging.UnitIn) {
		t.Error(f.Data)
	}
	u := must[release.Usage](c, release.OpImageUsage, release.AppIn{App: appA})
	t.Logf("%+v", u)
	if len(u.Releases) != 2 || u.Total == 0 || u.Free == 0 || u.Kept["production"] == 0 {
		t.Errorf("%+v", u)
	}
	refused(c, release.OpVolumes, release.KeptIn{App: appA, Env: "production"}, "DEP-KEPT-USED")
	stop(staging)
	must[any](c, release.OpImageRemove, remove)
	if x := cli(t, "image", "ls", "-q", "nova/"+appA); len(strings.Fields(x)) != 1 {
		t.Error(x)
	}
	stop(one)
	stop(other)
	must[any](c, release.OpVolumes, release.KeptIn{App: appA, Env: "production"})
	if x := cli(t, "volume", "ls", "-q", "--filter", "name=nova-"+appA); len(strings.Fields(x)) != 2 || strings.Contains(x, "production") {
		t.Error(x)
	}
	if x := cli(t, "network", "ls", "-q", "--filter", "name=nova-brk"); x != "" {
		t.Error("a network was left")
	}
}

func TestRealDEP01_StartLineAndCrashes(t *testing.T) {
	c := realReleases(t)
	n, err := streams(t, c, release.OpImageFetch, release.FetchImageIn{App: appA, Release: relOne, Image: "busybox:1.36", Rules: rules}, nil)
	if err != nil {
		t.Fatal(err, n.text())
	}
	t.Log("\n" + n.text())
	if x := cli(t, "image", "ls", "-q", "busybox:1.36"); x != "" {
		t.Error("the foreign name was left")
	}
	in := runIn(appA, "production", relOne, n.built.Image, 28105)
	in.Plan.Kept = []release.Kept{{Path: "/data"}}
	// The line's program gets the signal and its time, also behind a shell.
	in.Plan.Start = `cd /data && sh -c 'trap "sleep 1; echo done > /data/end; exit 5" TERM; while :; do sleep 0.1; done'`
	must[release.State](c, release.OpImageStart, in)
	time.Sleep(500 * time.Millisecond)
	stop := in.UnitIn
	stop.Finish = 10 * time.Second
	began := time.Now()
	s := must[release.State](c, release.OpImageStop, stop)
	if took := time.Since(began); took < time.Second || took > 5*time.Second || s.Code != 5 {
		t.Error(took, s.Code)
	}
	once := release.RunOnceIn{RunIn: in, Step: release.Step{ID: "x", Command: "cat /data/end"}, Limit: 10 * time.Second}
	if n, _ := streams(t, c, release.OpImageOnce, once, nil); !strings.Contains(n.text(), "x: done") {
		t.Error(n.text())
	}
	// One that does not listen to the signal is ended when the time is over.
	in.Plan.Start = `sh -c 'trap "" TERM; while :; do sleep 0.1; done'`
	must[release.State](c, release.OpImageStart, in)
	stop.Finish = time.Second
	began = time.Now()
	if s := must[release.State](c, release.OpImageStop, stop); s.Code != 137 || time.Since(began) > 5*time.Second {
		t.Error(s.Code, time.Since(began))
	}
	in.Plan.Start = "exit 4"
	must[release.State](c, release.OpImageStart, in)
	time.Sleep(1500 * time.Millisecond)
	l := ownStates(c)
	if len(l) != 1 || l[0].Restarts == 0 || l[0].Phase == unit.Waiting && (l[0].Code != 4 || l[0].Reason != unit.ByCrash) {
		t.Errorf("%+v", l)
	}
	began = time.Now()
	must[release.State](c, release.OpImageStop, stop)
	t.Log("one that crashes was stopped in", time.Since(began))
	// Ends of one command.
	in.Plan.MemoryMB = 32
	for _, x := range []struct{ command, reason string }{{"tail -c 200000000 /dev/zero | wc -c", "memory"}, {"sleep 7773", "time"}, {"exec 1>&- 2>&-; sleep 1; exit 6", "exit"}} {
		once := release.RunOnceIn{RunIn: in, Step: release.Step{ID: "x", Command: "set -o pipefail; " + x.command}, Limit: 20 * time.Second}
		if x.reason == "time" {
			once.Limit = 4 * time.Second
		}
		if n, err := streams(t, c, release.OpImageOnce, once, nil); err != nil || n.last().Reason != x.reason {
			t.Errorf("%s: %v %+v", x.command, err, n.ends)
		} else {
			t.Log(n.ends, time.Since(began))
		}
	}
	if x := cli(t, "ps", "-aq", "--filter", "name=nova-brk"); x != "" {
		t.Error("a container was left")
	}
	in.Port = 28106
	hold, err := net.Listen("tcp", "127.0.0.1:28106")
	if err != nil {
		t.Fatal(err)
	}
	defer hold.Close()
	in.Plan.Start = "sleep 1"
	refused(c, release.OpImageStart, in, "DEP-PORT-TAKEN")
	if x := cli(t, "ps", "-aq", "--filter", "name=nova-brk"); x != "" {
		t.Error("a container was left after a failed start")
	}
}
