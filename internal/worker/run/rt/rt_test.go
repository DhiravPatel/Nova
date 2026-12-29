package rt

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/ProtonMail/go-crypto/openpgp/clearsign"

	"github.com/nova-desktop/nova/internal/worker/safefs"
)

func TestRUN02_T01_Ranges(t *testing.T) {
	for _, x := range []struct{ lang, want, yes, no string }{
		{"node", "22", "22.0.0 22.24.0", "21.9.9 23.0.0"},
		{"node", "v24.24.0", "24.24.0", "24.24.1"},
		{"node", "^20.19.0 || >=22.12.0", "20.19.0 20.20.2 22.12.0 26.1.0", "20.18.9 21.0.0 22.11.9"},
		{"node", ">=18 <23", "18.0.0 22.9.9", "23.0.0 17.9.9"},
		{"node", ">= 18.0.0 < 23", "18.0.0 22.9.9", "23.0.0"},
		{"node", "~20.1", "20.1.5", "20.2.0"},
		{"node", "20.x", "20.9.0", "21.0.0"},
		{"node", "18 - 20", "18.0.0 20.9.9", "21.0.0"},
		{"node", ">20", "21.0.0", "20.9.9"},
		{"node", "*", "1.0.0", ""},
		{"node", "^0.2.3", "0.2.4", "0.3.0"},
		{"python", ">=3.12,<3.14", "3.12.0 3.13.9", "3.14.0 3.11.9"},
		{"python", "~=3.12", "3.12.0 3.99.0", "4.0.0"},
		{"python", "~=3.12.1", "3.12.1 3.12.9", "3.13.0"},
		{"python", "==3.13.*", "3.13.1", "3.14.0"},
		{"python", ">=3.9, !=3.9.7", "3.9.6 3.9.8", "3.9.7 3.8.9"},
		{"python", "3.13", "3.13.1", "3.12.1"},
	} {
		r, err := ParseRange(x.lang, x.want)
		if err != nil {
			t.Errorf("%q: %v", x.want, err)
			continue
		}
		for v := range strings.FieldsSeq(x.yes) {
			if p, _ := ParseVersion(v); !r.Match(p) {
				t.Errorf("%q leaves %s out", x.want, v)
			}
		}
		for v := range strings.FieldsSeq(x.no) {
			if p, _ := ParseVersion(v); r.Match(p) {
				t.Errorf("%q accepts %s", x.want, v)
			}
		}
	}
	for _, s := range []string{"../../x", "$(id)", "22; rm", "1.2.3.4", ">=", "22-rc1", strings.Repeat("9", 300)} {
		if _, err := ParseRange("node", s); err == nil {
			t.Errorf("%q was accepted", s)
		}
	}
}

func FuzzParseRange(f *testing.F) {
	f.Add(">=1 || ^2.x - 3")
	f.Fuzz(func(t *testing.T, s string) {
		if r, err := ParseRange("node", s); err == nil {
			r.Match(Version{22, 1, 0})
		}
	})
}

func TestRUN02_T01_FilesOfTheCommunity(t *testing.T) {
	dir := t.TempDir()
	put := func(n, s string) { _ = os.WriteFile(filepath.Join(dir, n), []byte(s), 0o644) }
	put(".nvmrc", "# comment\nv22\n")
	put("package.json", `{"engines":{"node":">=24"}}`)
	put("pyproject.toml", "[tool.x]\nrequires-python = \"no\"\n[project]\nname='a'\nrequires-python = \">=3.13\"\n")
	_ = os.Symlink("/etc/passwd", filepath.Join(dir, ".python-version"))
	d, err := safefs.Open(safefs.Name(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	w := Wants(d)
	if len(w) != 3 || w[0] != (Want{"node", ".nvmrc", "v22"}) || w[1].Text != ">=24" || w[2] != (Want{"python", "pyproject.toml", ">=3.13"}) {
		t.Fatal(w)
	}
	put(".node-version", "20")
	before, err := SetWant(d, "node", "24.24.0")
	if err != nil || len(before) != 2 || before[0].Text != "# comment\nv22" {
		t.Fatal(before, err)
	}
	for _, n := range []string{".nvmrc", ".node-version"} {
		if b, _ := os.ReadFile(filepath.Join(dir, n)); string(b) != "24.24.0\n" {
			t.Fatalf("%s: %q", n, b)
		}
	}
}

func TestRUN01_CatalogueIsComplete(t *testing.T) {
	c := Built()
	for _, l := range c.Languages {
		n := 0
		for _, r := range l.Versions {
			if r.Recommended {
				n++
			}
			for _, a := range []string{"linux/amd64", "linux/arm64"} {
				if f := r.Files[a]; !strings.HasPrefix(f.URL, "https://") || len(f.SHA256) != 64 || f.Size < 1<<20 {
					t.Errorf("%s %s %s: %+v", l.ID, r.Version, a, f)
				}
			}
			if _, err := ParseVersion(r.Version); err != nil || len(r.End) != 10 {
				t.Errorf("%+v", r)
			}
		}
		if n != 1 {
			t.Errorf("%s has %d recommended versions", l.ID, n)
		}
	}
	l, _ := c.Language("node")
	r, _ := ParseRange("node", "lts/jod")
	if b, ok := l.Best(r); !ok || !strings.HasPrefix(b.Version, "22.") {
		t.Fatal(b)
	}
}

// host is a server for downloads that answers in place of the official ones.
type host struct {
	mu    sync.Mutex
	files map[string][]byte
	hits  map[string]int
}

func (h *host) RoundTrip(r *http.Request) (*http.Response, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.hits[r.URL.String()]++
	b, ok := h.files[r.URL.String()]
	a := &http.Response{StatusCode: 200, Status: "200 OK", Header: http.Header{}, Request: r, Body: io.NopCloser(bytes.NewReader(b)), ContentLength: int64(len(b))}
	if !ok {
		a.StatusCode, a.Status = 404, "404 Not Found"
	}
	if to, ok := strings.CutPrefix(string(b), "redirect:"); ok {
		a.StatusCode, a.Status = 302, "302 Found"
		a.Header.Set("Location", to)
	}
	return a, nil
}

func fakeNode(t *testing.T, version string) []byte {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	w := tar.NewWriter(z)
	for n, s := range map[string]string{"bin/node": "#!/bin/sh\necho " + version, "bin/npm": "#!/bin/sh\necho 1"} {
		if err := w.WriteHeader(&tar.Header{Name: "node/" + n, Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(s))}); err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(s))
	}
	w.Close()
	z.Close()
	return b.Bytes()
}

func store(t *testing.T) (*Store, *host, *Release) {
	key, err := openpgp.NewEntity("Releaser", "", "r@example.org", nil)
	if err != nil {
		t.Fatal(err)
	}
	var pub bytes.Buffer
	a, _ := armor.Encode(&pub, "PGP PUBLIC KEY BLOCK", nil)
	_ = key.Serialize(a)
	a.Close()
	s := New(filepath.Join(t.TempDir(), "rt"))
	t.Cleanup(func() { unprotect(s.Root) })
	h := &host{files: map[string][]byte{}, hits: map[string]int{}}
	s.Client, s.Keys = &http.Client{Transport: h}, pub.Bytes()
	body := fakeNode(t, "24.24.0")
	sum := sha256.Sum256(body)
	name := "node-v24.24.0-linux-arm64.tar.gz"
	f := File{URL: "https://nodejs.org/dist/v24.24.0/" + name, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(body))}
	h.files[f.URL] = body
	var signed bytes.Buffer
	w, err := clearsign.Encode(&signed, key.PrivateKey, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte(f.SHA256 + "  " + name + "\n"))
	w.Close()
	h.files["https://nodejs.org/dist/v24.24.0/SHASUMS256.txt.asc"] = signed.Bytes()
	l := &s.Catalogue.Languages[0]
	for i := range l.Versions {
		if l.Versions[i].Version == "24.24.0" {
			l.Versions[i].Files, l.Versions[i].Libraries = map[string]File{machine(): f}, nil
			return s, h, &l.Versions[i]
		}
	}
	t.Fatal("version is missing")
	return nil, nil, nil
}

func none(string, int64, int64) {}

func TestRUN01_T01_InstallAndT06_Together(t *testing.T) {
	s, h, r := store(t)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			i, err := s.Install(context.Background(), "node", "24.24.0", none)
			if err != nil || i.Version != "24.24.0" {
				t.Error(i, err)
			}
		})
	}
	wg.Wait()
	if h.hits[r.Files[machine()].URL] != 1 {
		t.Fatal(h.hits)
	}
	l := s.List(context.Background())
	if len(l) == 0 || l[0].Lang != "node" {
		t.Fatal(l)
	}
	d := s.dir("node", "24.24.0")
	if err := os.WriteFile(filepath.Join(d, "bin", "x"), nil, 0o644); os.Getuid() != 0 && !errors.Is(err, os.ErrPermission) {
		t.Fatal("the runtime can be written to", err)
	}
	if _, err := s.Remove("node", "24.24.0"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(d); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestRUN01_T02_ChecksumAndSignature(t *testing.T) {
	s, h, r := store(t)
	u := r.Files[machine()].URL
	good := h.files[u]
	h.files[u] = append([]byte{good[0] ^ 1}, good[1:]...)
	if _, err := s.Install(context.Background(), "node", "24.24.0", none); !errors.Is(err, ErrChecksum) {
		t.Fatal(err)
	}
	if h.hits[u] != 2 {
		t.Fatal("was not tried again")
	}
	h.files[u] = good
	asc := "https://nodejs.org/dist/v24.24.0/SHASUMS256.txt.asc"
	h.files[asc] = bytes.Replace(h.files[asc], []byte("node-v24"), []byte("node-v25"), 1)
	if _, err := s.Install(context.Background(), "node", "24.24.0", none); !errors.Is(err, ErrSignature) {
		t.Fatal(err)
	}
	l, _ := os.ReadDir(filepath.Join(s.Root, "node"))
	if len(l) != 0 {
		t.Fatal("something was left behind", l)
	}
}

func TestRUN01_OnlyOfficialPlaces(t *testing.T) {
	s, h, _ := store(t)
	h.files["https://nodejs.org/x"] = []byte("redirect:https://evil.example/x")
	h.files["https://evil.example/x"] = []byte("bad")
	for _, u := range []string{"https://nodejs.org/x", "https://evil.example/x", "http://nodejs.org/x", "file:///etc/passwd", "https://nodejs.org.evil.example/x"} {
		if _, err := s.text(context.Background(), u, 100); err == nil {
			t.Errorf("%s was fetched", u)
		}
	}
	if h.hits["https://evil.example/x"] != 0 {
		t.Fatal("a foreign server was asked")
	}
}

// The real list of a real release, checked with the real keys.
func TestRUN01_RealSignature(t *testing.T) {
	b, err := os.ReadFile("testdata/SHASUMS256.txt.asc")
	if err != nil {
		t.Fatal(err)
	}
	s := New(t.TempDir())
	l, err := s.checkSums(b)
	if err != nil {
		t.Fatal(err)
	}
	n, _ := s.Catalogue.Language("node")
	r, _ := n.Find("26.15.1")
	f := r.Files["linux/arm64"]
	if l[filepath.Base(f.URL)] != f.SHA256 {
		t.Fatal("the catalogue has another checksum")
	}
	if _, err := s.checkSums(bytes.Replace(b, []byte("445cbe20"), []byte("445cbe21"), 1)); !errors.Is(err, ErrSignature) {
		t.Fatal(err)
	}
}

func TestRUN01_T04_NoBuild(t *testing.T) {
	s, _, r := store(t)
	r.Files = map[string]File{}
	if _, err := s.Install(context.Background(), "node", "24.24.0", none); !errors.Is(err, ErrNoBuild) {
		t.Fatal(err)
	}
}

func TestRUN01_T03_MissingLibrary(t *testing.T) {
	d := t.TempDir()
	_ = os.WriteFile(d+"/node", []byte("#!/bin/sh\necho 'node: error while loading shared libraries: libatomic.so.1: cannot open shared object file: No such file' >&2; exit 127"), 0o755)
	var l LibraryError
	if err := try(context.Background(), "node", "1.0.0", d); !errors.As(err, &l) || l.Library != "libatomic.so.1" {
		t.Fatal(err)
	}
}

func TestRUN02_NoWishFitsAll(t *testing.T) {
	v, _ := ParseVersion("3.14.1")
	if !(Range{}).Match(v) {
		t.Error("a project without a wish finds no version")
	}
}
