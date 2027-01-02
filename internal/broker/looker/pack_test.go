package looker

import (
	"archive/tar"
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAPP03_PackAndUnpack(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	at := time.Unix(1_700_000_000, 0)
	for p, text := range map[string]string{"data/one.txt": "one", "data/deep/two": strings.Repeat("x", 100_000), Bin + "/gone": "never"} {
		if err := os.MkdirAll(filepath.Join(a, filepath.Dir(p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(a, p), []byte(text), 0o640); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.Symlink("one.txt", filepath.Join(a, "data/link"))
	_ = os.Chtimes(filepath.Join(a, "data/deep"), at, at)
	var w bytes.Buffer
	if err := pack(t.Context(), a, &w); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(&w)
	if l, _ := r.ReadString('\n'); l != "{}\n" {
		t.Fatal(l)
	}
	raw := make([]byte, r.Buffered()+w.Len())
	n, _ := r.Read(raw)
	for n < len(raw) {
		m, err := r.Read(raw[n:])
		if err != nil {
			break
		}
		n += m
	}
	out, err := unpack(t.Context(), b, bytes.NewReader(raw[:n]))
	if err != nil || out.Files != 2 || out.Bytes != 100_003 {
		t.Fatalf("%+v %v", out, err)
	}
	if x, _ := os.ReadFile(filepath.Join(b, "data/link")); string(x) != "one" {
		t.Errorf("%q", x)
	}
	if st, _ := os.Stat(filepath.Join(b, "data/deep")); !st.ModTime().Equal(at) {
		t.Error(st.ModTime())
	}
	if st, _ := os.Stat(filepath.Join(b, "data/one.txt")); st.Mode().Perm() != 0o640 {
		t.Error(st.Mode())
	}
	if _, err := os.Stat(filepath.Join(b, Bin)); err == nil {
		t.Error("the bin was packed")
	}
	// Only an empty volume is filled, and a cut archive is no archive.
	if _, err := unpack(t.Context(), b, bytes.NewReader(raw[:n])); err == nil {
		t.Error("filled twice")
	}
	if _, err := unpack(t.Context(), t.TempDir(), bytes.NewReader(raw[:n/2])); err == nil {
		t.Error("half an archive")
	}
}

// An archive of a few bytes can describe a file with a hole of any size.
func TestAPP03_ArchiveWithAHole(t *testing.T) {
	block := func(name string, kind byte, body string) []byte {
		var b bytes.Buffer
		w := tar.NewWriter(&b)
		if err := w.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o600, Uid: os.Getuid() % 1000, Gid: os.Getgid() % 1000, Size: int64(len(body)), Format: tar.FormatUSTAR}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
		if err := w.Flush(); err != nil {
			t.Fatal(err)
		}
		h := b.Bytes()
		h[156] = kind // and its sum anew
		copy(h[148:156], "        ")
		sum := 0
		for _, x := range h[:512] {
			sum += int(x)
		}
		copy(h[148:156], fmt.Sprintf("%06o\x00 ", sum))
		return h
	}
	line := func(k, v string) string {
		n := len(k) + len(v) + 3
		for n != len(fmt.Sprint(n))+len(k)+len(v)+3 {
			n = len(fmt.Sprint(n)) + len(k) + len(v) + 3
		}
		return fmt.Sprintf("%d %s=%s\n", n, k, v)
	}
	const size = 8 << 20
	raw := append(block("x", tar.TypeXHeader, line("GNU.sparse.size", fmt.Sprint(size))+line("GNU.sparse.numblocks", "1")+line("GNU.sparse.map", "0,1")), block("f", tar.TypeReg, "a")...)
	raw = append(raw, make([]byte, 1024)...)
	if h, err := tar.NewReader(bytes.NewReader(raw)).Next(); err != nil || h.Size != size {
		t.Fatalf("the archive of the test is wrong: %+v %v", h, err)
	}
	d := t.TempDir()
	var f *failure
	if out, err := unpack(t.Context(), d, bytes.NewReader(raw)); !errors.As(err, &f) || f.code != "path" {
		t.Errorf("%d bytes became %d: %v", len(raw), out.Bytes, err)
	}
	if l, _ := os.ReadDir(d); len(l) != 0 {
		t.Error("something was written")
	}
}

func TestAPP03_HostileArchive(t *testing.T) {
	for name, l := range map[string][]tar.Header{
		"up":       {{Name: "../x", Typeflag: tar.TypeReg, Mode: 0o600}},
		"absolute": {{Name: "/etc/x", Typeflag: tar.TypeReg, Mode: 0o600}},
		"link":     {{Name: "l", Typeflag: tar.TypeSymlink, Linkname: "/tmp", Mode: 0o777}, {Name: "l/x", Typeflag: tar.TypeReg, Mode: 0o600}},
		"device":   {{Name: "d", Typeflag: tar.TypeBlock, Mode: 0o600}},
		"hard":     {{Name: "h", Typeflag: tar.TypeLink, Linkname: "/etc/passwd", Mode: 0o600}},
	} {
		var b bytes.Buffer
		w := tar.NewWriter(&b)
		for _, h := range l {
			h.Uid, h.Gid = os.Getuid(), os.Getgid()
			if err := w.WriteHeader(&h); err != nil {
				t.Fatal(err)
			}
		}
		w.Close()
		if _, err := unpack(t.Context(), t.TempDir(), &b); err == nil {
			t.Errorf("%s was unpacked", name)
		}
	}
}
