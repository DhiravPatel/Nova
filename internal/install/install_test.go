package install

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/paths"
)

// machine is a healthy Ubuntu server below a temporary folder.
func machine(t *testing.T, change map[string]string) CheckOptions {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"etc/os-release":            "PRETTY_NAME=\"Ubuntu 24.04.5 LTS\"\nID=ubuntu\nID_LIKE=debian\nVERSION_ID=\"24.04\"\n",
		"proc/mounts":               "cgroup2 /sys/fs/cgroup cgroup2 rw 0 0\n",
		"proc/meminfo":              "MemTotal: 4000000 kB\nMemAvailable: 3000000 kB\nSwapTotal: 0 kB\n",
		"proc/net/tcp":              "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n   0: 00000000:0016 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 77 1\n",
		"proc/12/comm":              "sshd\n",
		"proc/1/environ":            "PATH=/bin\x00",
		"sys/fs/selinux/enforce":    "",
		"usr/keep":                  "",
		"var/keep":                  "",
		"proc/12/fd/.keep-the-dirs": "",
	}
	for k, v := range change {
		files[k] = v
	}
	for k, v := range files {
		p := filepath.Join(root, k)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("socket:[77]", filepath.Join(root, "proc/12/fd/3")); err != nil {
		t.Fatal(err)
	}
	return CheckOptions{root: root, arch: "arm64", now: time.Now,
		free:    func(string) (int64, error) { return 10 << 30, nil },
		synced:  func() (bool, bool) { return true, true },
		manager: func(context.Context) (string, error) { return "255.4-1ubuntu8", nil }}
}

func find(t *testing.T, r *Report, id string) Finding {
	t.Helper()
	for _, f := range r.Findings {
		if f.ID == id {
			return f
		}
	}
	t.Fatalf("no finding %q in %+v", id, r.Findings)
	return Finding{}
}

func TestINS01_T01_Normal(t *testing.T) {
	o := machine(t, nil)
	r := Check(t.Context(), o)
	if r.Verdict != "yes" || r.LowMemory {
		t.Fatalf("%+v", r)
	}
	if f := find(t, r, "port"); !strings.Contains(f.Text, "22 (sshd)") {
		t.Fatalf("the program behind a port is not named: %s", f.Text)
	}
}

func TestINS01_T02_UnsupportedSystem(t *testing.T) {
	r := Check(t.Context(), machine(t, map[string]string{"etc/os-release": "PRETTY_NAME=\"Debian GNU/Linux 11\"\nID=debian\nVERSION_ID=\"11\"\n"}))
	f := find(t, r, "system")
	if r.Verdict != "no" || f.Code != "INS-01-E1" || !strings.HasPrefix(f.Fix, "Supported systems: Debian 12, Debian 13, Ubuntu") {
		t.Fatalf("%s %+v", r.Verdict, f)
	}
}

func TestINS01_T03_OtherPanel(t *testing.T) {
	c := map[string]string{"usr/local/hestia/x": ""}
	r := Check(t.Context(), machine(t, c))
	if f := find(t, r, "panel"); r.Verdict != "yes with warnings" || f.Code != "INS-01-E2" || !strings.Contains(f.Text, "HestiaCP") {
		t.Fatalf("%s %+v", r.Verdict, f)
	}
	o := machine(t, c)
	o.Strict = true
	if r := Check(t.Context(), o); r.Verdict != "no" {
		t.Fatal("strict must stop at a warning")
	}
}

func TestINS01_T04_LittleMemory(t *testing.T) {
	c := map[string]string{"proc/meminfo": "MemTotal: 1000000 kB\nMemAvailable: 450000 kB\n"}
	o := machine(t, c)
	r := Check(t.Context(), o)
	if f := find(t, r, "memory"); r.Verdict != "no" || f.Code != "INS-01-E3" || !strings.Contains(f.Fix, "--low-memory") {
		t.Fatalf("%s %+v", r.Verdict, f)
	}
	o.LowMemory = true
	if r := Check(t.Context(), o); r.Verdict != "yes with warnings" {
		t.Fatal(r.Verdict)
	}
	c["proc/meminfo"] = "MemTotal: 500000 kB\nMemAvailable: 200000 kB\n"
	o = machine(t, c)
	o.LowMemory = true
	if r := Check(t.Context(), o); r.Verdict != "no" {
		t.Fatal("low-memory mode does not make good a large shortfall")
	}
}

func TestINS01_T05_WrongClock(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	o := machine(t, nil)
	o.TimeSource = srv.URL
	if f := find(t, Check(t.Context(), o), "clock"); f.Level != Fine {
		t.Fatalf("%+v", f)
	}
	o.now = func() time.Time { return time.Now().Add(-5 * time.Minute) }
	if f := find(t, Check(t.Context(), o), "clock"); f.Code != "INS-01-E4" || f.Level != Blocking {
		t.Fatalf("%+v", f)
	}
	o.Skip = "network"
	if r := Check(t.Context(), o); r.Verdict != "yes" {
		t.Fatal("the clock belongs to the network area")
	}
}

func TestINS01_T06_InsideContainer(t *testing.T) {
	r := Check(t.Context(), machine(t, map[string]string{"proc/1/environ": "container=lxc\x00"}))
	if f := find(t, r, "container"); r.Verdict != "no" || f.Level != Blocking {
		t.Fatalf("%+v", f)
	}
}

func TestINS01_T07_OneGigabyte(t *testing.T) {
	r := Check(t.Context(), machine(t, map[string]string{"proc/meminfo": "MemTotal: 1000000 kB\nMemAvailable: 700000 kB\n"}))
	if !r.LowMemory || r.Verdict != "yes with warnings" {
		t.Fatalf("%+v", r)
	}
}

func TestINS01_T08_UnfittingValues(t *testing.T) {
	for _, c := range [][2]string{{"loose", ""}, {"", "disk"}} {
		if _, err := ParseChoices(c[0], c[1]); fault.From(err).Code != "INVALID" {
			t.Fatalf("%v: %v", c, err)
		}
	}
	if o, err := ParseChoices("strict", "network"); err != nil || !o.Strict || o.Skip != "network" {
		t.Fatal(o, err)
	}
}

func TestBusyPortIsExplained(t *testing.T) {
	r := Check(t.Context(), machine(t, map[string]string{
		"proc/net/tcp": "h\n 0: 0100007F:20FB 00000000:0000 0A 0:0 0:0 0 0 0 77 1\n", "proc/12/comm": "java\n"}))
	if f := find(t, r, "port"); f.Level != Blocking || !strings.Contains(f.Text, "8443") || !strings.Contains(f.Text, "java") {
		t.Fatalf("%+v", f)
	}
}

func TestRecordRemembersWhatIsGone(t *testing.T) {
	d := paths.Dev(t.TempDir())
	if err := os.MkdirAll(d.State, 0o755); err != nil {
		t.Fatal(err)
	}
	if r, err := LoadRecord(d); r != nil || err != nil {
		t.Fatal(r, err)
	}
	r := &Record{Version: "1"}
	r.Add("account", "nova-web", "")
	r.Add("account", "nova-web", "")
	r.keepFiles([]File{{"/a", "1"}, {"/b", "2"}})
	r.keepFiles([]File{{"/b", "3"}})
	if err := r.Save(d); err != nil {
		t.Fatal(err)
	}
	r, err := LoadRecord(d)
	if err != nil || len(r.Items) != 2 || !r.Has("file", "/b") || r.Has("file", "/a") {
		t.Fatalf("%+v %v", r, err)
	}
	r.find("account", "nova-web").Gone = true
	if r.Has("account", "nova-web") || len(r.Left("account")) != 0 {
		t.Fatal("gone items are still listed")
	}
}

func TestINS16_T07_UnfittingValues(t *testing.T) {
	d := paths.Dev(t.TempDir())
	for _, o := range []RemoveOptions{{Data: "burn", KeepDays: 30}, {Data: KeepData, KeepDays: 0}, {Data: KeepData, KeepDays: 400}} {
		if err := Remove(t.Context(), d, o, strings.NewReader(""), io.Discard); fault.From(err).Code != "INVALID" {
			t.Fatalf("%+v: %v", o, err)
		}
	}
}

func TestCleanNamesNoOtherFolder(t *testing.T) {
	for in, want := range map[string]string{"1.2.3": "1.2.3", "../../etc": "_.._etc", "..": "", "1/2": "1_2"} {
		if got := clean(in); got != want {
			t.Errorf("%q -> %q, expected %q", in, got, want)
		}
	}
}

func TestINS16_NamesRunningPrograms(t *testing.T) {
	d := t.TempDir()
	if l := projectPrograms(d); len(l) != 0 {
		t.Fatalf("an empty server has %v", l)
	}
	for _, p := range []string{"user-4000001.slice/user@4000001.service/app.slice/nova-part-a-web.service", "user-4000001.slice/user@4000001.service/app.slice/nova-part-b-web.service",
		"user-4000002.slice/user@4000002.service/app.slice/other.service"} {
		if err := os.MkdirAll(filepath.Join(d, "user.slice", p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if l := projectPrograms(d); !slices.Equal(l, []string{"4000001 (2)"}) {
		t.Fatalf("got %v", l)
	}
}
