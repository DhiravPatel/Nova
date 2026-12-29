package unpack

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func pack(t testing.TB, l ...*tar.Header) *bytes.Buffer {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	w := tar.NewWriter(z)
	for _, h := range l {
		body := []byte(h.Name)
		if h.Typeflag == tar.TypeReg {
			h.Size = int64(len(body))
		}
		if h.Mode == 0 {
			h.Mode = 0o755
		}
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			_, _ = w.Write(body)
		}
	}
	w.Close()
	z.Close()
	return &b
}

func TestRUN01_UnpackStaysInside(t *testing.T) {
	reg, sym, hard := byte(tar.TypeReg), byte(tar.TypeSymlink), byte(tar.TypeLink)
	for name, l := range map[string][]*tar.Header{
		"up":            {{Name: "a/../../evil", Typeflag: reg}},
		"absolute":      {{Name: "/tmp/evil", Typeflag: reg}},
		"link out":      {{Name: "a/l", Typeflag: sym, Linkname: "../../out"}},
		"link absolute": {{Name: "a/l", Typeflag: sym, Linkname: "/etc"}},
		"hard link out": {{Name: "a/l", Typeflag: hard, Linkname: "../../etc/passwd"}},
		"hard link abs": {{Name: "a/l", Typeflag: hard, Linkname: "/etc/passwd"}},
		"device":        {{Name: "a/d", Typeflag: tar.TypeChar}},
		"fifo":          {{Name: "a/d", Typeflag: tar.TypeFifo}},
		"backslash":     {{Name: `a\..\b`, Typeflag: reg}},
	} {
		t.Run(name, func(t *testing.T) {
			base := t.TempDir()
			_ = os.Mkdir(base+"/in", 0o755)
			r, _ := os.OpenRoot(base + "/in")
			defer r.Close()
			if err := TarGz(pack(t, l...), r, 0, Limits{1 << 20, 100}); !errors.Is(err, ErrUnsafe) {
				t.Fatal(err)
			}
			if e, _ := os.ReadDir(base); len(e) != 1 {
				t.Fatal("something was written outside")
			}
		})
	}
	r, _ := os.OpenRoot(t.TempDir())
	defer r.Close()
	good := pack(t, &tar.Header{Name: "v1/bin/node", Typeflag: reg, Mode: 0o4755}, &tar.Header{Name: "v1/bin/npm", Typeflag: sym, Linkname: "../lib/npm.js"},
		&tar.Header{Name: "v1/lib/npm.js", Typeflag: reg, Mode: 0o644}, &tar.Header{Name: "v1/two", Typeflag: hard, Linkname: "v1/lib/npm.js"})
	if err := TarGz(good, r, 1, Limits{1 << 20, 100}); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Lstat(filepath.Join(r.Name(), "bin/node")); err != nil || st.Mode() != 0o755 {
		t.Fatal(st.Mode(), err)
	}
	if b, err := os.ReadFile(filepath.Join(r.Name(), "bin/npm")); err != nil || string(b) != "v1/lib/npm.js" {
		t.Fatal(string(b), err)
	}
	if err := TarGz(pack(t, &tar.Header{Name: "aaaaaaaaaaaaaaaaaaaaaaaaaa", Typeflag: reg}), r, 0, Limits{10, 100}); !errors.Is(err, ErrTooLarge) {
		t.Fatal(err)
	}
}

// A link inside that is used as a folder later must not lead anywhere else.
func TestRUN01_LinkThenFile(t *testing.T) {
	base := t.TempDir()
	r, _ := os.OpenRoot(base)
	defer r.Close()
	b := pack(t, &tar.Header{Name: "d/x", Typeflag: tar.TypeReg}, &tar.Header{Name: "l", Typeflag: tar.TypeSymlink, Linkname: "d"}, &tar.Header{Name: "l/y", Typeflag: tar.TypeReg})
	if err := TarGz(b, r, 0, Limits{1000, 10}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(base + "/d/y"); err != nil {
		t.Fatal(err)
	}
}

func FuzzZip(f *testing.F) {
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	x, _ := w.Create("../evil")
	_, _ = x.Write([]byte("x"))
	w.Close()
	f.Add(b.Bytes())
	f.Fuzz(func(t *testing.T, p []byte) {
		base := t.TempDir()
		_ = os.Mkdir(base+"/in", 0o755)
		r, _ := os.OpenRoot(base + "/in")
		defer r.Close()
		_ = Zip(bytes.NewReader(p), int64(len(p)), r, 0, Limits{1 << 20, 100})
		if e, _ := os.ReadDir(base); len(e) != 1 {
			t.Fatal("something was written outside")
		}
	})
}
