package git_test

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/git"
	. "github.com/nova-desktop/nova/internal/modules/prj/prjtest"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	wgit "github.com/nova-desktop/nova/internal/worker/git"
	wrun "github.com/nova-desktop/nova/internal/worker/run"
)

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	c.Env = []string{"HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=S", "GIT_AUTHOR_EMAIL=s@example.org", "GIT_COMMITTER_NAME=S", "GIT_COMMITTER_EMAIL=s@example.org"}
	b, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %s", args, b)
	}
	return strings.TrimSpace(string(b))
}

// codeHost serves the repositories below root to whoever has the token.
func codeHost(t *testing.T, token string) (url, root, ca string) {
	root = t.TempDir()
	h := &cgi.Handler{Path: run(t, root, "--exec-path") + "/git-http-backend", Env: []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1", "GIT_CONFIG_NOSYSTEM=1", "HOME=" + root}}
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, p, _ := r.BasicAuth(); p != token {
			w.Header().Set("WWW-Authenticate", `Basic realm="x"`)
			w.WriteHeader(401)
			return
		}
		r.Header.Del("Authorization")
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(s.Close)
	return s.URL, root, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw}))
}

func TestGIT02_T01_TokenOpensTheHost(t *testing.T) {
	b, id := project(t)
	token := b.Plant("token")
	url, root, ca := codeHost(t, token)
	run(t, root, "clone", "-q", "--bare", filepath.Join(b.Home, "projects/shop"), root+"/shop.git")
	run(t, root+"/shop.git", "config", "http.receivepack", "true")
	told := make(chan core.Event, 1)
	b.On("git.host-connected", func(_ context.Context, e core.Event) { told <- e })

	in := M{"address": url + "/shop.git", "kind": "token", "secret": token, "ca": ca, "write": true}
	b.Dev.Refused("git.hosts.begin", in, "", "IDENTITY")
	b.As("Operator").Confirmed().Refused("git.hosts.begin", in, "", "NO-PERMISSION")
	// Without the certificate of this host the connection is not made.
	if _, err := b.Dev.Confirmed().Try("git.hosts.begin", M{"address": url + "/shop.git", "kind": "token", "secret": token}, ""); err == nil {
		t.Fatal("an unknown certificate was accepted")
	}
	for _, x := range []M{{"kind": "password"}, {"kind": "token", "secret": "a\nb"}, {"kind": "token", "secret": ""}, {"kind": "token", "secret": "x", "ca": "-----BEGIN PRIVATE KEY-----"}, {"kind": "deploy-key", "address": "ext::sh -c id"}, {"kind": "deploy-key", "address": "-oProxyCommand=id"}, {"kind": "app", "client": "a b"}, {"kind": "deploy-key", "service": "evil"}} {
		y := M{"address": url + "/shop.git"}
		for k, v := range x {
			y[k] = v
		}
		if _, err := b.Dev.Confirmed().Try("git.hosts.begin", y, ""); err == nil || fault.From(err).Status >= 500 {
			t.Errorf("%v: %v", x, err)
		}
	}
	var h git.HostView
	b.Dev.Confirmed().Do("git.hosts.begin", in, "", &h)
	if h.State != "ready" || !h.Write || h.Branches != 1 || !h.OwnCA {
		t.Fatalf("%+v", h)
	}
	e := <-told
	if e.Data["kind"] != "token" || e.Data["scope"] != "read-write" {
		t.Errorf("%+v", e)
	}
	// From now on nobody types anything.
	b.Dev.Do("git.connect", M{"project": id, "address": url + "/shop.git"}, "", nil)
	b.Put("projects/shop/n.txt", "n")
	b.Dev.Do("git.commit", M{"project": id, "all": true, "message": "n"}, "", nil)
	if j := b.Job(b.Dev, "git.send", M{"project": id}, ""); j.State != "succeeded" {
		t.Fatalf("%+v", j.Error)
	}
	if j := b.Job(b.Dev, "git.clone", M{"address": url + "/shop.git", "name": "again"}, ""); j.State != "succeeded" {
		t.Fatalf("%+v", j.Error)
	}
	// Somebody else does not get it, and cannot bring their own fields.
	other := b.Person(core.Person{ID: "other", Name: "Other", Roles: []string{"Developer"}, Account: coretest.Account})
	if _, err := other.Try("git.fetch", M{"project": id}, ""); err == nil {
		t.Error("the connection of another person was used")
	}
	if _, err := b.Dev.Try("git.fetch", M{"project": id, "access": M{"host": "127.0.0.1", "secret": "x"}}, ""); err == nil {
		t.Error("a browser chose the host")
	}
	var l []git.HostView
	if other.Do("git.hosts", M{}, "", &l); len(l) != 0 {
		t.Errorf("%+v", l)
	}
	other.Refused("git.hosts.test", M{"id": h.ID}, "", "NOT-FOUND")
	b.NoLeaks()

	// Taken away here, and then listed for the host.
	b.Dev.Do("git.hosts.remove", M{"id": h.ID}, "", &h)
	if h.State != "removed" {
		t.Fatalf("%+v", h)
	}
	if _, err := b.Dev.Try("git.fetch", M{"project": id}, ""); err == nil {
		t.Error("the access still works")
	}
	b.Dev.Do("git.hosts.done", M{"id": h.ID}, "", nil)
	if b.Dev.Do("git.hosts", M{}, "", &l); len(l) != 0 {
		t.Errorf("%+v", l)
	}
}

func TestGIT02_T03_T05_KeysAndPeople(t *testing.T) {
	b, id := project(t)
	dev := b.Dev.Confirmed()
	var h, mine git.HostView
	dev.Do("git.hosts.begin", M{"project": id, "address": "https://github.com/acme/shop", "kind": "deploy-key"}, "", &h)
	if h.State != "pending" || h.Write || !strings.HasPrefix(h.Public, "ssh-ed25519 ") || h.Page != "https://github.com/acme/shop/settings/keys/new" || h.Project != id {
		t.Fatalf("%+v", h)
	}
	raw, _ := json.Marshal(h)
	if strings.Contains(string(raw), "PRIVATE") {
		t.Fatal("the private half left the server")
	}
	// Cancelled: nothing stays.
	b.Dev.Do("git.hosts.cancel", M{"id": h.ID}, "", nil)
	var l []git.HostView
	if b.Dev.Do("git.hosts", M{}, "", &l); len(l) != 0 {
		t.Fatalf("%+v", l)
	}
	var n int
	if err := b.DB().QueryRow(`SELECT count(*) FROM scr_secrets`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d %v", n, err)
	}
	dev.Do("git.hosts.begin", M{"project": id, "address": "git@github.com:acme/shop.git", "kind": "deploy-key"}, "", &h)
	b.Dev.Confirmed().Do("git.hosts.begin", M{"address": "git@github.com:acme/shop.git", "kind": "personal-key"}, "", &mine)
	if _, err := b.DB().Exec(`UPDATE git_hosts SET state='ready'`); err != nil {
		t.Skip("the records cannot be written from here")
	}
	b.Emit("person.removed", core.Object{Kind: "person", ID: "Developer"}, core.Data{"person": "Developer"})
	for range 500 {
		if b.Dev.Do("git.hosts", M{}, "", &l); len(l) == 2 && (l[0].State == "removed" || l[1].State == "removed") {
			break
		}
	}
	for _, x := range l {
		if (x.Kind == "deploy-key") != (x.State == "ready") {
			t.Errorf("%+v", x)
		}
	}
}

func TestGIT06_GIT07_GIT08_GIT10_ThroughCore(t *testing.T) {
	b, id := project(t)
	p := M{"project": id}
	with := func(x M) M {
		y := M{"project": id}
		for k, v := range x {
			y[k] = v
		}
		return y
	}
	checks := 0
	ok := true
	ops.Stream(b.Worker, "run.check", func(_ *ops.Call, _ wrun.CheckIn, s *rpc.Stream) error {
		checks++
		return s.Send(wrun.CheckMsg{Out: &wrun.CheckOut{Command: "npm test", OK: ok, Output: "broken"}})
	})
	commit := func(text, msg string) {
		b.Put("projects/shop/a.txt", text)
		b.Dev.Do("git.commit", with(M{"all": true, "message": msg}), "", nil)
	}
	commit("one\ntwo\nthree\n", "a")
	var sw wgit.Switched
	b.Dev.Do("git.branches.switch", with(M{"branch": "other", "new": true}), "", &sw)
	commit("one\ntheirs\nthree\n", "theirs")
	b.Dev.Do("git.branches.switch", with(M{"branch": sw.Before}), "", nil)
	commit("one\nmine\nthree\n", "mine")
	b.As("Operator").Refused("git.branches.switch", with(M{"branch": "other"}), "", "NO-PERMISSION")
	b.Dev.Refused("git.branches.switch", with(M{"branch": "other", "changes": "x"}), "", "INVALID")
	f := b.Dev.Refused("git.branches.switch", with(M{"branch": "a b", "new": true}), "", "GIT-06-E1")
	if f.Data["suggestion"] == nil {
		t.Errorf("%+v", f)
	}

	var look wgit.CombineLook
	b.Dev.Do("git.combine.look", with(M{"branch": "other", "how": "merge"}), "", &look)
	if look.Count != 1 {
		t.Fatalf("%+v", look)
	}
	j := b.Job(b.Dev, "git.combine", with(M{"branch": "other", "how": "merge"}), "")
	if j.State != "succeeded" || checks != 0 {
		t.Fatalf("%+v %d", j.Error, checks)
	}
	if j = b.Job(b.Dev, "git.combine.finish", p, ""); j.State != "failed" || j.Error.Code != "GIT-07-E1" {
		t.Fatalf("%+v", j)
	}
	var x wgit.Conflict
	b.Dev.Do("git.conflict", with(M{"path": "a.txt"}), "", &x)
	b.Dev.Refused("git.conflict.solve", with(M{"path": "a.txt", "version": x.Version, "choices": []M{{"n": 1, "take": "all"}}}), "", "INVALID")
	b.Dev.Do("git.conflict.solve", with(M{"path": "a.txt", "version": x.Version, "choices": []M{{"n": 1, "take": "both"}}}), "", nil)
	ok = false
	if j = b.Job(b.Dev, "git.combine.finish", p, ""); j.State != "failed" || j.Error.Code != "GIT-07-E2" || j.Error.Data["point"] == nil {
		t.Fatalf("%+v", j.Error)
	}
	if checks != 1 {
		t.Error("the check of the project did not run")
	}
	b.Dev.Do("git.restore", with(M{"point": j.Error.Data["point"]}), "", nil)
	raw, _ := os.ReadFile(filepath.Join(b.Home, "projects/shop/a.txt"))
	if string(raw) != "one\nmine\nthree\n" {
		t.Errorf("%s", raw)
	}

	b.Put("projects/shop/a.txt", "half\n")
	var a wgit.Aside
	b.Dev.Do("git.asides.put", with(M{"name": "half"}), "", &a)
	b.Dev.Do("git.asides.bring", with(M{"id": a.ID}), "", nil)
	b.Dev.Do("git.commit", with(M{"all": true, "message": "half"}), "", nil)
	var u wgit.Undone
	b.Dev.Do("git.undo", with(M{"what": "last"}), "", &u)
	if u.Way != "take-back" || u.Point == "" {
		t.Errorf("%+v", u)
	}
	b.Dev.Refused("git.undo", with(M{"what": "everything"}), "", "INVALID")
}

func TestGIT12_ThroughCore(t *testing.T) {
	b, id := project(t)
	secret := "ghp_" + strings.Repeat("aB3dE6gH9", 4)
	b.PlantValue("token", secret)
	b.Put("projects/shop/conf.js", "const token = \""+secret+"\"\n")
	f := b.Dev.Refused("git.commit", M{"project": id, "all": true, "message": "x"}, "", "GIT-04-E1")
	raw, _ := json.Marshal(f.Data["findings"])
	var l []wgit.Finding
	if json.Unmarshal(raw, &l); len(l) != 1 {
		t.Fatalf("%s", raw)
	}
	in := M{"project": id, "path": "conf.js", "mark": l[0].Mark, "name": "GITHUB_TOKEN"}
	var o git.MoveOut
	b.Dev.Do("git.finds.move", in, "", &o)
	got, _ := os.ReadFile(filepath.Join(b.Home, "projects/shop/conf.js"))
	if string(got) != "const token = process.env.GITHUB_TOKEN\n" || o.Secret != "GITHUB_TOKEN" {
		t.Fatalf("%s %+v", got, o)
	}
	b.NoLeaks()
	// The same value, typed again somewhere else, is known now although its
	// form would tell nothing.
	b.Put("projects/shop/other.txt", "x "+secret+"\n")
	b.Dev.Refused("git.commit", M{"project": id, "all": true, "message": "x"}, "", "GIT-04-E1")
	_ = os.Remove(filepath.Join(b.Home, "projects/shop/other.txt"))

	// In the history: found by the look through everything, and explained.
	old := "const t = \"ghp_" + strings.Repeat("Zx81Kq72L", 4) + "\"\n"
	b.Put("projects/shop/old.js", old)
	run(t, filepath.Join(b.Home, "projects/shop"), "add", "old.js")
	run(t, filepath.Join(b.Home, "projects/shop"), "commit", "-qm", "old", "--no-verify")
	if j := b.Job(b.Dev, "git.finds.scan", M{"project": id}, ""); j.State != "succeeded" {
		t.Fatalf("%+v", j.Error)
	}
	var s git.FindsOut
	b.Dev.Do("git.finds", M{"project": id}, "", &s)
	if len(s.Findings) != 1 || s.At == "" {
		t.Fatalf("%+v", s)
	}
	mark := M{"project": id, "marks": []string{s.Findings[0].Mark}}
	b.Dev.Refused("git.finds.harmless", mark, "", "INVALID") // no reason
	mark["reason"] = "An example from the manual"
	b.Dev.Do("git.finds.harmless", mark, "", &s)
	if len(s.Findings) != 0 || len(s.Harmless) != 1 || s.Harmless[0].Reason != "An example from the manual" || s.Harmless[0].Path != "old.js" {
		t.Fatalf("%+v", s)
	}
	mark["off"] = true
	if b.Dev.Do("git.finds.harmless", mark, "", &s); len(s.Findings) != 1 {
		t.Fatalf("%+v", s)
	}
}
