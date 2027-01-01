package broker

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/guard"
	"github.com/nova-desktop/nova/internal/broker/looker"
	"github.com/nova-desktop/nova/internal/compose"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Everything here carries the mark "nv-ctr2".
func dock(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("/usr/bin/docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %v: %s", args, out)
	}
	return strings.TrimSpace(string(out))
}

// wipe removes what carries the mark, before and after a test. Images go only
// by a name with the mark, and the empty one of the tool only if it was not
// here before: an installed NOVA may have made it.
func wipe(t *testing.T) {
	list := func(args string) []string {
		out, _ := exec.Command("/usr/bin/docker", strings.Fields(args)...).Output()
		return strings.Fields(string(out))
	}
	had := len(list("images -q "+toolImage)) > 0
	before := list("ps -aq --filter name=^/nova-look-")
	clean := func() {
		end := func(how string, l []string) {
			for _, x := range l {
				_ = exec.Command("/usr/bin/docker", append(strings.Fields(how), x)...).Run()
			}
		}
		end("rm -fv", list("ps -aq --filter name=^/nv-ctr2"))
		end("rm -fv", list("ps -aq --filter label=com.docker.compose.project=nv-ctr2"))
		end("rm -f", slices.DeleteFunc(list("ps -aq --filter name=^/nova-look-"), func(x string) bool { return slices.Contains(before, x) }))
		end("network rm", list("network ls -q --filter name=^nv-ctr2"))
		end("volume rm", list("volume ls -q --filter name=^nv-ctr2"))
		// By name and without force, so another name of the same image stays.
		end("rmi", slices.DeleteFunc(list("images --format {{.Repository}}:{{.Tag}}"), func(n string) bool {
			repo := n[:max(strings.LastIndex(n, ":"), 0)]
			return !strings.HasPrefix(repo[strings.LastIndex(repo, "/")+1:], "nv-ctr2") || strings.HasSuffix(n, "<none>")
		}))
	}
	clean()
	t.Cleanup(func() {
		clean()
		if !had {
			_ = exec.Command("/usr/bin/docker", "rmi", toolImage).Run()
		}
	})
}

// each reads the messages of a stream.
func messages[Out any](t *testing.T, c *client, op string, in any, body []byte) (out []Out, err error) {
	t.Helper()
	call, err := rpc.Open(t.Context(), c.dial, c.request(op, in))
	if err != nil {
		t.Fatal(err)
	}
	defer call.Close()
	if body != nil {
		go func() { _, _ = call.Write(body); _ = call.CloseSend() }()
	}
	for {
		m, err := call.Recv()
		if errors.Is(err, io.EOF) {
			return out, nil
		} else if err != nil {
			return out, err
		}
		var x Out
		if err := json.Unmarshal(m.Message, &x); err != nil {
			t.Fatal(err)
		}
		out = append(out, x)
	}
}

func codeIs(t *testing.T, err error, code string) *fault.Fault {
	t.Helper()
	f := fault.From(err)
	if f == nil || f.Code != code {
		t.Fatalf("%+v, expected %s", f, code)
	}
	return f
}

// shelf is a registry on this computer, as small as it can be.
type shelf struct {
	mu    sync.Mutex
	blobs map[string][]byte
	tags  map[string][]byte
	kinds map[string]string
	user  string
	slow  bool
}

func (s *shelf) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	u, p, _ := r.BasicAuth()
	if u != s.user || p != "right-token-1" {
		w.Header().Set("WWW-Authenticate", `Basic realm="shelf"`)
		w.WriteHeader(401)
		fmt.Fprint(w, `{"errors":[{"code":"UNAUTHORIZED","message":"authentication required"}]}`)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/v2/")
	sum := func(b []byte) string { h := sha256.Sum256(b); return "sha256:" + hex.EncodeToString(h[:]) }
	_, last, _ := strings.Cut(path, "/blobs/")
	switch {
	case path == "":
	case strings.Contains(path, "/blobs/uploads/") && r.Method == "POST":
		w.Header().Set("Location", "/v2/"+path+"one"+fmt.Sprint(time.Now().UnixNano()))
		w.WriteHeader(202)
	case strings.Contains(path, "/blobs/uploads/"):
		b, _ := io.ReadAll(r.Body)
		s.blobs[path] = append(s.blobs[path], b...)
		if d := r.URL.Query().Get("digest"); r.Method == "PUT" {
			s.blobs[d] = s.blobs[path]
			w.Header().Set("Docker-Content-Digest", d)
			w.WriteHeader(201)
			return
		}
		w.Header().Set("Location", r.URL.Path)
		w.Header().Set("Range", fmt.Sprintf("0-%d", len(s.blobs[path])-1))
		w.WriteHeader(202)
	case strings.Contains(path, "/blobs/"):
		b, ok := s.blobs[last]
		if !ok {
			w.WriteHeader(404)
			return
		}
		w.Header().Set("Docker-Content-Digest", last)
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(b))
	case strings.Contains(path, "/manifests/"):
		if r.Method == "PUT" {
			b, _ := io.ReadAll(r.Body)
			name, _, _ := strings.Cut(path, "/manifests/")
			for _, k := range []string{path, name + "/manifests/" + sum(b)} {
				s.tags[k], s.kinds[k] = b, r.Header.Get("Content-Type")
			}
			w.Header().Set("Docker-Content-Digest", sum(b))
			w.WriteHeader(201)
			return
		}
		b, ok := s.tags[path]
		if !ok {
			w.WriteHeader(404)
			fmt.Fprint(w, `{"errors":[{"code":"MANIFEST_UNKNOWN","message":"manifest unknown"}]}`)
			return
		}
		w.Header().Set("Content-Type", s.kinds[path])
		w.Header().Set("Docker-Content-Digest", sum(b))
		w.Header().Set("Content-Length", fmt.Sprint(len(b)))
		if r.Method != "HEAD" {
			_, _ = w.Write(b)
		}
	default:
		w.WriteHeader(404)
	}
}

func registry(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: &shelf{user: "sam", blobs: map[string][]byte{}, tags: map[string][]byte{}, kinds: map[string]string{}}}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { srv.Close() })
	return l.Addr().String()
}

var open = api.Rules{Policy: guard.Policy{Others: "normal", Admins: "ask"}, Folders: map[string]string{"nv-ctr2": "/srv/nv-ctr2", "nvproject1": "/srv/nv-ctr2"}}

func TestRealCTR12_CTR17_Registry(t *testing.T) {
	c := real(t)
	wipe(t)
	reg := registry(t)
	good := &api.Login{Registry: reg, User: "sam", Password: "right-token-1"}
	bad := &api.Login{Registry: reg, User: "sam", Password: "wrong-token-9"}
	must[any](c, api.OpLogin, api.LoginIn{Engine: api.Docker, Login: *good})
	if f := refused(c, api.OpLogin, api.LoginIn{Engine: api.Docker, Login: *bad}, "CTR-17-E1"); strings.Contains(f.Detail, "wrong-token") {
		t.Error("the token is in the fault")
	}
	name := reg + "/team/nv-ctr2:1"
	own := exec.Command("/usr/bin/docker", "build", "-q", "-t", "nv-ctr2-own:1", "-")
	own.Stdin = strings.NewReader("FROM busybox\nRUN echo nv-ctr2 > /mark\n")
	if out, err := own.CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	img := must[api.ImagesOut](c, api.OpImages, api.ImagesIn{Engine: api.Docker})
	i := slices.IndexFunc(img.Images, func(x api.Image) bool { return slices.Contains(x.Names, "nv-ctr2-own:1") })
	box := img.Images[i]
	if box.Size < 1e6 || img.Total < box.Size || img.Free == 0 {
		t.Errorf("%+v %d %d", box, img.Total, img.Free)
	}
	must[any](c, api.OpImageName, api.NameIn{ImageRef: api.ImageRef{Engine: api.Docker, ID: box.ID}, Add: name})
	// The engine refuses without, and with a wrong, access.
	_, err := messages[api.PullStep](t, c, api.OpImagePush, api.PushIn{Engine: api.Docker, ID: box.ID, Name: name}, nil)
	codeIs(t, err, "CTR-PULL-DENIED")
	steps, err := messages[api.PullStep](t, c, api.OpImagePush, api.PushIn{Engine: api.Docker, ID: box.ID, Name: name, Login: good}, nil)
	if err != nil {
		t.Fatalf("%+v", fault.From(err))
	}
	t.Logf("pushed %+v", steps[len(steps)-1])
	must[any](c, api.OpImageName, api.NameIn{ImageRef: api.ImageRef{Engine: api.Docker, ID: box.ID}, Remove: name})
	refused(c, api.OpImageName, api.NameIn{ImageRef: api.ImageRef{Engine: api.Docker, ID: box.ID}, Remove: "nv-ctr2-own:1"}, "CTR-IMAGE-LAST-NAME")

	dock(t, "rmi", "nv-ctr2-own:1")

	look := must[api.ImageLookOut](c, api.OpImageLook, api.ImageLookIn{Engine: api.Docker, Image: name, Login: good, Rules: open})
	t.Logf("%+v", look)
	if !look.Fits || look.Digest == "" || look.Have != "" {
		t.Errorf("%+v", look)
	}
	refused(c, api.OpImageLook, api.ImageLookIn{Engine: api.Docker, Image: name, Rules: open}, "CTR-PULL-DENIED")
	refused(c, api.OpImageLook, api.ImageLookIn{Engine: api.Docker, Image: reg + "/team/nv-ctr2:nine", Login: good, Rules: open}, "CTR-PULL-ABSENT")
	refused(c, api.OpImageLook, api.ImageLookIn{Engine: api.Docker, Image: "ghcr.io/x/y:1", Login: good, Rules: open}, "INVALID")

	_, err = messages[api.PullStep](t, c, api.OpImagePull, api.PullIn{Engine: api.Docker, Image: name, Login: bad, Rules: open}, nil)
	codeIs(t, err, "CTR-PULL-DENIED")
	steps, err = messages[api.PullStep](t, c, api.OpImagePull, api.PullIn{Engine: api.Docker, Image: name, Login: good, Rules: open}, nil)
	if err != nil {
		t.Fatalf("%+v", fault.From(err))
	}
	p := steps[len(steps)-1].Pulled
	t.Logf("pulled %+v", p)
	if p == nil || p.Digest != reg+"/team/nv-ctr2@"+look.Digest || p.Same {
		t.Errorf("%+v", p)
	}
	steps, _ = messages[api.PullStep](t, c, api.OpImagePull, api.PullIn{Engine: api.Docker, Image: name, Login: good, Rules: open}, nil)
	if p = steps[len(steps)-1].Pulled; !p.Same {
		t.Errorf("fetched twice: %+v", p)
	}
	l := must[api.LayersOut](c, api.OpImageLayers, api.ImageRef{Engine: api.Docker, ID: p.ID})
	if len(l.Layers) == 0 || l.Arch == "" {
		t.Errorf("%+v", l)
	}
	dock(t, "create", "--name", "nv-ctr2-user", name)
	drop := api.DropIn{ImageRef: api.ImageRef{Engine: api.Docker, ID: p.ID}, Names: []string{name}}
	f := refused(c, api.OpImageDrop, drop, "CTR-14-E1")
	t.Log(f.Message)
	dock(t, "rm", "nv-ctr2-user")
	dock(t, "tag", name, "nv-ctr2-more:1") // somebody gives it a second name
	refused(c, api.OpImageDrop, drop, "CTR-IMAGE-NAMES")
	drop.Names = append(drop.Names, "nv-ctr2-more:1")
	t.Logf("%+v", must[api.DropOut](c, api.OpImageDrop, drop))
	if exec.Command("/usr/bin/docker", "image", "inspect", "busybox").Run() != nil {
		t.Error("the image of somebody else is gone")
	}
}

func TestRealCTR13_Build(t *testing.T) {
	c := real(t)
	wipe(t)
	in := api.BuildIn{Engine: api.Docker, Name: "nv-ctr2-built:1", File: "Dockerfile", MemoryMB: 256, LimitSec: 60, Secrets: map[string]string{"TOKEN": "very-secret-77"}, Args: map[string]string{"MODE": "fast"}, Target: "last", Labels: map[string]string{api.LabelProject: "nvproject1"}}
	file := "FROM busybox AS one\nARG MODE\nRUN --mount=type=secret,id=TOKEN echo got $(cat /run/secrets/TOKEN) in $MODE\nFROM one AS last\nCOPY . /src\nFROM one AS never\nRUN false\n"
	src := tarOf(file2{name: "Dockerfile", text: file}, file2{name: ".env", text: "A=1"}, file2{name: "a.txt", text: "x"})
	in.Size = int64(len(src))
	_, err := streams(t, c, api.OpImageMake, in, src)
	codeIs(t, err, "CTR-13-E3")
	src = tarOf(file2{name: "Dockerfile", text: file}, file2{name: ".env", text: "A=1"}, file2{name: ".dockerignore", text: ".env\n"})
	in.Size = int64(len(src))
	n, err := streams(t, c, api.OpImageMake, in, src)
	if err != nil {
		t.Fatalf("%+v %+v", fault.From(err), n)
	}
	if strings.Contains(n.raw, "very-secret") || !strings.Contains(n.raw, "in fast") {
		t.Errorf("the secret is visible, or nothing was read: %s", n.raw)
	}
	if h := dock(t, "history", "--no-trunc", "nv-ctr2-built:1"); strings.Contains(h, "very-secret") {
		t.Error("the secret is in the image")
	}
}

func TestRealCTR18_CTR19_Volumes(t *testing.T) {
	c := real(t)
	wipe(t)
	v := api.VolumeIn{Engine: api.Docker, Name: "nv-ctr2-a"}
	must[any](c, api.OpVolumeMake, api.VolumeMakeIn{Engine: api.Docker, Name: v.Name, Project: "nvproject1", Rules: open})
	refused(c, api.OpVolumeMake, api.VolumeMakeIn{Engine: api.Docker, Name: v.Name, Rules: open}, "CTR-VOLUME-TAKEN")
	f := refused(c, api.OpVolumeMake, api.VolumeMakeIn{Engine: api.Docker, Name: "nv-ctr2-etc", Folder: "/etc", Rules: open}, "CTR-GUARD-REFUSED")
	t.Log(f.Data)
	dock(t, "run", "--rm", "-v", v.Name+":/d", "busybox", "sh", "-c", "mkdir -p /d/sub; echo hello > /d/sub/one.txt; chown -R 33:33 /d; ln -s /etc/passwd /d/out; echo 18 > /d/PG_VERSION; mkdir /d/global")
	files := func(op, p string, more looker.In) api.FilesOut {
		more.Path = p
		return must[api.FilesOut](c, api.OpVolumeFiles, api.FilesIn{VolumeIn: v, Op: op, In: more})
	}
	begin := time.Now()
	l := files("list", "/", looker.In{})
	t.Log("first look ", time.Since(begin))
	begin = time.Now()
	files("list", "/sub", looker.In{})
	t.Log("second look", time.Since(begin))
	if len(l.Entries) != 4 {
		t.Errorf("%+v", l.Entries)
	}
	if _, err := do[api.FilesOut](c, api.OpVolumeFiles, api.FilesIn{VolumeIn: v, Op: "list", In: looker.In{Path: "/out/.."}}); err != nil {
		t.Log("link:", fault.From(err).Code)
	}
	// Reading and writing.
	w, err := messages[looker.Out](t, c, api.OpVolumeWrite, api.FilesIn{VolumeIn: v, In: looker.In{Path: "/sub/two.txt", Size: 5}}, []byte("12345"))
	if err != nil || len(w) != 1 || w[0].Entry.UID != 33 {
		t.Fatalf("%+v %+v", w, fault.From(err))
	}
	_, err = messages[looker.Out](t, c, api.OpVolumeWrite, api.FilesIn{VolumeIn: v, In: looker.In{Path: "/sub/two.txt", Size: 5, Version: "old"}}, []byte("54321"))
	codeIs(t, err, "CTR-FILE-CHANGED")
	gone := files("remove", "/sub/one.txt", looker.In{})
	files("undo", "/sub/one.txt", looker.In{Version: gone.Undo})
	if s := dock(t, "run", "--rm", "-v", v.Name+":/d", "busybox", "sh", "-c", "cat /d/sub/one.txt /d/sub/two.txt"); s != "hello\n12345" {
		t.Error(s)
	}
	_, err = messages[any](t, c, api.OpVolumeRead, api.FilesIn{VolumeIn: v, In: looker.In{Path: "/out"}}, nil)
	if err == nil {
		t.Error("a link leads out of the volume")
	}
	// The container of the tool.
	tool := dock(t, "ps", "-q", "--filter", "name=nova-look-")
	t.Log(dock(t, "inspect", strings.Fields(tool)[0], "--format", "{{.HostConfig.NetworkMode}} {{.HostConfig.CapAdd}} {{.HostConfig.CapDrop}} {{.HostConfig.ReadonlyRootfs}}"))

	s := must[map[string]looker.Seen](c, api.OpVolumeSee, api.VolumesIn{Engine: api.Docker, Names: []string{v.Name}})
	if s[v.Name].Kind != "postgresql" || s[v.Name].Major != "18" {
		t.Errorf("%+v", s)
	}
	out := must[looker.Out](c, api.OpVolumeCopy, api.VolumeCopyIn{VolumeIn: v, To: "nv-ctr2-b"})
	if out.Files != 3 {
		t.Errorf("%+v", out)
	}
	if s := dock(t, "run", "--rm", "-v", "nv-ctr2-b:/d", "busybox", "stat", "-c", "%u %a", "/d/sub/one.txt"); s != "33 644" {
		t.Error(s)
	}
	run(t, "holder", "-v", v.Name+":/d", "busybox", "sleep", "600")
	refused(c, api.OpVolumeDrop, v, "CTR-18-E1")
	refused(c, api.OpVolumeCopy, api.VolumeCopyIn{VolumeIn: v, To: "nv-ctr2-c"}, "CTR-VOLUME-RUNNING")
	dock(t, "rm", "-f", "ctr-test-holder")
	begin = time.Now()
	must[any](c, api.OpVolumeDrop, v) // although the tool holds it
	t.Log("removed in", time.Since(begin))
	if l := must[api.VolumesOut](c, api.OpVolumes, api.VolumesIn{Engine: api.Docker, Sizes: true, Names: []string{v.Name, "nv-ctr2-b"}}); len(l.Volumes) != 1 || l.Volumes[0].Size <= 0 {
		t.Errorf("%+v", l)
	}
	run(t, "db", "-v", "nv-ctr2-b:/var/lib/mysql", "-e", "MYSQL_ROOT_PASSWORD=x", "--entrypoint", "sleep", "mysql:8.4", "600")
	refused(c, api.OpVolumeFiles, api.FilesIn{VolumeIn: api.VolumeIn{Engine: api.Docker, Name: "nv-ctr2-b"}, Op: "folder", In: looker.In{Path: "/x"}}, "CTR-19-E1")
}

func TestRealCTR20_Networks(t *testing.T) {
	c := real(t)
	wipe(t)
	n := must[api.NetRef](c, api.OpNetworkMake, api.NetMakeIn{Engine: api.Docker, Name: "nv-ctr2-net", Project: "nvproject1"})
	refused(c, api.OpNetworkMake, api.NetMakeIn{Engine: api.Docker, Name: "nv-ctr2-net"}, "CTR-NETWORK-TAKEN")
	l := must[[]api.Net](c, api.OpNetworks, api.ImagesIn{Engine: api.Docker})
	i := slices.IndexFunc(l, func(x api.Net) bool { return x.ID == n.ID })
	refused(c, api.OpNetworkMake, api.NetMakeIn{Engine: api.Docker, Name: "nv-ctr2-two", Range: l[i].Ranges[0]}, "CTR-20-E1")
	refused(c, api.OpNetworkMake, api.NetMakeIn{Engine: api.Docker, Name: "nv-ctr2-two", Range: "8.8.8.0/24"}, "INVALID")
	a := run(t, "a", "--network", n.Name, "busybox", "sleep", "600")
	b := run(t, "b", "--label", api.LabelProject+"=nvproject1", "busybox", "sh", "-c", "mkdir /w; echo hi > /w/index.html; httpd -f -p 8080 -h /w")
	test := func(port int) api.NetTestOut {
		return must[api.NetTestOut](c, api.OpNetworkTest, api.NetTestIn{From: a, To: b, Port: port})
	}
	if x := test(8080); x.Steps[0].Good || len(x.Common) != 0 {
		t.Errorf("%+v", x)
	}
	must[any](c, api.OpNetworkJoin, api.JoinIn{NetRef: n, Container: b, Rules: open})
	x := test(8080)
	t.Logf("%+v", x)
	if len(x.Steps) != 4 || !x.Steps[3].Good || x.NoNames {
		t.Errorf("%+v", x)
	}
	if x = test(8081); x.Steps[len(x.Steps)-1].Why != "refused" {
		t.Errorf("%+v", x)
	}
	refused(c, api.OpNetworkDrop, n, "CTR-20-E2")
	must[any](c, api.OpNetworkJoin, api.JoinIn{NetRef: n, Container: b, Leave: true, Rules: open})
	dock(t, "rm", "-f", a.Name)
	must[any](c, api.OpNetworkDrop, n)
	if s := dock(t, "ps", "-aq", "--filter", "name=nova-look-"); s != "" {
		t.Error("a tool is left: ", s)
	}
}

func stackOf(t *testing.T, text string) api.StackIn {
	t.Helper()
	r := compose.Read(compose.Input{Name: "nv-ctr2", Files: []compose.File{{Name: "compose.yaml", Text: text}}, Dir: "/srv/nv-ctr2", Values: map[string]string{}, Private: true})
	if len(r.Issues) > 0 || r.Stack == nil {
		t.Fatalf("%+v", r.Issues)
	}
	return api.StackIn{Engine: api.Docker, Stack: *r.Stack, Owner: "nvproject1", Folder: "/srv/nv-ctr2", Files: []string{"/srv/nv-ctr2/compose.yaml"}, Key: "0123456789abcdef0123", Rules: open, Known: true}
}

func apply(t *testing.T, c *client, in api.StackIn) map[string]api.PartDone {
	t.Helper()
	l, err := messages[api.StackNews](t, c, api.OpStackApply, in, nil)
	if err != nil {
		f := fault.From(err)
		t.Fatalf("%s %s %s %v", f.Code, f.Message, f.Detail, f.Data)
	}
	out := map[string]api.PartDone{}
	for _, d := range l[len(l)-1].Over.Parts {
		out[d.Service] = d
	}
	return out
}

func planned(c *client, in api.StackIn) string {
	p := must[api.StackPlan](c, api.OpStackPlan, in)
	s := ""
	for _, x := range p.Parts {
		s += x.Service + ":" + x.Action
		if len(x.Changed) > 0 {
			s += fmt.Sprint(x.Changed)
		}
		if x.ByHand {
			s += "!" + x.How
		}
		s += " "
	}
	return strings.TrimSpace(s)
}

const shop = `
services:
  db:
    image: busybox
    stop_grace_period: 1s
    command: ["sh", "-c", "sleep 2; touch /data/ready; sleep 600"]
    volumes: [data:/data]
    healthcheck: {test: ["CMD", "test", "-f", "/data/ready"], interval: 1s, retries: 20}
  init:
    image: busybox
    stop_grace_period: 1s
    command: ["sh", "-c", "test -f /data/ready"]
    volumes: [data:/data]
    depends_on: {db: {condition: service_healthy}}
  web:
    image: busybox
    stop_grace_period: 1s
    command: ["sh", "-c", "mkdir -p /w; echo MARK > /w/index.html; httpd -f -p 80 -h /w"]
    ports: ["18198:80"]
    environment: {DB_PASSWORD: pw-in-file-1}
    depends_on: {init: {condition: service_completed_successfully}}
    read_only: false
    configs: [{source: c, target: /etc/shop/app.conf}]
configs: {c: {content: "a=1"}}
volumes: {data: {}}
`

func TestRealCTR21_CTR22_Stack(t *testing.T) {
	c := real(t)
	wipe(t)
	in := stackOf(t, shop)
	if s := planned(c, in); s != "db:create init:create web:create" {
		t.Error(s)
	}
	begin := time.Now()
	d := apply(t, c, in)
	t.Log("up in", time.Since(begin))
	if d["db"].State != "healthy" || d["init"].State != "finished" || d["web"].State != "running" {
		t.Fatalf("%+v", d)
	}
	if s := dock(t, "exec", "nv-ctr2-web-1", "sh", "-c", "cat /etc/shop/app.conf; wget -qO- http://localhost"); s != "a=1MARK" {
		t.Error(s)
	}
	if s := dock(t, "port", "nv-ctr2-web-1"); !strings.Contains(s, "127.0.0.1:18198") || strings.Contains(s, "0.0.0.0:") {
		t.Error(s)
	}
	seals := func(d map[string]api.PartDone) map[string]string {
		m := map[string]string{}
		for k, x := range d {
			m[k] = x.Seal
		}
		return m
	}
	in.Seals = seals(d)
	// A second time nothing happens, and comparing is quick (CTR-22).
	begin = time.Now()
	if s := planned(c, in); s != "db:keep init:keep web:keep" {
		t.Error(s)
	}
	if x := time.Since(begin); x > time.Second {
		t.Error("slow", x)
	}
	if s := dock(t, "inspect", "nv-ctr2-web-1"); !strings.Contains(s, "app.nova.stack") {
		t.Error("no mark")
	}

	// One setting changes: only this part is made anew, the data stay.
	before := dock(t, "inspect", "-f", "{{.Id}}", "nv-ctr2-db-1")
	in2 := stackOf(t, strings.Replace(shop, "MARK", "SECOND", 1))
	in2.Seals = in.Seals
	if s := planned(c, in2); s != "db:keep init:keep web:settings[command]" {
		t.Error(s)
	}
	d2 := apply(t, c, in2)
	if dock(t, "inspect", "-f", "{{.Id}}", "nv-ctr2-db-1") != before || d2["web"].State != "running" {
		t.Errorf("%+v", d2)
	}
	// Somebody changes a container in a terminal (CTR-22-E2).
	in2.Seals = seals(d2)
	dock(t, "update", "--memory", "100m", "--memory-swap", "200m", "nv-ctr2-web-1")
	if s := planned(c, in2); s != "db:keep init:keep web:settings!settings" {
		t.Error(s)
	}
	dock(t, "rm", "-f", "nv-ctr2-init-1")
	dock(t, "stop", "-t", "1", "nv-ctr2-db-1")
	if s := planned(c, in2); s != "db:start init:create!gone web:settings!settings" {
		t.Error(s)
	}
	d2 = apply(t, c, in2)
	if d2["db"].State != "healthy" || d2["web"].State != "running" {
		t.Errorf("%+v", d2)
	}
	in2.Seals = seals(d2)

	// A part that fails: the others keep running (CTR-21-E3).
	in3 := stackOf(t, shop+"\n")
	in3.Stack.Services[slices.IndexFunc(in3.Stack.Services, func(x compose.Service) bool { return x.Name == "web" })].Command = &[]string{"sh", "-c", "echo broken pw-in-file-1; exit 3"}
	d3 := apply(t, c, in3)
	if x := d3["web"]; x.State != "failed" || x.Exit != 3 || !strings.Contains(x.Detail, "broken") || strings.Contains(x.Detail, "pw-in-file") || d3["db"].State != "healthy" {
		t.Errorf("%+v", d3)
	}
	// A port that somebody has: the former container comes back.
	apply(t, c, in2)
	l, err := net.Listen("tcp", "127.0.0.1:18197")
	if err != nil {
		t.Fatal(err)
	}
	in4 := stackOf(t, strings.Replace(shop, "18198", "18197", 1))
	d4 := apply(t, c, in4)
	l.Close()
	if x := d4["web"]; x.State != "kept" || x.Code != "CTR-PORT-TAKEN" {
		t.Errorf("%+v", x)
	}
	if s := dock(t, "ps", "--filter", "label=com.docker.compose.project=nv-ctr2", "--format", "{{.Names}}"); !strings.Contains(s, "nv-ctr2-web-1") || strings.Contains(s, "kept") {
		t.Error(s)
	}

	// A service goes: its container only on request, its volume never.
	in5 := stackOf(t, "services: {db: {image: busybox, command: sleep 600, stop_grace_period: 1s}}")
	if s := planned(c, in5); !strings.Contains(s, "web:orphan") || !strings.Contains(s, "init:orphan") {
		t.Error(s)
	}
	in5.Orphans = true
	apply(t, c, in5)
	if s := dock(t, "ps", "-a", "--filter", "label=com.docker.compose.project=nv-ctr2", "--format", "{{.Names}}"); s != "nv-ctr2-db-1" {
		t.Error(s)
	}
	seen := must[[]api.StackSeen](c, api.OpStacks, api.StacksIn{Engine: api.Docker})
	t.Logf("%+v", seen)
	r := must[api.StackRemoved](c, api.OpStackRemove, api.StackRemoveIn{Engine: api.Docker, Name: "nv-ctr2"})
	if !slices.Equal(r.Kept, []string{"nv-ctr2_data"}) || len(r.Networks) != 1 || len(r.Failed) > 0 {
		t.Errorf("%+v", r)
	}
	r = must[api.StackRemoved](c, api.OpStackRemove, api.StackRemoveIn{Engine: api.Docker, Name: "nv-ctr2", Volumes: []string{"nv-ctr2_data"}})
	if len(r.Volumes) != 1 {
		t.Errorf("%+v", r)
	}
}

func TestRealCTR21_ReadOnlyFilesAndOldData(t *testing.T) {
	c := real(t)
	wipe(t)
	text := `
services:
  a:
    image: busybox
    stop_grace_period: 1s
    read_only: true
    command: ["sh", "-c", "cat /run/secrets/key && ! touch /etc/x && sleep 600"]
    volumes: [/keep]
    secrets: [key]
secrets: {key: {environment: KEY}}
`
	read := func(mark string) api.StackIn {
		r := compose.Read(compose.Input{Name: "nv-ctr2", Files: []compose.File{{Name: "compose.yaml", Text: strings.Replace(text, "sleep 600", mark, 1)}}, Dir: "/srv/nv-ctr2", Values: map[string]string{"KEY": "file-secret-5"}, Secrets: map[string]bool{"KEY": true}, Private: true})
		if len(r.Issues) > 0 {
			t.Fatalf("%+v", r.Issues)
		}
		in := stackOf(t, "services: {a: {image: busybox}}")
		in.Stack = *r.Stack
		return in
	}
	d := apply(t, c, read("sleep 600"))
	if d["a"].State != "running" {
		t.Fatalf("%+v", d)
	}
	dock(t, "exec", "nv-ctr2-a-1", "sh", "-c", "echo old > /keep/file")
	if s := dock(t, "inspect", "nv-ctr2-a-1"); strings.Contains(s, "file-secret-5") {
		t.Error("the secret is in the settings")
	}
	// The volume goes on by its name, so nobody but this test removes it.
	keep := dock(t, "inspect", "-f", `{{range .Mounts}}{{if eq .Destination "/keep"}}{{.Name}}{{end}}{{end}}`, "nv-ctr2-a-1")
	defer func() {
		_ = exec.Command("/usr/bin/docker", "rm", "-fv", "nv-ctr2-a-1").Run()
		_ = exec.Command("/usr/bin/docker", "volume", "rm", keep).Run()
	}()
	d = apply(t, c, read("sleep 601"))
	if s := dock(t, "exec", "nv-ctr2-a-1", "cat", "/keep/file", "/run/secrets/key"); s != "old\nfile-secret-5" {
		t.Error(s)
	}
	_ = d
}

func TestRealCTR24_Clean(t *testing.T) {
	c := real(t)
	wipe(t)
	dock(t, "create", "--name", "nv-ctr2-old", "busybox", "true")
	dock(t, "volume", "create", "nv-ctr2-data")
	dock(t, "network", "create", "nv-ctr2-idle")
	look := must[api.CleanLookOut](c, api.OpCleanLook, api.CleanLookIn{Engine: api.Docker, Days: 7})
	find := func(l []api.Spare, kind, name string) *api.Spare {
		for i, x := range l {
			if x.Kind == kind && x.Name == name {
				return &l[i]
			}
		}
		t.Fatalf("%s %s is missing in %+v", kind, name, l)
		return nil
	}
	if x := find(look.Items, api.CleanContainers, "nv-ctr2-old"); x.Keep != "young" {
		t.Errorf("%+v", x)
	}
	for _, x := range look.Items {
		if strings.HasPrefix(x.Name, "nova/") && x.Keep != "release" || strings.HasPrefix(x.Name, "nova-") && x.Keep == "" {
			t.Errorf("not protected: %+v", x)
		}
	}
	look = must[api.CleanLookOut](c, api.OpCleanLook, api.CleanLookIn{Engine: api.Docker})
	var l []api.Choice
	for _, x := range look.Items {
		if strings.HasPrefix(x.Name, "nv-ctr2") {
			l = append(l, api.Choice{Kind: x.Kind, ID: x.ID, Name: x.Name})
		}
	}
	// One begins to be used after the look.
	dock(t, "run", "-d", "--name", "nv-ctr2-new", "--network", "nv-ctr2-idle", "busybox", "sleep", "600")
	out := must[api.CleanOut](c, api.OpClean, api.CleanIn{Engine: api.Docker, Items: l})
	t.Logf("%+v", out.Stayed)
	if len(out.Removed) != 2 {
		t.Errorf("%+v", out.Removed)
	}
	for _, x := range out.Stayed {
		if x.Name == "nv-ctr2-idle" && x.Why != "used" {
			t.Errorf("%+v", x)
		}
	}
}
