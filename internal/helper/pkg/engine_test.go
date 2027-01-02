package pkg

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/outside"
	"github.com/nova-desktop/nova/internal/helper/pkg/pkgapi"
	"github.com/nova-desktop/nova/internal/paths"
)

// machineWith is a system on which an engine is installed.
type machineWith struct {
	*engines
	t     *testing.T
	have  map[string]string
	did   []string
	steps []string
	fail  string // part of the first call that fails
	words map[string]string
}

type silent struct{ m *machineWith }

func (s silent) ask(_ context.Context, argv ...string) (string, error) {
	return s.m.engines.ask(context.Background(), argv...)
}
func (s silent) run(ctx context.Context, limit time.Duration, _ string, argv ...string) (string, error) {
	return s.m.engines.run(ctx, limit, argv...)
}

func onMachine(t *testing.T, release string, have ...string) *machineWith {
	t.Helper()
	root := t.TempDir()
	write := func(p, s string) {
		p = filepath.Join(root, p)
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(s), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	write("/etc/os-release", release)
	write("/proc/meminfo", "MemTotal:        1005772 kB\n")
	write("/etc/resolv.conf", "nameserver 172.18.0.2\nnameserver 127.0.0.53\n")
	write("/etc/apt/sources.list.d/ubuntu.sources", "Types: deb\nURIs: http://ports.ubuntu.com/ubuntu-ports/\nSuites: noble\nComponents: main\nSigned-By: /usr/share/keyrings/ubuntu-archive-keyring.gpg\n")
	m := &machineWith{t: t, have: map[string]string{}, words: map[string]string{"policy": "podman:\n  Installed: (none)\n  Candidate: 5.4.2+ds1-1\n", "version": "29.1.3\n"}}
	for _, n := range have {
		m.have[n] = ""
	}
	say := func(s string) error {
		m.did = append(m.did, s)
		if m.fail != "" && strings.Contains(s, m.fail) {
			m.fail = ""
			return &outside.ExitError{Err: errors.New("exit status 100"), Said: "E: it failed"}
		}
		return nil
	}
	d := paths.Dirs{State: filepath.Join(root, "state")}
	if err := os.MkdirAll(d.State, 0o755); err != nil {
		t.Fatal(err)
	}
	h := &helper{d: d, root: at(root), free: func() int64 { return 5 << 30 }, now: time.Now}
	h.f = func() (family, error) { return &apt{s: silent{m}, at: at(root)}, nil }
	m.engines = &engines{helper: h,
		packages: func(context.Context) (map[string]string, error) { return m.have, nil },
		bring: func(_ context.Context, names []string) ([]string, error) {
			err := say("bring " + strings.Join(names, " "))
			came := []string{}
			for _, n := range names {
				if _, ok := m.have[n]; !ok && (err == nil || n == names[0]) {
					m.have[n] = ""
					came = append(came, n)
				}
			}
			return came, err
		},
		dismiss: func(_ context.Context, names []string) error {
			if err := say("dismiss " + strings.Join(names, " ")); err != nil {
				return err
			}
			for _, n := range names {
				delete(m.have, n)
			}
			return nil
		},
		ask: func(_ context.Context, argv ...string) (string, error) { return m.words[argv[1]], nil },
		run: func(_ context.Context, _ time.Duration, argv ...string) (string, error) {
			return m.words[argv[1]], say(strings.Join(argv, " "))
		},
		service: func(_ context.Context, method, unit string, on bool) error { return say(method + " " + unit) },
		active:  func(_ context.Context, unit string) bool { return unit == "nftables.service" },
		routes: func() ([]netip.Prefix, error) {
			return []netip.Prefix{netip.MustParsePrefix("10.0.0.0/24"), netip.MustParsePrefix("172.17.5.0/24")}, nil
		},
	}
	return m
}

func (m *machineWith) install(in pkgapi.EngineIn) (*pkgapi.EngineDone, error) {
	var done *pkgapi.EngineDone
	err := m.engines.install(m.t.Context(), in, func(s pkgapi.EngineStep) error {
		m.steps = append(m.steps, s.Step)
		done = s.Done
		return nil
	})
	return done, err
}

func (m *machineWith) file(p string) string { return m.root.read(p) }

const noble = "PRETTY_NAME=\"Ubuntu 24.04 LTS\"\nID=ubuntu\nVERSION_ID=\"24.04\"\nVERSION_CODENAME=noble\n"

func TestCTR02_T01_Docker(t *testing.T) {
	m := onMachine(t, noble)
	l, err := m.look(t.Context(), pkgapi.EngineAvoid{Avoid: []string{"172.19.0.0/16"}})
	if err != nil || l.Memory != 1005772<<10 || l.Firewall != "nftables" || l.Range != "172.20.0.0/16" || !slices.Equal(l.Used, []string{"172.17.5.0/24"}) || l.Choices[0].Why != "" || l.Choices[1].Version != "5.4.2" || l.Made != nil {
		t.Fatalf("%+v %v", l, err)
	}
	done, err := m.install(pkgapi.EngineIn{Kind: pkgapi.Docker, EngineAvoid: pkgapi.EngineAvoid{Avoid: []string{"172.19.0.0/16"}}})
	if err != nil {
		t.Fatal(err)
	}
	if done.Version != "29.1.3" || done.Range != "172.20.0.0/16" || done.Untested || !slices.Equal(done.Packages, dockerPackages) {
		t.Errorf("%+v", done)
	}
	if !slices.Equal(m.steps, []string{"source", "settings", "packages", "start", "test", "done"}) {
		t.Error(m.steps)
	}
	var set struct {
		Driver string            `json:"log-driver"`
		Opts   map[string]string `json:"log-opts"`
		Live   bool              `json:"live-restore"`
		Pools  []struct {
			Base string
			Size int
		} `json:"default-address-pools"`
		Bip string
	}
	if err := json.Unmarshal([]byte(m.file(dockerFile)), &set); err != nil || set.Opts["max-size"] != "10m" || !set.Live || len(set.Pools) != 2 || set.Pools[0].Base != "172.20.64.0/18" || set.Pools[0].Size != 24 || set.Bip != "172.20.0.1/24" {
		t.Errorf("%+v %v", set, err)
	}
	src, _ := filepath.Glob(m.root.path("/etc/apt/sources.list.d/nova-docker-*.sources"))
	if len(src) != 1 {
		t.Fatal(src)
	}
	if b, _ := os.ReadFile(src[0]); !strings.Contains(string(b), "URIs: https://download.docker.com/linux/ubuntu\nSuites: noble\nComponents: stable\nSigned-By: /etc/apt/keyrings/nova-docker-") {
		t.Errorf("%s", b)
	}
	pref, _ := filepath.Glob(m.root.path("/etc/apt/preferences.d/nova-docker-*"))
	if b, _ := os.ReadFile(pref[0]); !strings.Contains(string(b), "Package: *\nPin: origin \"download.docker.com\"\nPin-Priority: 100") || !strings.Contains(string(b), "docker-ce docker-ce-cli") {
		t.Errorf("%s", b)
	}
	// A second time there is nothing to install.
	if _, err := m.install(pkgapi.EngineIn{Kind: pkgapi.Docker}); fault.From(err).Code != "CTR-ENGINE-THERE" {
		t.Error(err)
	}
	// T09: the engine goes, the data stay.
	if err := os.MkdirAll(m.root.path("/var/lib/docker/volumes"), 0o755); err != nil {
		t.Fatal(err)
	}
	m.did, m.words["ps"] = nil, strings.Repeat("a", 64)+"\n--force\n"
	var gone *pkgapi.EngineDone
	if err := m.remove(t.Context(), pkgapi.EngineRef{Kind: pkgapi.Docker}, func(s pkgapi.EngineStep) error { gone = s.Done; return nil }); err != nil {
		t.Fatal(err)
	}
	if len(gone.Left) != 1 || gone.Left[0].Path != "/var/lib/docker" || len(m.have) != 0 || m.root.exists(dockerFile) || !m.root.exists("/var/lib/docker/volumes") {
		t.Errorf("%+v %v", gone, m.have)
	}
	if !slices.Contains(m.did, "/usr/bin/docker stop --time 30 "+strings.Repeat("a", 64)) {
		t.Errorf("%q", m.did)
	}
	if b, _ := os.ReadFile(src[0]); !strings.Contains(string(b), "Enabled: no") {
		t.Errorf("the source still works: %s", b)
	}
	if err := m.remove(t.Context(), pkgapi.EngineRef{Kind: pkgapi.Docker}, func(pkgapi.EngineStep) error { return nil }); fault.From(err).Code != "CTR-ENGINE-FOREIGN" {
		t.Error(err)
	}
	// And comes again through the same source, whose packages are read anew.
	m.did = nil
	if _, err := m.install(pkgapi.EngineIn{Kind: pkgapi.Docker}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(src[0]); !strings.Contains(string(b), "Enabled: yes") || !slices.ContainsFunc(m.did, func(s string) bool { return strings.HasSuffix(s, " update") }) {
		t.Errorf("%s %q", b, m.did)
	}
}

func TestCTR02_T02_OlderPackages(t *testing.T) {
	m := onMachine(t, noble, "docker.io", "containerd", "runc", "nginx")
	f := func(err error) string { return fault.From(err).Code }
	_, err := m.install(pkgapi.EngineIn{Kind: pkgapi.Docker})
	if f(err) != "CTR-02-E1" || fault.From(err).Message != `An older package called "docker.io" is installed.` || len(m.did) != 0 {
		t.Fatal(err, m.did)
	}
	// Only exactly what was shown.
	for _, l := range [][]string{{"docker.io"}, {"docker.io", "containerd", "runc", "nginx"}, {"docker.io", "containerd", "nginx"}} {
		if _, err := m.install(pkgapi.EngineIn{Kind: pkgapi.Docker, Replace: l}); f(err) != "CTR-02-E1" || len(m.did) != 0 {
			t.Fatal(l, err, m.did)
		}
	}
	yes := pkgapi.EngineIn{Kind: pkgapi.Docker, Replace: []string{"runc", "containerd", "docker.io"}}
	// Settings of somebody else stay, and everything returns after a failure.
	mine := `{"log-driver":"journald","registry-mirrors":["https://mirror.example"]}`
	if err := m.place(dockerFile, []byte(mine)); err != nil {
		t.Fatal(err)
	}
	m.fail = "docker run"
	if _, err := m.install(yes); f(err) != "CTR-ENGINE-FAILED" {
		t.Fatal(err)
	}
	if len(m.have) != 4 || m.file(dockerFile) != mine {
		t.Errorf("%v %s", m.have, m.file(dockerFile))
	}
	if n, err := m.note(); n != nil || err != nil {
		t.Errorf("%+v %v", n, err)
	}
	// While fetching nothing was touched yet.
	m.did, m.fail = nil, "--download-only"
	if _, err := m.install(yes); err == nil || slices.ContainsFunc(m.did, func(s string) bool { return strings.HasPrefix(s, "dismiss") || strings.HasPrefix(s, "RestartUnit") }) {
		t.Errorf("%v %q", err, m.did)
	}
	if _, err := m.install(yes); err != nil {
		t.Fatal(err)
	}
	s := m.file(dockerFile)
	if !strings.Contains(s, `"journald"`) || !strings.Contains(s, "mirror.example") || !strings.Contains(s, "live-restore") || strings.Contains(s, "log-opts") || m.have["nginx"] != "" {
		t.Error(s)
	}
	if l, err := m.look(t.Context(), pkgapi.EngineAvoid{}); err != nil || l.Made == nil || l.Made.Before != nil || len(l.Made.Replaced) != 3 {
		t.Errorf("%+v %v", l, err)
	}
}

func TestCTR02_T03_CutOffAndTaken(t *testing.T) {
	m := onMachine(t, noble)
	// A cut in the middle leaves a note that is not ready.
	if err := m.setNote(&pkgapi.EngineNote{Kind: pkgapi.Docker, Packages: []string{"docker-ce"}, Replaced: []string{}, Settings: dockerFile}); err != nil {
		t.Fatal(err)
	}
	m.have["docker-ce"] = ""
	if _, err := m.install(pkgapi.EngineIn{Kind: pkgapi.Docker}); err != nil {
		t.Fatal(err)
	}
	// Every range is in use.
	m = onMachine(t, noble)
	m.routes = func() ([]netip.Prefix, error) {
		return []netip.Prefix{netip.MustParsePrefix("172.16.0.0/12"), netip.MustParsePrefix("10.0.0.0/8")}, nil
	}
	if _, err := m.install(pkgapi.EngineIn{Kind: pkgapi.Docker}); fault.From(err).Code != "CTR-02-E2" {
		t.Error(err)
	}
	m.free = func() int64 { return 1 << 20 }
	if _, err := m.install(pkgapi.EngineIn{Kind: pkgapi.Docker}); fault.From(err).Code != "CTR-ENGINE-ROOM" {
		t.Error(err)
	}
	// The registry does not answer: installed, but not proved.
	m = onMachine(t, noble)
	failing := m.engines.run
	m.engines.run = func(ctx context.Context, d time.Duration, argv ...string) (string, error) {
		if argv[1] == "image" || argv[1] == "pull" {
			return "", errors.New("no network")
		}
		return failing(ctx, d, argv...)
	}
	if done, err := m.install(pkgapi.EngineIn{Kind: pkgapi.Docker}); err != nil || !done.Untested {
		t.Errorf("%+v %v", done, err)
	}
}

func TestCTR02_T04_Podman(t *testing.T) {
	m := onMachine(t, noble, "docker.io")
	if _, err := m.install(pkgapi.EngineIn{Kind: pkgapi.Podman}); err != nil {
		t.Fatal(err)
	}
	if s := m.file(podmanFile); !strings.Contains(s, `default_subnet = "172.19.0.0/24"`) || !strings.Contains(s, "log_size_max = 10485760") {
		t.Error(s)
	}
	if s := m.file(podmanDrop); !strings.Contains(s, "SocketGroup=nova-engine\nSocketMode=0660") {
		t.Error(s)
	}
	if !slices.Contains(m.did, "RestartUnit podman.socket") || m.have["docker.io"] != "" {
		t.Errorf("%q", m.did)
	}
	if err := m.remove(t.Context(), pkgapi.EngineRef{Kind: pkgapi.Podman}, func(pkgapi.EngineStep) error { return nil }); err != nil || m.root.exists(podmanDrop) || m.root.exists(podmanFile) {
		t.Error(err)
	}
	for _, old := range []string{"3.4.4+ds1-1", "4.9.3+ds1-1ubuntu0.2"} { // NOVA would only look at them (CTR-01-E2)
		m = onMachine(t, noble)
		m.words["policy"] = "podman:\n  Candidate: " + old + "\n"
		if _, err := m.install(pkgapi.EngineIn{Kind: pkgapi.Podman}); fault.From(err).Code != "CTR-ENGINE-SYSTEM" {
			t.Error(old, err)
		}
	}
	m = onMachine(t, "ID=arch\n")
	if _, err := m.install(pkgapi.EngineIn{Kind: pkgapi.Docker}); fault.From(err).Code != "CTR-ENGINE-SYSTEM" {
		t.Error(err)
	}
}

// T06: values that nobody can choose on the screen.
func TestCTR02_T06_HostileValues(t *testing.T) {
	m := onMachine(t, "ID=ubuntu\nVERSION_CODENAME=\"noble main\\nSigned-By: x\"\n", "nginx")
	for _, kind := range []string{"", "lxc", "Docker", "docker ", "../docker", "--help", "docker\n"} {
		if _, err := m.install(pkgapi.EngineIn{Kind: kind}); err == nil {
			t.Errorf("%q was installed", kind)
		}
		if err := m.remove(t.Context(), pkgapi.EngineRef{Kind: kind}, func(pkgapi.EngineStep) error { return nil }); err == nil {
			t.Errorf("%q was removed", kind)
		}
	}
	if _, err := m.install(pkgapi.EngineIn{Kind: pkgapi.Docker}); err == nil {
		t.Error("a strange name of a version reached the source")
	}
	m = onMachine(t, noble, "nginx")
	for _, a := range []string{"", "1.2.3.0/24", "10.0.0.1/8", "10.0.0.0", "0.0.0.0/0", "10.0.0.0/4", "fd00::/8", "172.17.0.0/16; rm", "--x"} {
		if _, err := m.look(t.Context(), pkgapi.EngineAvoid{Avoid: []string{a}}); err == nil {
			t.Errorf("%q is no range", a)
		}
	}
	if _, err := m.look(t.Context(), pkgapi.EngineAvoid{Avoid: slices.Repeat([]string{"10.0.0.0/8"}, 21)}); err == nil {
		t.Error("21 ranges")
	}
	if _, err := m.install(pkgapi.EngineIn{Kind: pkgapi.Docker, Replace: []string{"nginx"}}); err == nil || len(m.did) != 0 {
		t.Errorf("%v %q", err, m.did)
	}
	// Broken settings are not replaced, nor is a link followed.
	if err := m.place(dockerFile, []byte("{broken")); err != nil {
		t.Fatal(err)
	}
	if _, err := m.install(pkgapi.EngineIn{Kind: pkgapi.Docker}); fault.From(err).Code != "CTR-ENGINE-SETTINGS" || len(m.did) != 0 {
		t.Errorf("%v %q", err, m.did)
	}
	if err := errors.Join(os.Remove(m.root.path(dockerFile)), os.Symlink("/etc/shadow", m.root.path(dockerFile))); err != nil {
		t.Fatal(err)
	}
	if err := m.place(dockerFile, []byte("{}")); err == nil {
		t.Error("a link was followed")
	}
}

func TestCTR02_KeyOfDocker(t *testing.T) {
	l, err := pkgapi.ReadKeys([]byte(dockerKey), time.Now())
	if err != nil || len(l) == 0 || l[0].Print != dockerPrint || l[0].Revoked || l[0].Expired {
		t.Errorf("%+v %v", l, err)
	}
}

func TestCTR02_SwarmKeepsItsSettings(t *testing.T) {
	b, err := dockerSettings(nil, netip.MustParsePrefix("172.20.0.0/16"), false, true)
	if err != nil || strings.Contains(string(b), "live-restore") || strings.Contains(string(b), "bip") {
		t.Errorf("%s %v", b, err)
	}
}
