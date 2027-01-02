package pkg

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/pkg/pkgapi"
	"github.com/nova-desktop/nova/internal/paths"
)

// These tests build tiny packages of their own (nvpkg-…), offer them on a
// local address, and install and remove only those. They need root on a Debian
// or Ubuntu that can be thrown away: tools/vm testroot ./internal/helper/pkg/
//
// /etc and the lists of apt are never the real ones: the tests run in a
// mount namespace of their own, in which scratch copies lie over them, and do
// not begin without it. So programs are children here and no services of
// systemd, which would see the real folders; TestReal_OwnService is about that.

func TestMain(m *testing.M) {
	role := ""
	if len(os.Args) > 1 {
		role = os.Args[1]
	}
	var err error
	switch {
	case role == RunRole:
		err = RunMain(context.Background(), paths.FromEnv(), os.Args[2:])
	case role == ScanRole:
		err = ScanMain(context.Background(), os.Args[2:])
	case os.Getuid() == 0 && os.Getenv(inside) == "":
		x := exec.Command(os.Args[0], os.Args[1:]...)
		x.Env = append(os.Environ(), inside+"=1")
		x.Stdout, x.Stderr = os.Stdout, os.Stderr
		x.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWNS}
		err = x.Run()
	case os.Getuid() == 0:
		var drop func()
		if drop, err = cover(); err == nil {
			code := m.Run()
			drop()
			os.Exit(code)
		}
	default:
		os.Exit(m.Run())
	}
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	os.Exit(0)
}

const (
	inside  = "NVPKG_INSIDE"
	scratch = ".nvpkg-scratch" // only the copies have this file
)

var covered = []string{"/etc", "/var/lib/apt/lists"}

// cover lays copies over the folders of apt, seen only by this process and
// its children.
func cover() (func(), error) {
	if err := syscall.Mount("", "/", "", syscall.MS_REC|syscall.MS_PRIVATE, ""); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("/var/tmp", "nvpkg-")
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		return nil, err
	}
	for i, p := range covered {
		to := filepath.Join(dir, fmt.Sprint(i))
		if b, err := exec.Command("cp", "-a", p, to).CombinedOutput(); err != nil {
			return nil, fmt.Errorf("%s: %w %s", p, err, b)
		}
		if err := os.WriteFile(filepath.Join(to, scratch), nil, 0o644); err != nil {
			return nil, err
		}
		if err := syscall.Mount(to, p, "", syscall.MS_BIND, ""); err != nil {
			return nil, err
		}
	}
	return func() {
		for _, p := range covered {
			_ = syscall.Unmount(p, syscall.MNT_DETACH)
		}
		_ = os.RemoveAll(dir)
	}, nil
}

// child calls programs as children, so that they see the copies.
type child struct{ direct }

func sh(t *testing.T, args ...string) string {
	t.Helper()
	b, err := exec.Command(args[0], args[1:]...).CombinedOutput()
	if err != nil {
		t.Fatalf("%.300q: %v %s", args, err, b)
	}
	return strings.TrimSpace(string(b))
}
func quiet(args ...string) string {
	b, _ := exec.Command(args[0], args[1:]...).CombinedOutput()
	return strings.TrimSpace(string(b))
}

type shop struct {
	t   *testing.T
	dir string
	h   *helper
	url string
	key string
	run *exec.Cmd
}

// begin starts the inner program in a session of its own.
func (s *shop) begin(_ context.Context, id string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	x := exec.Command(self, RunRole, id)
	x.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	log, err := os.OpenFile(filepath.Join(s.dir, "log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	x.Stdout, x.Stderr = log, log
	if err := x.Start(); err != nil {
		return err
	}
	s.run = x
	go func() { _ = x.Wait() }()
	return nil
}

// kill ends the run and all that it has started, at once, as systemd does it.
// apt gives dpkg a session of its own, so the parents are followed.
func (s *shop) kill() {
	if s.run == nil {
		return
	}
	l := []string{fmt.Sprint(s.run.Process.Pid)}
	for i := 0; i < len(l); i++ {
		l = append(l, strings.Fields(quiet("pgrep", "--parent", l[i]))...)
	}
	quiet(append([]string{"kill", "-KILL"}, l...)...)
	s.run = nil
}

const unitText = "[Unit]\nDescription=NOVA test\n[Service]\nExecStart=/usr/bin/sleep 100000\n[Install]\nWantedBy=multi-user.target\n"

// The way in which packages of Debian start a service.
const starts = `#!/bin/sh
set -e
[ "$1" = configure ] || exit 0
systemctl daemon-reload
systemctl --quiet enable nvpkg-svc.service
if [ -n "$2" ]; then deb-systemd-invoke restart nvpkg-svc.service || true; else deb-systemd-invoke start nvpkg-svc.service || true; fi
`

func newShop(t *testing.T) *shop {
	if os.Getuid() != 0 {
		t.Skip("needs root")
	}
	if !exists("/usr/bin/apt-ftparchive") || !exists("/usr/bin/gpg") {
		t.Skip("needs apt-ftparchive and gpg")
	}
	for _, p := range covered {
		if !exists(filepath.Join(p, scratch)) {
			t.Fatal(p + " is the real one; nothing is tested with it")
		}
	}
	s := &shop{t: t, dir: t.TempDir()}
	clean := func() {
		s.kill()
		quiet("dpkg", "--configure", "-a")
		for _, n := range strings.Fields(quiet("dpkg-query", "--show", "--showformat=${Package} ", "nvpkg-*")) {
			if strings.HasPrefix(n, "nvpkg-") {
				quiet("dpkg", "--purge", "--force-depends", n)
			}
		}
		for _, p := range []string{"/etc/apt/sources.list.d/nova-nv-test-*", "/etc/apt/preferences.d/nova-nv-test-*", "/etc/apt/keyrings/nova-nv-test-*", "/var/lib/apt/lists/127.0.0.1*", "/etc/nvpkg*", "/var/cache/apt/archives/nvpkg-*"} {
			l, _ := filepath.Glob(p)
			for _, f := range l {
				_ = os.RemoveAll(f)
			}
		}
		// systemd itself made this link, so it lies in the real folder.
		_ = exec.Command("nsenter", "-t", "1", "-m", "rm", "-f", "/etc/systemd/system/multi-user.target.wants/nvpkg-svc.service").Run()
		_ = exec.Command("systemctl", "daemon-reload").Run()
	}
	clean()
	t.Cleanup(clean)
	root := filepath.Join(s.dir, "root")
	d := paths.Dev(root)
	if err := os.MkdirAll(d.State, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NOVA_DEV_ROOT", root)
	s.h = &helper{d: d, f: func() (family, error) { return detect(child{}) }, scan: askScan, begin: s.begin, free: free, now: time.Now}
	srv := httptest.NewServer(http.FileServer(http.Dir(filepath.Join(s.dir, "repo"))))
	t.Cleanup(srv.Close)
	s.url = srv.URL
	home := filepath.Join(s.dir, "gpg")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { quiet("gpgconf", "--homedir", home, "--kill", "all") })
	sh(t, "gpg", "--homedir", home, "--batch", "--passphrase", "", "--quick-generate-key", "Nova Test <test@example.invalid>", "ed25519", "sign", "0")
	s.key = sh(t, "gpg", "--homedir", home, "--armor", "--export")
	return s
}

// deb builds one package. files and scripts are named by their paths; those
// without a slash belong to the control part.
func (s *shop) deb(name, version, depends, more string, files map[string]string) {
	s.t.Helper()
	dir := filepath.Join(s.dir, "build", name+version)
	put := func(p, text string, mode os.FileMode) {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			s.t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), mode); err != nil {
			s.t.Fatal(err)
		}
	}
	c := "Package: " + name + "\nVersion: " + version + "\nArchitecture: all\nMaintainer: Nova Test <test@example.invalid>\nDescription: tiny test package of nova\n"
	if depends != "" {
		c += "Depends: " + depends + "\n"
	}
	put(filepath.Join(dir, "DEBIAN/control"), c+more, 0o644)
	for p, text := range files {
		if strings.HasPrefix(p, "/") {
			put(filepath.Join(dir, p), text, 0o644)
		} else {
			mode := os.FileMode(0o755)
			if p == "conffiles" {
				mode = 0o644
			}
			put(filepath.Join(dir, "DEBIAN", p), text, mode)
		}
	}
	repo := filepath.Join(s.dir, "repo")
	_ = os.MkdirAll(repo, 0o755)
	sh(s.t, "dpkg-deb", "--root-owner-group", "--build", dir, filepath.Join(repo, name+"_"+version+"_all.deb"))
}

// publish writes the signed list, as a source without versions of the system.
func (s *shop) publish() {
	s.t.Helper()
	repo := filepath.Join(s.dir, "repo")
	x := exec.Command("sh", "-c", `cd "$1" && rm -f InRelease Release && apt-ftparchive packages . > Packages && apt-ftparchive -o APT::FTPArchive::Release::Origin=NovaTest release . > ../Release && mv ../Release Release && gpg --homedir "$2" --batch --yes --clearsign -o InRelease Release`, "x", repo, filepath.Join(s.dir, "gpg"))
	if b, err := x.CombinedOutput(); err != nil {
		s.t.Fatalf("%v %s", err, b)
	}
}

func (s *shop) print() string {
	l, err := pkgapi.ReadKeys([]byte(s.key), time.Now())
	if err != nil || len(l) != 1 {
		s.t.Fatal(l, err)
	}
	return l[0].Print
}

func (s *shop) add() pkgapi.Source {
	s.t.Helper()
	o, err := s.h.addSource(s.t.Context(), pkgapi.SourceIn{Name: "nv-test", Address: s.url, Suites: []string{"./"}, Key: s.key, Print: s.print()})
	if err != nil {
		s.t.Fatalf("%v %+v", err, fault.From(err))
	}
	return o.Source
}

// again fetches only the lists of the test source.
func (s *shop) again() {
	s.t.Helper()
	l, _ := filepath.Glob("/etc/apt/sources.list.d/nova-nv-test-*.sources")
	if len(l) != 1 {
		s.t.Fatal(l)
	}
	a := &apt{s: child{}}
	if out, err := a.test(s.t.Context(), strings.TrimSuffix(filepath.Base(l[0]), ".sources")); err != nil {
		s.t.Fatal(out, err)
	}
}

func exact(l ...string) []pkgapi.Exact {
	out := []pkgapi.Exact{}
	for _, n := range l {
		out = append(out, pkgapi.Exact{Name: n})
	}
	return out
}

func (s *shop) preview(in pkgapi.PreviewIn) *pkgapi.Plan {
	s.t.Helper()
	p, err := s.h.preview(s.t.Context(), in)
	if err != nil {
		s.t.Fatalf("%v %+v", err, fault.From(err))
	}
	return p
}

func (s *shop) start(in pkgapi.ApplyIn) {
	s.t.Helper()
	if _, err := s.h.apply(s.t.Context(), "robin", in); err != nil {
		s.t.Fatalf("%v %+v", err, fault.From(err))
	}
}

func (s *shop) wait() *pkgapi.Run {
	s.t.Helper()
	for end := time.Now().Add(3 * time.Minute); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		r, err := pkgapi.Load(s.h.d)
		if err != nil {
			s.t.Fatal(err)
		}
		if r.Result != "" {
			for pkgapi.Live(s.h.d) {
				time.Sleep(20 * time.Millisecond)
			}
			return r
		}
	}
	s.t.Fatal("the run did not end: ", quiet("tail", "-n", "50", filepath.Join(s.dir, "log")))
	return nil
}

func (s *shop) do(in pkgapi.PreviewIn) *pkgapi.Run {
	s.t.Helper()
	p := s.preview(in)
	s.start(pkgapi.ApplyIn{Plan: p.ID, Do: p.Do, Hold: true})
	r := s.wait()
	if r.Result != pkgapi.Worked {
		s.t.Fatalf("%s %s %s\n%s\nbroken %v quiet %v", r.Result, r.Code, r.Detail, strings.Join(r.Log, "\n"), r.Broken, r.Quiet)
	}
	return r
}

func active() string { return quiet("systemctl", "is-active", "nvpkg-svc") }

func version(n string) string {
	return quiet("dpkg-query", "--show", "--showformat=${db:Status-Status} ${Version}", n)
}
func refused(t *testing.T, err error, code string) *fault.Fault {
	t.Helper()
	if err == nil || fault.From(err).Code != code {
		t.Fatalf("got %v, wanted %s", err, code)
	}
	return fault.From(err)
}
func names2(l []pkgapi.Part) string {
	o := []string{}
	for _, x := range l {
		o = append(o, x.Name)
	}
	return strings.Join(o, " ")
}

func TestReal_InstallUpdateRemove(t *testing.T) {
	s := newShop(t)
	conf := map[string]string{"/etc/nvpkg.conf": "color=blue\n", "conffiles": "/etc/nvpkg.conf\n"}
	s.deb("nvpkg-lib", "1.0", "", "", nil)
	s.deb("nvpkg-app", "1.0", "nvpkg-lib (>= 1.0)", "", conf)
	s.deb("nvpkg-svc", "1.0", "", "", map[string]string{"/usr/lib/systemd/system/nvpkg-svc.service": unitText, "postinst": starts})
	s.publish()
	src := s.add()
	if !src.Limited || !src.Added || len(src.Keys) != 1 || src.Keys[0].Expired || !src.On {
		t.Fatalf("%+v", src)
	}
	began := time.Now()
	p := s.preview(pkgapi.PreviewIn{Do: pkgapi.Install, Packages: exact("nvpkg-app", "nvpkg-svc")})
	t.Log("preview took", time.Since(began))
	if names2(p.Install) != "nvpkg-app nvpkg-svc nvpkg-lib" || p.Name() != "nvpkg-app, nvpkg-svc" || p.Install[0].To != "1.0" || p.Install[2].Asked || p.Install[0].Source != src.ID {
		t.Fatalf("%+v", p)
	}
	s.start(pkgapi.ApplyIn{Plan: p.ID, Do: p.Do, Hold: true})
	if _, err := s.h.apply(t.Context(), "robin", pkgapi.ApplyIn{Plan: p.ID, Do: p.Do}); err == nil {
		t.Fatal("a second one at the same time (PKG-R4)")
	}
	r := s.wait()
	if r.Result != pkgapi.Worked || len(r.Parts) != 3 {
		t.Fatalf("%+v", r)
	}
	// PKG-01-T04: the new service waits.
	if len(r.Brought) != 1 || r.Brought[0].Runs || !r.Brought[0].Held || active() == "active" {
		t.Fatalf("%+v %s", r.Brought, active())
	}
	if exists(policyFile) || exists("/run/nova-packages") {
		t.Fatal("the rule for new services is still there")
	}
	if a := quiet("apt-mark", "showauto"); !strings.Contains(a, "nvpkg-lib") || strings.Contains(a, "nvpkg-app") {
		t.Fatal("the marks are wrong")
	}
	// An update, with a settings file that a person changed (PKG-R3).
	if err := os.WriteFile("/etc/nvpkg.conf", []byte("color=mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sh(t, "systemctl", "start", "nvpkg-svc")
	conf["/etc/nvpkg.conf"] = "color=red\n"
	s.deb("nvpkg-lib", "1.1", "", "", nil)
	s.deb("nvpkg-app", "2.0", "nvpkg-lib (>= 1.1)", "", conf)
	s.deb("nvpkg-svc", "1.0-2", "", "", map[string]string{"/usr/lib/systemd/system/nvpkg-svc.service": unitText, "postinst": starts})
	s.publish()
	s.again()
	f, _ := s.h.f()
	l, err := f.updates(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	l = slices.DeleteFunc(l, func(u pkgapi.Update) bool { return !strings.HasPrefix(u.Name, "nvpkg-") })
	if len(l) != 3 || l[0].Name != "nvpkg-app" || l[0].Kind != pkgapi.Version || l[0].From != "1.0" || l[0].To != "2.0" || l[2].Kind != pkgapi.Repair {
		t.Fatalf("%+v", l)
	}
	r = s.do(pkgapi.PreviewIn{Do: pkgapi.Updates, Packages: exact("nvpkg-app", "nvpkg-svc")})
	if version("nvpkg-app") != "installed 2.0" || version("nvpkg-lib") != "installed 1.1" || len(r.Parts) != 3 || r.Parts[0].From != "1.0" {
		t.Fatalf("%+v", r.Parts)
	}
	if b, _ := os.ReadFile("/etc/nvpkg.conf"); string(b) != "color=mine\n" {
		t.Fatalf("the settings were overwritten: %s", b)
	}
	if len(r.Settings) != 1 || r.Settings[0] != (pkgapi.Setting{Package: "nvpkg-app", File: "/etc/nvpkg.conf", Other: "/etc/nvpkg.conf.dpkg-dist", Kept: true}) {
		t.Fatalf("%+v", r.Settings)
	}
	if quiet("systemctl", "is-active", "nvpkg-svc") != "active" || len(r.Brought) != 0 {
		t.Fatal("the service does not run after the update")
	}
	if a := quiet("apt-mark", "showauto"); !strings.Contains(a, "nvpkg-lib") {
		t.Fatal("the mark was lost")
	}
	// Back to the version before (PKG-04-T10).
	r = s.do(pkgapi.PreviewIn{Do: pkgapi.Back, Packages: []pkgapi.Exact{{Name: "nvpkg-app", Version: "1.0"}}})
	if version("nvpkg-app") != "installed 1.0" || r.Parts[0].From != "2.0" {
		t.Fatalf("%+v", r.Parts)
	}
	// Removal: companions are named, and go only if somebody wants it.
	p = s.preview(pkgapi.PreviewIn{Do: pkgapi.Remove, Packages: exact("nvpkg-lib")})
	if names2(p.Remove) != "nvpkg-lib nvpkg-app" || p.Name() != "nvpkg-lib" || len(p.Parents) != 1 || p.Parents[0].Name != "nvpkg-app" {
		t.Fatalf("%+v", p)
	}
	p = s.preview(pkgapi.PreviewIn{Do: pkgapi.Remove, Packages: exact("nvpkg-app")})
	if names2(p.Remove) != "nvpkg-app" || names2(p.Idle) != "nvpkg-lib" {
		t.Fatalf("%+v", p)
	}
	r = s.do(pkgapi.PreviewIn{Do: pkgapi.Remove, Packages: exact("nvpkg-app", "nvpkg-svc"), Purge: true, Unused: true})
	if len(r.Parts) != 3 || exists("/etc/nvpkg.conf") || quiet("systemctl", "is-active", "nvpkg-svc") == "active" {
		t.Fatalf("%+v", r)
	}
	// Installed again, the settings are back (PKG-02-T09).
	p = s.preview(pkgapi.PreviewIn{Do: pkgapi.Install, Packages: exact("nvpkg-app")})
	if p.Kept == "" {
		t.Fatal("the kept settings are not named")
	}
	s.start(pkgapi.ApplyIn{Plan: p.ID, Do: p.Do, Hold: true})
	if r = s.wait(); r.Result != pkgapi.Worked {
		t.Fatalf("%+v", r)
	}
	if b, _ := os.ReadFile("/etc/nvpkg.conf"); string(b) != "color=mine\n" {
		t.Fatalf("the settings did not come back: %q", b)
	}
	// The source goes and comes back.
	if o, err := s.h.turnSource(t.Context(), src.ID, false); err != nil || o.Source.On {
		t.Fatal(err)
	}
	if o, err := s.h.addSource(t.Context(), pkgapi.SourceIn{Back: src.ID}); err != nil || !o.Source.On {
		t.Fatal(err)
	}
}

// Nothing but what the preview has shown.
func TestReal_ChangedSince(t *testing.T) {
	s := newShop(t)
	s.deb("nvpkg-app", "1.0", "", "", nil)
	s.publish()
	s.add()
	p := s.preview(pkgapi.PreviewIn{Do: pkgapi.Install, Packages: exact("nvpkg-app")})
	_ = os.Remove(filepath.Join(s.dir, "repo", "nvpkg-app_1.0_all.deb"))
	s.deb("nvpkg-more", "1.0", "", "", nil)
	s.deb("nvpkg-app", "1.1", "nvpkg-more", "", nil)
	s.publish()
	s.again()
	s.start(pkgapi.ApplyIn{Plan: p.ID, Do: p.Do})
	if r := s.wait(); r.Result != pkgapi.Nothing || r.Code != "PKG-CHANGED" || strings.Contains(version("nvpkg-app"), "installed 1") {
		t.Fatalf("%+v", r)
	}
}

// PKG-04-E2: the run is killed in the middle, and completed afterwards.
func TestReal_Interrupted(t *testing.T) {
	s := newShop(t)
	s.deb("nvpkg-slow", "1.0", "", "", map[string]string{"postinst": "#!/bin/sh\n[ -e /run/nvpkg-fast ] || sleep 60\n"})
	s.deb("nvpkg-two", "1.0", "nvpkg-slow", "", nil)
	s.publish()
	s.add()
	t.Cleanup(func() { _ = os.Remove("/run/nvpkg-fast") })
	p := s.preview(pkgapi.PreviewIn{Do: pkgapi.Install, Packages: exact("nvpkg-two")})
	s.start(pkgapi.ApplyIn{Plan: p.ID, Do: p.Do})
	for i := 0; quiet("pgrep", "-f", "nvpkg-slow.postinst") == ""; i++ {
		if time.Sleep(100 * time.Millisecond); i > 300 {
			t.Fatal("it does not begin")
		}
	}
	if !pkgapi.Live(s.h.d) {
		t.Fatal("the run is not seen")
	}
	f, _ := s.h.f()
	st, err := f.state(t.Context())
	if err != nil || st.Busy == "" || len(st.Half) != 0 {
		t.Fatalf("%+v %v", st, err)
	}
	s.kill()
	for pkgapi.Live(s.h.d) {
		time.Sleep(50 * time.Millisecond)
	}
	s.h.now = func() time.Time { return time.Now() }
	r, _ := pkgapi.Load(s.h.d)
	r.Changed = r.Changed.Add(-time.Minute) // the moment that a new run gets to begin
	if err := pkgapi.Save(s.h.d, r); err != nil {
		t.Fatal(err)
	}
	o, err := s.h.look(t.Context(), pkgapi.LookIn{What: pkgapi.LookState})
	if err != nil || !o.State.Cut || len(o.State.Half) == 0 {
		t.Fatalf("%+v %v", o.State, err)
	}
	p = s.preview(pkgapi.PreviewIn{Do: pkgapi.Remove, Packages: exact("nvpkg-slow")})
	_, err = s.h.apply(t.Context(), "robin", pkgapi.ApplyIn{Plan: p.ID, Do: p.Do})
	refused(t, err, "PKG-04-E2")
	if err := os.WriteFile("/run/nvpkg-fast", nil, 0o644); err != nil {
		t.Fatal(err)
	}
	s.start(pkgapi.ApplyIn{Do: pkgapi.Finish})
	if r := s.wait(); r.Result != pkgapi.Worked || !strings.HasPrefix(version("nvpkg-slow"), "installed") {
		t.Fatalf("%+v", r)
	}
	o, err = s.h.look(t.Context(), pkgapi.LookIn{What: pkgapi.LookState})
	if err != nil || o.State.Cut || len(o.State.Half) != 0 {
		t.Fatalf("%+v %v", o.State, err)
	}
}

// Another package manager works at the same time: the run waits for it.
func TestReal_HeldLock(t *testing.T) {
	s := newShop(t)
	s.deb("nvpkg-app", "1.0", "", "", nil)
	s.publish()
	s.add()
	p := s.preview(pkgapi.PreviewIn{Do: pkgapi.Install, Packages: exact("nvpkg-app")})
	// A program of its own: such a lock ends when its process closes the file
	// anywhere.
	other := exec.Command("/usr/bin/python3", "-c", "import fcntl,time\nf=open('/var/lib/dpkg/lock-frontend','r+')\nfcntl.lockf(f,fcntl.LOCK_EX)\nprint('held',flush=True)\ntime.sleep(300)")
	out, _ := other.StdoutPipe()
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Process.Kill() })
	if _, err := out.Read(make([]byte, 5)); err != nil {
		t.Fatal(err)
	}
	s.start(pkgapi.ApplyIn{Plan: p.ID, Do: p.Do})
	for i := 0; ; i++ {
		r, _ := pkgapi.Load(s.h.d)
		if r.Phase == pkgapi.Waiting && r.Now != "" {
			break
		}
		if time.Sleep(100 * time.Millisecond); i > 100 {
			t.Fatalf("%+v", r)
		}
	}
	time.Sleep(time.Second)
	if strings.HasPrefix(version("nvpkg-app"), "installed") {
		t.Fatal("it did not wait")
	}
	_ = other.Process.Kill()
	_ = other.Wait()
	if r := s.wait(); r.Result != pkgapi.Worked {
		t.Fatalf("%+v", r)
	}
}

// A script of a package fails, and a service does not come back.
func TestReal_Trouble(t *testing.T) {
	s := newShop(t)
	s.deb("nvpkg-svc", "1.0", "", "", map[string]string{"/usr/lib/systemd/system/nvpkg-svc.service": unitText, "postinst": starts})
	s.deb("nvpkg-bad", "1.0", "", "", map[string]string{"postinst": "#!/bin/sh\necho it broke\nexit 3\n"})
	s.deb("nvpkg-not", "1.0", "", "Conflicts: nvpkg-svc\n", nil)
	s.publish()
	s.add()
	p := s.preview(pkgapi.PreviewIn{Do: pkgapi.Install, Packages: exact("nvpkg-svc")})
	s.start(pkgapi.ApplyIn{Plan: p.ID, Do: p.Do})
	if r := s.wait(); r.Result != pkgapi.Worked || len(r.Brought) != 1 || !r.Brought[0].Runs {
		t.Fatalf("%+v", r)
	}
	// PKG-01-E1: what would be removed is named, and has to be confirmed.
	p = s.preview(pkgapi.PreviewIn{Do: pkgapi.Install, Packages: exact("nvpkg-not")})
	if p.Name() != "nvpkg-svc" {
		t.Fatalf("%+v", p)
	}
	_, err := s.h.apply(t.Context(), "robin", pkgapi.ApplyIn{Plan: p.ID, Do: p.Do})
	if f := refused(t, err, "PKG-01-E1"); !strings.Contains(f.Message, "nvpkg-svc") {
		t.Fatal(f.Message)
	}
	s.deb("nvpkg-svc", "2.0", "", "", map[string]string{"/usr/lib/systemd/system/nvpkg-svc.service": strings.Replace(unitText, "/usr/bin/sleep 100000", "/usr/bin/false", 1), "postinst": starts})
	s.publish()
	s.again()
	p = s.preview(pkgapi.PreviewIn{Do: pkgapi.Updates, Packages: exact("nvpkg-svc")})
	s.start(pkgapi.ApplyIn{Plan: p.ID, Do: p.Do, Hold: true})
	if r := s.wait(); r.Result != pkgapi.Partly || !slices.Equal(r.Broken, []string{"nvpkg-svc.service"}) || !p.Update[0].Returns {
		t.Fatalf("%+v", r)
	}
	p = s.preview(pkgapi.PreviewIn{Do: pkgapi.Install, Packages: exact("nvpkg-bad")})
	s.start(pkgapi.ApplyIn{Plan: p.ID, Do: p.Do})
	r := s.wait()
	if r.Result != pkgapi.Failed || r.Code == "" || !strings.Contains(strings.Join(r.Log, "\n"), "it broke") {
		t.Fatalf("%+v", r)
	}
	t.Log(r.Code, r.Detail)
}

// The run is a service of its own, so it goes on when the helper ends. It sees
// the real folders of apt, so it is given a plan that changes nothing: the
// package does not exist.
func TestReal_OwnService(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root")
	}
	d := paths.Dev(t.TempDir())
	t.Setenv("NOVA_DEV_ROOT", filepath.Dir(d.State))
	if err := os.MkdirAll(pkgapi.Dir(d), 0o755); err != nil {
		t.Fatal(err)
	}
	x := pkgapi.Part{Name: "nvpkg-never", To: "1.0", Asked: true}
	r := &pkgapi.Run{ID: "ownservice", Do: pkgapi.Install, Plan: pkgapi.Plan{Do: pkgapi.Install, Install: []pkgapi.Part{x}}, Wish: pkgapi.ApplyIn{Do: pkgapi.Install}, Phase: pkgapi.Waiting, Started: time.Now(), Changed: time.Now()}
	if err := pkgapi.Save(d, r); err != nil {
		t.Fatal(err)
	}
	if err := begin(t.Context(), r.ID); err != nil {
		t.Fatal(err)
	}
	if g := quiet("systemctl", "show", "--property=KillMode,TimeoutStopUSec,Type", runUnit); !strings.Contains(g, "KillMode=mixed") || !strings.Contains(g, "TimeoutStopUSec=30min") {
		t.Error(g)
	}
	for end := time.Now().Add(time.Minute); r.Result == "" && time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		var err error
		if r, err = pkgapi.Load(d); err != nil {
			t.Fatal(err)
		}
	}
	if r.Result != pkgapi.Nothing || r.Code != "PKG-CHANGED" {
		t.Fatalf("%+v", r)
	}
}

func TestReal_Refusals(t *testing.T) {
	s := newShop(t)
	for n, code := range map[string]string{"dpkg": "PKG-02-E2", "libc6": "PKG-02-E2", "systemd": "PKG-02-E2", "nvpkg-app": "PKG-NOT-HERE", pkgapi.Own: "PKG-NOVA"} {
		_, err := s.h.preview(t.Context(), pkgapi.PreviewIn{Do: pkgapi.Remove, Packages: exact(n)})
		refused(t, err, code)
	}
	// Something harmless that vital packages need.
	_, err := s.h.preview(t.Context(), pkgapi.PreviewIn{Do: pkgapi.Remove, Packages: exact("libacl1")})
	refused(t, err, "PKG-02-E2")
	_, err = s.h.preview(t.Context(), pkgapi.PreviewIn{Do: pkgapi.Install, Packages: exact("nvpkg-nothing")})
	refused(t, err, "PKG-UNKNOWN")
	s.deb("nvpkg-app", "1.0", "", "Installed-Size: 99999999999\n", nil)
	s.publish()
	s.add()
	p := s.preview(pkgapi.PreviewIn{Do: pkgapi.Install, Packages: exact("nvpkg-app")})
	_, err = s.h.apply(t.Context(), "robin", pkgapi.ApplyIn{Plan: p.ID, Do: p.Do})
	refused(t, err, "PKG-04-E3")
}

func TestReal_Look(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root")
	}
	h := &helper{d: paths.Dev(t.TempDir()), f: func() (family, error) { return detect(real{}) }, scan: askScan}
	for _, in := range []pkgapi.LookIn{{What: "state"}, {What: "installed"}, {What: "updates"}, {What: "sources"}, {What: "running"}, {What: "search", Words: []string{"curl"}}, {What: "search", Words: []string{"picture"}}, {What: "changes", Names: []string{"bash"}}} {
		began := time.Now()
		o, err := h.look(t.Context(), in)
		took := time.Since(began)
		if err != nil {
			t.Errorf("%v: %v %+v", in, err, fault.From(err))
			continue
		}
		t.Log(in.What, took, len(o.Installed), len(o.Updates), len(o.Found), len(o.Sources))
		switch in.What {
		case "state":
			t.Logf("%+v", o.State)
		case "sources":
			for _, s := range o.Sources {
				t.Logf("%+v", s)
			}
		case "running":
			t.Logf("%+v", o.Running)
		case "search":
			if len(o.Found) == 0 || in.Words[0] == "curl" && o.Found[0].Name != "curl" {
				t.Errorf("%+v", o.Found[:min(3, len(o.Found))])
			}
		case "installed":
			if !slices.ContainsFunc(o.Installed, func(p pkgapi.Installed) bool { return p.Name == "dpkg" && p.Vital && p.Source != "" }) {
				t.Error("dpkg is not vital or has no source")
			}
		}
	}
}
