package static

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPRJ01_StaticServer(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{"index.html": "hello", ".env": "SECRET=1", ".git/config": "x", "sub/index.html": "sub", "a.js": "1"} {
		if err := errors.Join(os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o700), os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.Symlink("/etc/passwd", dir+"/out")
	root, _ := os.OpenRoot(dir)
	defer root.Close()
	s := httptest.NewServer(files(root))
	defer s.Close()
	for p, want := range map[string]int{"/": 200, "/sub/": 200, "/a.js": 200, "/.env": 404, "/.git/config": 404, "/%2eenv": 404, "/sub/../.env": 404, "/out": 404, "/none": 404, "/%2e%2e/%2e%2e/etc/passwd": 404} {
		r, err := http.Get(s.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if r.StatusCode != want || strings.Contains(string(b), "SECRET") || strings.Contains(string(b), "root:") {
			t.Errorf("%s: %d %s", p, r.StatusCode, b)
		}
	}
	if r, _ := http.Post(s.URL+"/", "text/plain", nil); r.StatusCode != 405 {
		t.Error("writing was accepted")
	}
}
