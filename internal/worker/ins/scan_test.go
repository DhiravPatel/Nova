package ins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

func put(t testing.TB, p, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func server(t testing.TB) (*Scanner, string) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	n := func(p string) safefs.Name { return safefs.Name(filepath.Join(dir, p)) }
	for _, d := range []string{"home/robin", "home/dana", "www", "units", "cron.d"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return &Scanner{Home: n("home/robin"), Homes: []safefs.Name{n("home/robin"), n("home/dana")}, Web: []safefs.Name{n("www")}, Units: filepath.Join(dir, "units"),
		Tabs: []string{filepath.Join(dir, "crontab"), filepath.Join(dir, "cron.d")}, Owner: func(int) string { return "robin" }, Rest: func() {}, Hold: func() []unit.Holder { return nil }}, dir
}

func run(t testing.TB, s *Scanner, in In) Batch {
	t.Helper()
	all := empty()
	if err := s.Scan(context.Background(), in, func(b Batch) error {
		all.Projects, all.Programs, all.Units, all.Tasks = append(all.Projects, b.Projects...), append(all.Programs, b.Programs...), append(all.Units, b.Units...), append(all.Tasks, b.Tasks...)
		all.Done, all.Partial, all.Folders = b.Done, b.Partial, b.Folders
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return all
}

func names(b Batch) []string {
	out := []string{}
	for _, p := range b.Projects {
		out = append(out, p.Name)
	}
	slices.Sort(out)
	return out
}

func TestINS13_T01_Projects(t *testing.T) {
	s, dir := server(t)
	put(t, dir+"/home/robin/index.html", "x") // a home is never a project
	put(t, dir+"/home/robin/code/shop/package.json", `{"dependencies":{"next":"1"},"scripts":{"dev":"TOKEN=hunter2 next dev"}}`)
	put(t, dir+"/home/robin/code/shop/sub/package.json", `{"dependencies":{"express":"1"}}`) // belongs to shop
	put(t, dir+"/home/robin/code/shop/node_modules/x/go.mod", "module x")
	put(t, dir+"/home/robin/mono/.git/HEAD", "x")
	put(t, dir+"/home/robin/mono/apps/api/go.mod", "module x")
	put(t, dir+"/home/robin/mono/apps/api/main.go", "package main")
	put(t, dir+"/home/robin/mono/apps/web/package.json", `{"dependencies":{"vite":"1"},"scripts":{"dev":"vite"}}`)
	put(t, dir+"/home/robin/.cache/tool/go.mod", "module x")
	put(t, dir+"/home/robin/a/b/c/d/e/deep/go.mod", "module x") // below the sensible depth
	put(t, dir+"/home/dana/blog/index.html", "x")
	put(t, dir+"/www/index.html", "x")
	put(t, dir+"/www/club/index.html", "x")
	if err := os.Symlink("/etc", dir+"/www/link"); err != nil {
		t.Fatal(err)
	}
	b := run(t, s, In{Home: true, Web: true, Files: true})
	if got := strings.Join(names(b), " "); got != "blog club mono shop www" {
		t.Fatal(got)
	}
	if !b.Done || b.Partial {
		t.Fatalf("%+v", b)
	}
	for _, p := range b.Projects {
		if p.Name == "mono" && (!p.Git || p.Apps != 2 || len(p.Evidence) == 0) {
			t.Errorf("%+v", p)
		}
		if p.Name == "shop" && (p.Framework != "nextjs" || p.Account != "robin") {
			t.Errorf("%+v", p)
		}
	}
	if raw, _ := json.Marshal(b); strings.Contains(string(raw), "hunter2") {
		t.Error("a script was passed on")
	}
	if b = run(t, s, In{Web: true, Files: true}); strings.Join(names(b), " ") != "club www" {
		t.Error(names(b))
	}
	if b = run(t, s, In{Folders: []safefs.Name{safefs.Name(dir + "/home/dana")}, Files: true}); strings.Join(names(b), " ") != "blog" {
		t.Error(names(b))
	}
}

func TestINS13_T05_OnlyWhatTheAccountMayRead(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	s, dir := server(t)
	put(t, dir+"/home/dana/blog/index.html", "x")
	if err := os.Chmod(dir+"/home/dana", 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir+"/home/dana", 0o700) }) //nolint:gosec // a folder
	if b := run(t, s, In{Home: true, Files: true}); len(b.Projects) != 0 || !b.Done {
		t.Fatalf("%+v", b)
	}
}

func TestINS13_T07_SystemFolders(t *testing.T) {
	s, dir := server(t)
	if err := os.Symlink("/usr", dir+"/way"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/", "/etc", "/usr/share", dir + "/way", "relative", "", "/a\x00b", dir + "/absent"} {
		if err := s.Scan(context.Background(), In{Folders: []safefs.Name{safefs.Name(p)}, Files: true}, func(Batch) error { return nil }); err == nil {
			t.Errorf("%q was searched", p)
		}
	}
	for p, want := range map[string]bool{"/var/www/x": false, "/var/lib": true, "/varnish": false, "/opt/x": false, "/var/www/../lib": true, "/home/x": false, "/usr/local/www": false} {
		if System(safefs.Name(p)) != want {
			t.Errorf("%s: %v", p, !want)
		}
	}
}

func TestINS13_T13_Tasks(t *testing.T) {
	s, dir := server(t)
	s.Table = func(context.Context) []byte {
		return []byte("# note\nMAILTO=x\n*/5 * * * * cd /srv/shop && TOKEN=hunter2 ./work.sh --key hunter2\n@daily /srv/shop/backup.sh -p hunter2 > /dev/null\n0 4 * * mon nice -n 10 /opt/a/run hunter2\nbroken line\n")
	}
	put(t, dir+"/crontab", "17 * * * * root cd / && run-parts --report /etc/cron.hourly\n25 6 * * * root test -x /usr/sbin/anacron || { cd / && run-parts --report /etc/cron.daily; }\n5 * * * * root command -v x > /dev/null && { /opt/b/run hunter2; }\n1 2 3 4 5 $(x) evil\n")
	put(t, dir+"/cron.d/sysstat", "5 * * * * root command -v debian-sa1 > /dev/null && debian-sa1 1 1\n")
	b := run(t, s, In{Tasks: true})
	got := []string{}
	for _, x := range b.Tasks {
		got = append(got, x.When+"|"+x.Account+"|"+x.Program)
	}
	want := []string{"*/5 * * * *||./work.sh", "@daily||/srv/shop/backup.sh", "0 4 * * mon||/opt/a/run", "5 * * * *|root|/opt/b/run"}
	if !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	if b.Tasks[0].Dirs[0] != "/srv/shop" || b.Tasks[0].Line != 3 {
		t.Errorf("%+v", b.Tasks[0])
	}
	if raw, _ := json.Marshal(b); strings.Contains(string(raw), "hunter2") {
		t.Error("an argument was passed on")
	}
}

func TestINS13_T14_FoldersOfServices(t *testing.T) {
	s, dir := server(t)
	put(t, dir+"/units/shop.service", "[Service]\nEnvironment=KEY=hunter2\nExecStart=/usr/bin/node \\\n  /srv/shop/server.js --key=hunter2\nWorkingDirectory=-/srv/shop\n")
	put(t, dir+"/units/other.service", "[Service]\nExecStart=/usr/bin/true\n")
	put(t, dir+"/units/x.timer", "[Service]\nWorkingDirectory=/srv/x\n")
	put(t, dir+"/home/robin/.config/systemd/user/notes.service", "[Service]\nWorkingDirectory=%h/notes\nExecStart=/usr/bin/true\n")
	b := run(t, s, In{})
	if len(b.Units) != 2 || !b.Units[1].Own || string(b.Units[1].Dirs[0]) != dir+"/home/robin/notes" || b.Units[0].Name != "shop.service" || b.Units[0].Dirs[0] != "/srv/shop" {
		t.Fatalf("%+v", b.Units)
	}
	if raw, _ := json.Marshal(b); strings.Contains(string(raw), "hunter2") {
		t.Error("a part of the definition was passed on")
	}
}

func TestINS13_HostileNames(t *testing.T) {
	s, dir := server(t)
	put(t, dir+"/www/evil\n\u202eexe/index.html", "x")
	put(t, dir+"/www/long/package.json", `{"scripts":{"dev":"`+strings.Repeat("x", 5000)+`"},"dependencies":{"vite":"1"}}`)
	put(t, dir+"/www/broken/package.json", `{"scripts": [`)
	b := run(t, s, In{Web: true, Files: true})
	for _, p := range b.Projects {
		if strings.ContainsAny(p.Name, "\n\u202e") {
			t.Errorf("%q", p.Name)
		}
		for _, e := range p.Evidence {
			if len([]rune(e.Value)) > 101 {
				t.Errorf("%d signs", len(e.Value))
			}
		}
	}
}

func TestINS13_T02_StopsAndCounts(t *testing.T) {
	s, dir := server(t)
	for i := range 400 {
		put(t, fmt.Sprintf("%s/www/s%03d/index.html", dir, i), "x")
	}
	if b := run(t, s, In{Web: true, Files: true}); len(b.Projects) != maxFound || !b.Partial || !b.Done {
		t.Fatalf("%d %v %v", len(b.Projects), b.Partial, b.Done)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.Rest = cancel
	if err := s.Scan(ctx, In{Web: true, Files: true}, func(Batch) error { return ctx.Err() }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// The search may use a tenth of one processor.
func TestINS13_T09_Pace(t *testing.T) {
	p := newPace()
	defer p.end()
	began, first := time.Now(), worked()
	for time.Since(began) < 1200*time.Millisecond {
		for x, end := 0, time.Now().Add(3*time.Millisecond); time.Now().Before(end); x++ {
			_ = x * x
		}
		p.rest(context.Background())
	}
	if s := float64(worked()-first) / float64(time.Since(began)); isThread && s > 0.1 {
		t.Errorf("used %.2f of a processor", s)
	}
}
