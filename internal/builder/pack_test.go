package builder

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/run/unpack"
)

// tree writes files; "->" in front of the content makes a link.
func tree(t testing.TB, files map[string]string) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for n, s := range files {
		p := filepath.Join(d, n)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if to, ok := strings.CutPrefix(s, "->"); ok {
			err = os.Symlink(strings.ReplaceAll(to, "ROOT", d), p)
		} else {
			err = os.WriteFile(p, []byte(s), 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func packed(t testing.TB, k *packer) (names []string, b []byte) {
	t.Helper()
	if err := k.collect(); err != nil {
		t.Fatal(err)
	}
	var w bytes.Buffer
	if err := k.write(&w); err != nil {
		t.Fatal(err)
	}
	r := tar.NewReader(bytes.NewReader(w.Bytes()))
	for {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return names, w.Bytes()
		}
		if err != nil {
			t.Fatal(err)
		}
		n := h.Name
		if h.Linkname != "" {
			n += " -> " + h.Linkname
		}
		names = append(names, n)
	}
}

func TestDEP05_T01_ResultHoldsTheApplicationOnly(t *testing.T) {
	d := tree(t, map[string]string{
		"b.js": "b", "a/x": "x", ".git/config": "c", "sub/.git": "gitdir: x", ".env": "K=1", ".env.local": "K=1", ".env.example": "K=",
		"deep/id_ed25519": "k", "tls/server.key": "-----BEGIN PRIVATE KEY-----", "tls/ca.pem": "-----BEGIN CERTIFICATE-----", ".npmrc": "//r/:_authToken=1", "x/.npmrc": "save-exact=true",
		"node_modules/p/test/k.pem": "-----BEGIN RSA PRIVATE KEY-----", "node_modules/.bin/p": "->../p/cli.js", "node_modules/p/cli.js": "#!", "abs": "->ROOT/a/x", "odd": "->a/../b.js", "gone": "->a/nothing",
		".venv/pyvenv.cfg": "home = /rt/python/bin", ".venv/bin/python3": "->/rt/python/bin/python3", ".venv/bin/python": "->python3",
	})
	k := &packer{root: d, clean: true, runtimes: []string{"/rt"}, places: [][2]string{{d, d}}}
	names, one := packed(t, k)
	want := []string{
		".env.example", ".venv/", ".venv/bin/", ".venv/bin/python -> python3", ".venv/pyvenv.cfg", "a/", "a/x", "abs -> a/x", "b.js", "deep/", "gone -> a/nothing",
		"node_modules/", "node_modules/.bin/", "node_modules/.bin/p -> ../p/cli.js", "node_modules/p/", "node_modules/p/cli.js", "node_modules/p/test/", "node_modules/p/test/k.pem",
		"odd -> b.js", "sub/", "tls/", "tls/ca.pem", "x/", "x/.npmrc",
	}
	if !slices.Equal(names, want) {
		t.Errorf("\n%q\n%q", names, want)
	}
	if want := []string{".env", ".env.local", ".npmrc", "deep/id_ed25519", "tls/server.key"}; !slices.Equal(k.left, want) {
		t.Errorf("left out: %q", k.left)
	}
	later := time.Now().Add(time.Hour)
	_ = os.Chtimes(filepath.Join(d, "b.js"), later, later)
	if _, two := packed(t, &packer{root: d, clean: true, runtimes: []string{"/rt"}, places: [][2]string{{d, d}}}); !bytes.Equal(one, two) {
		t.Error("the same result is another archive")
	}
	// The worker takes it.
	r, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := unpack.Tar(bytes.NewReader(one), r, 0, unpack.Limits{Bytes: 1 << 20, Files: 1000}); err != nil {
		t.Error(err)
	}
}

func TestLinksThatLeadOutAreRefused(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"absolute":        {"l": "->/etc/passwd"},
		"up":              {"l": "->../x"},
		"up later":        {"a/l": "->../../x"},
		"through another": {"in/here": "x", "l": "->../" + "../../../../../../../../../etc/hosts"},
		"python, no venv": {"bin/python3": "->/rt/python/bin/python3"},
	} {
		k := &packer{root: tree(t, files), clean: true, runtimes: []string{"/rt"}}
		var f *fault.Fault
		if err := k.collect(); !errors.As(err, &f) || f.Code != "BUILD-LINK" {
			t.Errorf("%s: %v", name, err)
		}
	}
	// In the store such a link is only left out.
	k := &packer{root: tree(t, map[string]string{"l": "->/etc/passwd", "a": "a"})}
	if names, _ := packed(t, k); !slices.Equal(names, []string{"a"}) {
		t.Error(names)
	}
}

func TestDEP18_T02_StartPageIsMissing(t *testing.T) {
	d := tree(t, map[string]string{"dist/x.html": "x", "site/out/index.html": "x", "www/index.html": "x", "node_modules/p/index.html": "x", "evil": "->/etc"})
	for _, output := range []string{"dist", "nothing", "evil"} {
		_, err := pages(d, output)
		var f *fault.Fault
		if !errors.As(err, &f) || f.Code != "DEP-18-E1" || !slices.Equal(f.Data["folders"].([]string), []string{"www", "site/out"}) {
			t.Errorf("%s: %v %v", output, err, f)
		}
	}
	if p, err := pages(d, "www"); err != nil || p != filepath.Join(d, "www") {
		t.Error(p, err)
	}
}

func TestStoreIsLimited(t *testing.T) {
	d := tree(t, map[string]string{"old": strings.Repeat("o", 1000), "new": strings.Repeat("n", 500)})
	past := time.Now().Add(-time.Hour)
	_ = os.Chtimes(filepath.Join(d, "old"), past, past)
	for limit, want := range map[int64][]string{2000: {"new", "old"}, 900: {"new"}, 100: nil} {
		k := &packer{root: d}
		if err := k.collect(); err != nil {
			t.Fatal(err)
		}
		k.shrink(limit, time.Now().Add(-time.Minute))
		var got []string
		for _, e := range k.list {
			got = append(got, e.name)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%d: %v", limit, got)
		}
	}
}
