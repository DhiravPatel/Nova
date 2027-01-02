package broker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/guard"
	"github.com/nova-desktop/nova/internal/broker/looker"
	"github.com/nova-desktop/nova/internal/compose"
	"github.com/nova-desktop/nova/internal/fault"
)

func stackWish(x compose.Service) api.StackIn {
	x.Name, x.Image = "web", "shop:1"
	return api.StackIn{Engine: api.Docker, Key: "0123456789abcdef", Rules: rules, Stack: compose.Stack{Name: "shop", Services: []compose.Service{x},
		Networks: []compose.Network{{Key: "default", Name: "shop_default"}}, Volumes: []compose.Volume{{Key: "data", Name: "shop_data"}}}}
}

// Whatever a file can say about rights over the server arrives at the guard,
// in the words of the engine (CTR-21-T, CTR-27).
func TestCTR21_GuardSeesEverySetting(t *testing.T) {
	f := newFake(t)
	noImages(f)
	c := serve(t, f.b)
	all := -1
	for name, x := range map[string]compose.Service{
		"privileged":   {Privileged: true},
		"rights":       {CapAdd: []string{"SYS_ADMIN"}},
		"socket":       {Mounts: []compose.Mount{{Kind: compose.Bind, Source: "/var/run/docker.sock", Target: "/s"}}},
		"folder":       {Mounts: []compose.Mount{{Kind: compose.Bind, Source: "/etc", Target: "/e", ReadOnly: true}}},
		"network":      {NetworkMode: "host"},
		"foreign":      {NetworkMode: "container:other"},
		"programs":     {PidMode: "host"},
		"memory":       {IpcMode: "host"},
		"names":        {UTSMode: "host"},
		"accounts":     {UsernsMode: "host"},
		"device":       {Devices: []compose.Device{{Host: "/dev/sda", Inside: "/dev/sda", Rights: "rwm"}}},
		"filter":       {Security: []string{"seccomp=unconfined"}},
		"apparmor":     {Security: []string{"apparmor=unconfined"}},
		"kernel":       {Sysctls: map[string]string{"kernel.panic": "1"}},
		"group":        {Cgroup: "/system.slice"},
		"runtime":      {Runtime: "other"},
		"port":         {Ports: []compose.Port{{Port: "80", Inside: 80, Protocol: "tcp"}}},
		"card":         {GPUs: &all},
		"kind of disk": {Mounts: []compose.Mount{{Kind: compose.Named, Source: "data", Target: "/d"}}},
	} {
		t.Run(name, func(t *testing.T) {
			in := stackWish(x)
			if name == "kind of disk" { // a volume that is a folder of the server
				in.Stack.Volumes[0].Options = map[string]string{"type": "none", "o": "bind", "device": "/etc"}
			}
			p := must[api.StackPlan](c, api.OpStackPlan, in)
			if p.Verdict != "refused" {
				t.Errorf("not refused: %+v", p)
			}
			if _, err := messages2(t, c, in); err == nil {
				t.Error("carried out")
			}
		})
	}
	for _, r := range f.posts() {
		if !strings.Contains(r, "/_ping") {
			t.Errorf("something was sent to the engine: %s", r)
		}
	}
	if p := must[api.StackPlan](c, api.OpStackPlan, stackWish(compose.Service{})); p.Verdict != "" || len(p.Networks) != 1 {
		t.Errorf("an ordinary stack: %+v", p)
	}
	in := stackWish(compose.Service{})
	in.Stack.Networks[0].Driver, in.Stack.Networks[0].Options = "macvlan", map[string]string{"parent": "eth0"}
	if p := must[api.StackPlan](c, api.OpStackPlan, in); p.Verdict != "refused" {
		t.Errorf("a network on the card of the server: %+v", p)
	}
}

// noImages lets the fake engine say that it has no image.
func noImages(f *fake) {
	f.more = func(w http.ResponseWriter, _ *http.Request, p string) bool {
		if !strings.HasPrefix(p, "images/") {
			return false
		}
		w.WriteHeader(404)
		_, _ = w.Write([]byte(`{"message":"No such image"}`))
		return true
	}
}

func messages2(t *testing.T, c *client, in api.StackIn) (string, error) {
	t.Helper()
	n, err := streams(t, c, api.OpStackApply, in, nil)
	return n.raw, err
}

func TestCTR21_HostileNames(t *testing.T) {
	f := newFake(t)
	c := serve(t, f.b)
	for name, change := range map[string]func(*api.StackIn){
		"stack":            func(in *api.StackIn) { in.Stack.Name = "../x" },
		"stack of nova":    func(in *api.StackIn) { in.Stack.Name = "nova-x" },
		"service":          func(in *api.StackIn) { in.Stack.Services[0].Name = "a/b" },
		"container":        func(in *api.StackIn) { in.Stack.Services[0].Container = "nova-app-production-1" },
		"container as old": func(in *api.StackIn) { in.Stack.Services[0].Container = "x" + api.KeptEnd + "1" },
		"label of NOVA":    func(in *api.StackIn) { in.Stack.Services[0].Labels = map[string]string{api.LabelRelease: "x"} },
		"label of Compose": func(in *api.StackIn) { in.Stack.Services[0].Labels = map[string]string{composeProject: "other"} },
		"network":          func(in *api.StackIn) { in.Stack.Networks[0].Name = "x/../y" },
		"network of nova":  func(in *api.StackIn) { in.Stack.Networks[0].Name = "nova-abc" },
		"built in":         func(in *api.StackIn) { in.Stack.Networks[0].Name = "host" },
		"volume":           func(in *api.StackIn) { in.Stack.Volumes[0].Name = "../../etc" },
		"volume of nova":   func(in *api.StackIn) { in.Stack.Volumes[0].Name = "nova-abc-production-1" },
		"file":             func(in *api.StackIn) { in.Stack.Services[0].Files = []compose.Given{{Path: "/a/../../etc/x"}} },
		"image":            func(in *api.StackIn) { in.Stack.Services[0].Image = "a b" },
		"image of nova":    func(in *api.StackIn) { in.Stack.Services[0].Image = "nova/app:1" },
		"no key":           func(in *api.StackIn) { in.Key = "" },
		"variable":         func(in *api.StackIn) { in.Stack.Services[0].Env = map[string]string{"A=B": "x"} },
	} {
		in := stackWish(compose.Service{})
		change(&in)
		if _, err := do[api.StackPlan](c, api.OpStackPlan, in); err == nil || fault.From(err).Code != "INVALID" {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, x := range []struct {
		op string
		in any
	}{
		{api.OpVolumeDrop, api.VolumeIn{Engine: api.Docker, Name: "../x"}}, {api.OpVolumeFiles, api.FilesIn{VolumeIn: api.VolumeIn{Engine: api.Docker, Name: "x?force=1"}, Op: "list"}},
		{api.OpVolumeFiles, api.FilesIn{VolumeIn: api.VolumeIn{Engine: api.Docker, Name: "x"}, Op: "keep"}}, {api.OpVolumeMake, api.VolumeMakeIn{Engine: api.Docker, Name: "nova-x"}},
		{api.OpVolumeMake, api.VolumeMakeIn{Engine: api.Docker, Name: "x", Folder: "/a/../etc"}}, {api.OpNetworkDrop, api.NetRef{Engine: api.Docker, ID: "bridge", Name: "bridge"}},
		{api.OpImageDrop, api.DropIn{ImageRef: api.ImageRef{Engine: api.Docker, ID: "busybox"}}}, {api.OpLogin, api.LoginIn{Engine: api.Docker, Login: api.Login{Registry: "a/b", User: "u", Password: "p"}}},
		{api.OpImageLook, api.ImageLookIn{Engine: api.Docker, Image: "-x"}}, {api.OpStackRemove, api.StackRemoveIn{Engine: api.Docker, Name: "A/.."}}, {api.OpCleanLook, api.CleanLookIn{Engine: api.Docker, Days: -1}},
	} {
		if _, err := do[any](c, x.op, x.in); err == nil || fault.From(err).Code != "INVALID" {
			t.Errorf("%s %+v: %v", x.op, x.in, err)
		}
	}
}

// A dangerous setting was confirmed for one set of findings and not for more.
func TestCTR21_CriticalNeedsItsMark(t *testing.T) {
	f := newFake(t)
	noImages(f)
	c := serve(t, f.b)
	in := stackWish(compose.Service{Privileged: true})
	in.Who = api.Who{Admin: true, Reason: true, Critical: true}
	p := must[api.StackPlan](c, api.OpStackPlan, in)
	if p.Verdict != "" || !p.Critical {
		t.Fatalf("%+v", p)
	}
	in.Mark = "another"
	_, err := messages2(t, c, in)
	if fault.From(err).Code != "CTR-GUARD-ASKS" {
		t.Error(err)
	}
}

// A stack has a name of its own, which is not that of its project. NOVA marks
// its parts with the project, and the guard must not take this for a claim.
func TestCTR21_StackOfAProject(t *testing.T) {
	f := newFake(t)
	noImages(f)
	c := serve(t, f.b)
	home := "/home/nv-nobody/projects/shop-web"
	in := stackWish(compose.Service{})
	in.Owner, in.Rules.Folders = "projectone", map[string]string{"shop-web": home, "projectone": home, "projecttwo": "/home/nv-nobody/projects/two"}
	if p := must[api.StackPlan](c, api.OpStackPlan, in); p.Verdict != "" {
		t.Errorf("not for a member of the project: %+v", p)
	}
	// It opens nothing of another project.
	in.Stack.Services[0].Mounts = []compose.Mount{{Kind: compose.Bind, Source: "/home/nv-nobody/projects/two/data", Target: "/d"}}
	if p := must[api.StackPlan](c, api.OpStackPlan, in); p.Verdict != "refused" {
		t.Errorf("the folder of another project: %+v", p)
	}
}

func TestCTR21_BodyAndPrints(t *testing.T) {
	in := stackWish(compose.Service{Env: map[string]string{"KEY": "a-secret-1"}, Hidden: []string{"KEY"}})
	a := prints(&in, &in.Stack.Services[0])
	in.Stack.Services[0].Env["KEY"] = "a-secret-2"
	b := prints(&in, &in.Stack.Services[0])
	if l := changedFields(a, b); len(l) != 1 || l[0] != "env" || strings.Contains(a, "secret") {
		t.Errorf("%v %s", l, a)
	}
	in.Stack.Services[0].Image = "shop:2"
	if prints(&in, &in.Stack.Services[0]) != b {
		t.Error("another image is another setting")
	}
	raw, err := stackBody(&in, &in.Stack.Services[0], "docker.io/library/shop:2", map[string]string{"/keep": strings.Repeat("a", 64)}, false)
	if err != nil {
		t.Fatal(err)
	}
	var x struct {
		Labels     map[string]string
		HostConfig struct {
			SecurityOpt []string
			Memory      int64
			Mounts      []struct{ Source, Target string }
		}
	}
	_ = json.Unmarshal(raw, &x)
	if x.Labels[api.LabelHidden] != "KEY" || x.Labels[api.LabelRelease] != "" || x.HostConfig.Memory == 0 || len(x.HostConfig.SecurityOpt) != 1 || len(x.HostConfig.Mounts) != 1 {
		t.Errorf("%s", raw)
	}
	s := func(raw string) string { a, b := seal("k", json.RawMessage(raw)); return a + b }
	one := s(`{"Config":{"Hostname":"a","User":"x"},"HostConfig":{"Memory":1},"NetworkSettings":{"Networks":{"n":{"IPAddress":"1"}}}}`)
	if one != s(`{"Config":{"Hostname":"b","User":"x","New":""},"HostConfig":{"Memory":1,"Other":[],"More":null},"NetworkSettings":{"Networks":{"n":{"IPAddress":"2"}}}}`) {
		t.Error("what an engine adds by itself counts as a change")
	}
	if one == s(`{"Config":{"User":"x"},"HostConfig":{"Memory":2},"NetworkSettings":{"Networks":{"n":{}}}}`) {
		t.Error("a change is not seen")
	}
}

func TestCTR12_RegistryWords(t *testing.T) {
	for words, code := range map[string]string{
		"toomanyrequests: You have reached your unauthenticated pull rate limit": "CTR-12-E1",
		"no matching manifest for linux/arm64/v8 in the manifest list entries":   "CTR-12-E2",
		"denied: requested access to the resource is denied":                     "CTR-PULL-DENIED",
		"manifest unknown": "CTR-PULL-ABSENT", "write /x: no space left on device": "CTR-PULL-ROOM", "tls: x509: certificate signed by unknown authority": "CTR-PULL-CERT",
		"dial tcp: lookup x: no such host": "CTR-PULL-UNREACHABLE", "unexpected EOF": "CTR-12-E3",
	} {
		if f := registryFault("docker.io/library/x:1", words); f.Code != code || f.Next == "" {
			t.Errorf("%s: %s", words, f.Code)
		}
	}
}

// A password goes only to the registry it belongs to, and never into an error.
func TestCTR17_Login(t *testing.T) {
	l := &api.Login{Registry: "ghcr.io", User: "sam", Password: "token-12345"}
	if _, err := withLogin(context.Background(), l, "docker.io/library/x:1"); err == nil || strings.Contains(err.Error(), "token") {
		t.Error(err)
	}
	f := newFake(t)
	var head string
	f.more = func(w http.ResponseWriter, r *http.Request, p string) bool {
		if p == "auth" {
			w.WriteHeader(500)
			_, _ = w.Write([]byte(`{"message":"Get https://ghcr.io/v2/: denied: token-12345"}`))
			return true
		}
		if strings.HasPrefix(p, "distribution/") {
			head = r.Header.Get("X-Registry-Auth")
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"message":"denied"}`))
			return true
		}
		return false
	}
	c := serve(t, f.b)
	if f := refused(c, api.OpLogin, api.LoginIn{Engine: api.Docker, Login: *l}, "CTR-17-E1"); strings.Contains(f.Detail, "token-12345") {
		t.Error("the token is in the fault")
	}
	in := api.ImageLookIn{Engine: api.Docker, Image: "ghcr.io/a/b:1", Login: l, Rules: open2}
	refused(c, api.OpImageLook, in, "CTR-PULL-DENIED")
	if head == "" {
		t.Error("the access was not given")
	}
	in.Login = nil
	refused(c, api.OpImageLook, in, "CTR-PULL-DENIED")
	if c.fence(); head != "" {
		t.Error("the access was kept")
	}
}

var open2 = api.Rules{Policy: guard.Policy{Others: "normal", Admins: "ask"}}

// BuildKit gets a secret only by its name, and access only for its registry.
func TestCTR13_Session(t *testing.T) {
	m := &buildMore{secrets: map[string]string{"TOKEN": "s-1"}, logins: []api.Login{{Registry: "docker.io", User: "sam", Password: "p-1"}}}
	ask := func(path, word string) (string, string) {
		b := append([]byte{0, 0, 0, 0, byte(len(word) + 2), 1<<3 | 2, byte(len(word))}, word...)
		w := httptest.NewRecorder()
		if !m.answer(w, httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(b)))) {
			t.Fatal("not answered")
		}
		return w.Body.String(), w.Header().Get("Grpc-Status")
	}
	if b, s := ask(askSecret, "TOKEN"); !strings.HasSuffix(b, "s-1") || s != "0" {
		t.Errorf("%q %s", b, s)
	}
	if b, s := ask(askSecret, "OTHER"); b != "" || s != "5" {
		t.Errorf("%q %s", b, s)
	}
	if b, _ := ask(askAccess, "https://index.docker.io/v1/"); !strings.HasSuffix(b, "p-1") {
		t.Errorf("%q", b)
	}
	if b, _ := ask(askAccess, "evil.example"); strings.Contains(b, "p-1") {
		t.Error("another registry got the access")
	}
	var none *buildMore
	if none.answer(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, askSecret, nil)) {
		t.Error("a release build offers secrets")
	}
}

func TestCTR20_Ranges(t *testing.T) {
	rows := []networkRow{{Name: "one"}}
	rows[0].IPAM.Config = []struct{ Subnet string }{{"172.18.0.0/16"}}
	for r, good := range map[string]bool{"172.30.0.0/24": true, "fd00:1::/64": true, "172.18.5.0/24": false, "172.16.0.0/12": false, "8.8.8.0/24": false, "0.0.0.0/0": false, "172.30.0.1/24": false, "10.0.0.0/8": false, "x": false, "192.168.1.0/24": false} {
		if _, err := checkRange(r, rows, []api.UsedRange{{Range: "192.168.0.10/16", By: "eth0"}, {Range: "0.0.0.0/0", By: "way out"}}); (err == nil) != good {
			t.Errorf("%s: %v", r, err)
		}
	}
}

func TestCTR19_Faults(t *testing.T) {
	for _, w := range []string{"absent", "exists", "changed", "folder", "not-folder", "path", "read-only", "full", "large", "denied", "failed"} {
		if f := fault.From(fileFault(looker.Out{Error: w})); f.Status >= 500 && w != "full" || f.Next == "" {
			t.Errorf("%s: %+v", w, f)
		}
	}
}
