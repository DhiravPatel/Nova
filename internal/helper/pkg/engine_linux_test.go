package pkg

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/pkg/pkgapi"
	"github.com/nova-desktop/nova/internal/paths"
)

// TestRealCTR02 installs engines for real, so it runs only where somebody says
// so: in a system that is thrown away afterwards. NOVA_ENGINE_TRIAL names what
// to install: docker, podman or older (docker.io first).
func TestRealCTR02_Install(t *testing.T) {
	trial := os.Getenv("NOVA_ENGINE_TRIAL")
	if trial == "" {
		t.Skip("only in a system that is thrown away")
	}
	if _, err := os.Stat("/ctr-test-system"); err != nil {
		t.Fatal("this writes to /etc and removes engines: it runs only in the container that carries the mark /ctr-test-system")
	}
	d := paths.Dirs{State: t.TempDir()}
	h := &helper{d: d, root: at("/"), f: func() (family, error) { return detect(real{}) }, scan: askScan, free: free, now: time.Now}
	e := realEngines(h)
	l, err := e.look(t.Context(), pkgapi.EngineAvoid{})
	t.Logf("%+v %v", l, err)
	kind, in := pkgapi.Docker, pkgapi.EngineIn{}
	if trial == pkgapi.Podman {
		kind = trial
	}
	for _, x := range l.Older {
		in.Replace = append(in.Replace, x.Name)
	}
	in.Kind = kind
	begin := time.Now()
	var done *pkgapi.EngineDone
	err = e.install(t.Context(), in, func(s pkgapi.EngineStep) error {
		t.Logf("%5.1fs %s", time.Since(begin).Seconds(), s.Step)
		done = s.Done
		return nil
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, fault.From(err).Detail)
	}
	t.Logf("%+v after %v", done, time.Since(begin))
	for _, argv := range [][]string{{"info"}, {"run", "--rm", "--network", "bridge", "docker.io/library/busybox:stable", "ip", "addr"}, {"ps", "-a"}} {
		s, err := e.run(t.Context(), time.Minute, append([]string{"/usr/bin/" + kind}, argv...)...)
		t.Logf("%v: %v\n%s", argv, err, s)
	}
	socket := map[string]string{pkgapi.Docker: "/run/docker.sock", pkgapi.Podman: "/run/podman/podman.sock"}[kind]
	for _, p := range []string{socket, filepath.Dir(socket)} {
		st, err := os.Stat(p)
		t.Log(p, st, err)
	}
	if _, err := e.run(t.Context(), time.Minute, "/usr/bin/"+kind, "run", "--detach", "--name", "ctr-test-stays", "--restart", "always", "--volume", "ctr-test-data:/data", "docker.io/library/busybox:stable", "sleep", "1000"); err != nil {
		t.Error(err)
	}
	err = e.remove(t.Context(), pkgapi.EngineRef{Kind: kind}, func(s pkgapi.EngineStep) error {
		t.Logf("%5.1fs %s", time.Since(begin).Seconds(), s.Step)
		done = s.Done
		return nil
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, fault.From(err).Detail)
	}
	t.Logf("%+v", done)
	if s, _ := e.ask(t.Context(), "/usr/bin/pgrep", "-a", "sleep"); strings.Contains(s, "1000") {
		t.Error("a container goes on without its engine: " + s)
	}
	if len(done.Left) == 0 {
		t.Error("the data are gone")
	}
}
