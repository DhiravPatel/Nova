package sec

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/redact"
)

const planted = "AKIAIOSFODNN7EXAMPLE"

func scanCall(t *testing.T) *ops.Call {
	return &ops.Call{Context: t.Context(), Log: slog.New(slog.DiscardHandler)}
}

func put(t *testing.T, p, text string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
}

// openDir is a folder that every account reaches; t.TempDir is private.
func openDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("/tmp", "nv-sec-scan")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	if d, err = filepath.EvalSymlinks(d); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(d, 0o755); err != nil {
		t.Fatal(err)
	}
	return d
}

func site(t *testing.T, dir string) *scanner {
	t.Helper()
	files := http.FileServer(http.Dir(dir))
	h := http.NewServeMux()
	h.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "shop.example" {
			w.WriteHeader(404)
			return
		}
		if strings.HasSuffix(r.URL.Path, "gate.env") {
			_, _ = w.Write([]byte("Please sign in")) // 200, but not the file
			return
		}
		files.ServeHTTP(w, r)
	})
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return &scanner{doors: []string{strings.TrimPrefix(s.URL, "http://")}, home: t.TempDir}
}

func TestSEC10_T01_WhoCanReadIt(t *testing.T) {
	dir := openDir(t)
	secret := "AWS_ACCESS_KEY_ID=" + planted + "\n"
	put(t, dir+"/.env", "A=1\n"+secret, 0o644)
	put(t, dir+"/gate.env", secret, 0o644)
	put(t, dir+"/private.env", secret, 0o600)
	put(t, dir+"/.env.example", secret, 0o644)
	put(t, dir+"/backup-2026.zip", "PK\x03\x04 something", 0o644)
	put(t, dir+"/.git/HEAD", "ref: refs/heads/main\n", 0o644)
	put(t, dir+"/closed/.env", secret+"#", 0o644)
	put(t, dir+"/node_modules/x/.env", secret, 0o644)
	put(t, dir+"/index.html", "<h1>Hello</h1>", 0o644)
	_ = os.Chmod(dir+"/closed", 0o700)
	_ = os.Symlink("/etc/passwd", dir+"/link")
	s := site(t, dir)
	out, err := s.scan(scanCall(t), ScanIn{Roots: []Root{{Dir: dir, Kind: RootWeb, Names: []string{"shop.example"}}}})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(out)
	if strings.Contains(string(b), planted) {
		t.Fatal("a value left the worker")
	}
	find := func(p string) *Exposed {
		for _, x := range out.Found {
			if x.Path == dir+p {
				return &x
			}
		}
		return nil
	}
	if x := find("/.env"); x == nil || x.Who != "internet" || x.URL != "http://shop.example/.env" || x.Line != 2 || !x.Quiet || !x.Mine {
		t.Errorf("%+v", x)
	}
	if x := find("/gate.env"); x == nil || x.Who != "accounts" || !x.Asked || x.URL != "" {
		t.Errorf("a page with a sign-in counted as the file: %+v", x)
	}
	if x := find("/private.env"); x == nil || x.Who != "internet" {
		// The stand-in runs as the same account, as many programs do.
		t.Errorf("%+v", x)
	}
	if x := find("/.env.example"); x == nil || !x.Example {
		t.Errorf("SEC-10-T03: %+v", x)
	}
	if x := find("/backup-2026.zip"); x == nil || !slices.Equal(x.Kinds, []string{"backup"}) || x.Who != "internet" {
		t.Errorf("SEC-10-T04: %+v", x)
	}
	if x := find("/.git/HEAD"); x == nil || x.Kinds[0] != "repository" {
		t.Errorf("%+v", x)
	}
	if find("/node_modules/x/.env") != nil || find("/index.html") != nil || find("/link") != nil {
		t.Errorf("%s", b)
	}
}

func TestSEC10_T12_PrivateFilesAreFine(t *testing.T) {
	dir := openDir(t)
	put(t, dir+"/.env", "K="+planted, 0o600)
	put(t, dir+"/open.txt", "the word is hunter-of-the-lost-2049", 0o644)
	p := redact.NewPrints()
	p.Add("stored-secret", "hunter-of-the-lost-2049")
	s := &scanner{doors: []string{"127.0.0.1:1"}, home: t.TempDir}
	out, err := s.scan(scanCall(t), ScanIn{Roots: []Root{{Dir: dir, Kind: RootProject, Prints: p, Names: []string{"shop.example"}}}})
	if err != nil || len(out.Found) != 1 || out.Found[0].Who != "accounts" || out.Found[0].Kinds[0] != "stored-secret" || out.Found[0].Asked || out.Fine != 1 {
		t.Fatalf("%+v %v", out, err)
	}
}

func TestSEC10_E1_ClosingAndBack(t *testing.T) {
	dir := openDir(t)
	put(t, dir+"/.env", "K="+planted, 0o644)
	// A server of another account loses the file; this one reads the rights.
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if st, err := os.Stat(dir + r.URL.Path); err != nil || st.Mode()&0o004 == 0 {
			w.WriteHeader(403)
			return
		}
		http.ServeFile(w, r, dir+r.URL.Path)
	}))
	defer h.Close()
	s := &scanner{doors: []string{strings.TrimPrefix(h.URL, "http://")}}
	out, err := s.rights(scanCall(t), RightsIn{Path: dir + "/.env", URL: "http://shop.example/.env"})
	if err != nil || out.Before != "0644" || out.Still {
		t.Fatalf("%+v %v", out, err)
	}
	if st, _ := os.Stat(dir + "/.env"); st.Mode().Perm() != 0o600 {
		t.Fatal(st.Mode())
	}
	if _, err = s.rights(scanCall(t), RightsIn{Path: dir + "/.env", Mode: out.Before}); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(dir + "/.env"); st.Mode().Perm() != 0o644 {
		t.Fatal(st.Mode())
	}
	// The same account serves it: closing does not help, and that is said.
	same := site(t, dir)
	if out, err = same.rights(scanCall(t), RightsIn{Path: dir + "/.env", URL: "http://shop.example/.env"}); err != nil || !out.Still {
		t.Fatalf("%+v %v", out, err)
	}
}

func TestSEC10_T05_UnfittingValues(t *testing.T) {
	s := &scanner{home: t.TempDir}
	for _, r := range [][]Root{nil, {{Dir: "/", Kind: RootWeb}}, {{Dir: "relative", Kind: RootWeb}}, {{Dir: "/etc/../root", Kind: RootSettings}}, {{Dir: "/tmp", Kind: "everything"}}, {{Dir: "/tmp", Kind: RootWeb, Names: []string{"a/b"}}}, {{Dir: "/tmp", Kind: RootWeb, Names: []string{"a\r\nX: y"}}}, make([]Root, 201)} {
		if _, err := s.scan(scanCall(t), ScanIn{Roots: r}); err == nil {
			t.Errorf("accepted %+v", r)
		}
	}
	link := filepath.Join(t.TempDir(), "link")
	_ = os.Symlink("/etc/hosts", link)
	for _, r := range []RightsIn{{}, {Path: "x"}, {Path: "/etc/hosts"}, {Path: link}, {Path: "/tmp/../etc/hosts"}, {Path: "/etc/hosts", Mode: "4755"}, {Path: "/etc/hosts", Mode: "u+s"}} {
		if _, err := s.rights(scanCall(t), r); err == nil {
			t.Errorf("accepted %+v", r)
		}
	}
}
