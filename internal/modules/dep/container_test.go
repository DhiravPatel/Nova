package dep

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
)

// engineOf plays the Engine Broker. An "image" is a folder with the files of
// the commit, a "container" the test program in it.
type engineOf struct {
	mu     sync.Mutex
	images map[string]string
	runs   map[string]*box
	env    map[string]string // of the last build
	once   []string
	fail   string // reason with which the next build ends
}

type box struct {
	state release.State
	cmd   *exec.Cmd
}

func playEngine(b *bench) *engineOf {
	e := &engineOf{images: map[string]string{}, runs: map[string]*box{}}
	b.T.Cleanup(func() {
		for _, x := range e.runs {
			_ = x.cmd.Process.Kill()
		}
	})
	r := b.Broker
	key := func(u release.UnitIn) string { return u.App + "/" + u.Release + "/" + u.Env }
	ops.Stream(r, release.OpImageBuild, func(c *ops.Call, in release.ImageIn, s *rpc.Stream) error {
		x, err := io.ReadAll(s.Reader())
		if err != nil {
			return err
		}
		e.mu.Lock()
		e.env = in.Env
		why := e.fail
		e.mu.Unlock()
		_ = s.Send(release.News{Lines: []release.Line{{Step: "build", At: time.Now(), Text: "FROM scratch"}}})
		if why != "" {
			return s.Send(release.News{End: &release.StepEnd{Step: "build", Reason: why, Code: 1}})
		}
		if int64(len(x)) != in.Size {
			return errors.New("another size than was said")
		}
		d := b.T.TempDir()
		for t := tar.NewReader(bytes.NewReader(x)); ; {
			h, err := t.Next()
			if err != nil {
				break
			}
			f, _ := io.ReadAll(t)
			_ = os.MkdirAll(filepath.Dir(filepath.Join(d, h.Name)), 0o755)
			_ = os.WriteFile(filepath.Join(d, h.Name), f, 0o600)
		}
		sum := sha256.Sum256([]byte(in.Release))
		id := "sha256:" + hex.EncodeToString(sum[:])
		e.mu.Lock()
		e.images[id] = d
		e.mu.Unlock()
		return s.Send(release.News{Built: &release.Built{Image: id, Bytes: in.Size, Files: 3}})
	})
	ops.Handle(r, release.OpImageStart, func(_ *ops.Call, in release.RunIn) (release.State, error) {
		e.mu.Lock()
		defer e.mu.Unlock()
		if x := e.runs[key(in.UnitIn)]; x != nil {
			return x.state, nil
		}
		exe, _ := os.Executable()
		cmd := exec.Command(exe, "app")
		cmd.Dir = e.images[in.Image]
		cmd.Env = []string{"PORT=" + strconv.Itoa(in.Port)}
		if in.Hand != nil {
			for n, v := range in.Hand.Env {
				cmd.Env = append(cmd.Env, n+"="+v)
			}
		}
		if err := cmd.Start(); err != nil {
			return release.State{}, err
		}
		x := &box{cmd: cmd, state: release.State{App: in.App, Env: in.Env, Release: in.Release, Phase: unit.Ready, Port: in.Port, Listen: []int{in.Port}, Since: time.Now(), Ref: "c"}}
		e.runs[key(in.UnitIn)] = x
		return x.state, nil
	})
	ops.Handle(r, release.OpImageStop, func(_ *ops.Call, in release.UnitIn) (release.State, error) {
		e.mu.Lock()
		defer e.mu.Unlock()
		if x := e.runs[key(in)]; x != nil {
			_ = x.cmd.Process.Kill()
			_ = x.cmd.Wait()
			delete(e.runs, key(in))
		}
		return release.State{App: in.App, Env: in.Env, Release: in.Release, Phase: unit.Ended}, nil
	})
	ops.Handle(r, release.OpImageStates, func(*ops.Call, struct{}) ([]release.State, error) {
		e.mu.Lock()
		defer e.mu.Unlock()
		out := []release.State{}
		for _, k := range slices.Sorted(maps.Keys(e.runs)) {
			out = append(out, e.runs[k].state)
		}
		return out, nil
	})
	ops.Stream(r, release.OpImageOnce, func(_ *ops.Call, in release.RunOnceIn, s *rpc.Stream) error {
		e.mu.Lock()
		e.once = append(e.once, in.Step.Command)
		e.mu.Unlock()
		code := 0
		if in.Step.Command == "false" {
			code = 1
		}
		return s.Send(release.News{End: &release.StepEnd{Step: in.Step.ID, Code: code, Reason: map[bool]string{true: "exit"}[code != 0]}})
	})
	ops.Handle(r, release.OpImageRemove, func(_ *ops.Call, in release.ImageRemoveIn) (struct{}, error) {
		e.mu.Lock()
		defer e.mu.Unlock()
		delete(e.images, in.Image)
		return struct{}{}, nil
	})
	ops.Handle(r, release.OpImageUsage, func(*ops.Call, release.AppIn) (release.Usage, error) {
		return release.Usage{Releases: map[string]int64{}, Kept: map[string]int64{}}, nil
	})
	return e
}

func (e *engineOf) count() int { e.mu.Lock(); defer e.mu.Unlock(); return len(e.runs) }

// Containers go the same way: build, prove, switch, go back, come back after a
// crash, and the values of the build are never secrets.
func TestDEP05_T11_Container(t *testing.T) {
	b := start(t)
	e := playEngine(b)
	b.Put("shop/Dockerfile", "FROM scratch\n")
	b.value("PUBLIC_NAME", "Shop & Co", "test")
	b.secret("PAY_KEY", "test")
	checks := append(slices.Clone(health), M{"kind": "command", "command": "true", "seconds": 5})
	a := b.app(M{"plan": M{"style": "container", "method": "file", "file": "Dockerfile", "port": 8080, "runtimes": []M{}, "steps": []M{}, "kept": []M{}, "assets": []string{}, "store": true}, "checks": checks})
	b.Dev.Do("apps.edit", M{"app": a.ID, "build": M{"memoryMB": 0, "minutes": 0, "variables": []string{"PUBLIC_NAME"}, "packages": false}}, "", nil)
	point := func() (names any) {
		b.T.Helper()
		var o struct{ Points []Point }
		b.Dev.Do("apps.ready", M{"app": a.ID, "env": "test"}, "", &o)
		for _, p := range o.Points {
			if p.ID == "container-address" {
				return p.Data["names"]
			}
		}
		return nil
	}
	if x := point(); x != nil {
		t.Errorf("a warning without a reason: %v", x)
	}
	b.value("QUEUE_URL", "postgres://shop@127.0.0.1:5432/shop", "test")
	b.value("PUBLIC_URL", "https://localhost.example.org/a", "test")
	if x := point(); fmt.Sprint(x) != "[QUEUE_URL]" {
		t.Errorf("an address that a container cannot reach: %v", x)
	}
	first := b.commit("With a build file")
	b.release(a, "test", first, nil)
	b.sees(a, "test", "one")
	if len(e.env) != 1 || e.env["PUBLIC_NAME"] != "Shop & Co" {
		t.Errorf("%v", e.env)
	}
	d := b.release(a, "test", b.version("two", ""), nil)
	b.sees(a, "test", "two")
	if d.Release.Image == "" || e.count() != 2 || len(e.once) == 0 {
		t.Errorf("%+v %d %v", d.Release, e.count(), e.once)
	}
	var o StartOut
	b.sure("releases.back", M{"app": a.ID, "name": "Shop", "env": "test"}, "Shop", &o)
	b.ended(o)
	b.sees(a, "test", "one")

	b.failed(a, "test", b.version("three", "sick"), "DEP-UNHEALTHY")
	if e.count() != 2 {
		t.Errorf("%d containers", e.count())
	}
	e.mu.Lock()
	e.fail = "memory"
	e.mu.Unlock()
	b.failed(a, "test", b.version("four", ""), "DEP-05-E1")
	b.sees(a, "test", "one")

	// All containers are gone, as after a restart of the engine.
	e.mu.Lock()
	for k, x := range e.runs {
		_ = x.cmd.Process.Kill()
		_ = x.cmd.Wait()
		delete(e.runs, k)
	}
	e.mu.Unlock()
	b.until("it runs again", func() bool { return strings.HasPrefix(b.visit(a, "test"), "one") })

	b.Dev.Do("apps.edit", M{"app": a.ID, "build": M{"memoryMB": 0, "minutes": 0, "variables": []string{"PAY_KEY"}, "packages": false}}, "", nil)
	b.failed(a, "test", b.version("five", ""), "DEP-SECRET-IN-IMAGE")
	b.NoLeaks()
	if b.m.AppName(a.ID) != "Shop" || b.m.AppName("x") != "" {
		t.Error("the name for lists is wrong")
	}
}
