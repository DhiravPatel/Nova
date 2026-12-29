package edt

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const big = 20 << 20

func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == "save-forever" {
		// Saves two contents in turn until it is killed.
		v := ""
		if b, err := os.ReadFile(os.Args[2]); err == nil {
			v = version(b)
		}
		for i := 0; ; i++ {
			b := bytes.Repeat([]byte{"ab"[i%2]}, 3<<20)
			s, err := save(SaveIn{Path: Name(os.Args[2]), Base: v, Form: Form{Encoding: UTF8}, Limit: big}, b)
			if err != nil {
				fmt.Println(err)
				os.Exit(1)
			}
			v = s.Version
		}
	}
	d, err := os.MkdirTemp("", "edt")
	if err != nil {
		panic(err)
	}
	os.Setenv("NOVA_DEV_ROOT", d)
	c := m.Run()
	os.RemoveAll(d)
	os.Exit(c)
}

func place(t testing.TB) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func put(t testing.TB, p, s string) Name {
	t.Helper()
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	return Name(p)
}

func get(t testing.TB, p Name) string {
	t.Helper()
	b, err := os.ReadFile(string(p))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func mustOpen(t testing.TB, p Name) File {
	t.Helper()
	f, err := open(OpenIn{Path: p, Limit: big})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func code(err error) string {
	if err == nil {
		return ""
	}
	return fault.From(err).Code
}

func TestEDT01_T01_And_R5_RoundTrip(t *testing.T) {
	d := place(t)
	for name, c := range map[string]struct {
		in   string
		form Form
		text string
	}{
		"plain":   {"a\nb\n", Form{UTF8, false, "lf"}, "a\nb\n"},
		"empty":   {"", Form{UTF8, false, ""}, ""},
		"bom":     {"\xEF\xBB\xBFä\r\nb", Form{UTF8, true, "crlf"}, "ä\nb"},
		"oldmac":  {"a\rb\r", Form{UTF8, false, "cr"}, "a\nb\n"},
		"mixed":   {"a\r\nb\nc\rd\r\n", Form{UTF8, false, "mixed"}, "a\nb\nc\nd\n"},
		"latin":   {"caf\xe9 \x80 \x81\n", Form{Win1252, false, "lf"}, "café € \u0081\n"},
		"utf16le": {"\xFF\xFEa\x00\n\x00\x3d\xd8\x00\xde", Form{UTF16LE, true, "lf"}, "a\n😀"},
		"utf16be": {"\x00a\x00b\x00c\x00\r\x00\n", Form{UTF16BE, false, "crlf"}, "abc\n"},
	} {
		p := put(t, filepath.Join(d, name), c.in)
		f := mustOpen(t, p)
		if f.Form != c.form || *f.Text != c.text || !f.Exact || !f.Writable || f.Mode != "0644" {
			t.Errorf("%s: %+v %q", name, f, *f.Text)
			continue
		}
		// One more character and back again: the file is what it was.
		s, err := save(SaveIn{Path: p, Base: f.Version, Form: f.Form, Limit: big}, []byte(*f.Text+"x"))
		if err != nil {
			t.Fatal(name, err)
		}
		if g := mustOpen(t, p); *g.Text != *f.Text+"x" || g.Version != s.Version {
			t.Errorf("%s: %q", name, *g.Text)
		}
		if _, err := save(SaveIn{Path: p, Base: s.Version, Form: f.Form, Limit: big}, []byte(*f.Text)); err != nil {
			t.Fatal(name, err)
		}
		if got := get(t, p); got != c.in {
			t.Errorf("%s: became %q", name, got)
		}
	}
}

func TestMixedLineEndsStay(t *testing.T) {
	old := "one\r\ntwo\nthree\r\nfour\nfive\r\nsix\n"
	for _, c := range [][2]string{
		{"one\ntwo\nthree\nfour\nfive\nsix\n", old},
		{"one\ntwo\nnew\nthree\nfour\nfive\nsix\n", "one\r\ntwo\nnew\nthree\r\nfour\nfive\r\nsix\n"},
		{"one\nTWO\nthree\nFOUR\nfive\nsix\n", "one\r\nTWO\r\nthree\r\nFOUR\r\nfive\r\nsix\n"},
		{"one\nthree\nfour\nsix\n", "one\r\nthree\r\nfour\nsix\n"},
		{"one\ntwo\nthree\nfour\nfive\nsix", "one\r\ntwo\nthree\r\nfour\nfive\r\nsix"},
	} {
		if got := string(withEnds([]byte(c[0]), "mixed", []byte(old))); got != c[1] {
			t.Errorf("%q became %q, expected %q", c[0], got, c[1])
		}
	}
}

func TestEDT01_T02_NotText(t *testing.T) {
	d := place(t)
	p := put(t, filepath.Join(d, "x"), "\x7fELF\x00\x01\x02\x00\x00\x00binary")
	if _, err := open(OpenIn{Path: p, Limit: big}); code(err) != "EDT-01-E1" {
		t.Fatal(err)
	}
	f, err := open(OpenIn{Path: p, Limit: big, Raw: true})
	if err != nil || f.Writable || !strings.Contains(*f.Text, "ELF") {
		t.Fatal(f, err)
	}
	if _, err := open(OpenIn{Path: Name(d), Limit: big}); code(err) != "FIL-IS-A-FOLDER" {
		t.Fatal(err)
	}
	if _, err := open(OpenIn{Path: Name(d + "/none"), Limit: big}); code(err) != "FIL-GONE" {
		t.Fatal(err)
	}
}

func TestEDT01_T03_LargeFile(t *testing.T) {
	d := place(t)
	var b strings.Builder
	for i := range 40_000 {
		fmt.Fprintf(&b, "line %d with some text ä\r\n", i+1)
	}
	p := put(t, filepath.Join(d, "big"), b.String())
	f, err := open(OpenIn{Path: p, Limit: 100_000})
	if err != nil || !f.Viewer || f.Text != nil || f.Encoding != UTF8 {
		t.Fatalf("%+v %v", f, err)
	}
	var all strings.Builder
	for at := int64(0); at < f.Size; {
		s, err := slice(SliceIn{Path: p, At: at, Encoding: UTF8})
		if err != nil || s.From != at || s.To <= at {
			t.Fatalf("%+v %v", s, err)
		}
		all.WriteString(strings.ReplaceAll(s.Text, "\n", "\r\n"))
		at = s.To
	}
	if all.String() != b.String() {
		t.Fatal("the pieces are not the whole")
	}
	o, err := find(context.Background(), FindIn{Path: p, Encoding: UTF8, Text: "LINE 30000 ", IgnoreCase: true})
	if err != nil || !o.Found {
		t.Fatal(o, err)
	}
	l, err := find(context.Background(), FindIn{Path: p, Encoding: UTF8, Line: 30000})
	if err != nil || l.At != o.At {
		t.Fatal(l, o, err)
	}
	if l, _ = find(context.Background(), FindIn{Path: p, Encoding: UTF8, Line: 99_999}); l.Found || l.Lines != 40_001 {
		t.Fatal(l)
	}
	s, _ := slice(SliceIn{Path: p, At: o.At + 5, Bytes: 60, Encoding: UTF8})
	if s.From != o.At || !strings.HasPrefix(s.Text, "line 30000 ") {
		t.Fatalf("%+v", s)
	}
	in := SpliceIn{Path: p, Version: s.Version, From: s.From, To: s.To, Sum: s.Sum, Encoding: UTF8, LineEnds: s.LineEnds}
	if _, err := splice(in, []byte("changed\n")); err != nil {
		t.Fatal(err)
	}
	want := b.String()[:s.From] + "changed\r\n" + b.String()[s.To:]
	if get(t, p) != want {
		t.Fatal("the rest was touched")
	}
	if _, err := splice(in, []byte("again\n")); code(err) != "EDT-02-E1" {
		t.Fatal(err)
	}
}

func TestEDT01_T06_UnfittingValues(t *testing.T) {
	d := place(t)
	p := put(t, filepath.Join(d, "a"), "x")
	if _, err := open(OpenIn{Path: "a", Limit: big}); code(err) != "INVALID" {
		t.Fatal(err)
	}
	if _, err := open(OpenIn{Path: p, Encoding: "klingon", Limit: big}); code(err) != "INVALID" {
		t.Fatal(err)
	}
	if _, err := save(SaveIn{Path: p, Form: Form{Encoding: UTF8, LineEnds: "lfcr"}}, nil); code(err) != "INVALID" {
		t.Fatal(err)
	}
	// A letter that the encoding does not have is named and not replaced.
	l := put(t, filepath.Join(d, "l"), "caf\xe9")
	f := mustOpen(t, l)
	_, err := save(SaveIn{Path: l, Base: f.Version, Form: f.Form, Limit: big}, []byte("café 漢"))
	if x := fault.From(err); x.Code != "EDT-ENCODING" || !strings.Contains(x.Message, "漢") || get(t, l) != "caf\xe9" {
		t.Fatal(err)
	}
}

func TestEDT02_T02_ChangedOnDisk(t *testing.T) {
	d := place(t)
	p := put(t, filepath.Join(d, "a"), "one")
	f := mustOpen(t, p)
	// The same size and the same time: only the content tells.
	st, _ := os.Stat(string(p))
	put(t, string(p), "two")
	_ = os.Chtimes(string(p), st.ModTime(), st.ModTime())
	_, err := save(SaveIn{Path: p, Base: f.Version, Form: f.Form, Limit: big}, []byte("mine"))
	x := fault.From(err)
	if x.Code != "EDT-02-E1" || x.Data["version"] != version([]byte("two")) || get(t, p) != "two" {
		t.Fatalf("%+v", x)
	}
	// Overwriting after having seen it.
	if _, err := save(SaveIn{Path: p, Base: x.Data["version"].(string), Form: f.Form, Limit: big}, []byte("mine")); err != nil {
		t.Fatal(err)
	}
	// A repeated save whose answer was lost.
	if s, err := save(SaveIn{Path: p, Base: x.Data["version"].(string), Form: f.Form, Limit: big}, []byte("mine")); err != nil || !s.Same {
		t.Fatal(s, err)
	}
	if _, err := save(SaveIn{Path: p, Form: f.Form, Limit: big}, []byte("new")); code(err) != "EDT-EXISTS" {
		t.Fatal(err)
	}
	os.Remove(string(p))
	_, err = save(SaveIn{Path: p, Base: version([]byte("mine")), Form: f.Form, Limit: big}, []byte("x"))
	if x := fault.From(err); x.Code != "EDT-02-E1" || x.Data["gone"] != true {
		t.Fatal(err)
	}
	if s, err := save(SaveIn{Path: p, Form: f.Form, Limit: big}, []byte("x")); err != nil || !s.Created {
		t.Fatal(s, err)
	}
}

// Two editors save at the same time. Exactly one of each pair wins, and the
// other one hears of it.
func TestEDT02_T02_TwoEditors(t *testing.T) {
	d := place(t)
	p := put(t, filepath.Join(d, "a"), "start")
	for round := range 60 {
		base := version([]byte(get(t, p)))
		type res struct {
			who string
			err error
		}
		c := make(chan res, 2)
		for _, who := range []string{"anna", "ben"} {
			go func() {
				_, err := save(SaveIn{Path: p, Base: base, Form: Form{Encoding: UTF8}, Limit: big}, fmt.Appendf(nil, "%s %d", who, round))
				c <- res{who, err}
			}()
		}
		a, b := <-c, <-c
		if a.err != nil {
			a, b = b, a
		}
		if a.err != nil || code(b.err) != "EDT-02-E1" {
			t.Fatalf("round %d: %v %v", round, a.err, b.err)
		}
		if got := get(t, p); got != fmt.Sprintf("%s %d", a.who, round) {
			t.Fatalf("%s won and %q is there", a.who, got)
		}
	}
	if l, _ := os.ReadDir(d); len(l) != 1 {
		t.Fatal("something was left behind", l)
	}
}

func TestEDT02_T03_ReadOnly(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root may write everything")
	}
	d := place(t)
	p := put(t, filepath.Join(d, "a"), "x")
	_ = os.Chmod(string(p), 0o444)
	f := mustOpen(t, p)
	_, err := save(SaveIn{Path: p, Base: f.Version, Form: f.Form, Limit: big}, []byte("y"))
	if x := fault.From(err); f.Writable || x.Code != "EDT-02-E2" || x.Message != "This file is set to read-only." || get(t, p) != "x" {
		t.Fatal(err)
	}
	r := mustOpen(t, "/etc/hosts")
	_, err = save(SaveIn{Path: "/etc/hosts", Base: r.Version, Form: r.Form, Limit: big}, []byte("y"))
	if x := fault.From(err); r.Writable || r.Owner != "root" || x.Message != "This file belongs to root." {
		t.Fatal(err)
	}
	_, err = save(SaveIn{Path: "/etc/nova-test-x", Form: r.Form, Limit: big}, []byte("y"))
	if x := fault.From(err); x.Code != "EDT-02-E2" || !strings.Contains(x.Message, "folder") {
		t.Fatal(err)
	}
}

func TestEDT02_T05_Links(t *testing.T) {
	d := place(t)
	_ = os.Mkdir(d+"/real", 0o755)
	p := put(t, d+"/real/a.conf", "x")
	_ = os.Chmod(string(p), 0o640)
	_ = os.Symlink("real/a.conf", d+"/link")
	_ = os.Symlink("link", d+"/second")
	f := mustOpen(t, Name(d+"/second"))
	if f.Target != p {
		t.Fatalf("%+v", f)
	}
	if _, err := save(SaveIn{Path: Name(d + "/second"), Base: f.Version, Form: f.Form, Limit: big}, []byte("y")); err != nil {
		t.Fatal(err)
	}
	for _, l := range []string{"/link", "/second"} {
		if st, _ := os.Lstat(d + l); st.Mode()&fs.ModeSymlink == 0 {
			t.Fatal(l, "is no link any more")
		}
	}
	if st, _ := os.Stat(string(p)); get(t, p) != "y" || st.Mode().Perm() != 0o640 {
		t.Fatal(st.Mode())
	}
	// A hard link keeps both names, and the old content is kept first.
	_ = os.Link(string(p), d+"/other")
	f = mustOpen(t, p)
	s, err := save(SaveIn{Path: p, Base: f.Version, Form: f.Form, Limit: big}, []byte("z"))
	if err != nil || get(t, Name(d+"/other")) != "z" || s.Copy == "" || get(t, s.Copy) != "y" {
		t.Fatal(s, err)
	}
}

func TestEDT02_T06_ClosedFolder(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root may write everything")
	}
	d := place(t)
	p := put(t, d+"/a", "old")
	_ = os.Chmod(d, 0o555)
	defer os.Chmod(d, 0o755)
	f := mustOpen(t, p)
	s, err := save(SaveIn{Path: p, Base: f.Version, Form: f.Form, Limit: big}, []byte("new"))
	if err != nil || get(t, p) != "new" || s.Copy == "" || get(t, s.Copy) != "old" {
		t.Fatal(s, err)
	}
}

// The power fails in the middle of saving, again and again.
func TestEDT02_PowerLoss(t *testing.T) {
	d := place(t)
	p := put(t, d+"/a", strings.Repeat("a", 3<<20))
	exe, _ := os.Executable()
	seen := map[byte]int{}
	rounds := 40
	if testing.Short() {
		rounds = 10
	}
	for range rounds {
		c := exec.Command(exe, "save-forever", string(p))
		c.Stdout = os.Stderr
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(40*time.Millisecond + time.Duration(rand.IntN(250_000))*time.Microsecond)
		_ = c.Process.Kill()
		_ = c.Wait()
		b := get(t, p)
		if len(b) != 3<<20 || strings.Count(b, b[:1]) != len(b) {
			t.Fatalf("a mixture of %d bytes", len(b))
		}
		seen[b[0]]++
	}
	left, _ := os.ReadDir(d)
	t.Logf("%d interruptions, contents %v, unfinished files left: %d", rounds, seen, len(left)-1)
	if len(seen) < 2 && !testing.Short() {
		t.Log("only one content was seen")
	}
	o, _ := tree(TreeIn{Name(d)})
	if len(o.Entries) != 1 {
		t.Fatal("unfinished files are shown", o)
	}
}

func TestEDT02_T09_Duration(t *testing.T) {
	d := place(t)
	text := bytes.Repeat([]byte("a line of forty characters in the file \n"), 5<<20/40)
	p := put(t, d+"/a", string(text))
	v := version(text)
	var all []time.Duration
	for i := range 20 {
		text[0] = byte('a' + i%2 + 1)
		at := time.Now()
		s, err := save(SaveIn{Path: p, Base: v, Form: Form{Encoding: UTF8, LineEnds: "lf"}, Limit: big}, text)
		if err != nil {
			t.Fatal(err)
		}
		all, v = append(all, time.Since(at)), s.Version
	}
	slices.Sort(all)
	t.Logf("saving 5 MB: median %v, 95%% %v", all[10], all[18])
}

func TestEDT01_T04_Tree(t *testing.T) {
	d := place(t)
	for _, f := range []string{"node_modules/x/index.js", ".git/HEAD", "src/b.go", "src/a.go", "README.md", "Zoo", ".env"} {
		_ = os.MkdirAll(filepath.Dir(d+"/"+f), 0o755)
		put(t, d+"/"+f, "")
	}
	_ = os.Symlink("src", d+"/lnk")
	_ = os.Symlink("nowhere", d+"/broken")
	o, err := tree(TreeIn{Name(d)})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range o.Entries {
		m := string(e.Name)
		if e.Heavy {
			m += "!"
		}
		if e.Folder {
			m += "/"
		}
		if e.Special {
			m += "?"
		}
		got = append(got, m)
	}
	if s := strings.Join(got, " "); s != ".git!/ lnk/ node_modules!/ src/ .env broken? README.md Zoo" {
		t.Fatal(s)
	}
	f, err := files(context.Background(), FilesIn{Name(d)})
	if err != nil || f.Left != 2 || f.Partial || !slices.Contains(f.Files, "src/a.go") || slices.ContainsFunc(f.Files, func(n Name) bool { return strings.HasPrefix(string(n), "node_modules") }) {
		t.Fatalf("%+v %v", f, err)
	}
}

func TestStyle(t *testing.T) {
	d := place(t)
	_ = os.MkdirAll(d+"/a/b", 0o755)
	put(t, d+"/.editorconfig", "root = true\n[*]\nindent_style=space\nindent_size=4\ntrim_trailing_whitespace = true\n[*.{js,ts}]\nindent_size = 2\n[Makefile]\nindent_style = tab\n[lib/**.py]\nindent_size=8\n")
	put(t, d+"/a/.editorconfig", "[*.js]\ninsert_final_newline=true\n")
	s := styleOf(Name(d + "/a/b/x.js"))
	if s == nil || s.IndentWith != "space" || s.IndentSize != 2 || !*s.Trim || !*s.FinalLine {
		t.Fatalf("%+v", s)
	}
	if s := styleOf(Name(d + "/Makefile")); s.IndentWith != "tab" {
		t.Fatalf("%+v", s)
	}
	for _, c := range []struct {
		p, f string
		ok   bool
	}{{"*.py", "a/b.py", true}, {"lib/**.py", "lib/x/y.py", true}, {"/a.txt", "b/a.txt", false}, {"{package.json,.travis.yml}", "package.json", true},
		{"file{1..3}", "file2", true}, {"file{1..3}", "file4", false}, {"[!a]b", "ab", false}, {"[!a]b", "cb", true}, {"a.b", "axb", false}, {"(", "(", true}, {"[", "[", true}, {"{x", "x", false}} {
		if matches(c.p, c.f) != c.ok {
			t.Errorf("%s %s", c.p, c.f)
		}
	}
}

func FuzzText(f *testing.F) {
	f.Add([]byte("a\r\nb\rc\nü\x80"))
	f.Add([]byte("\xff\xfea\x00\x00\xd8"))
	f.Fuzz(func(t *testing.T, b []byte) {
		text, form, _, exact, err := read(b, "", false)
		if err != nil || !exact {
			return
		}
		old, _ := decode(b, form)
		back, err := encode(withEnds(text, form.LineEnds, old), form)
		if err != nil || !bytes.Equal(back, b) {
			t.Fatalf("%q became %q (%+v, %v)", b, back, form, err)
		}
	})
}

func TestErrorsStayFaults(t *testing.T) {
	d, err := safefs.Open(Name(place(t)))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if code(refused(fmt.Errorf("x: %w", errors.Join(fs.ErrPermission)), d, "none", "/none")) != "EDT-02-E2" {
		t.Fatal()
	}
}
