package git_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/git"
	"github.com/nova-desktop/nova/internal/modules/prj"
	. "github.com/nova-desktop/nova/internal/modules/prj/prjtest"
	wgit "github.com/nova-desktop/nova/internal/worker/git"
)

func TestMain(m *testing.M) { Main(m) }

func project(t *testing.T) (*Bed, string) {
	b := Start(t, Options{})
	t.Cleanup(b.StopAll)
	b.Dev.Do("git.author.set", M{"name": "Chen", "email": "chen@example.org"}, "", nil)
	var m prj.Made
	b.Dev.Do("projects.create", M{"template": "empty", "name": "shop"}, "", &m)
	if j := b.End(m.Job.ID); j.State != "succeeded" {
		t.Fatalf("%+v", j.Error)
	}
	return b, m.Project
}

func TestGIT03_GIT04_T01_ThroughCore(t *testing.T) {
	b, id := project(t)
	b.Put("projects/shop/a.txt", "one\ntwo\n")
	var s git.StatusOut
	b.Dev.Do("git.status", M{"project": id}, "", &s)
	if s.Project != id || s.Name != "shop" || s.Head == "" || len(s.Files) != 1 || !s.Trusted {
		t.Fatalf("%+v", s)
	}
	var d wgit.Diff
	b.Dev.Do("git.diff", M{"project": id, "path": "a.txt"}, "", &d)
	if len(d.Hunks) != 1 {
		t.Fatalf("%+v", d)
	}
	var r wgit.Recorded
	b.Dev.Do("git.commit", M{"project": id, "files": []M{{"path": "a.txt"}}, "message": "Add a"}, "", &r)
	if r.Files != 1 || r.Subject != "Add a" {
		t.Errorf("%+v", r)
	}
	raw, _ := b.Dev.Try("git.history", M{"project": id}, "")
	if !strings.Contains(string(raw), "chen@example.org") {
		t.Errorf("%s", raw)
	}
	b.Dev.Do("git.commit.undo", M{"project": id, "commit": r.Commit}, "", nil)
	b.Dev.Do("git.status", M{"project": id}, "", &s)
	if len(s.Files) != 1 {
		t.Errorf("%+v", s.Files)
	}
	// The same repository by its folder is the same project, with its trust.
	b.Dev.Do("git.status", M{"dir": filepath.Join(b.Home, "projects/shop")}, "", &s)
	if s.Project != id {
		t.Error("the folder is not recognised as the project")
	}
	b.As("Operator").Refused("git.status", M{"project": id}, "", "NO-PERMISSION")
	for _, in := range []M{{"project": id, "path": "../x"}, {"project": id, "path": ".git/config"}, {"project": id, "path": "/etc/passwd"}} {
		b.Dev.Refused("git.diff", in, "", "INVALID")
	}
	b.Dev.Refused("git.status", M{}, "", "INVALID")
}

func TestGIT04_T03_NameNeeded(t *testing.T) {
	b, id := project(t)
	b.Put("projects/shop/a.txt", "x")
	other := b.As("Administrator") // the same account, but no name yet
	other.Refused("git.commit", M{"project": id, "all": true, "message": "x"}, "", "GIT-04-E2")
	for _, a := range []M{{"name": "", "email": "a@b.c"}, {"name": "a\nb", "email": "a@b.c"}, {"name": "a", "email": "nothing"}} {
		if _, err := other.Try("git.author.set", a, ""); err == nil {
			t.Errorf("taken: %v", a)
		}
	}
}

func TestGIT04_T02_SecretFoundAndMarked(t *testing.T) {
	b, id := project(t)
	secret := "ghp_" + strings.Repeat("aB3dE6gH9", 4)
	b.PlantValue("token", secret)
	b.Put("projects/shop/conf.js", "const token = \""+secret+"\"\n")
	in := M{"project": id, "all": true, "message": "conf"}
	f := b.Dev.Refused("git.commit", in, "", "GIT-04-E1")
	raw, _ := json.Marshal(f.Data)
	if strings.Contains(string(raw), secret) {
		t.Error("the value was returned")
	}
	b.NoLeaks()
	var found struct {
		Findings []wgit.Finding `json:"findings"`
	}
	_ = json.Unmarshal(raw, &found)
	if len(found.Findings) == 0 {
		t.Fatalf("%s", raw)
	}
	in["harmless"] = []string{found.Findings[0].Mark}
	b.Dev.Refused("git.commit", in, "", "INVALID") // everybody can read why
	in["reason"] = "A value for tests"
	b.Dev.Do("git.commit", in, "", nil)
}

// A repository from somewhere else: it is read, and nothing of it is run.
func TestGIT03_ForeignRepositoryStaysAsleep(t *testing.T) {
	b, id := project(t)
	hit := filepath.Join(b.Home, "hit")
	b.Put("projects/shop/.git/hooks/pre-commit", "#!/bin/sh\ntouch '"+hit+"'\n")
	_ = os.Chmod(filepath.Join(b.Home, "projects/shop/.git/hooks/pre-commit"), 0o755)
	b.Dev.Do("projects.trust", M{"project": id, "trusted": false}, "", nil)
	b.Put("projects/shop/a.txt", "x")
	b.Dev.Do("git.commit", M{"project": id, "all": true, "message": "quiet"}, "", nil)
	if _, err := os.Stat(hit); err == nil {
		t.Fatal("the hook of an untrusted project ran")
	}
	// Trust comes from the record, never from the wish.
	if _, err := b.Dev.Try("git.commit", M{"project": id, "all": true, "message": "x", "trusted": true}, ""); err == nil {
		t.Error("the wish decided about trust")
	}
	b.Dev.Do("projects.trust", M{"project": id, "trusted": true}, "", nil)
	b.Put("projects/shop/b.txt", "x")
	b.Dev.Do("git.commit", M{"project": id, "all": true, "message": "loud"}, "", nil)
	if _, err := os.Stat(hit); err != nil {
		t.Error("the project's own check did not run although it is trusted")
	}
}

// Access data is handed over in memory and appears nowhere.
func TestGIT01_GIT05_AccessLeavesNoTrace(t *testing.T) {
	b, id := project(t)
	secret := b.Plant("password")
	access := M{"user": "chen", "secret": secret}
	const nowhere = "https://127.0.0.1:1/a/b.git" // nobody listens
	j := b.Job(b.Dev, "git.clone", M{"address": nowhere, "name": "c", "access": access}, "")
	if j.State != "failed" {
		t.Fatal(j.State)
	}
	b.Dev.Do("git.connect", M{"project": id, "address": nowhere}, "", nil)
	if j = b.Job(b.Dev, "git.send", M{"project": id, "access": access}, ""); j.State != "failed" {
		t.Fatal(j.State)
	}
	if _, err := b.Dev.Try("git.fetch", M{"project": id, "access": access}, ""); err == nil {
		t.Fatal("fetched from nowhere")
	}
	// A password inside of the address is refused or taken out, never kept.
	inside := "https://chen:" + secret + "@127.0.0.1:1/a/b.git"
	_, _ = b.Dev.Try("git.connect", M{"project": id, "address": inside}, "")
	_, _ = b.Dev.Try("git.address", M{"address": inside}, "")
	b.NoLeaks()
	conf, _ := os.ReadFile(filepath.Join(b.Home, "projects/shop/.git/config"))
	if strings.Contains(string(conf), secret) {
		t.Error("the password is in the settings of the repository")
	}
	if _, err := os.Stat(filepath.Join(b.Home, "projects/c")); err == nil {
		t.Error("a failed clone left something behind")
	}
	for _, a := range []string{"ext::sh -c id", "file:///etc", "http://example.org/a", "-oProxyCommand=id", "git://example.org/a", "ssh://-oProxyCommand=id/a"} {
		if _, err := b.Dev.Try("git.clone", M{"address": a}, ""); err == nil || fault.From(err).Status >= 500 {
			t.Errorf("%s: %v", a, err)
		}
	}
}
