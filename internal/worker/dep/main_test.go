package dep

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/worker/git"
	"github.com/nova-desktop/nova/internal/worker/run/rt"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
)

// The test program is its own keeper, the program that git asks, and the
// application of a release.
func TestMain(m *testing.M) {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	var err error
	switch {
	case len(os.Args) == 3 && os.Args[1] == "part":
		err = unit.Run(ctx, os.Args[2])
	case len(os.Args) == 3 && os.Args[1] == "git-askpass":
		err = git.Askpass(os.Args[2], os.Stdout)
	case len(os.Args) == 2 && os.Args[1] == "application":
		err = application(ctx)
	default:
		os.Exit(m.Run())
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

// application answers as programs of people do, good and bad ones.
func application(ctx context.Context) error {
	fmt.Println("the key is", os.Getenv("API_KEY"))
	h := http.NewServeMux()
	h.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "fine host=%s proto=%s key=%s", r.Host, r.Header.Get("X-Forwarded-Proto"), os.Getenv("API_KEY"))
	})
	h.HandleFunc("/private", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/login?next=secret", http.StatusFound)
	})
	h.HandleFunc("/away", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, os.Getenv("AWAY")+"/x?token=1", http.StatusFound)
	})
	h.HandleFunc("/database", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(503)
		fmt.Fprint(w, `{"database":"down"}`)
	})
	h.HandleFunc("/bare", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Println("Error: connect ECONNREFUSED 127.0.0.1:5432")
		w.WriteHeader(500)
	})
	h.HandleFunc("/large", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("x"), 1<<20))
		fmt.Fprint(w, "THE-END")
	})
	h.HandleFunc("/slow", func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(1500 * time.Millisecond)
		fmt.Fprint(w, "slow but complete")
	})
	h.HandleFunc("/write", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, os.WriteFile("data/"+r.URL.Query().Get("n"), []byte("x"), 0o600), " ", os.WriteFile("own", nil, 0o600) != nil)
	})
	h.HandleFunc("/read", func(w http.ResponseWriter, _ *http.Request) {
		l, _ := os.ReadDir("data")
		for _, e := range l {
			fmt.Fprint(w, e.Name(), " ")
		}
	})
	if os.Getenv("EASY") != "" {
		h.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "always") })
	}
	l, err := net.Listen("tcp", "127.0.0.1:"+os.Getenv("PORT"))
	if err != nil {
		fmt.Println(err)
		if os.Getenv("STAY") != "" { // as programs that catch every error
			<-ctx.Done()
		}
		return err
	}
	s := &http.Server{Handler: h, ReadHeaderTimeout: time.Minute}
	go func() { _ = s.Serve(l) }()
	fmt.Println("listening")
	<-ctx.Done()
	fmt.Println("asked to end")
	return s.Shutdown(context.Background())
}

var bg = context.Background()

func self() string { p, _ := os.Executable(); return p }

func module(t *testing.T) *Module {
	t.Helper()
	home, _ := filepath.EvalSymlinks(t.TempDir())
	m := &Module{Home: home, Root: filepath.Join(home, "releases"), Now: time.Now, Services: []string{filepath.Join(home, "services")},
		Units:    &unit.Units{Root: filepath.Join(home, "units"), Program: []string{self(), "part"}, Plain: true},
		Runtimes: &rt.Store{Root: filepath.Join(home, "runtimes"), Catalogue: rt.Built()},
		Git:      &git.Module{Self: self(), Home: home, State: filepath.Join(home, ".state"), Allow: "https:ssh", Env: []string{"GIT_CONFIG_NOSYSTEM=1"}}}
	for _, p := range []string{"/opt/homebrew/bin/git", "/usr/local/bin/git", "/usr/bin/git"} {
		if _, err := os.Stat(p); err == nil && m.Git.Git == "" {
			m.Git.Git = p
		}
	}
	t.Cleanup(func() {
		for _, id := range m.Units.List("") {
			_, _ = m.Units.Stop(bg, id)
		}
		// Releases are read-only, which the removal of the test does not like.
		_ = filepath.WalkDir(home, func(p string, e os.DirEntry, _ error) error {
			if e != nil && e.IsDir() {
				_ = os.Chmod(p, 0o700)
			}
			return nil
		})
	})
	return m
}

// again is the worker after a restart: only what is on the disk is left.
func again(m *Module) *Module {
	return &Module{Home: m.Home, Root: m.Root, Now: m.Now, Services: m.Services, Units: &unit.Units{Root: m.Units.Root, Program: m.Units.Program, Plain: true}, Runtimes: m.Runtimes, Git: m.Git}
}

func put(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for n, c := range files {
		p := filepath.Join(dir, n)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func text(dir, name string) string {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return "?" + err.Error()
	}
	return string(b)
}

func there(dir, name string) bool { _, err := os.Lstat(filepath.Join(dir, name)); return err == nil }

func code(err error) string {
	if err == nil {
		return ""
	}
	return fault.From(err).Code
}

func ok(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%+v", fault.From(err))
	}
}

func file(name, content string) tar.Header {
	return tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(content)), Uname: content}
}

// archive writes entries as they are, also those that no honest program would
// write. The content of a file travels in Uname.
func archive(l ...tar.Header) []byte {
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, h := range l {
		c := h.Uname
		h.Uname = ""
		if h.Typeflag == tar.TypeDir && h.Mode == 0 {
			h.Mode = 0o755
		}
		if err := w.WriteHeader(&h); err != nil {
			panic(err)
		}
		if h.Typeflag == tar.TypeReg {
			_, _ = w.Write([]byte(c))
		}
	}
	_ = w.Close()
	return b.Bytes()
}

func files(m map[string]string) []byte {
	l := []tar.Header{}
	for n, c := range m {
		l = append(l, file(n, c))
	}
	return archive(l...)
}

const app = "shopshop1"

func rel(n int) string { return fmt.Sprintf("release%04d", n) }

func folder(kept ...string) release.Plan {
	p := release.Plan{Style: release.Folder, Method: release.Commands, Start: "exec '" + self() + "' application"}
	for _, k := range kept {
		p.Kept = append(p.Kept, release.Kept{Path: k})
	}
	return p
}

func static(assets ...string) release.Plan {
	return release.Plan{Style: release.Static, Method: release.Automatic, Output: "dist", Assets: assets}
}

func store(t *testing.T, m *Module, n int, former string, p release.Plan, tarred []byte) release.Stored {
	t.Helper()
	s, err := m.Store(bg, release.StoreIn{App: app, Release: rel(n), Plan: p, Former: former}, bytes.NewReader(tarred))
	ok(t, err)
	return s
}

func in(n int, env string) release.UnitIn { return release.UnitIn{App: app, Release: rel(n), Env: env} }

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func until(t *testing.T, what string, fn func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if fn() {
			return
		}
	}
	t.Fatal("not in time: " + what)
}

func show(v any) string { b, _ := json.Marshal(v); return string(b) }

func has(l []string, s string) bool {
	return strings.Contains("\n"+strings.Join(l, "\n")+"\n", "\n"+s+"\n")
}
