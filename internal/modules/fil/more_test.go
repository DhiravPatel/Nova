package fil

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha1" //nolint:gosec // the format asks for it
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"golang.org/x/text/encoding/charmap"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
)

// drain reads a stream of one kind of message to its end.
func drain[T any](t *testing.T, c *rpc.Call) (out []T, err error) {
	t.Helper()
	defer c.Close()
	for {
		f, err := c.Recv()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return out, err
		}
		var v T
		if err := json.Unmarshal(f.Message, &v); err != nil {
			t.Fatal(err)
		}
		out = append(out, v)
	}
}

func (b *bed) search(in M) (map[string]filapi.SearchHit, filapi.SearchEnd) {
	b.t.Helper()
	l, err := drain[filapi.SearchMessage](b.t, b.dev.Stream("files.search", in))
	if err != nil {
		b.t.Fatal(err)
	}
	hits := map[string]filapi.SearchHit{}
	var end *filapi.SearchEnd
	for _, m := range l {
		for _, h := range m.Hits {
			hits[strings.TrimPrefix(string(h.Path), b.d+"/")] = h
		}
		if m.End != nil {
			end = m.End
		}
	}
	if end == nil {
		b.t.Fatal("the search did not say where it looked")
	}
	return hits, *end
}

func needs(t *testing.T, err error, code string) *fault.Fault {
	t.Helper()
	f := fault.From(err)
	if err == nil || f.Code != code {
		t.Fatalf("got %v, expected %s", err, code)
	}
	return f
}

func (b *bed) failed(action string, in any, code string) core.JobInfo {
	b.t.Helper()
	var j core.JobInfo
	b.dev.Do(action, in, "", &j)
	j = b.WaitJob(j.ID)
	if j.Error == nil || j.Error.Code != code {
		b.t.Fatalf("%s ended with %+v, expected %s", action, j.Error, code)
	}
	return j
}

func (b *bed) finished(action string, in any) core.JobInfo {
	b.t.Helper()
	j := b.job(action, in, "")
	if j.State != "succeeded" {
		b.t.Fatalf("%s ended as %s: %+v", action, j.State, j.Error)
	}
	return j
}

func (b *bed) eventually(what string, ok func() bool) {
	b.t.Helper()
	for range 250 {
		if ok() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	b.t.Fatalf("%s did not arrive", what)
}

func TestFIL10_T01_NamesAndContents(t *testing.T) {
	b := start(t)
	b.put("shop/config.js", "// first\nconst port = 1\nexport const Listen = 'ü 8080'\n// last\n")
	b.put("shop/listen.txt", "nothing")
	b.put("shop/other.txt", "nothing")
	hits, end := b.search(M{"path": b.d, "text": "listen", "inside": true})
	h := hits["shop/config.js"]
	if len(h.Lines) != 1 || h.Lines[0].Line != 3 || h.Lines[0].Col != 14 || h.Lines[0].Before != "const port = 1" || h.Lines[0].After != "// last" {
		t.Errorf("lines %+v", h.Lines)
	}
	if l := h.Lines; len(l) == 1 && l[0].Text[l[0].From:l[0].To] != "Listen" {
		t.Errorf("marked %q", l[0].Text[l[0].From:l[0].To])
	}
	if !hits["shop/listen.txt"].Name || len(hits) != 2 || end.Files < 3 {
		t.Errorf("%d hits, %+v", len(hits), end)
	}
	if hits, _ = b.search(M{"path": b.d, "text": "listen", "inside": true, "matchCase": true}); len(hits) != 1 {
		t.Errorf("with capitals %v", hits)
	}
	if hits, _ = b.search(M{"path": b.d, "text": "o*.t?t", "pattern": true}); len(hits) != 1 || hits["shop/other.txt"].Path == "" {
		t.Errorf("pattern in names %v", hits)
	}
	if hits, _ = b.search(M{"path": b.d, "text": `port\s*=\s*\d`, "pattern": true, "inside": true}); len(hits) != 1 {
		t.Errorf("pattern in contents %v", hits)
	}
}

func TestFIL10_Filters(t *testing.T) {
	b := start(t)
	b.put("small.log", "x")
	b.put("big.log", strings.Repeat("x", 5000))
	old := b.put("old.txt", "x")
	long := time.Now().AddDate(0, -2, 0)
	if err := os.Chtimes(old, long, long); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		in   M
		want string
	}{
		{M{"kinds": []string{"log"}, "minSize": 1000}, "big.log"},
		{M{"kinds": []string{"log"}, "maxSize": 1000}, "small.log"},
		{M{"kinds": []string{"document"}, "until": time.Now().AddDate(0, -1, 0)}, "old.txt"},
	} {
		c.in["path"] = b.d
		if hits, _ := b.search(c.in); len(hits) != 1 || hits[c.want].Path == "" {
			t.Errorf("%v: %v", c.in, hits)
		}
	}
	me, _ := user.Current()
	if hits, _ := b.search(M{"path": b.d, "owner": me.Username, "text": "log"}); len(hits) != 2 {
		t.Errorf("owner: %v", hits)
	}
}

// T03, T05 and what is left out.
func TestFIL10_T03_SaysWhereItDidNotLook(t *testing.T) {
	b := start(t)
	b.put("package.json", "{}")
	b.put("node_modules/a/needle.js", "needle")
	b.put("dist/needle.js", "needle")
	b.put(".git/needle", "needle")
	b.put("data.bin", "\x00\x01needle\x00")
	b.put("closed/needle.txt", "needle")
	if os.Getuid() != 0 {
		if err := os.Chmod(b.d+"/closed", 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(b.d+"/closed", 0o700) })
	}
	hits, end := b.search(M{"path": b.d, "text": "needle", "inside": true})
	if os.Getuid() != 0 && (len(hits) != 1 || !hits["data.bin"].Binary || len(hits["data.bin"].Lines) != 0) {
		t.Errorf("hits %+v", hits)
	}
	for why, n := range map[string]int{"dependencies": 1, "builds": 1, "versions": 1} {
		if end.Counts[why] != n {
			t.Errorf("%s: %d skipped, expected %d", why, end.Counts[why], n)
		}
	}
	if os.Getuid() != 0 && (end.Counts["access"] != 1 || !slices.ContainsFunc(end.Skipped, func(s filapi.Skipped) bool { return s.Why == "access" && string(s.Path) == b.d+"/closed" })) {
		t.Errorf("skipped %+v", end)
	}
	if hits, _ = b.search(M{"path": b.d, "text": "needle", "include": []string{"dependencies", "builds", "versions"}}); len(hits) < 3 {
		t.Errorf("with everything: %v", hits)
	}
}

func TestFIL10_SecretsStayCovered(t *testing.T) {
	b := start(t)
	key := b.Plant("password in a file")
	b.put(".env", "DB_PASSWORD="+key+"\n")
	hits, _ := b.search(M{"path": b.d, "text": key, "inside": true})
	if len(hits) != 0 {
		t.Errorf("the value can be guessed by searching: %v", hits)
	}
	hits, _ = b.search(M{"path": b.d, "text": "db_pass", "inside": true})
	if h := hits[".env"]; !h.Secret || len(h.Lines) != 1 || strings.Contains(h.Lines[0].Text, key) {
		t.Errorf("hit %+v", hits)
	}
	b.NoLeaks()
}

func TestFIL10_T06_T07_Refused(t *testing.T) {
	b := start(t)
	for _, in := range []M{
		{"path": b.d}, {"path": b.d, "text": "(", "pattern": true, "inside": true}, {"path": b.d, "text": "x", "kinds": []string{"cats"}},
		{"path": b.d, "text": "x", "include": []string{"everything"}}, {"path": b.d, "text": "x", "minSize": 2, "maxSize": 1}, {"path": b.d, "text": "x", "owner": "no-such-person"},
		{"path": b.d, "text": "a\nb", "inside": true},
	} {
		if _, err := drain[filapi.SearchMessage](t, b.dev.Stream("files.search", in)); fault.From(err).Code != "INVALID" {
			t.Errorf("%v: %v", in, err)
		}
	}
	_, err := drain[filapi.SearchMessage](t, b.As("Guest").Stream("files.search", M{"path": b.d, "text": "x"}))
	needs(t, err, "NO-PERMISSION")
}

// A search can be stopped: the worker ends when nobody listens.
func TestFIL10_T02_Stops(t *testing.T) {
	b := start(t)
	for i := range 40 {
		for j := range 50 {
			b.put(fmt.Sprintf("d%d/f%d", i, j), "needle")
		}
	}
	c := b.dev.Stream("files.search", M{"path": b.d, "text": "needle", "inside": true})
	message[filapi.SearchMessage](t, c)
	c.Close()
	if hits, _ := b.search(M{"path": b.d, "text": "f1", "matchCase": true}); len(hits) < 40 {
		t.Errorf("the next search found %d", len(hits))
	}
}

// T08, T09: the index behind the global search.
func TestFIL10_T09_GlobalSearch(t *testing.T) {
	b := start(t)
	b.put("letters/Invoice March.pdf", "")
	b.put("node_modules/invoice/invoice.js", "")
	find := func(text string) (out []dsk.Found) {
		t.Helper()
		for range 200 {
			c, err := b.ForPerson(t.Context(), "Developer", "files.search", "FIL-10")
			if err != nil {
				t.Fatal(err)
			}
			l, err := b.m.find(c, dsk.Query{Text: text, Limit: 20})
			if err != nil {
				t.Fatal(err)
			}
			if len(l) > 0 {
				return l
			}
			time.Sleep(20 * time.Millisecond)
		}
		return nil
	}
	l := find("invoice")
	if len(l) != 1 || l[0].Name != "Invoice March.pdf" || l[0].Kind != "file" || l[0].Place != b.d+"/letters" {
		t.Fatalf("found %+v", l)
	}
	if l := find("letters"); len(l) != 1 || l[0].Kind != "folder" {
		t.Errorf("found %+v", l)
	}
	if err := os.Remove(b.d + "/letters/Invoice March.pdf"); err != nil {
		t.Fatal(err)
	}
	c, _ := b.ForPerson(t.Context(), "Developer", "files.search", "FIL-10")
	if l, _ := b.m.find(c, dsk.Query{Text: "invoice", Limit: 20}); len(l) != 0 {
		t.Errorf("a removed file is still offered: %+v", l)
	}
}

// FIL-11.

func mode(t *testing.T, p string) string {
	t.Helper()
	st, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%03o", st.Mode().Perm())
}

func TestFIL11_T01_T09_ChangeATreeAndBack(t *testing.T) {
	state, home := t.TempDir(), t.TempDir()
	b := startIn(t, state, home)
	f, run := b.put("site/a/index.html", "x"), b.put("site/run.sh", "x")
	d := b.d + "/site"
	for p, m := range map[string]os.FileMode{d: 0o700, d + "/a": 0o711, f: 0o600, run: 0o750} {
		if err := os.Chmod(p, m); err != nil {
			t.Fatal(err)
		}
	}
	in := M{"paths": []string{d}, "inside": true, "file": M{"mode": "0040", "mask": "0070"}, "folder": M{"mode": "0050", "mask": "0070"}}
	var plan filapi.RightsPlan
	b.dev.Do("files.rights.plan", in, "", &plan)
	if plan.Files != 2 || plan.Folders != 2 || plan.Foreign != 0 {
		t.Errorf("plan %+v", plan)
	}
	out := result[rightsDone](t, b.finished("files.rights", in))
	if out.Changed != 4 || out.Before != "" && !strings.Contains(out.Before, "0700") || mode(t, d) != "750" || mode(t, f) != "640" || mode(t, run) != "740" || mode(t, d+"/a") != "751" {
		t.Errorf("%+v %s %s %s", out, mode(t, d), mode(t, f), mode(t, run))
	}
	var h []rightsEntry
	b.dev.Do("files.rights.history", nil, "", &h)
	if len(h) != 1 || h[0].Count != 4 || string(h[0].Paths[0]) != d {
		t.Errorf("history %+v", h)
	}
	// The way back also works after a restart (T09).
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	b = startIn(t, state, home)
	b.finished("files.rights.back", M{"id": out.Back})
	if mode(t, d) != "700" || mode(t, f) != "600" || mode(t, run) != "750" || mode(t, d+"/a") != "711" {
		t.Errorf("after the way back: %s %s %s %s", mode(t, d), mode(t, f), mode(t, run), mode(t, d+"/a"))
	}
	b.dev.Refused("files.rights.back", M{"id": out.Back}, "", "FIL-UNDONE")
}

func TestFIL11_T10_RecordAndEvent(t *testing.T) {
	b := start(t)
	p := b.put("a", "x")
	got := make(chan core.Event, 4)
	b.On("file.permissions-changed", func(_ context.Context, e core.Event) { got <- e })
	b.finished("files.rights", M{"paths": []string{p}, "file": M{"mode": "0", "mask": "0044"}})
	select {
	case e := <-got:
		if e.Data["before"] == e.Data["after"] || fmt.Sprint(e.Data["count"]) != "1" {
			t.Errorf("event %+v", e.Data)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no event")
	}
	if b.audit("files.rights", "done") < 1 {
		t.Error("no record")
	}
	b.As("Operator").Refused("files.rights", M{"paths": []string{p}, "file": M{"mode": "0", "mask": "0044"}}, "", "NO-PERMISSION")
	if b.audit("files.rights", "refused") != 1 {
		t.Error("the refusal has no record")
	}
}

func TestFIL11_T02_T04_T06_Refusals(t *testing.T) {
	b := start(t)
	p := b.put("a", "x")
	key := b.put(".ssh/id_ed25519", "-----BEGIN OPENSSH PRIVATE KEY-----\nx\n")
	if err := os.Chmod(key, 0o600); err != nil {
		t.Fatal(err)
	}
	open := M{"paths": []string{p}, "file": M{"mode": "0666", "mask": "0777"}}
	b.failed("files.rights", open, "FIL-11-E1")
	if mode(t, p) != "644" {
		t.Error("changed in spite of the refusal")
	}
	open["everybody"] = true
	b.finished("files.rights", open)
	if mode(t, p) != "666" {
		t.Error("the confirmed wish was not done")
	}
	b.failed("files.rights", M{"paths": []string{key}, "file": M{"mode": "0040", "mask": "0040"}}, "FIL-KEY")
	if mode(t, key) != "600" {
		t.Error("the key was opened")
	}
	for _, in := range []M{
		{"paths": []string{p}}, {"paths": []string{p}, "owner": "no-such-person"}, {"paths": []string{p}, "group": "no-such-group"},
		{"paths": []string{p}, "file": M{"mode": "4755", "mask": "7777"}}, {"paths": []string{p}, "file": M{"mode": "rwx", "mask": "0777"}}, {"paths": []string{p}, "file": M{"mode": "0700", "mask": "0070"}},
	} {
		b.failed("files.rights", in, "INVALID")
	}
	b.failed("files.rights", M{"paths": []string{"/"}, "inside": true, "file": M{"mode": "0600", "mask": "0777"}}, "FIL-PROTECTED")
	// Raised rights are another permission and ask for the identity.
	b.dev.Refused("files.rights.raised", open, "a", "NO-PERMISSION")
	admin := b.As("Administrator")
	admin.Refused("files.rights.raised", open, "", "CONFIRM")
	admin.Refused("files.rights.raised", open, "a", "IDENTITY")
}

// FIL-12.

type thing struct {
	name, text, link string
	mode             int64
	kind             byte
}

func tarOf(l ...thing) []byte {
	var out bytes.Buffer
	w := tar.NewWriter(&out)
	for _, x := range l {
		h := &tar.Header{Name: x.name, Size: int64(len(x.text)), Mode: x.mode, Typeflag: x.kind, Linkname: x.link, Format: tar.FormatPAX}
		if h.Mode == 0 {
			h.Mode = 0o644
		}
		if err := w.WriteHeader(h); err != nil {
			panic(err)
		}
		_, _ = io.WriteString(w, x.text)
	}
	w.Close()
	return out.Bytes()
}

func zipOf(l ...thing) []byte {
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	for _, x := range l {
		h := &zip.FileHeader{Name: x.name, Method: zip.Deflate}
		h.SetMode(0o644)
		if x.link != "" {
			h.SetMode(os.ModeSymlink | 0o777)
			x.text = x.link
		}
		f, err := w.CreateHeader(h)
		if err != nil {
			panic(err)
		}
		_, _ = io.WriteString(f, x.text)
	}
	w.Close()
	return out.Bytes()
}

func (b *bed) look(path string, more ...any) filapi.ArchiveLook {
	b.t.Helper()
	in := M{"path": path}
	for i := 0; i < len(more); i += 2 {
		in[more[i].(string)] = more[i+1]
	}
	var l filapi.ArchiveLook
	b.dev.Do("files.archive.look", in, "", &l)
	return l
}

func TestFIL12_T01_T10_EveryFormatAndBack(t *testing.T) {
	for _, format := range []string{"", "tar.gz", "tar.zst"} {
		t.Run("format "+format, func(t *testing.T) {
			b := start(t)
			b.put("shop/a.txt", "one")
			b.put("shop/sub/ü b.txt", "two")
			b.put("shop/node_modules/x/x.js", "x")
			b.put("shop/package.json", "{}")
			if err := os.Chmod(b.put("shop/run.sh", "#!"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("a.txt", b.d+"/shop/link"); err != nil {
				t.Fatal(err)
			}
			c := result[compressed](t, b.finished("files.compress", M{"paths": []string{b.d + "/shop"}, "to": b.d, "name": "shop", "format": format, "leaveOut": []string{"dependencies"}}))
			if want := b.d + "/shop." + map[string]string{"": "zip"}[format] + format; string(c.Path) != want || c.Size == 0 {
				t.Fatalf("archive %+v, expected %s", c, want)
			}
			l := b.look(string(c.Path))
			if l.Suspicious || l.Password || l.Files != 5 || l.Folder != "shop" {
				t.Errorf("look %+v", l)
			}
			x := result[extracted](t, b.finished("files.extract", M{"path": c.Path, "to": b.d}))
			n := filepath.Base(string(x.Target))
			if n == "shop" || b.get(n+"/a.txt") != "one" || b.get(n+"/sub/ü b.txt") != "two" || b.get(n+"/link") != "one" || mode(t, b.d+"/"+n+"/run.sh") != "755" {
				t.Errorf("extracted to %q: %v", n, b.names(n))
			}
			if slices.Contains(b.names(n), "node_modules") {
				t.Error("dependencies are in the archive")
			}
			b.undo(x.undone.Undo)
			b.undo(c.undone.Undo)
			if l := b.names("."); len(l) != 1 || l[0] != "shop" {
				t.Errorf("after the way back: %v", l)
			}
			if b.audit("files.extract", "done") < 1 || b.audit("files.compress", "done") < 1 {
				t.Error("no records")
			}
		})
	}
}

// T04: names that lead out, links that later entries follow, special files.
func TestFIL12_T04_NothingGetsOut(t *testing.T) {
	out := t.TempDir()
	evil := []thing{
		{name: "ok/good.txt", text: "good", kind: tar.TypeReg},
		{name: "../escape1", text: "bad", kind: tar.TypeReg},
		{name: "ok/../../escape2", text: "bad", kind: tar.TypeReg},
		{name: out + "/escape3", text: "bad", kind: tar.TypeReg},
		{name: "ok/trap", link: out, kind: tar.TypeSymlink},
		{name: "ok/trap/escape4", text: "bad", kind: tar.TypeReg},
		{name: "ok/up", link: "../../..", kind: tar.TypeSymlink},
		{name: "ok/up/escape5", text: "bad", kind: tar.TypeReg},
	}
	check := func(t *testing.T, b *bed, x extracted) {
		t.Helper()
		l, _ := os.ReadDir(out)
		if len(l) != 0 {
			t.Fatalf("something was written outside: %v", l)
		}
		_ = filepath.WalkDir(b.home, func(p string, _ os.DirEntry, _ error) error {
			if strings.Contains(p, "escape") && !strings.HasPrefix(p, string(x.Target)+"/") {
				t.Errorf("outside of the folder: %s", p)
			}
			return nil
		})
		if x.OutsideCount == 0 || len(x.Outside) == 0 {
			t.Errorf("the skipped entries are not named: %+v", x)
		}
		if b, _ := os.ReadFile(string(x.Target) + "/good.txt"); string(b) != "good" {
			t.Errorf("the good file is missing in %s", x.Target)
		}
	}
	t.Run("tar", func(t *testing.T) {
		b := start(t)
		more := append(slices.Clone(evil),
			thing{name: "ok/hard", link: "/etc/passwd", kind: tar.TypeLink}, thing{name: "ok/hard2", link: "../../../../etc/passwd", kind: tar.TypeLink},
			thing{name: "ok/disk", kind: tar.TypeBlock}, thing{name: "ok/pipe", kind: tar.TypeFifo}, thing{name: "ok/suid", text: "x", mode: 0o6777, kind: tar.TypeReg})
		p := b.put("evil.tar", string(tarOf(more...)))
		x := result[extracted](t, b.finished("files.extract", M{"path": p, "to": b.d}))
		check(t, b, x)
		for _, n := range []string{"hard", "hard2", "disk", "pipe"} {
			if _, err := os.Lstat(string(x.Target) + "/" + n); err == nil {
				t.Errorf("%s was made", n)
			}
		}
		if st, err := os.Lstat(string(x.Target) + "/suid"); err != nil || st.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 || st.Mode().Perm()&0o022 != 0 {
			t.Errorf("dangerous rights: %v %v", st.Mode(), err)
		}
	})
	t.Run("zip", func(t *testing.T) {
		b := start(t)
		more := append(slices.Clone(evil), thing{name: `ok\..\..\escape6`, text: "bad"})
		p := b.put("evil.zip", string(zipOf(more...)))
		if l := b.look(p); l.UnsafeCount == 0 {
			t.Errorf("the look says nothing about it: %+v", l)
		}
		check(t, b, result[extracted](t, b.finished("files.extract", M{"path": p, "to": b.d})))
	})
	t.Run("only bad entries", func(t *testing.T) {
		b := start(t)
		p := b.put("evil.zip", string(zipOf(evil[1])))
		b.failed("files.extract", M{"path": p, "to": b.d}, "FIL-12-E3")
		if l := b.names("."); len(l) != 1 {
			t.Errorf("left behind: %v", l)
		}
	})
}

func TestFIL12_T02_Bomb(t *testing.T) {
	b := start(t)
	p := filepath.Join(b.d, "bomb.tar.gz")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	z, _ := gzip.NewWriterLevel(f, gzip.BestSpeed)
	w := tar.NewWriter(z)
	const size = 1100 << 20
	_ = w.WriteHeader(&tar.Header{Name: "zeros", Size: size, Mode: 0o644, Typeflag: tar.TypeReg})
	zeros := make([]byte, 1<<20)
	for range size >> 20 {
		if _, err := w.Write(zeros); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(w.Close(), z.Close(), f.Close()); err != nil {
		t.Fatal(err)
	}
	if l := b.look(p); !l.Suspicious || l.Bytes != size {
		t.Errorf("look %+v", l)
	}
	j := b.failed("files.extract", M{"path": p, "to": b.d}, "FIL-12-E1")
	if !strings.Contains(j.Error.Message, "1.2 GB") && !strings.Contains(j.Error.Message, "1.1 GB") {
		t.Errorf("message %q", j.Error.Message)
	}
	// With a limit it goes until there and not further.
	var info core.JobInfo
	b.dev.Do("files.extract", M{"path": p, "to": b.d, "limit": 5 << 20}, "", &info)
	info = b.WaitJob(info.ID)
	x := result[extracted](t, info)
	if !x.Limited || x.Bytes > 5<<20 {
		t.Errorf("%+v %+v", x, info.Error)
	}
	for _, n := range b.names(".") {
		if strings.HasPrefix(n, ".nova") {
			t.Errorf("%s was left behind", n)
		}
	}
}

// oldZip protects an entry as zip did in 1990.
func oldZip(name, text, password string) []byte {
	k := [3]uint32{0x12345678, 0x23456789, 0x34567890}
	table := crc32.IEEETable
	turn := func(c byte) {
		k[0] = table[byte(k[0])^c] ^ k[0]>>8
		k[1] = (k[1]+k[0]&0xff)*134775813 + 1
		k[2] = table[byte(k[2])^byte(k[1]>>24)] ^ k[2]>>8
	}
	for _, c := range []byte(password) {
		turn(c)
	}
	sum := crc32.ChecksumIEEE([]byte(text))
	plain := append(append(make([]byte, 11), byte(sum>>24)), text...)
	for i, c := range plain {
		t := uint16(k[2] | 2)
		plain[i] = c ^ byte(t*(t^1)>>8)
		turn(c)
	}
	return rawZip(&zip.FileHeader{Name: name, Method: zip.Store, Flags: 1, CRC32: sum, UncompressedSize64: uint64(len(text))}, plain)
}

func rawZip(h *zip.FileHeader, body []byte) []byte {
	h.CompressedSize64 = uint64(len(body))
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	f, err := w.CreateRaw(h)
	if err != nil {
		panic(err)
	}
	_, _ = f.Write(body)
	w.Close()
	return out.Bytes()
}

// aesZip protects an entry with AES-256 as WinZip does.
func aesZip(name, text, password string) []byte {
	salt := []byte("0123456789abcdef")
	k, err := pbkdf2.Key(sha1.New, password, salt, 1000, 66)
	if err != nil {
		panic(err)
	}
	c, _ := aes.NewCipher(k[:32])
	body := []byte(text)
	for i := 0; i < len(body); i += 16 {
		var n, x [16]byte
		binary.LittleEndian.PutUint64(n[:], uint64(i/16+1))
		c.Encrypt(x[:], n[:])
		for j := i; j < min(i+16, len(body)); j++ {
			body[j] ^= x[j-i]
		}
	}
	m := hmac.New(sha1.New, k[32:64])
	m.Write(body)
	all := append(append(append(slices.Clone(salt), k[64:]...), body...), m.Sum(nil)[:10]...)
	return rawZip(&zip.FileHeader{Name: name, Method: 99, Flags: 1, UncompressedSize64: uint64(len(text)), Extra: []byte{0x01, 0x99, 7, 0, 2, 0, 'A', 'E', 3, 0, 0}}, all)
}

func TestFIL12_T03_Password(t *testing.T) {
	for name, make := range map[string]func(name, text, password string) []byte{"old": oldZip, "aes": aesZip} {
		t.Run(name, func(t *testing.T) {
			b := start(t)
			pw := b.Plant("password of an archive")
			p := b.put("locked.zip", string(make("letter.txt", "the text of the letter", pw)))
			if l := b.look(p); !l.Password {
				t.Errorf("look %+v", l)
			}
			b.failed("files.extract", M{"path": p, "to": b.d}, "FIL-12-E2")
			b.failed("files.extract", M{"path": p, "to": b.d, "password": "wrong"}, "FIL-12-E2")
			x := result[extracted](t, b.finished("files.extract", M{"path": p, "to": b.d, "password": pw}))
			if g, _ := os.ReadFile(string(x.Target) + "/letter.txt"); string(g) != "the text of the letter" {
				t.Errorf("content %q of %+v", g, x)
			}
			b.NoLeaks()
		})
	}
}

func TestFIL12_T05_T06_EncodingAndOneFile(t *testing.T) {
	b := start(t)
	old, err := charmap.CodePage866.NewEncoder().String("письмо.txt")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	for _, n := range []string{old, "b/one.txt", "b/two.txt"} {
		f, _ := w.CreateHeader(&zip.FileHeader{Name: n, NonUTF8: n == old})
		_, _ = io.WriteString(f, n)
	}
	w.Close()
	p := b.put("old.zip", out.String())
	if l := b.look(p); !l.Unsure {
		t.Errorf("the doubt is not told: %+v", l)
	}
	l := b.look(p, "encoding", "cp866")
	if !slices.ContainsFunc(l.Items, func(i filapi.ArchiveItem) bool { return i.Name == "письмо.txt" }) {
		t.Errorf("names %+v", l.Items)
	}
	x := result[extracted](t, b.finished("files.extract", M{"path": p, "to": b.d, "encoding": "cp866", "only": []string{"письмо.txt", "b/two.txt"}}))
	if x.Files != 2 {
		t.Errorf("%+v", x)
	}
	if _, err := os.Stat(string(x.Target) + "/письмо.txt"); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(string(x.Target) + "/b/one.txt"); err == nil {
		t.Error("more than wanted was extracted")
	}
	b.dev.Refused("files.archive.look", M{"path": p, "encoding": "klingon"}, "", "INVALID")
}

func TestFIL12_HereBrokenAndRefused(t *testing.T) {
	b := start(t)
	b.put("here/a.txt", "mine")
	p := b.put("x.zip", string(zipOf(thing{name: "a.txt", text: "theirs"}, thing{name: "c.txt", text: "c"})))
	x := result[extracted](t, b.finished("files.extract", M{"path": p, "to": b.d + "/here", "here": true}))
	b.want("here/a.txt", "mine") // what is there is never replaced
	b.want("here/c.txt", "c")
	if len(b.names("here")) != 3 {
		t.Errorf("names %v", b.names("here"))
	}
	b.undo(x.undone.Undo)
	if l := b.names("here"); len(l) != 1 {
		t.Errorf("after the way back %v", l)
	}
	// A broken archive gives what can be read.
	var buf bytes.Buffer
	z, _ := zstd.NewWriter(&buf)
	_, _ = z.Write(tarOf(thing{name: "t/one", text: "one", kind: tar.TypeReg}, thing{name: "t/two", text: strings.Repeat("two", 1000), kind: tar.TypeReg})[:2000])
	z.Close()
	q := b.put("broken.tar.zst", buf.String())
	y := result[extracted](t, b.finished("files.extract", M{"path": q, "to": b.d}))
	if g, _ := os.ReadFile(string(y.Target) + "/one"); string(g) != "one" || !y.Damaged {
		t.Errorf("%+v", y)
	}
	b.dev.Refused("files.archive.look", M{"path": b.put("no.zip", "just text")}, "", "FIL-NO-ARCHIVE")
	b.failed("files.compress", M{"paths": []string{p}, "to": b.d, "name": "x", "format": "rar"}, "INVALID")
	b.failed("files.extract", M{"path": p, "to": b.d, "only": []string{"../x"}}, "INVALID")
	b.As("Operator").Refused("files.extract", M{"path": p, "to": b.d}, "", "NO-PERMISSION")
	b.As("Operator").Refused("files.compress", M{"paths": []string{p}, "to": b.d, "name": "x"}, "", "NO-PERMISSION")
}

// FIL-14.

func TestFIL14_T01_Facts(t *testing.T) {
	b := start(t)
	p := b.put("d/a.txt", "abc")
	b.put("d/e/b.txt", "12345")
	l, err := drain[filapi.ChecksumMessage](t, b.dev.Stream("files.checksum", M{"path": p, "kinds": []string{"sha256", "md5"}}))
	if err != nil {
		t.Fatal(err)
	}
	if s := l[len(l)-1].Sums; s["sha256"] != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" || s["md5"] != "900150983cd24fb0d6963f7d28e17f72" {
		t.Errorf("sums %v", s)
	}
	_, err = drain[filapi.ChecksumMessage](t, b.dev.Stream("files.checksum", M{"path": p, "kinds": []string{"crc"}}))
	needs(t, err, "INVALID")
	size := func(in M) filapi.SizeMessage {
		t.Helper()
		in["path"] = b.d + "/d"
		l, err := drain[filapi.SizeMessage](t, b.dev.Stream("files.size", in))
		if err != nil {
			t.Fatal(err)
		}
		return l[len(l)-1]
	}
	first := size(M{})
	if first.Files != 2 || first.Bytes != 8 || !first.Done || first.At == nil {
		t.Errorf("size %+v", first)
	}
	b.put("d/c.txt", "1")
	if again := size(M{}); again.Bytes != 8 || !again.At.Equal(*first.At) {
		t.Errorf("the kept size is %+v", again)
	}
	if fresh := size(M{"again": true}); fresh.Bytes != 9 {
		t.Errorf("counted again: %+v", fresh)
	}
	_, err = drain[filapi.SizeMessage](t, b.As("Guest").Stream("files.size", M{"path": b.d}))
	needs(t, err, "NO-PERMISSION")
}

// FIL-16.

func (b *bed) marks(c interface {
	Do(action string, in any, confirm string, out any)
}) (m marksOut) {
	b.t.Helper()
	c.Do("files.marks", nil, "", &m)
	return m
}

func TestFIL16_T01_T02_Favourites(t *testing.T) {
	b := start(t)
	d, e := b.put("one/x", ""), b.put("two/x", "")
	d, e = filepath.Dir(d), filepath.Dir(e)
	var f favourite
	b.dev.Do("files.favourite.add", M{"path": d}, "", &f)
	b.dev.Do("files.favourite.add", M{"path": e, "position": 0}, "", nil)
	b.dev.Refused("files.favourite.add", M{"path": d}, "", "FIL-FAVOURITE-TWICE")
	m := b.marks(b.dev)
	if len(m.Favourites) != 2 || m.Favourites[0].Name != "two" || !m.Favourites[1].Folder || m.Favourites[1].Gone {
		t.Fatalf("favourites %+v", m.Favourites)
	}
	// It follows a new name, and that of a folder above.
	b.dev.Do("files.rename", M{"folder": b.d, "items": []M{{"from": "one", "to": "two"}, {"from": "two", "to": "one"}}}, "", nil)
	b.eventually("the exchange", func() bool {
		m := b.marks(b.dev)
		return string(m.Favourites[0].Path) == d && string(m.Favourites[1].Path) == e && !m.Favourites[0].Gone
	})
	b.dev.Do("files.rename", M{"folder": b.home, "items": []M{{"from": "work", "to": "job"}}}, "", nil)
	b.eventually("the folder above", func() bool { return string(b.marks(b.dev).Favourites[0].Path) == b.home+"/job/one" })
	if err := os.RemoveAll(b.home + "/job/one"); err != nil {
		t.Fatal(err)
	}
	if m = b.marks(b.dev); !m.Favourites[0].Gone || m.Favourites[1].Gone {
		t.Errorf("gone: %+v", m.Favourites)
	}
	b.dev.Refused("files.favourite.add", M{"path": b.home + "/job/none"}, "", "FIL-16-E1")
	b.dev.Do("files.favourite.update", M{"id": m.Favourites[0].ID, "path": b.home, "name": "Home"}, "", nil)
	if m = b.marks(b.dev); m.Favourites[0].Gone || m.Favourites[0].Name != "Home" {
		t.Errorf("new place: %+v", m.Favourites)
	}
	// Nobody else has them or can change them.
	other := b.As("Operator")
	if m := b.marks(other); len(m.Favourites) != 0 {
		t.Errorf("somebody else sees %+v", m.Favourites)
	}
	other.Refused("files.favourite.update", M{"id": f.ID, "name": "x"}, "", "NOT-FOUND")
	other.Do("files.favourite.remove", M{"id": f.ID}, "", nil)
	b.dev.Do("files.favourite.remove", M{"id": f.ID}, "", nil)
	if m = b.marks(b.dev); len(m.Favourites) != 1 {
		t.Errorf("after removing one: %+v", m.Favourites)
	}
}

func TestFIL16_T04_T06_Recent(t *testing.T) {
	b := start(t)
	for i := range 105 {
		b.dev.Do("files.recent.add", M{"path": fmt.Sprintf("%s/f%d", b.d, i)}, "", nil)
	}
	m := b.marks(b.dev)
	if len(m.Recent) != 100 || string(m.Recent[0].Path) != b.d+"/f104" || !m.Recent[0].Gone {
		t.Fatalf("%d recent items, first %+v", len(m.Recent), m.Recent[0])
	}
	if m := b.marks(b.As("Owner")); len(m.Recent) != 0 {
		t.Error("somebody else sees what was opened")
	}
	b.dev.Do("files.recent.pause", M{"paused": true}, "", nil)
	b.dev.Do("files.recent.clear", nil, "", nil)
	b.dev.Do("files.recent.add", M{"path": b.d}, "", nil)
	if m = b.marks(b.dev); len(m.Recent) != 0 || !m.Paused {
		t.Errorf("paused: %+v", m)
	}
}

func TestFIL16_T05_Labels(t *testing.T) {
	b := start(t)
	p := b.put("a.txt", "")
	var l label
	b.dev.Do("files.label.save", M{"name": " Later ", "colour": "amber"}, "", &l)
	if l.Name != "Later" || l.ID == "" {
		t.Errorf("label %+v", l)
	}
	b.dev.Refused("files.label.save", M{"name": "later", "colour": "red"}, "", "FIL-LABEL-TAKEN")
	b.dev.Refused("files.label.save", M{"name": "x", "colour": "#fff"}, "", "INVALID")
	b.dev.Refused("files.label.save", M{"name": "a\nb", "colour": "red"}, "", "INVALID")
	b.dev.Refused("files.label.save", M{"name": "x", "colour": "red", "project": "none"}, "", "NOT-FOUND")
	b.dev.Do("files.label.set", M{"label": l.ID, "paths": []string{p}, "on": true}, "", nil)
	var in map[string][]string
	b.dev.Do("files.labelled", M{"path": b.d}, "", &in)
	if !slices.Equal(in["a.txt"], []string{l.ID}) {
		t.Errorf("labelled %v", in)
	}
	// The label stays when the name changes, and nothing is on the disk.
	b.dev.Do("files.rename", M{"folder": b.d, "items": []M{{"from": "a.txt", "to": "b\xff.txt"}}}, "", nil)
	b.eventually("the new name", func() bool {
		var l2 []labelledItem
		b.dev.Do("files.label.items", M{"id": l.ID}, "", &l2)
		return len(l2) == 1 && !l2[0].Gone && l2[0].Path.Base() != "a.txt"
	})
	other := b.As("Administrator")
	other.Refused("files.label.items", M{"id": l.ID}, "", "NOT-FOUND")
	other.Refused("files.label.set", M{"label": l.ID, "paths": []string{b.d}, "on": true}, "", "NOT-FOUND")
	other.Refused("files.label.remove", M{"id": l.ID}, "", "NOT-FOUND")
	b.dev.Do("files.label.remove", M{"id": l.ID}, "", nil)
	if m := b.marks(b.dev); len(m.Labels) != 0 {
		t.Errorf("labels %+v", m.Labels)
	}
}
