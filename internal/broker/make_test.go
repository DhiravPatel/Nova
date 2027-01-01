package broker

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/fault"
)

// world lets the fake engine make, rename and remove containers.
type world struct {
	f       *fake
	n       int
	bodies  map[string]obj // by identity
	volumes map[string]obj
	noStart string // words of the engine for the next start
	dropped []string
}

const testImage = `{"Id":"sha256:%s","RepoTags":["%s"],"RepoDigests":[],"Architecture":"amd64","Size":1000,"Created":"2026-01-01T00:00:00Z",
"Config":{"Env":["PATH=/bin","LANG=C"],"Cmd":["serve"],"Entrypoint":["/start"],"WorkingDir":"/app","Labels":{"maker":"x","app.nova.app":"evil"},"Volumes":{"/data":{}},"ExposedPorts":{"80/tcp":{}}}}`

func newWorld(t *testing.T) (*client, *world) {
	t.Helper()
	f := newFake(t)
	f.things = map[string]string{}
	w := &world{f: f, bodies: map[string]obj{}, volumes: map[string]obj{}}
	f.more = w.serve
	return serve(t, f.b), w
}

func (w *world) put(id, name, status string) {
	b := w.bodies[id]
	host, _ := b["HostConfig"].(obj)
	top := obj{}
	for k, v := range b {
		if k != "HostConfig" && k != "NetworkingConfig" {
			top[k] = v
		}
	}
	if top["Env"] == nil {
		top["Env"] = []any{}
	}
	top["Env"] = append([]any{"PATH=/bin", "LANG=C"}, top["Env"].([]any)...)
	labels := obj{"maker": "x"}
	given, _ := top["Labels"].(obj)
	for k, v := range given {
		labels[k] = v
	}
	top["Labels"] = labels
	mounts := []obj{}
	l, _ := host["Mounts"].([]any)
	for _, v := range l {
		m := v.(obj)
		ro, _ := m["ReadOnly"].(bool)
		mounts = append(mounts, obj{"Type": m["Type"], "Name": m["Source"], "Source": m["Source"], "Destination": m["Target"], "RW": !ro})
	}
	if w.n == 0 { // the first one has a volume without a name
		mounts = append(mounts, obj{"Type": "volume", "Name": id64("e"), "Source": "/x", "Destination": "/data", "RW": true})
		top["Volumes"] = obj{"/data": obj{}}
	}
	nets, _ := b["NetworkingConfig"].(obj)
	ends := nets["EndpointsConfig"]
	if ends == nil {
		ends = obj{"bridge": obj{"IPAddress": "172.17.0.2"}}
	}
	raw, _ := json.Marshal(obj{"Id": id, "Name": "/" + name, "Image": "sha256:" + id64("1"), "Created": "2026-01-01T00:00:00Z", "State": obj{"Status": status}, "Config": top, "HostConfig": host,
		"Mounts": mounts, "NetworkSettings": obj{"Networks": ends, "Ports": obj{}}})
	w.f.things[id] = string(raw)
}

func id64(c string) string { return strings.Repeat(c, 64) }

func (w *world) find(ref string) (string, body) {
	for id, raw := range w.f.things {
		var b body
		_ = json.Unmarshal([]byte(raw), &b)
		if id == ref || b.Name == "/"+ref {
			b.Name = strings.TrimPrefix(b.Name, "/")
			return id, b
		}
	}
	return "", body{}
}

func (w *world) serve(rw http.ResponseWriter, r *http.Request, p string) bool {
	parts := strings.Split(p, "/")
	say := func(code int, v any) bool { rw.WriteHeader(code); _ = json.NewEncoder(rw).Encode(v); return true }
	var in obj
	if r.Body != nil && r.Method == http.MethodPost {
		_ = json.NewDecoder(r.Body).Decode(&in)
	}
	switch {
	case strings.HasPrefix(p, "images/"):
		if strings.Contains(p, "absent") {
			return say(404, obj{"message": "No such image"})
		}
		c := "1"
		if strings.Contains(p, "other") {
			c = "2"
		}
		_, _ = fmt.Fprintf(rw, testImage, id64(c), "shop:1")
		return true
	case p == "networks":
		return say(200, []obj{{"Name": "shop_net", "Id": id64("7"), "Driver": "bridge", "Labels": obj{api.LabelProject: "p1"}}})
	case p == "volumes":
		l := []obj{}
		for _, v := range w.volumes {
			l = append(l, v)
		}
		return say(200, obj{"Volumes": l})
	case p == "volumes/create":
		n := in["Name"].(string)
		if w.volumes[n] == nil {
			w.volumes[n] = in
		}
		return say(201, w.volumes[n])
	case parts[0] == "volumes" && r.Method == http.MethodDelete:
		w.dropped = append(w.dropped, parts[1])
		delete(w.volumes, parts[1])
		return say(204, nil)
	case parts[0] == "volumes" && w.volumes[parts[1]] != nil:
		return say(200, w.volumes[parts[1]])
	case p == "containers/create":
		if id, _ := w.find(r.FormValue("name")); id != "" {
			return say(409, obj{"message": "Conflict. The container name is already in use"})
		}
		w.n++
		id := strings.Repeat(fmt.Sprint(w.n), 64)
		w.bodies[id] = in
		w.put(id, r.FormValue("name"), "created")
		return say(201, obj{"Id": id})
	case p == "containers/json":
		l := []obj{}
		for id := range w.f.things {
			_, b := w.find(id)
			ms := []obj{}
			for _, m := range b.Mounts {
				ms = append(ms, obj{"Type": m.Type, "Name": m.Name})
			}
			l = append(l, obj{"Id": id, "Names": []string{"/" + b.Name}, "Labels": b.Config.Labels, "HostConfig": obj{"NetworkMode": b.HostConfig.NetworkMode}, "Mounts": ms})
		}
		return say(200, l)
	case parts[0] == "containers" && len(parts) >= 2:
		id, b := w.find(parts[1])
		if id == "" {
			return say(404, obj{"message": "No such container"})
		}
		if r.Method == http.MethodDelete {
			w.dropped = append(w.dropped, b.Name)
			delete(w.f.things, id)
			return say(204, nil)
		}
		set := func(from, to string) bool {
			w.f.things[id] = strings.Replace(w.f.things[id], from, to, 1)
			return say(204, nil)
		}
		state := `"Status":"` + b.State.Status + `"`
		switch parts[len(parts)-1] {
		case "json":
			_, _ = rw.Write([]byte(w.f.things[id]))
			return true
		case "start":
			if w.noStart != "" {
				s := w.noStart
				w.noStart = ""
				return say(500, obj{"message": s})
			}
			return set(state, `"Status":"running"`)
		case "stop":
			return set(state, `"Status":"exited"`)
		case "rename":
			return set(`"Name":"/`+b.Name+`"`, `"Name":"/`+r.FormValue("name")+`"`)
		case "update":
			h := w.bodies[id]["HostConfig"].(obj)
			for k, v := range in {
				h[k] = v
			}
			n := w.n
			w.n = max(n, 1)
			w.put(id, b.Name, b.State.Status)
			w.n = n
			return say(200, obj{})
		}
	}
	return false
}

func simple() api.Plan {
	return api.Plan{Name: "shop", Image: "shop:1", Restart: api.RestartStopped, Check: api.PlanCheck{Kind: api.CheckImage}, Memory: 256 << 20, CPUs: 0.5,
		Variables: []api.PlanVariable{{Name: "API_KEY", Value: "correct-horse"}, {Name: "MODE", Value: "live"}},
		Ports:     []api.PlanPort{{Inside: 80, Protocol: "tcp", Reach: api.ReachServer, Port: 8080}},
		Mounts:    []api.PlanMount{{Kind: "volume", Source: "shop_data", Target: "/data"}}}
}

func TestCTR05_T01_Create(t *testing.T) {
	c, w := newWorld(t)
	w.n = 1
	out := must[api.MakeOut](c, api.OpMake, api.MakeIn{Engine: api.Docker, Plan: simple(), Project: "p1", Rules: rules, Watched: true, Hidden: []string{"API_KEY"}})
	b := w.bodies[out.ID]
	host := b["HostConfig"].(obj)
	got, _ := json.Marshal(host["PortBindings"])
	if string(got) != `{"80/tcp":[{"HostIp":"127.0.0.1","HostPort":"8080"}]}` {
		t.Errorf("only this server may reach the port: %s", got)
	}
	l := b["Labels"].(obj)
	if l[api.LabelProject] != "p1" || l[api.LabelApp] != "" || l[api.LabelHidden] != "API_KEY" {
		t.Errorf("labels of the image must not count: %v", l)
	}
	if fmt.Sprint(host["SecurityOpt"]) != "[no-new-privileges]" || host["RestartPolicy"].(obj)["Name"] != "unless-stopped" || host["Privileged"] != false {
		t.Errorf("%v", host)
	}
	if !slices.Equal(out.Volumes, []string{"shop_data"}) || w.volumes["shop_data"]["Labels"].(obj)[api.LabelProject] != "p1" || len(out.Lost) != 0 {
		t.Errorf("%+v %v", out, w.volumes)
	}
	// What was made can be read again in the same words, without the secret.
	p := must[api.PlanOut](c, api.OpPlan, api.PlanIn{Ref: out.Ref, Rules: rules})
	want := simple()
	want.Variables[0] = api.PlanVariable{Name: "API_KEY", Secret: true, Keep: true}
	want.Networks, want.Rights, want.Devices, want.Command, want.Entrypoint = []string{}, []string{}, []string{}, p.Plan.Command, p.Plan.Entrypoint
	a, _ := json.Marshal(p.Plan)
	x, _ := json.Marshal(want)
	if string(a) != string(x) {
		t.Errorf("\n%s\n%s", a, x)
	}
	refused(c, api.OpMake, api.MakeIn{Engine: api.Docker, Plan: simple(), Project: "p1", Rules: rules}, "CTR-05-E3")
}

func TestCTR05_T02_GuardAndHostileValues(t *testing.T) {
	c, w := newWorld(t)
	w.n = 1
	with := func(f func(*api.Plan)) api.Plan { p := simple(); f(&p); return p }
	root := with(func(p *api.Plan) { p.Mounts = []api.PlanMount{{Kind: "folder", Source: "/", Target: "/host"}} })
	f := refused(c, api.OpMake, api.MakeIn{Engine: api.Docker, Plan: root, Rules: rules}, "CTR-GUARD-REFUSED")
	if !strings.Contains(fmt.Sprint(f.Data["findings"]), "HostConfig.Mounts") {
		t.Error("the setting is not named: ", f.Data)
	}
	refused(c, api.OpMake, api.MakeIn{Engine: api.Docker, Plan: root, Rules: rules, Who: api.Who{Admin: true, Reason: true}}, "CTR-GUARD-ASKS")
	refused(c, api.OpMake, api.MakeIn{Engine: api.Docker, Plan: root, Rules: rules, Who: api.Who{Admin: true, Critical: true}}, "CTR-GUARD-ASKS")
	refused(c, api.OpMake, api.MakeIn{Engine: api.Docker, Plan: with(func(p *api.Plan) { p.Networks = []string{"shop_net"} }), Project: "p2", Rules: rules}, "CTR-GUARD-REFUSED")
	if len(w.bodies) != 0 || len(w.volumes) != 0 {
		t.Error("something was made for a refused wish")
	}
	dry := must[api.MakeOut](c, api.OpMake, api.MakeIn{Engine: api.Docker, Plan: root, Rules: rules, Who: api.Who{Admin: true}, Dry: true})
	if dry.Verdict != "asks" || !dry.Critical || !slices.Equal(dry.Lost, []string{"/data"}) || len(w.bodies) != 0 {
		t.Errorf("%+v", dry)
	}
	must[api.MakeOut](c, api.OpMake, api.MakeIn{Engine: api.Docker, Plan: root, Rules: rules, Who: api.Who{Admin: true, Reason: true, Critical: true}})

	for name, f := range map[string]func(*api.Plan){
		"name with a path":     func(p *api.Plan) { p.Name = "../x" },
		"name with a question": func(p *api.Plan) { p.Name = "a?force=1" },
		"name of NOVA":         func(p *api.Plan) { p.Name = "nova-x" },
		"name of a kept one":   func(p *api.Plan) { p.Name = "a.nova-kept-1" },
		"image with a path":    func(p *api.Plan) { p.Image = "../../containers/x" },
		"image of NOVA":        func(p *api.Plan) { p.Image = "nova/x:1" },
		"variable":             func(p *api.Plan) { p.Variables[0].Name = "A=B" },
		"value with an end":    func(p *api.Plan) { p.Variables[0].Value = "a\x00b" },
		"kept value":           func(p *api.Plan) { p.Variables[0].Keep = true },
		"variable twice":       func(p *api.Plan) { p.Variables[1].Name = "API_KEY" },
		"port":                 func(p *api.Plan) { p.Ports[0].Inside = 70000 },
		"protocol":             func(p *api.Plan) { p.Ports[0].Protocol = "sctp" },
		"address":              func(p *api.Plan) { p.Ports[0].Address = "10.0.0.1" },
		"reach":                func(p *api.Plan) { p.Ports[0].Reach = "internet" },
		"target with options":  func(p *api.Plan) { p.Mounts[0].Target = "/data:shared" },
		"target above":         func(p *api.Plan) { p.Mounts[0].Target = "/data/../etc" },
		"source of a volume":   func(p *api.Plan) { p.Mounts[0].Source = "/etc" },
		"relative folder":      func(p *api.Plan) { p.Mounts[0] = api.PlanMount{Kind: "folder", Source: "etc", Target: "/x"} },
		"kind of a mount":      func(p *api.Plan) { p.Mounts[0].Kind = "npipe" },
		"fill":                 func(p *api.Plan) { p.Mounts[0].Fill = true },
		"network":              func(p *api.Plan) { p.Networks = []string{"container:x"} },
		"host as a network":    func(p *api.Plan) { p.Networks = []string{"host"} },
		"memory":               func(p *api.Plan) { p.Memory = 1000 },
		"processors":           func(p *api.Plan) { p.CPUs = -1 },
		"restart":              func(p *api.Plan) { p.Restart = "on-failure" },
		"path of a check":      func(p *api.Plan) { p.Check = api.PlanCheck{Kind: "web", Port: 80, Path: "/';reboot;'"} },
		"end of a line":        func(p *api.Plan) { p.Check = api.PlanCheck{Kind: "web", Port: 80, Path: "/a\nb"} },
		"rhythm":               func(p *api.Plan) { p.Check = api.PlanCheck{Kind: "port", Port: 80, EverySec: 1} },
		"user":                 func(p *api.Plan) { p.User = "a b" },
		"host name":            func(p *api.Plan) { p.Hostname = "a/b" },
		"right":                func(p *api.Plan) { p.Rights = []string{"cap sys"} },
		"device":               func(p *api.Plan) { p.Devices = []string{"/dev/../etc/shadow"} },
		"hidden command":       func(p *api.Plan) { p.Command = []string{"[hidden: password]"} },
	} {
		t.Run(name, func(t *testing.T) {
			refused(c, api.OpMake, api.MakeIn{Engine: api.Docker, Plan: with(f), Rules: rules, Who: api.Who{Admin: true, Reason: true, Critical: true}}, "INVALID")
		})
	}
}

func TestCTR05_T03_TakenBackIfItDoesNotStart(t *testing.T) {
	c, w := newWorld(t)
	w.n = 1
	w.noStart = "driver failed: Bind for 127.0.0.1:8080 failed: port is already allocated correct-horse"
	f := refused(c, api.OpMake, api.MakeIn{Engine: api.Docker, Plan: simple(), Rules: rules}, "CTR-PORT-TAKEN")
	if f.Data["port"] != 8080.0 || strings.Contains(f.Detail, "correct-horse") {
		t.Errorf("%+v", f)
	}
	if len(w.f.things) != 0 || len(w.volumes) != 0 {
		t.Error("something was left: ", w.f.things, w.volumes)
	}
}

func old(t *testing.T, w *world) api.Ref {
	t.Helper()
	w.bodies[id("a")] = obj{"Image": "shop:1", "Env": []any{"API_KEY=correct-horse", "MODE=live"}, "Cmd": []any{"serve"}, "Entrypoint": []any{"/start"}, "WorkingDir": "/app", "Hostname": id("a")[:12],
		"Labels": obj{"own": "kept", "com.docker.compose.project": "shop"}, "HostConfig": obj{"Memory": 268435456, "RestartPolicy": obj{"Name": "always"}, "NetworkMode": "bridge", "ShmSize": 67108864}}
	w.put(id("a"), "shop", "running")
	w.n = 1
	return api.Ref{Engine: api.Docker, ID: id("a"), Name: "shop"}
}

func TestCTR10_T01_ReplaceKeepsEverythingElse(t *testing.T) {
	c, w := newWorld(t)
	r := old(t, w)
	p := must[api.PlanOut](c, api.OpPlan, api.PlanIn{Ref: r, Rules: rules}).Plan
	if b, _ := json.Marshal(p); strings.Contains(string(b), "correct-horse") {
		t.Fatal("a secret in the plan")
	}
	p.Variables[1].Value = "test"
	p.Memory = 512 << 20
	out := must[api.ReplaceOut](c, api.OpReplace, api.ReplaceIn{Ref: r, Plan: p, Rules: rules, Who: api.Who{Admin: true}})
	b := w.bodies[out.ID]
	h := b["HostConfig"].(obj)
	if env := fmt.Sprint(b["Env"]); env != "[API_KEY=correct-horse MODE=test]" {
		t.Error(env)
	}
	if b["Cmd"] != nil || b["Hostname"] != nil || b["Labels"].(obj)["own"] != "kept" || b["Labels"].(obj)["maker"] != nil || h["ShmSize"] != 67108864.0 || h["RestartPolicy"].(obj)["Name"] != "always" {
		t.Errorf("%v", b)
	}
	if m := fmt.Sprint(h["Mounts"]); !strings.Contains(m, id64("e")) || b["Volumes"] != nil && len(b["Volumes"].(obj)) > 0 {
		t.Error("the volume without a name was lost: ", m)
	}
	if _, x := w.find("shop"); x.ID != out.ID || x.State.Status != "running" {
		t.Error("the new one does not run under the name")
	}
	if _, x := w.find(r.ID); x.Name != out.Old.Name || x.State.Status != "exited" || x.HostConfig.RestartPolicy.Name != "no" {
		t.Errorf("%+v", x)
	}
	d, _ := json.Marshal(out.Diffs)
	if string(d) != `[{"field":"variable","before":"MODE","after":"MODE"},{"field":"memory","before":"268435456","after":"536870912"}]` {
		t.Error(string(d))
	}
	// And back, with the rule that it had.
	back := must[api.SwapOut](c, api.OpSwap, api.SwapIn{Now: out.Ref, Old: out.Old, Name: "shop", Policy: out.Policy, Start: true, Rules: rules, Who: api.Who{Admin: true, Except: []string{out.OldMark}}})
	if _, x := w.find("shop"); x.ID != r.ID || x.State.Status != "running" || x.HostConfig.RestartPolicy.Name != "always" || back.Kept == nil {
		t.Errorf("%+v %+v", x, back)
	}
}

func TestCTR10_T02_OldOneBackIfTheNewDoesNotStart(t *testing.T) {
	c, w := newWorld(t)
	r := old(t, w)
	p := must[api.PlanOut](c, api.OpPlan, api.PlanIn{Ref: r, Rules: rules}).Plan
	p.Image = "other:2"
	p.Mounts = append(p.Mounts, api.PlanMount{Kind: "volume", Source: "fresh", Target: "/new"})
	w.noStart = "exec: no such file"
	refused(c, api.OpReplace, api.ReplaceIn{Ref: r, Plan: p, Rules: rules, Who: api.Who{Admin: true}}, "CTR-NOT-STARTED")
	if _, x := w.find("shop"); x.ID != r.ID || x.State.Status != "running" || x.HostConfig.RestartPolicy.Name != "always" || len(w.f.things) != 1 || len(w.volumes) != 0 {
		t.Errorf("%+v %v", x, w.volumes)
	}
	// Somebody without administrator rights cannot use an exception to run
	// another program with the rights of the container.
	w.bodies[r.ID]["HostConfig"].(obj)["Privileged"] = true
	w.put(r.ID, "shop", "running")
	dry := must[api.ReplaceOut](c, api.OpReplace, api.ReplaceIn{Ref: r, Plan: must[api.PlanOut](c, api.OpPlan, api.PlanIn{Ref: r, Rules: rules}).Plan, Rules: rules, Dry: true})
	refused(c, api.OpReplace, api.ReplaceIn{Ref: r, Plan: func() api.Plan {
		p := must[api.PlanOut](c, api.OpPlan, api.PlanIn{Ref: r, Rules: rules}).Plan
		p.Command = []string{"evil"}
		return p
	}(), Rules: rules, Who: api.Who{Except: []string{dry.Mark, dry.OldMark}}}, "CTR-GUARD-REFUSED")
}

func TestCTR11_T01_Remove(t *testing.T) {
	c, w := newWorld(t)
	r := old(t, w)
	w.bodies[id("b")] = obj{"Image": "shop:1", "HostConfig": obj{"NetworkMode": "container:" + r.ID}}
	w.put(id("b"), "proxy", "running")
	f := refused(c, api.OpRemove, api.RemoveIn{Ref: r, Stop: true}, "CTR-11-E2")
	if f.Message != `"proxy" shares the network of this container.` {
		t.Error(f.Message)
	}
	delete(w.f.things, id("b"))
	refused(c, api.OpRemove, api.RemoveIn{Ref: r}, "CTR-RUNS")
	refused(c, api.OpRemove, api.RemoveIn{Ref: r, Stop: true, Volumes: []string{"foreign"}}, "INVALID")
	out := must[api.RemoveOut](c, api.OpRemove, api.RemoveIn{Ref: r, Stop: true})
	if b, _ := json.Marshal(out); strings.Contains(string(b), "correct-horse") || len(out.Kept) != 1 || len(w.f.things) != 0 || !slices.Equal(w.dropped, []string{"shop"}) {
		t.Errorf("%s %v", b, w.dropped)
	}
	w.n = 0
	r = old(t, w)
	w.n = 1
	out = must[api.RemoveOut](c, api.OpRemove, api.RemoveIn{Ref: r, Stop: true, Volumes: []string{id64("e")}})
	if !slices.Equal(out.Removed, []string{id64("e")}) || len(out.Kept) != 0 {
		t.Errorf("%+v", out)
	}
	w.bodies[id("c")] = obj{"Image": "x", "Labels": obj{api.LabelDatabase: "main"}, "HostConfig": obj{}}
	w.put(id("c"), api.DbPrefix+"main", "running")
	refused(c, api.OpRemove, api.RemoveIn{Ref: api.Ref{Engine: api.Docker, ID: id("c"), Name: api.DbPrefix + "main"}, Stop: true}, "CTR-OF-DATABASES")
}

func TestCTR09_T01_Limits(t *testing.T) {
	c, w := newWorld(t)
	r := old(t, w)
	mem, cpu, none := int64(300<<20), 1.5, int64(0)
	out := must[api.LimitsOut](c, api.OpLimits, api.LimitsIn{Ref: r, Memory: &mem, CPUs: &cpu, Rules: rules})
	if out.Before.Memory != 256<<20 || out.After.Memory != mem || out.After.CPUs != cpu || w.bodies[r.ID]["HostConfig"].(obj)["MemorySwap"] != float64(mem) {
		t.Errorf("%+v", out)
	}
	refused(c, api.OpLimits, api.LimitsIn{Ref: r, Memory: &none, Rules: rules}, "CTR-NEEDS-NEW")
	refused(c, api.OpLimits, api.LimitsIn{Ref: r, Restart: &api.Restart{Name: "sometimes"}, Rules: rules}, "INVALID")
}

func TestCTR25_T01_ChecksAreRecognisedAndValidShell(t *testing.T) {
	for _, c := range []api.PlanCheck{{Kind: api.CheckWeb, Port: 8080, Path: "/health?x=1&y=(z)"}, {Kind: api.CheckWeb, Port: 80}, {Kind: api.CheckPort, Port: 5432}, {Kind: api.CheckCommand, Command: "pg_isready || exit 1"}} {
		if strings.Contains(c.Path, "(") {
			if checkCheck(&c) == nil {
				t.Error("brackets were allowed")
			}
			c.Path = "/health?x=1&y=2"
		}
		if err := checkCheck(&c); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("/bin/sh", "-n", "-c", checkLine(c)).CombinedOutput(); err != nil {
			t.Errorf("%s: %s", checkLine(c), out)
		}
		raw, _ := json.Marshal(checkBody(c))
		var h healthcheck
		if err := json.Unmarshal(raw, &h); err != nil {
			t.Fatal(err)
		}
		if got := checkOf(&h); !sameCheck(got, c) {
			t.Errorf("%+v %+v", got, c)
		}
	}
	if f := fault.From(checkCheck(&api.PlanCheck{Kind: "file"})); f.Code != "INVALID" {
		t.Error(f)
	}
}
