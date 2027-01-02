package run

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/worker/run/rt"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// fakeVersion is an installed version with a program that only says its name.
func fakeVersion(t *testing.T, m *Module, lang, v, program string, age time.Duration) string {
	t.Helper()
	dir := filepath.Join(m.Store.Root, lang, v)
	b, _ := json.Marshal(rt.Installed{Lang: lang, Version: v, Size: 1000, At: time.Now().Add(-age).UTC().Format(time.RFC3339)})
	put(t, dir, map[string]string{".nova-runtime.json": string(b), "bin/" + program: "#!/bin/sh\necho v" + v + "\n"})
	old := time.Now().Add(-age)
	if err := os.Chtimes(filepath.Join(dir, "bin", program), old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil { // as Install leaves it
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	return dir
}

func item(l []Item, kind, id string) Item {
	for _, i := range l {
		if i.Kind == kind && i.ID == id {
			return i
		}
	}
	return Item{}
}

// home gives the module a home folder of its own, so that the files of the
// person who runs the tests are not read.
func home(t *testing.T) *Module {
	h := real(t, t.TempDir())
	t.Setenv("HOME", h)
	m := module(t)
	m.Store = rt.New(h + "/.local/share/nova/runtimes")
	return m
}

func TestRUN06_T_UsersAndTrash(t *testing.T) {
	m, dir := home(t), real(t, t.TempDir())
	day := 24 * time.Hour
	for _, v := range []string{"20.1.0", "22.1.0", "24.1.0", "26.1.0"} {
		fakeVersion(t, m, "node", v, "node", 90*day)
	}
	fresh := fakeVersion(t, m, "node", "25.1.0", "node", day)
	h, _ := os.UserHomeDir()
	put(t, h, map[string]string{".config/systemd/user/reports.service": "[Service]\nExecStart=%h/.local/share/nova/runtimes/node/22.1.0/bin/node x.js\n", ".profile": "PATH=$HOME/.local/share/nova/runtimes/node/26.1.0/bin:$PATH\n"})
	put(t, m.cache("npm"), map[string]string{"_cacache/x": strings.Repeat("x", 5000)})
	in := UsageIn{Projects: []Owner{{ID: prj, Name: "web", Dir: safefs.Name(dir), Use: map[string]string{"node": "20.1.0"}}}}
	begin := time.Now()
	u, err := m.Usage(context.Background(), in)
	if err != nil || time.Since(begin) > 10*time.Second {
		t.Fatal(err, time.Since(begin))
	}
	for id, want := range map[string]string{"node 20.1.0": "used project web", "node 22.1.0": "used service reports", "node 26.1.0": "used file ~/.profile", "node 24.1.0": "unused", "node 25.1.0": "perhaps"} {
		x := item(u.Items, KindVersion, id)
		got := x.State
		for _, y := range x.Users {
			got += " " + y.Kind + " " + y.Name
		}
		if x.State == Perhaps && want == Unused && x.LastUse == "" {
			continue // this disk does not note when a file was read
		}
		if got != want || x.Size != 1000 {
			t.Errorf("%s: %s, not %s (%+v)", id, got, want, x)
		}
	}
	if item(u.Items, KindStore, "npm").Size < 5000 {
		t.Error("the store is missing")
	}

	// T: what is used stays, and the message says by whom.
	_, err = m.Discard(context.Background(), DiscardIn{in, KindVersion, "node 22.1.0"})
	if code(err) != "RUN-06-E1" || !strings.Contains(err.Error(), "the service “reports”") {
		t.Error(err)
	}
	for _, id := range []string{"", "node", "node ../../x", "node 24.1.0/..", "central " + prj} {
		if _, err := m.Discard(context.Background(), DiscardIn{in, KindVersion, id}); code(err) != "NOT-FOUND" {
			t.Error(id, err)
		}
	}
	x, err := m.Discard(context.Background(), DiscardIn{in, KindVersion, "node 25.1.0"})
	if err != nil || x.Until == "" || x.From != fresh {
		t.Fatalf("%+v %v", x, err)
	}
	if exists(fresh) || len(m.Store.Own("node")) != 4 {
		t.Error("it is still there")
	}
	u, _ = m.Usage(context.Background(), in)
	if len(u.Trash) != 1 || u.Trash[0].ID != x.ID {
		t.Fatalf("%+v", u.Trash)
	}
	if out, err := m.Empty(context.Background(), TrashIn{Old: true}); err != nil || out.Freed != 0 {
		t.Error("deleted before the week was over", err)
	}
	if _, err := m.Return("../" + x.ID); code(err) != "NOT-FOUND" {
		t.Error(err)
	}
	if _, err := m.Return(x.ID); err != nil {
		t.Fatal(err)
	}
	if i, err := os.Stat(fresh); err != nil || i.Mode().Perm() != 0o555 || len(m.trashed()) != 0 {
		t.Error("it did not come back as it was", err)
	}
	// A week later it is gone for good.
	if x, err = m.Discard(context.Background(), DiscardIn{in, KindVersion, "node 25.1.0"}); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(m.trash(), x.ID, label)
	x.Until = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	b, _ := json.Marshal(x)
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := m.Empty(context.Background(), TrashIn{Old: true}); err != nil || out.Freed != 1000 || exists(filepath.Dir(p)) {
		t.Error(out, err)
	}
	// Package stores are deleted at once.
	if x, err = m.Discard(context.Background(), DiscardIn{in, KindStore, "npm"}); err != nil || x.Until != "" || exists(m.cache("npm")) {
		t.Errorf("%+v %v", x, err)
	}
}

// A service in a folder that cannot be read may need a version, so nothing is
// certainly unused.
func TestRUN06_UnreadFolderOfServices(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root may read every folder")
	}
	m := home(t)
	h, _ := os.UserHomeDir()
	none := func(string, Use) {}
	if !m.services(m.finder(), none) {
		t.Skip("the services of this computer cannot all be read")
	}
	shut := filepath.Join(h, ".config/systemd/user/shop.service.d")
	put(t, shut, map[string]string{"x.conf": "[Service]\n"})
	if !m.services(m.finder(), none) {
		t.Error("everything could be read")
	}
	if err := os.Chmod(shut, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(shut, 0o755) })
	if m.services(m.finder(), none) {
		t.Error("a folder that was not read does not count")
	}
	old := 90 * 24 * time.Hour
	fakeVersion(t, m, "node", "24.1.0", "node", old)
	u, err := m.Usage(t.Context(), UsageIn{})
	if x := item(u.Items, KindVersion, "node 24.1.0"); err != nil || x.State != Perhaps {
		t.Errorf("%+v %v", x, err)
	}
}

// A label in the trash cannot send something to another place.
func TestRUN06_ChangedLabel(t *testing.T) {
	m := home(t)
	put(t, m.trash()+"/abcdefgh12", map[string]string{label: `{"kind":"version","lang":"node","version":"24.1.0","name":"x","from":"` + m.Store.Root + `/../../../.ssh"}`, "content/a": "x"})
	if _, err := m.Return("abcdefgh12"); code(err) != "NOT-FOUND" {
		t.Error(err)
	}
	put(t, m.trash()+"/abcdefgh13", map[string]string{label: `{"kind":"environment","name":"x","from":"` + filepath.Dir(m.Store.Root) + `/other"}`, "content/a": "x"})
	if _, err := m.Return("abcdefgh13"); code(err) != "NOT-FOUND" {
		t.Error("an environment was put into another folder")
	}
}

func TestRUN06_RunningProgramAndEnvironments(t *testing.T) {
	m, dir := home(t), real(t, t.TempDir())
	v := fakeVersion(t, m, "node", "24.1.0", "node", 0)
	if _, err := m.Units.Start(context.Background(), unit.Spec{ID: "abcdefgh99", Title: "shop", Dir: dir, Command: []string{"/bin/sleep", "60"}, Env: map[string]string{"PATH": v + "/bin:/bin"}}); err != nil {
		t.Fatal(err)
	}
	defer m.Units.Stop(context.Background(), "abcdefgh99") //nolint:errcheck // the end of the test
	put(t, m.envs()+"/gonegone1", map[string]string{"pyvenv.cfg": "home = /usr/bin\nversion = 3.12.1\n"})
	u, err := m.Usage(context.Background(), UsageIn{})
	if err != nil {
		t.Fatal(err)
	}
	if x := item(u.Items, KindVersion, "node 24.1.0"); len(x.Users) != 1 || x.Users[0].Name != "shop" {
		t.Errorf("%+v", x)
	}
	x := item(u.Items, KindEnvironment, "central gonegone1")
	if x.Why != "project-gone" || x.State != Perhaps {
		t.Fatalf("%+v", x)
	}
	y, err := m.Discard(context.Background(), DiscardIn{Kind: KindEnvironment, ID: x.ID})
	if err != nil || exists(x.Path) {
		t.Fatal(err)
	}
	if _, err := m.Return(y.ID); err != nil || !exists(x.Path) {
		t.Error(err)
	}
}

func TestRUN06_TwoHundredVersionsInTenSeconds(t *testing.T) {
	m := home(t)
	in := UsageIn{}
	for i := range 200 {
		fakeVersion(t, m, "node", fmt.Sprintf("24.%d.0", i), "node", time.Hour)
		dir := t.TempDir()
		in.Projects = append(in.Projects, Owner{ID: fmt.Sprintf("project%04d", i), Name: "p", Dir: safefs.Name(dir), Use: map[string]string{"node": fmt.Sprintf("24.%d.0", i/2)}})
	}
	begin := time.Now()
	u, err := m.Usage(context.Background(), in)
	if err != nil || len(u.Items) != 200 || time.Since(begin) > 10*time.Second {
		t.Error(err, len(u.Items), time.Since(begin))
	}
	t.Log(time.Since(begin))
}

// ---- RUN-05: trial -------------------------------------------------------------

func TestRUN05_TrialInACopy(t *testing.T) {
	m, dir := home(t), real(t, t.TempDir())
	// npm of these versions runs the check of the project with sh.
	npm := "#!/bin/sh\nexec /bin/sh -c 'echo node $(basename $(dirname $(dirname \"$0\"))); test -f ok-$(basename $(dirname $(dirname \"$0\")))' \"$0\"\n"
	for _, v := range []string{"24.1.0", "26.1.0", "28.1.0"} {
		fakeVersion(t, m, "node", v, "node", 0)
		_ = os.Chmod(filepath.Join(m.Store.Root, "node", v), 0o755)
		put(t, filepath.Join(m.Store.Root, "node", v, "bin"), map[string]string{"npm": npm})
	}
	put(t, dir, map[string]string{"package.json": `{"scripts":{"test":"x"}}`, "ok-24.1.0": "", "ok-26.1.0": "", ".env": "DB=real", ".env.example": "DB=", "node_modules/a/x": "x", "src/a.js": "x", ".git/config": "x"})
	_ = os.Symlink("/etc/passwd", dir+"/out")
	_ = os.Symlink("src/a.js", dir+"/in")
	in := TrialIn{CheckIn: CheckIn{Project: prj, Dir: safefs.Name(dir), Use: map[string]string{"node": "24.1.0"}, Place: Inside}, Lang: "node", Version: "26.1.0"}
	o, err := m.Trial(context.Background(), in, func(Step) {})
	if err != nil {
		t.Fatal(err)
	}
	if !o.Check.OK || o.Stage != "check" || o.Before != nil || !strings.Contains(o.Check.Output, "26.1.0") {
		t.Errorf("%+v", o)
	}
	// It fails with the next one and works with the present one.
	in.Version = "28.1.0"
	if o, err = m.Trial(context.Background(), in, func(Step) {}); err != nil || o.Check.OK || o.Before == nil || !o.Before.OK {
		t.Errorf("%+v %v", o, err)
	}
	if l, _ := os.ReadDir(filepath.Join(m.State, "trials")); len(l) != 0 {
		t.Error("the copy is still there")
	}
	in.Project = "../../x"
	if _, err = m.Trial(context.Background(), in, func(Step) {}); code(err) != "NOT-FOUND" {
		t.Error(err)
	}
	// What gets into the copy.
	to := t.TempDir()
	left := budget{copyFiles, copyBytes}
	if err := copyTree(context.Background(), open(t, dir), to, &left, 0); err != nil {
		t.Fatal(err)
	}
	for n, want := range map[string]bool{"package.json": true, ".env.example": true, "src/a.js": true, "in": true, ".env": false, "out": false, "node_modules": false, ".git": false} {
		if exists(filepath.Join(to, n)) != want {
			t.Errorf("%s: %v", n, !want)
		}
	}
}
