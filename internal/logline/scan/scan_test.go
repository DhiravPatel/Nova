package scan

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/logline"
	"github.com/nova-desktop/nova/internal/logline/fields"
	"github.com/nova-desktop/nova/internal/redact"
)

var t0 = time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

type result struct {
	Part
	sent int
}

func file(t testing.TB, dir, name, text string, mod time.Time) File {
	t.Helper()
	p := filepath.Join(dir, name)
	b := []byte(text)
	if strings.HasSuffix(name, ".gz") {
		var z bytes.Buffer
		w := gzip.NewWriter(&z)
		_, _ = w.Write(b)
		_ = w.Close()
		b = z.Bytes()
	}
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(p, mod, mod)
	return File{Name: name, Size: int64(len(b)), Mod: mod, Open: func() (*os.File, error) { return os.Open(p) }}
}

func search(t testing.TB, q Query, hide *redact.Redactor, files ...File) result {
	t.Helper()
	var out result
	counts := map[int64]Count{}
	s, err := New(q, hide, fields.Reader{}, 3, time.Time{}, func(p Part) error {
		out.sent++
		out.Hits = append(out.Hits, p.Hits...)
		for _, c := range p.Counts {
			x := counts[c.At]
			counts[c.At] = Count{c.At, x.Errors + c.Errors, x.Warns + c.Warns, x.Others + c.Others}
		}
		out.Found += p.Found
		out.Looked += p.Looked
		out.Read += p.Read
		out.All += p.All
		out.Groups = append(out.Groups, p.Groups...)
		out.Skipped = append(out.Skipped, p.Skipped...)
		out.Local = out.Local || p.Local
		if p.Done {
			out.Done, out.Short, out.Fault = true, p.Short, p.Fault
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error)
	go func() { done <- s.End(s.Files(context.Background(), files, nil), "") }()
	if err := <-done; err != nil || !out.Done || out.Fault != nil {
		t.Fatal(err, out.Fault)
	}
	for _, c := range counts {
		out.Counts = append(out.Counts, c)
	}
	return out
}

func lines(from time.Time, n int, every time.Duration, text func(int) string) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "%s %s\n", from.Add(time.Duration(i)*every).Format("2006-01-02T15:04:05.000Z"), text(i))
	}
	return b.String()
}

// The quick way (only around possible hits) and the slow one (every line) have
// to find the same.
func TestLOG03_T01_FindsTheNeedleInAllFiles(t *testing.T) {
	d := t.TempDir()
	text := func(part string) func(int) string {
		return func(i int) string {
			switch {
			case i%1000 == 7:
				return "ERROR Needle " + part + fmt.Sprint(i) + "\n    at pay (/srv/shop/cart.js:12:5)\n    at more (/srv/shop/cart.js:13:5)"
			case i%1000 == 8:
				return "WARN needle low"
			}
			return "INFO request finished in " + fmt.Sprint(i) + " ms with a rather ordinary text behind it"
		}
	}
	const n = 30_000 // several blocks
	files := []File{
		file(t, d, "app.log", lines(t0, n, time.Second, text("new")), t0.Add(n*time.Second)),
		file(t, d, "app.log.1", lines(t0.Add(-n*time.Second), n, time.Second, text("old")), t0),
		file(t, d, "app.log.2.gz", lines(t0.Add(-2*n*time.Second), n, time.Second, text("older")), t0.Add(-n*time.Second)),
		file(t, d, "app.log.3.xz", "x", t0.Add(-2*n*time.Second)),
	}
	quick := search(t, Query{Words: []string{"needle"}, Hits: 1000, Step: int64(time.Hour)}, nil, files...)
	slow := search(t, Query{Expr: "needle", Hits: 1000, Step: int64(time.Hour)}, nil, files...)
	for name, r := range map[string]result{"quick": quick, "slow": slow} {
		if r.Found != 180 || len(r.Hits) != 180 || len(r.Skipped) != 1 {
			t.Errorf("%s: %d found, %d hits, skipped %v", name, r.Found, len(r.Hits), r.Skipped)
		}
		errs := 0
		for _, h := range r.Hits {
			if h.Level == logline.Error {
				errs++
				if strings.Count(h.Text, "\n") != 2 {
					t.Errorf("%s: a trace is not whole: %q", name, h.Text)
				}
			}
			if h.At == 0 || h.Pos == "" {
				t.Errorf("%s: %+v", name, h)
			}
		}
		if errs != 90 {
			t.Errorf("%s: %d errors", name, errs)
		}
		sum := int64(0)
		for _, c := range r.Counts {
			sum += c.Errors + c.Warns + c.Others
		}
		if sum != 180 {
			t.Errorf("%s: the columns have %d", name, sum)
		}
	}
	// LOG-04-T01: a filter for errors also finds a word inside of the trace.
	if r := search(t, Query{Words: []string{"cart.js:13"}, Levels: []string{"error"}}, nil, files...); r.Found != 90 {
		t.Error(r.Found)
	}
	// Only files and blocks that touch the period are read.
	from := t0.Add((n - 1200) * time.Second).UnixNano()
	r := search(t, Query{Words: []string{"needle"}, From: from}, nil, files...)
	if r.Found != 2 || r.Read > 2*block {
		t.Errorf("%d found in %d bytes", r.Found, r.Read)
	}
	r = search(t, Query{Words: []string{"needle"}, From: t0.UnixNano(), To: t0.Add(1200 * time.Second).UnixNano()}, nil, files...)
	if r.Found != 4 {
		t.Error(r.Found)
	}
}

func TestLOG03_T03_FieldsAreEqualForAllPrograms(t *testing.T) {
	d := t.TempDir()
	f := file(t, d, "x.log", `{"time":"2026-12-27T10:00:00Z","statusCode":500,"duration":120,"msg":"a"}
10.0.0.5 - - [27/Dec/2026:10:00:01 +0000] "GET /x HTTP/1.1" 500 5
time=2026-12-27T10:00:02Z status=200 duration=40ms msg=c
`, t0.Add(time.Minute))
	for _, x := range []struct {
		c    Cond
		want int64
	}{{Cond{"status", "=", "500"}, 2}, {Cond{"status_code", "=", "500"}, 2}, {Cond{"status", "=", "5*"}, 2}, {Cond{"status", "]", "500"}, 2}, {Cond{"status", "!", "500"}, 1}, {Cond{"duration", ">", "100"}, 1}, {Cond{"duration", "<", "100"}, 1}, {Cond{"client", "=", "10.0.0.5"}, 1}, {Cond{"nothing", "=", "x"}, 0}} {
		if r := search(t, Query{Fields: []Cond{x.c}}, nil, f); r.Found != x.want {
			t.Errorf("%+v: %d", x.c, r.Found)
		}
	}
}

func TestLOGR2_ASearchTellsNothingAboutSecrets(t *testing.T) {
	d := t.TempDir()
	key := "-----BEGIN PRIVATE KEY-----\n" + strings.Repeat("MIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQC7\n", 30) + "-----END PRIVATE KEY-----\n"
	text := "2026-12-27T10:00:00Z password=correct-horse-77\n2026-12-27T10:00:01Z token is\n  ghp_0123456789abcdefghijABCDEFGHIJ012345\n2026-12-27T10:00:02Z pass\x1b[1mword=battery-staple-9\n" + key + "2026-12-27T10:00:03Z open hunter2hunter2 end\n"
	p := redact.NewPrints()
	p.Add("stored", "hunter2hunter2")
	hide := Hide{Prints: []redact.Prints{*p}, Own: []Own{{"customer", "KD-[0-9]+"}}}.Redactor()
	for _, pad := range []int{0, 40_000} { // in the middle of a block, and at its border
		f := file(t, d, fmt.Sprint("s", pad), strings.Repeat("filler filler filler filler\n", pad)+text, t0)
		for _, w := range []string{"correct-horse", "ghp_0123", "battery-staple", "miievqibad", "hunter2"} {
			if r := search(t, Query{Words: []string{w}}, hide, f); r.Found != 0 || len(r.Hits) != 0 {
				t.Errorf("%q: %d %+v", w, r.Found, r.Hits)
			}
		}
		if r := search(t, Query{Expr: "MIIE|hunter2|ghp_0"}, hide, f); r.Found != 0 {
			t.Errorf("%+v", r.Hits)
		}
		if r := search(t, Query{Words: []string{"open"}}, hide, f); r.Found != 1 || strings.Contains(r.Hits[0].Text, "hunter") {
			t.Errorf("%+v", r.Hits)
		}
	}
	// A reader that sees single entries hides what looks like a line of a key.
	s, _ := New(Query{}, nil, fields.Reader{}, 0, time.Time{}, func(p Part) error {
		for _, h := range p.Hits {
			if strings.Contains(h.Text, "MIIE") {
				t.Error(h.Text)
			}
		}
		return nil
	})
	x := s.Flow()
	x.Alone = true
	x.Feed(logline.Raw{Text: "MIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQC7"})
	x.End()
	_ = s.End(nil, "")
}

func TestLOG01_HostileFilesAreHarmless(t *testing.T) {
	d := t.TempDir()
	long := strings.Repeat("a", 3<<20) + " needle\n"
	f := file(t, d, "long", "2026-12-27T10:00:00Z first needle\n"+long+"2026-12-27T10:00:01Z last needle\n", t0)
	r := search(t, Query{Words: []string{"needle"}}, nil, f)
	for _, h := range r.Hits {
		if len(h.Text) > mostText {
			t.Error(len(h.Text))
		}
	}
	if r.Found < 2 {
		t.Error(r.Found, r.Read, r.Looked)
	}
	f = file(t, d, "zero", strings.Repeat("\x00", 3<<20)+"\n\xff\xfe broken \x1b]0;evil\x07needle\n", t0)
	if r = search(t, Query{Words: []string{"needle"}}, nil, f); r.Found != 1 || strings.ContainsAny(r.Hits[0].Text, "\x1b\x07\x00") || !utf8.ValidString(r.Hits[0].Text) {
		t.Errorf("%d", r.Found)
	}
	at := time.Now()
	f = file(t, d, "slow", strings.Repeat(strings.Repeat("a", 200)+"!\n", 5000), t0)
	search(t, Query{Expr: "(a+)+$"}, nil, f)
	if d := time.Since(at); d > 5*time.Second {
		t.Error("an expression took", d)
	}
	for _, q := range []Query{{Expr: "("}, {Expr: "((a{1000}){1000}){1000}"}, {Words: []string{""}}, {Words: []string{"ABC"}}, {Hits: 5000}, {From: -1}, {Step: 5}, {Fields: []Cond{{"a", "~", "b"}}}} {
		if q.Check() == nil {
			t.Errorf("accepted: %+v", q)
		}
	}
}

func TestLOG01_T02_FilesWithoutAZone(t *testing.T) {
	d := t.TempDir()
	// Written at 10:00 UTC by a program that lives two hours further east.
	f := file(t, d, "east", "2026-12-27 11:59:58 INFO a\n2026-12-27 12:00:00 INFO b\n", t0)
	r := search(t, Query{}, nil, f)
	if r.Local || len(r.Hits) != 2 || r.Hits[0].At != t0.UnixNano() {
		t.Errorf("%+v", r)
	}
	// Nobody can tell: the file was touched later.
	f = file(t, d, "odd", "2026-12-27 12:00:00 INFO b\n", t0.Add(7*time.Minute))
	if r = search(t, Query{}, nil, f); !r.Local {
		t.Error("the missing zone is not reported")
	}
}

func TestLOG03_StopsAndSaysWhere(t *testing.T) {
	d := t.TempDir()
	f := file(t, d, "x", lines(t0, 100_000, time.Second, func(int) string { return "INFO x" + strings.Repeat("y", 50) }), t0.Add(100_000*time.Second))
	r := search(t, Query{Bytes: 2 << 20}, nil, f)
	if r.Short != "bytes" || r.Read < 2<<20 || r.Read > 4<<20 {
		t.Errorf("%q after %d", r.Short, r.Read)
	}
	s, _ := New(Query{}, nil, fields.Reader{}, 0, time.Now().Add(-time.Second), func(p Part) error {
		if p.Done && (p.Short != "time" || p.Back == 0) {
			t.Errorf("%+v", p)
		}
		return nil
	})
	done := make(chan struct{})
	go func() { _ = s.End(s.Files(context.Background(), []File{f}, nil), ""); close(done) }()
	<-done
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s, _ = New(Query{}, nil, fields.Reader{}, 0, time.Time{}, func(Part) error { return nil })
	over := make(chan error)
	go func() { over <- s.Files(ctx, []File{f}, nil) }()
	if err := <-over; err == nil {
		t.Error("it went on")
	}
}

func TestLOG05_T04_ManyErrorsAreCounted(t *testing.T) {
	d := t.TempDir()
	f := file(t, d, "x", lines(t0, 20_000, time.Millisecond, func(i int) string { return fmt.Sprintf("ERROR no card for user %d", i) })+lines(t0, 3, time.Second, func(int) string { return "ERROR disk is full" }), t0.Add(time.Minute))
	r := search(t, Query{Group: true, Levels: []string{"error"}}, nil, f)
	if len(r.Groups) != 2 || r.Groups[0].Count != 20_000 || len(r.Groups[0].Samples) != samples || r.Groups[1].Count != 3 || len(r.Hits) != 0 {
		t.Errorf("%d %+.300v", len(r.Groups), r.Groups)
	}
	if g := r.Groups[0]; g.First != t0.UnixNano() || g.Last != t0.Add(19_999*time.Millisecond).UnixNano() {
		t.Error(g.First, g.Last)
	}
	fine := search(t, Query{Group: true, Fine: []string{r.Groups[0].Key}}, nil, f)
	if len(fine.Groups) != mostGroups {
		t.Error(len(fine.Groups))
	}
}

func TestLOG03_AroundAHit(t *testing.T) {
	d := t.TempDir()
	text := lines(t0, 1000, time.Second, func(i int) string { return fmt.Sprint("line ", i) })
	for _, n := range []string{"a.log", "a.log.1.gz"} {
		f := file(t, d, n, text, t0)
		pos := int64(strings.Index(text, t0.Add(500*time.Second).Format("2006-01-02T15:04:05.000Z")))
		l, err := Around(f, pos, 3, 2, false)
		if err != nil || len(l) != 6 || !strings.HasSuffix(l[0].Text, "line 497") || !strings.HasSuffix(l[5].Text, "line 502") {
			t.Errorf("%s: %v %+v", n, err, l)
		}
		if l, _ = Around(f, 0, 5, 1, false); len(l) != 2 {
			t.Errorf("%s: %+v", n, l)
		}
		if l, _ = Around(f, pos, 0, 0, false); len(l) != 1 || !strings.HasSuffix(l[0].Text, "line 500") {
			t.Errorf("%s: %+v", n, l)
		}
	}
	f := file(t, d, "big", "a\n"+strings.Repeat("x", 2<<20)+"\nb\n", t0)
	if l, _ := Around(f, 2, 0, 0, true); len(l) != 1 || len(l[0].Text) != 2<<20 {
		t.Error(len(l))
	}
}

func TestLOG01_FindsAMoment(t *testing.T) {
	d := t.TempDir()
	text := lines(t0, 50_000, time.Second, func(i int) string { return fmt.Sprint("line ", i) })
	f := file(t, d, "x", text, t0.Add(50_000*time.Second))
	h, _ := f.Open()
	defer h.Close()
	for _, i := range []int{0, 1, 777, 25_000, 49_999} {
		at := t0.Add(time.Duration(i) * time.Second)
		if p := Find(h, f.Size, at.UnixNano(), nil, f.Mod); !strings.HasPrefix(text[p:], at.Format("2006-01-02T15:04:05.000Z")) {
			t.Errorf("%d: %.40q", i, text[p:])
		}
	}
	if p := Find(h, f.Size, t0.Add(time.Hour*999).UnixNano(), nil, f.Mod); p != f.Size {
		t.Error(p, f.Size)
	}
}

func TestLOG07_Siblings(t *testing.T) {
	for n, want := range map[string]bool{"a.log": true, "a.log.1": true, "a.log.2.gz": true, "a.log-20261227": true, "a.log-20261227.gz": true, "a.log.old": true, "a-20261227.log": true, "a-20261227.log.gz": true,
		"b.log": false, "a.log.bak.key": false, "a.logs": false, "a.log.1.2.3": false, "secret-a.log": false, "a-secret.log": false, "a.log..": false} {
		if Belongs(n, "a.log") != want {
			t.Error(n)
		}
	}
}

// LOG-03-T07: one gigabyte in about two seconds on a small server, for words.
func BenchmarkSearch(b *testing.B) {
	d := b.TempDir()
	f := file(b, d, "x", lines(t0, 200_000, time.Millisecond, func(i int) string {
		if i == 1000 {
			return "the needle"
		}
		return "INFO GET /shop/products?id=" + fmt.Sprint(i) + " 200 took 12 ms for client 10.0.0.5 with agent Mozilla/5.0"
	}), t0)
	for name, q := range map[string]Query{"word": {Words: []string{"needle"}, Step: int64(time.Minute)}, "errors": {Levels: []string{"error"}, Step: int64(time.Minute)}, "all": {Step: int64(time.Minute)}, "pattern": {Expr: "need+le"}} {
		b.Run(name, func(b *testing.B) {
			b.SetBytes(f.Size)
			for b.Loop() {
				search(b, q, nil, f)
			}
		})
	}
}
