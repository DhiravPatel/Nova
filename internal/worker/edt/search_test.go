package edt

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
)

func tree4(t testing.TB, files map[string]string) string {
	t.Helper()
	d := place(t)
	for p, s := range files {
		_ = os.MkdirAll(filepath.Dir(filepath.Join(d, p)), 0o755)
		put(t, filepath.Join(d, p), s)
	}
	return d
}

func run(t testing.TB, in SearchIn) (files map[Name]HitFile, done SearchDone) {
	t.Helper()
	files = map[Name]HitFile{}
	err := searchIn(t.Context(), in, func(v any) error {
		m := v.(map[string]any)
		if l, ok := m["files"].([]HitFile); ok {
			for _, f := range l {
				files[f.Path] = f
			}
		}
		if d, ok := m["done"].(SearchDone); ok {
			done = d
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files, done
}

func chosen(files map[Name]HitFile) (out []Chosen) {
	for _, f := range files {
		out = append(out, Chosen{Path: f.Path, Version: f.Version, Hits: len(f.Hits)})
	}
	return out
}

func TestEDT04_T01_SearchReplaceAndBack(t *testing.T) {
	was := map[string]string{
		"a.ts":                 "const Port = 1\r\n  x(port, port)\r\n",
		"src/b.ts":             "port\nsupport\nPORT 😀 port",
		"src/old.txt":          "caf\xe9 port\n",
		"node_modules/x/i.js":  "port",
		"bin":                  "port\x00\x01\x02",
		"src/deep/er/still.md": "nothing",
	}
	d := tree4(t, was)
	files, done := run(t, SearchIn{Path: Name(d), Pattern: Pattern{Text: "port"}})
	if len(files) != 3 || done.Hits != 8 || done.Files != 3 || done.Left != 1 || done.Searched != 5 {
		t.Fatalf("%+v %+v", files, done)
	}
	if h := files["a.ts"].Hits[2]; h.Line != 2 || h.Col != 10 || h.Len != 4 || h.Text != "x(port, port)" || h.At != 8 {
		t.Fatalf("%+v", h)
	}
	if h := files["src/b.ts"].Hits[3]; h.Line != 3 || h.Col != 8 {
		t.Fatalf("columns count like the browser: %+v", h)
	}
	if files, _ = run(t, SearchIn{Path: Name(d), Pattern: Pattern{Text: "port", Case: true, Word: true}}); len(files["a.ts"].Hits) != 2 || len(files["src/b.ts"].Hits) != 2 {
		t.Fatalf("%+v", files)
	}
	c := chosen(files)
	for i := range c {
		if c[i].Path == "a.ts" {
			c[i].Skip = []int{0}
		}
	}
	in := ReplaceIn{Path: Name(d), Pattern: Pattern{Text: "port", Case: true, Word: true}, With: "gate$1", Files: c}
	out, err := replace(t.Context(), in)
	if err != nil || len(out.Files) != 3 || out.Hits != 4 || len(out.Kept) != 0 || out.Point == "" {
		t.Fatalf("%+v %v", out, err)
	}
	for p, w := range map[string]string{"a.ts": "const Port = 1\r\n  x(port, gate$1)\r\n", "src/b.ts": "gate$1\nsupport\nPORT 😀 gate$1", "src/old.txt": "caf\xe9 gate$1\n"} {
		if s := get(t, Name(filepath.Join(d, p))); s != w {
			t.Errorf("%s: %q", p, s)
		}
	}
	l, _ := points(PointsIn{Path: Name(d)})
	if len(l.Points) != 1 || len(l.Points[0].Files) != 3 {
		t.Fatalf("%+v", l)
	}
	put(t, filepath.Join(d, "src/b.ts"), "somebody else")
	out, err = back(t.Context(), PointIn{Path: Name(d), ID: out.Point})
	if err != nil || len(out.Files) != 2 || len(out.Kept) != 1 || out.Kept[0] != (Kept{"src/b.ts", "changed"}) {
		t.Fatalf("%+v %v", out, err)
	}
	if get(t, Name(filepath.Join(d, "a.ts"))) != was["a.ts"] || get(t, Name(filepath.Join(d, "src/old.txt"))) != was["src/old.txt"] {
		t.Fatal("not as before")
	}
}

func TestEDT04_Expressions(t *testing.T) {
	d := tree4(t, map[string]string{"a": "get(user, 7)\r\nget(a,b)\r\n"})
	p := Pattern{Text: `get\((\w+),\s*(\w+)\)`, Regex: true, Case: true}
	files, _ := run(t, SearchIn{Path: Name(d), Pattern: p})
	if g := files["a"].Hits[0].Groups; !slices.Equal(g, []string{"get(user, 7)", "user", "7"}) {
		t.Fatal(g)
	}
	out, err := replace(t.Context(), ReplaceIn{Path: Name(d), Pattern: p, With: `$1.$2\n$$ $& $9 \\`, Files: chosen(files)})
	if err != nil || get(t, Name(d+"/a")) != "user.7\r\n$ get(user, 7) $9 \\\r\na.b\r\n$ get(a,b) $9 \\\r\n" {
		t.Fatalf("%+v %v %q", out, err, get(t, Name(d+"/a")))
	}
}

func TestEDT04_T02_ChangedMeanwhile(t *testing.T) {
	d := tree4(t, map[string]string{"a": "x", "b": "x", "c": "x", "gone": "x"})
	files, _ := run(t, SearchIn{Path: Name(d), Pattern: Pattern{Text: "x"}})
	put(t, d+"/a", "x and more")
	put(t, d+"/b", "x and more")
	_ = os.Remove(d + "/gone")
	out, err := replace(t.Context(), ReplaceIn{Path: Name(d), Pattern: Pattern{Text: "x"}, With: "y", Files: chosen(files)})
	if err != nil || len(out.Files) != 1 || len(out.Kept) != 3 || get(t, Name(d+"/a")) != "x and more" || get(t, Name(d+"/c")) != "y" {
		t.Fatalf("%+v %v", out, err)
	}
}

func TestEDT04_T03_NamesThePlace(t *testing.T) {
	for p, at := range map[string]int{"ä(b": 1, "(a)(b": 3, "a[bc": 1, `\((a`: 2, "a)": 1, "*a": 0, `a\`: 1, `(a)\1`: 3, "x(?=a)": 1, "[z-a]": 1, "(?<!a)": 0} {
		_, err := compile(Pattern{Text: p, Regex: true})
		f := fault.From(err)
		if f == nil || f.Code != "EDT-04-E2" || f.Data["at"] != at {
			t.Errorf("%s: %+v", p, f)
		}
	}
	_, err := compile(Pattern{Text: "(a", Regex: true})
	if fault.From(err).Message != "This pattern is not complete: a bracket is not closed." {
		t.Error(err)
	}
}

func TestEDT04_T04_SlowPattern(t *testing.T) {
	old := perFile
	perFile = time.Millisecond
	defer func() { perFile = old }()
	d := tree4(t, map[string]string{"slow": strings.Repeat(strings.Repeat("ab", 2000)+"\n", 200), "ok": "abcd"})
	files, done := run(t, SearchIn{Path: Name(d), Pattern: Pattern{Text: `(a.{1,300}){3}d`, Regex: true}})
	if !slices.Equal(done.Slow, []Name{"slow"}) || len(files) != 0 {
		t.Fatalf("%+v %v", done, files)
	}
}

func TestEDT04_T05_Protected(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root may write everything")
	}
	d := tree4(t, map[string]string{"a": "x"})
	_ = os.Chmod(d+"/a", 0o444)
	files, _ := run(t, SearchIn{Path: Name(d), Pattern: Pattern{Text: "x"}})
	if !files["a"].Protected {
		t.Fatal(files)
	}
	out, err := replace(t.Context(), ReplaceIn{Path: Name(d), Pattern: Pattern{Text: "x"}, With: "y", Files: chosen(files)})
	if err != nil || len(out.Files) != 0 || out.Kept[0].Why != "protected" || get(t, Name(d+"/a")) != "x" {
		t.Fatalf("%+v %v", out, err)
	}
}

func TestEDT04_T06_Unfitting(t *testing.T) {
	d := tree4(t, map[string]string{"a": "x"})
	none := func(any) error { return nil }
	for _, in := range []SearchIn{{Pattern: Pattern{Text: ""}}, {Pattern: Pattern{Text: "a\nb"}}, {Pattern: Pattern{Text: "a"}, Only: []string{"../x"}}, {Pattern: Pattern{Text: "a"}, Without: []string{"[a"}, Only: make([]string, 51)}} {
		in.Path = Name(d)
		if searchIn(t.Context(), in, none) == nil {
			t.Errorf("%+v", in)
		}
	}
	for _, p := range []Name{"../a", "/etc/passwd", "", "a/../../b", "b\x00"} {
		if _, err := replace(t.Context(), ReplaceIn{Path: Name(d), Pattern: Pattern{Text: "x"}, Files: []Chosen{{Path: p, Hits: 1}}}); err == nil {
			t.Errorf("%q", p)
		}
		if _, err := apply(t.Context(), ApplyIn{Path: Name(d), Files: []EditFile{{Path: p}}}); err == nil {
			t.Errorf("%q", p)
		}
	}
	for _, id := range []string{"", "..", "20260101-000000-00000000/../..", "x"} {
		if _, err := back(t.Context(), PointIn{Path: Name(d), ID: id}); err == nil {
			t.Errorf("%q", id)
		}
	}
}

func TestEDT04_Where(t *testing.T) {
	d := tree4(t, map[string]string{"src/a.ts": "x", "src/b.css": "x", "lib/src/c.ts": "x", "docs/d.md": "x", ".env": "x", "node_modules/e.ts": "x"})
	for _, c := range []struct {
		only, without string
		deps          bool
		want          string
	}{
		{"*.ts", "", false, "lib/src/c.ts src/a.ts"}, {".ts", "", false, "lib/src/c.ts src/a.ts"}, {"src", "", false, "lib/src/c.ts src/a.ts src/b.css"},
		{"./src/**", "", false, "src/a.ts src/b.css"}, {"", "src", false, ".env docs/d.md"}, {"*.{ts,md}", "lib", true, "docs/d.md node_modules/e.ts src/a.ts"},
		{"/src/", "", false, "src/a.ts src/b.css"},
	} {
		files, _ := run(t, SearchIn{Path: Name(d), Pattern: Pattern{Text: "x"}, Only: []string{c.only}, Without: []string{c.without}, Deps: c.deps})
		got := []string{}
		for p := range files {
			got = append(got, string(p))
		}
		slices.Sort(got)
		if strings.Join(got, " ") != c.want {
			t.Errorf("%q %q: %v", c.only, c.without, got)
		}
	}
}

func TestEDT04_Limits(t *testing.T) {
	d := tree4(t, map[string]string{"many": strings.Repeat("x\n", 1500), "long": strings.Repeat("é", 5000) + "x" + strings.Repeat("é", 5000)})
	files, done := run(t, SearchIn{Path: Name(d), Pattern: Pattern{Text: "x"}})
	if f := files["many"]; len(f.Hits) != hitsInFile || !f.More || done.Hits != hitsInFile+1 {
		t.Fatal(len(f.Hits), done)
	}
	if h := files["long"].Hits[0]; h.Col != 5000 || len(h.Text) > 600 || []rune(h.Text)[h.At] != 'x' {
		t.Fatalf("%+v", h)
	}
	for i := range 12 {
		put(t, fmt.Sprintf("%s/m%d", d, i), strings.Repeat("x\n", 1000))
	}
	if files, done = run(t, SearchIn{Path: Name(d), Pattern: Pattern{Text: "x"}}); !done.Partial || done.Hits != hitsMax {
		t.Fatal(done)
	}
}

func TestEDT06_ApplyEdits(t *testing.T) {
	d := tree4(t, map[string]string{"a": "😀 foo\r\nfoo\r\n"})
	v := version([]byte(get(t, Name(d+"/a"))))
	in := ApplyIn{Path: Name(d), Title: "foo", Files: []EditFile{{"a", v, []Edit{{1, 0, 1, 3, "bar\nbaz"}, {0, 3, 0, 6, "bar"}}}}}
	if out, err := apply(t.Context(), in); err != nil || get(t, Name(d+"/a")) != "😀 bar\r\nbar\r\nbaz\r\n" {
		t.Fatalf("%+v %v %q", out, err, get(t, Name(d+"/a")))
	}
	for _, e := range [][]Edit{{{0, 1, 0, 2, ""}}, {{9, 0, 9, 1, ""}}, {{0, 0, 0, 3, ""}, {0, 2, 0, 4, ""}}, {{0, 3, 0, 2, ""}}, {{-1, 0, 0, 0, ""}}} {
		in.Files[0].Edits, in.Files[0].Version = e, version([]byte(get(t, Name(d+"/a"))))
		if out, _ := apply(t.Context(), in); len(out.Files) != 0 || len(out.Kept) != 1 {
			t.Errorf("%+v %+v", e, out)
		}
	}
}

func TestEDT05_Symbols(t *testing.T) {
	d := tree4(t, map[string]string{
		"main.go":   "package x\n\nfunc (s *Server) Listen(a int) error {\n\tif x(1) {\n}\ntype Server struct {\n",
		"web/a.tsx": "export const Button = ({a}: P) => {\n  return foo(1)\n}\nexport interface Props {\nclass A {\n  async load(x) {\n  if (a) {\n  }\nconst inner = 1\n",
		"b.py":      "class Dog:\n    async def bark(self):\n        if x == 1:\n",
		"c.sql":     "CREATE TABLE IF NOT EXISTS `users` (\n", "Makefile": "build: a\n\tgo\nX := 1\n", "r.md": "# Title\n```\n# no\n```\n## Next ##\n",
		"node_modules/dep/index.js": "export function farAway(a) {\n}",
		"two/a.go":                  "func Listen() {}\n",
	})
	names := func(q string) string {
		out, err := symbols(t.Context(), SymbolsIn{Path: Name(d), Query: q})
		if err != nil || out.Building {
			t.Fatal(err, out)
		}
		l := []string{}
		for _, s := range out.Symbols {
			l = append(l, s.Name)
		}
		return strings.Join(l, " ")
	}
	all := strings.Fields(names(""))
	slices.Sort(all)
	if s := strings.Join(all, " "); s != "A Button Dog Listen Listen Next Props Server Title bark build inner load users" {
		t.Error(s)
	}
	if s := names("btn"); s != "Button" {
		t.Error(s)
	}
	o, err := define(t.Context(), DefineIn{Path: Name(d), Name: "Listen", From: "two/b.go"})
	if err != nil || len(o.Symbols) != 2 || o.Symbols[0].Path != "two/a.go" || o.Symbols[1].Line != 3 || o.Symbols[1].Col != 17 || !strings.HasPrefix(o.Symbols[1].Text, "func (s *Server)") {
		t.Fatalf("%+v %v", o, err)
	}
	o, err = define(t.Context(), DefineIn{Path: Name(d), Name: "farAway", From: "web/a.tsx"})
	if err != nil || len(o.Symbols) != 1 || !o.Symbols[0].Dep {
		t.Fatalf("%+v %v", o, err)
	}
	// A change is found.
	put(t, d+"/b.py", "def meow():\n")
	x := indexOf(Name(d))
	x.mu.Lock()
	x.checked = time.Time{}
	x.mu.Unlock()
	for end := time.Now().Add(5 * time.Second); names("meow") != "meow" || names("Dog") != ""; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the change was not found")
		}
	}
	if o, err := outline(OutlineIn{Path: "x.py", Text: "def a():\n"}); err != nil || o.Symbols[0].Name != "a" {
		t.Fatal(o, err)
	}
}

func TestEDT04_ListsAreNeverNull(t *testing.T) {
	d := place(t)
	p, _ := points(PointsIn{Path: Name(d)})
	r, _ := replace(t.Context(), ReplaceIn{Path: Name(d), Pattern: Pattern{Text: "x"}})
	s, _ := symbols(t.Context(), SymbolsIn{Path: Name(d)})
	for _, v := range []any{p, r, s, SearchDone{Slow: []Name{}}} {
		if b, _ := json.Marshal(v); strings.Contains(string(b), "null") {
			t.Errorf("%s", b)
		}
	}
}

// The target is half a second for 50,000 files.
func TestEDT04_T08_FirstResults(t *testing.T) {
	if testing.Short() {
		t.Skip()
	}
	d := place(t)
	n := 5000
	for i := range n {
		dir := fmt.Sprintf("%s/p%d/q%d", d, i/500, i/50%10)
		if i%50 == 0 {
			_ = os.MkdirAll(dir, 0o755)
		}
		if err := os.WriteFile(fmt.Sprintf("%s/f%d.ts", dir, i), []byte("const a = 1\nlet needle = a\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Now()
	first := time.Duration(0)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_ = searchIn(ctx, SearchIn{Path: Name(d), Pattern: Pattern{Text: "needle"}}, func(any) error {
		if first == 0 {
			first = time.Since(at)
		}
		return nil
	})
	t.Log("first results after", first, "all of", n, "files after", time.Since(at))
	if first > 2*time.Second {
		t.Error("too slow")
	}
}
