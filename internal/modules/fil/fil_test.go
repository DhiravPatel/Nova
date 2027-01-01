package fil

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
	wfil "github.com/nova-desktop/nova/internal/worker/fil"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
)

type M = map[string]any

type bed struct {
	*coretest.Kit
	t    *testing.T
	dev  coretest.Caller
	home string
	d    string // a folder to work in
	m    *module
	skew *atomic.Int64 // how far the clock of the module is ahead
}

func start(t *testing.T) *bed { return startIn(t, t.TempDir(), t.TempDir()) }

func startIn(t *testing.T, state, home string) *bed {
	t.Helper()
	home, err := filepath.EvalSymlinks(home)
	if err != nil {
		t.Fatal(err)
	}
	var m *module
	skew := new(atomic.Int64)
	k := coretest.NewIn(t, state, func(k *core.Kernel) error {
		var err error
		if m, err = register(k); err == nil {
			m.now = func() time.Time { return time.Now().Add(time.Duration(skew.Load())) }
		}
		return err
	})
	wfil.NewFor(Name(home)).Register(k.Worker)
	b := &bed{Kit: k, t: t, dev: k.As("Developer"), home: home, d: home + "/work", m: m, skew: skew}
	if err := os.MkdirAll(b.d, 0o755); err != nil {
		t.Fatal(err)
	}
	return b
}

func (b *bed) put(rel, s string) string {
	b.t.Helper()
	p := b.d + "/" + rel
	if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(s), 0o644)); err != nil {
		b.t.Fatal(err)
	}
	return p
}

func (b *bed) get(rel string) string {
	x, err := os.ReadFile(b.d + "/" + rel)
	if err != nil {
		return "(missing)"
	}
	return string(x)
}

func (b *bed) want(rel, s string) {
	b.t.Helper()
	if g := b.get(rel); g != s {
		b.t.Errorf("%s is %.60q, expected %.60q", rel, g, s)
	}
}

func (b *bed) names(rel string) []string {
	l, _ := os.ReadDir(b.d + "/" + rel)
	out := []string{}
	for _, e := range l {
		out = append(out, e.Name())
	}
	return out
}

func (b *bed) job(action string, in any, confirm string) core.JobInfo {
	b.t.Helper()
	var j core.JobInfo
	b.dev.Confirmed().Do(action, in, confirm, &j)
	return b.WaitJob(j.ID)
}

func (b *bed) undo(id string) {
	b.t.Helper()
	if id == "" {
		b.t.Fatal("no way back")
	}
	b.dev.Do("files.undo", M{"id": id}, "", nil)
}

func result[T any](t *testing.T, j core.JobInfo) T {
	t.Helper()
	var out T
	raw, _ := json.Marshal(j.Result)
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func entryNames(p filapi.Page) []string {
	out := []string{}
	for _, e := range p.Entries {
		out = append(out, string(e.Name))
	}
	return out
}

func message[T any](t *testing.T, c *rpc.Call) T {
	t.Helper()
	var out T
	type res struct {
		f   rpc.Frame
		err error
	}
	ch := make(chan res, 1)
	go func() { f, err := c.Recv(); ch <- res{f, err} }()
	select {
	case r := <-ch:
		if r.err != nil {
			t.Fatal(r.err)
		}
		if err := json.Unmarshal(r.f.Message, &out); err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("no message")
	}
	return out
}

// download collects a whole stream.
func (b *bed) download(in M) (filapi.Head, []byte, error) {
	c := b.dev.Stream("files.download", in)
	var head filapi.Head
	var body []byte
	for first := true; ; first = false {
		f, err := c.Recv()
		if errors.Is(err, io.EOF) {
			return head, body, nil
		}
		if err != nil {
			return head, body, err
		}
		if f.Message != nil && first {
			_ = json.Unmarshal(f.Message, &head)
		}
		body = append(body, f.Data...)
	}
}

func TestFIL01_T01_SortsPagesAndHides(t *testing.T) {
	b := start(t)
	for i := range 12 {
		b.put(fmt.Sprintf("file%d.txt", i+1), strings.Repeat("x", i))
	}
	b.put(".hidden", "")
	b.put("zoo/a", "")
	var p filapi.Page
	b.dev.Do("files.list", M{"path": b.d}, "", &p)
	if n := entryNames(p); n[0] != "zoo" || n[1] != "file1.txt" || n[2] != "file2.txt" || n[12] != "file12.txt" || p.Hidden != 1 || p.Total != 13 {
		t.Error(n, p.Hidden, p.Total)
	}
	for _, sort := range []string{"name", "size", "date", "kind"} {
		for _, desc := range []bool{false, true} {
			var all filapi.Page
			b.dev.Do("files.list", M{"path": b.d, "sort": sort, "descending": desc, "hidden": true}, "", &all)
			got := []string{}
			in := M{"path": b.d, "sort": sort, "descending": desc, "hidden": true, "limit": 3}
			for range 20 {
				var p filapi.Page
				b.dev.Do("files.list", in, "", &p)
				got = append(got, entryNames(p)...)
				if p.Next == nil {
					break
				}
				in["after"] = p.Next
			}
			if len(got) != 14 || !slices.Equal(got, entryNames(all)) {
				t.Errorf("%s %v: pages %v, whole %v", sort, desc, got, entryNames(all))
			}
		}
	}
}

func TestFIL01_T02_NoRights(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root may read everything")
	}
	b := start(t)
	b.put("secret/a", "")
	os.Chmod(b.d+"/secret", 0)
	t.Cleanup(func() { os.Chmod(b.d+"/secret", 0o755) })
	f := b.dev.Refused("files.list", M{"path": b.d + "/secret"}, "", "FIL-01-E1")
	if f.Data["owner"] == nil || f.Data["mode"] == nil {
		t.Error(f.Data)
	}
	var p filapi.Page
	b.dev.Do("files.list", M{"path": b.d}, "", &p)
	if !p.Entries[0].Locked {
		t.Error("no lock mark")
	}
}

func TestFIL01_T03_FolderIsGone(t *testing.T) {
	b := start(t)
	f := b.dev.Refused("files.list", M{"path": b.d + "/a/b/c"}, "", "FIL-01-E2")
	if f.Data["parent"] != b.d {
		t.Error(f.Data)
	}
}

func TestFIL01_T04_StaysInStep(t *testing.T) {
	b := start(t)
	b.put("a", "1")
	c := b.dev.Stream("files.folder", M{"path": b.d})
	for {
		if p := message[filapi.FolderMessage](t, c); p.Page != nil && !p.Page.Partial {
			break
		}
	}
	b.put("b", "2")
	os.Remove(b.d + "/a")
	put, gone := false, false
	for !put || !gone {
		m := message[filapi.FolderMessage](t, c)
		if m.Reload || (m.Page != nil && !slices.Contains(entryNames(*m.Page), "a")) {
			break
		}
		if m.Changes != nil {
			for _, e := range m.Changes.Put {
				put = put || e.Name == "b"
			}
			gone = gone || slices.Contains(m.Changes.Gone, "a")
		}
	}
}

func TestFIL01_T05_ManyEntries(t *testing.T) {
	b := start(t)
	n := 100_000
	if testing.Short() || runtime.GOOS != "linux" {
		n = 5000 // creating them takes minutes on a busy Mac
	}
	for i := range n {
		f, err := os.Create(fmt.Sprintf("%s/f%06d", b.d, i))
		if err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	at := time.Now()
	var p filapi.Page
	b.dev.Do("files.list", M{"path": b.d}, "", &p)
	took := time.Since(at)
	runtime.GC()
	runtime.ReadMemStats(&after)
	if p.Total != n || p.Entries[0].Name != "f000000" || p.Next == nil {
		t.Error(p.Total)
	}
	last := filapi.Cursor{Name: Name(fmt.Sprintf("f%06d", n-3))}
	b.dev.Do("files.list", M{"path": b.d, "after": last}, "", &p)
	if len(p.Entries) != 2 {
		t.Error(entryNames(p))
	}
	t.Logf("%d entries: first page %v, memory kept %d KB", n, took, (int64(after.HeapAlloc)-int64(before.HeapAlloc))/1024)
	c := b.dev.Stream("files.folder", M{"path": b.d})
	at = time.Now()
	message[filapi.FolderMessage](t, c)
	t.Logf("first message of the open folder after %v", time.Since(at))
}

var oddNames = []string{"line\nbreak", "<img src=x onerror=alert(1)>", "\u202egpj.exe", "tab\there", " space ", "-rf", "quote\"'`$(id)", "ü"}

func TestFIL01_T06_NamesAreBytes(t *testing.T) {
	b := start(t)
	odd := slices.Clone(oddNames)
	if runtime.GOOS == "linux" {
		odd = append(odd, "bad\xff\xfename", "\x01control")
	}
	for _, n := range odd {
		b.put(n, n)
	}
	var p filapi.Page
	b.dev.Do("files.list", M{"path": b.d}, "", &p)
	if len(p.Entries) != len(odd) {
		t.Fatal(entryNames(p))
	}
	for _, e := range p.Entries {
		if !slices.Contains(odd, string(e.Name)) {
			t.Errorf("%q", e.Name)
		}
		var v filapi.Preview
		b.dev.Do("files.preview", M{"path": Name(b.d).Join(e.Name)}, "", &v)
		if v.Size != int64(len(e.Name)) {
			t.Errorf("%q: %+v", e.Name, v)
		}
	}
	if runtime.GOOS == "linux" {
		b.dev.Do("files.rename", M{"folder": b.d, "items": []M{{"from": Name("bad\xff\xfename"), "to": "good"}}}, "", nil)
		b.want("good", "bad\xff\xfename")
	}
}

func TestFIL01_T07_UnfittingValues(t *testing.T) {
	b := start(t)
	b.dev.Refused("files.prefs.set", M{"kind": "usual", "view": "tiles", "sort": "name"}, "", "INVALID")
	b.dev.Refused("files.prefs.set", M{"kind": "usual", "view": "list", "sort": "colour"}, "", "INVALID")
	b.dev.Refused("files.list", M{"path": b.d, "sort": "colour"}, "", "INVALID")
	b.dev.Refused("files.list", M{"path": b.d, "hidden": "maybe"}, "", "INVALID")
	b.dev.Do("files.prefs.set", M{"kind": "usual", "view": "grid", "sort": "size", "descending": true}, "", nil)
	b.dev.Do("files.prefs.set", M{"hidden": true}, "", nil)
	b.dev.Do("files.prefs.set", M{"two": true}, "", nil)
	var p struct {
		Usual  prefs
		Hidden bool
	}
	b.dev.Do("files.prefs", M{}, "", &p)
	if p.Usual.View != "grid" || !p.Usual.Descending || !p.Hidden {
		t.Error(p)
	}
}

// Every input with a path or a name is tried with things that leave the
// folder.
func TestFIL01_T07_PathTricks(t *testing.T) {
	b := start(t)
	b.put("a", "a")
	up := b.dev
	for _, p := range []string{"", "relative", "../x", b.d + "/../../etc", b.d + "/./a", b.d + "//a", "/a\u0000zz", strings.Repeat("/a", 4000)} {
		for _, a := range []string{"files.list", "files.stat", "files.preview", "files.reveal"} {
			if _, err := up.Try(a, M{"path": p}, ""); err == nil {
				t.Errorf("%s took %.40q", a, p)
			}
		}
		for _, a := range []string{"files.trash", "files.measure"} {
			if _, err := up.Try(a, M{"paths": []string{p}}, ""); err == nil {
				t.Errorf("%s took %.40q", a, p)
			}
		}
		if _, err := up.Try("files.transfer", M{"paths": []string{p}, "to": b.d}, ""); err == nil {
			t.Errorf("source %.40q", p)
		}
		if _, err := up.Try("files.transfer", M{"paths": []string{b.d + "/a"}, "to": p}, ""); err == nil {
			t.Errorf("target %.40q", p)
		}
		if _, err := up.Try("files.create", M{"folder": p, "name": "n", "kind": "file"}, ""); err == nil {
			t.Errorf("folder %.40q", p)
		}
		if _, _, err := b.download(M{"paths": []string{p}}); err == nil {
			t.Errorf("download %.40q", p)
		}
	}
	for _, n := range []string{"", ".", "..", "../x", "/x", "a/../../x", "a/", strings.Repeat("n", 256)} {
		if _, err := up.Try("files.create", M{"folder": b.d, "name": n, "kind": "file"}, ""); err == nil {
			t.Errorf("created %.40q", n)
		}
		if _, err := up.Try("files.rename", M{"folder": b.d, "items": []M{{"from": "a", "to": n}}}, ""); err == nil {
			t.Errorf("renamed to %.40q", n)
		}
		if _, err := up.Try("files.rename", M{"folder": b.d, "items": []M{{"from": n, "to": "q"}}}, ""); err == nil {
			t.Errorf("renamed from %.40q", n)
		}
		if _, err := up.Try("files.upload.check", M{"folder": b.d, "paths": []string{n}, "bytes": 1}, ""); err == nil {
			t.Errorf("upload check %.40q", n)
		}
		u := b.begin(b.d, 1, 4, "ask")
		if _, err := b.pack(u, sent{n, "evil", ""}); err == nil {
			t.Errorf("pack %.40q", n)
		}
		if err := b.piece(u, n, []byte("evil"), 0); err == nil {
			t.Errorf("piece %.40q", n)
		}
	}
	if l, _ := os.ReadDir(b.home); len(l) > 2 {
		t.Error("something lies outside:", l)
	}
	b.want("a", "a")
}

func TestFIL_Rights(t *testing.T) {
	b := start(t)
	b.put("a", "a")
	p := b.d + "/a"
	read := map[string]any{"files.list": M{"path": b.d}, "files.preview": M{"path": p}, "files.places": M{}, "files.trash.list": M{}}
	for a, in := range read {
		b.As("Guest").Refused(a, in, "", "NO-PERMISSION")
		b.As("Viewer").Do(a, in, "", nil)
	}
	write := map[string]any{"files.create": M{"folder": b.d, "name": "x", "kind": "file"}, "files.upload.begin": M{"folder": b.d, "files": 1, "bytes": 1, "largest": 1, "conflict": "ask"},
		"files.rename": M{"folder": b.d, "items": []M{{"from": "a", "to": "b"}}}, "files.transfer": M{"paths": []string{p}, "to": b.home}, "files.trash": M{"paths": []string{p}}}
	for a, in := range write {
		b.As("Operator").Refused(a, in, "", "NO-PERMISSION")
	}
	b.As("Operator").Confirmed().Refused("files.delete", M{"paths": []string{p}}, "a", "NO-PERMISSION")
	b.want("a", "a")
}

func TestFIL02_T01_Preview(t *testing.T) {
	b := start(t)
	b.put("a.txt", "héllo\n")
	b.put("page.png", "<html><script>alert(1)</script>")
	b.put("v.svg", `<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>`)
	b.put("latin.txt", "caf\xe9 cr\xe8me")
	b.put("bin", "\x00\x01\x02\x03")
	see := func(n string, more M) (v filapi.Preview) {
		in := M{"path": b.d + "/" + n}
		for k, x := range more {
			in[k] = x
		}
		b.dev.Do("files.preview", in, "", &v)
		return v
	}
	if v := see("a.txt", nil); v.Is != "text" || v.Text != "héllo\n" || !v.Certain {
		t.Errorf("%+v", v)
	}
	for _, n := range []string{"page.png", "v.svg"} {
		if v := see(n, nil); v.Is != "text" {
			t.Errorf("%s is shown as %s", n, v.Is)
		}
	}
	if v := see("latin.txt", nil); v.Is != "text" || v.Certain || v.Text != "café crème" {
		t.Errorf("%+v", v)
	}
	if v := see("bin", nil); v.Is != "binary" || v.Text != "" {
		t.Errorf("%+v", v)
	}
	big := b.put("big.log", strings.Repeat("0123456789abcde\n", 200_000))
	v := see("big.log", nil)
	if len(v.Text) != 2<<20 && !v.More {
		t.Error(len(v.Text), v.More)
	}
	b.dev.Do("files.preview", M{"path": big, "offset": v.End}, "", &v)
	if !strings.HasPrefix(v.Text, "0123") {
		t.Errorf("%.20q", v.Text)
	}
}

func TestFIL02_T03_Empty(t *testing.T) {
	b := start(t)
	p := b.put("e", "")
	var v filapi.Preview
	b.dev.Do("files.preview", M{"path": p}, "", &v)
	if v.Is != "empty" {
		t.Error(v.Is)
	}
}

func TestFIL02_T04_SecretsAreCovered(t *testing.T) {
	b := start(t)
	for n, s := range map[string]string{".env": "KEY=hunter2\n", "id_rsa": "-----BEGIN OPENSSH PRIVATE KEY-----\nhunter2\n", "notes": "-----BEGIN PRIVATE KEY-----\nhunter2\n"} {
		p := b.put(n, s)
		raw, err := b.dev.Try("files.preview", M{"path": p}, "")
		if err != nil || bytes.Contains(raw, []byte("hunter2")) || !bytes.Contains(raw, []byte(`"secret"`)) {
			t.Errorf("%s: %s %v", n, raw, err)
		}
		var v filapi.Preview
		b.dev.Do("files.reveal", M{"path": p}, "", &v)
		if v.Text != s {
			t.Errorf("%+v", v)
		}
	}
	if n := b.audit("files.reveal", "done"); n != 3 {
		t.Error("records:", n)
	}
	if n := b.audit("files.preview", ""); n != 0 {
		t.Error("usual previews are recorded:", n)
	}
}

func (b *bed) audit(action, outcome string) (n int) {
	b.t.Helper()
	q, a := `SELECT count(*) FROM audit WHERE action=?`, []any{action}
	if outcome != "" {
		q += ` AND phase=?`
		a = append(a, outcome)
	}
	if err := b.DB().QueryRow(q, a...).Scan(&n); err != nil {
		b.t.Fatal(err)
	}
	return n
}

func TestFIL02_T05_Follow(t *testing.T) {
	b := start(t)
	p := b.put("log", "one\n")
	c := b.dev.Stream("files.follow", M{"path": p, "from": 4})
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString("two\n")
	f.Close()
	got := ""
	for !strings.Contains(got, "two\n") {
		got += message[filapi.FollowMessage](t, c).Text
	}
	if strings.Contains(got, "one") {
		t.Error(got)
	}
}

// Special files must not block a worker or be read.
func TestFIL02_T06_SpecialFiles(t *testing.T) {
	b := start(t)
	p := b.d + "/pipe"
	if err := unix.Mkfifo(p, 0o644); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		var v filapi.Preview
		b.dev.Do("files.preview", M{"path": p}, "", &v)
		if v.Is != "special" {
			t.Error(v.Is)
		}
		if _, _, err := b.download(M{"paths": []string{p}}); err == nil {
			t.Error("pipe was downloaded")
		}
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("blocked by a pipe")
	}
}

func TestFIL03_T01_CreateAndTakeBack(t *testing.T) {
	b := start(t)
	var out created
	b.dev.Do("files.create", M{"folder": b.d, "name": "x/y/z.txt", "kind": "file"}, "", &out)
	b.want("x/y/z.txt", "")
	b.undo(out.undone.Undo)
	if len(b.names("")) != 0 {
		t.Error(b.names(""))
	}
	b.dev.Refused("files.undo", M{"id": out.undone.Undo}, "", "FIL-UNDONE")
	for _, x := range []string{"readme", "gitignore", "env"} {
		b.dev.Do("files.create", M{"folder": b.d, "name": "t-" + x, "kind": "template", "template": x}, "", nil)
		if len(b.get("t-"+x)) < 10 {
			t.Error(x)
		}
	}
	b.dev.Refused("files.create", M{"folder": b.d, "name": "q", "kind": "socket"}, "", "INVALID")
}

func TestFIL03_T02_NameExists(t *testing.T) {
	b := start(t)
	b.put("assets/a", "keep")
	f := b.dev.Refused("files.create", M{"folder": b.d, "name": "assets", "kind": "folder"}, "", "FIL-03-E1")
	if !strings.Contains(f.Message, "assets") {
		t.Error(f.Message)
	}
	b.dev.Refused("files.create", M{"folder": b.d, "name": "assets", "kind": "file"}, "", "FIL-03-E1")
	b.want("assets/a", "keep")
}

// An undo must not touch a thing that has taken the name in the meantime.
func TestFIL03_T09_UndoChecksIdentity(t *testing.T) {
	b := start(t)
	var out created
	b.dev.Do("files.create", M{"folder": b.d, "name": "n", "kind": "file"}, "", &out)
	os.Rename(b.d+"/n", b.d+"/other")
	b.put("n", "somebody else's")
	if _, err := b.dev.Try("files.undo", M{"id": out.undone.Undo}, ""); err == nil {
		t.Error("undone")
	}
	b.want("n", "somebody else's")
}

type sent struct{ path, body, sum string }

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func (b *bed) begin(folder string, files int, size int64, conflict string) begun {
	b.t.Helper()
	var out begun
	b.dev.Do("files.upload.begin", M{"folder": folder, "files": files, "bytes": size, "largest": size, "conflict": conflict}, "", &out)
	return out
}

func finishCall(c *rpc.Call) (json.RawMessage, error) {
	var last json.RawMessage
	for {
		f, err := c.Recv()
		if errors.Is(err, io.EOF) {
			return last, nil
		}
		if err != nil {
			return nil, err
		}
		if f.Message != nil {
			last = f.Message
		}
	}
}

func packed(files ...sent) []byte {
	var body bytes.Buffer
	for _, f := range files {
		s := f.sum
		if s == "" {
			s = sum([]byte(f.body))
		}
		h, _ := json.Marshal(filapi.PackHead{Path: Name(f.path), Size: int64(len(f.body)), SHA256: s})
		_ = binary.Write(&body, binary.BigEndian, uint32(len(h)))
		body.Write(h)
		body.WriteString(f.body)
	}
	return body.Bytes()
}

func (b *bed) pack(u begun, files ...sent) (out filapi.PackOut, err error) {
	c := b.dev.Stream("files.upload.pack", M{"upload": u.ID})
	if _, err := c.Write(packed(files...)); err == nil {
		_ = c.CloseSend()
	}
	raw, err := finishCall(c)
	if err == nil {
		err = json.Unmarshal(raw, &out)
	}
	return out, err
}

func (b *bed) piece(u begun, path string, all []byte, i int) error {
	part := all[min(len(all), i*filapi.PieceSize):min(len(all), (i+1)*filapi.PieceSize)]
	return b.pieceAs(u, path, int64(len(all)), i, part, sum(part))
}

func (b *bed) pieceAs(u begun, path string, size int64, i int, part []byte, sha string) error {
	c := b.dev.Stream("files.upload.piece", M{"upload": u.ID, "path": path, "size": size, "index": i, "sha256": sha})
	if _, err := io.Copy(struct{ io.Writer }{c}, bytes.NewReader(part)); err == nil {
		_ = c.CloseSend()
	}
	_, err := finishCall(c)
	return err
}

func whole(all []byte) string {
	h := sha256.New()
	for i := 0; i < len(all); i += filapi.PieceSize {
		s := sha256.Sum256(all[i:min(len(all), i+filapi.PieceSize)])
		h.Write(s[:])
	}
	return hex.EncodeToString(h.Sum(nil))
}

func big() []byte {
	x := make([]byte, 2*filapi.PieceSize+12345)
	for i := range x {
		x[i] = byte(i * 7 >> 3)
	}
	return x
}

func TestFIL04_T01_Pieces(t *testing.T) {
	b := start(t)
	all := big()
	u := b.begin(b.d, 1, int64(len(all)), "ask")
	for _, i := range []int{2, 0, 1} { // in any order
		if err := b.piece(u, "sub/video.mp4", all, i); err != nil {
			t.Fatal(err)
		}
		if b.get("sub/video.mp4") != "(missing)" {
			t.Fatal("visible before it is complete")
		}
	}
	var f filapi.UploadedFile
	b.dev.Do("files.upload.finish", M{"upload": u.ID, "path": "sub/video.mp4", "size": len(all), "sha256": whole(all)}, "", &f)
	if f.State != "done" || b.get("sub/video.mp4") != string(all) {
		t.Fatal(f)
	}
	var end uploadEnd
	b.dev.Do("files.upload.end", M{"upload": u.ID}, "", &end)
	if n := b.names("sub"); len(n) != 1 || end.Files != 1 {
		t.Error(n, end)
	}
	if j := b.WaitJob(u.Job.ID); j.State != "succeeded" {
		t.Error(j.State, j.Error)
	}
	b.undo(end.undone.Undo)
	if len(b.names("")) != 0 {
		t.Error(b.names(""))
	}
}

// Every message about a job goes to all open browsers.
func TestFIL04_T01_ProgressIsCalm(t *testing.T) {
	b := start(t)
	all := big()
	watch := b.dev.Stream("jobs", M{})
	defer watch.Close()
	count := make(chan int, 1)
	go func() {
		n := 0
		for {
			f, err := watch.Recv()
			if err != nil {
				count <- -1
				return
			}
			var j core.JobInfo
			if json.Unmarshal(f.Message, &j) != nil || j.Kind != "files.upload" {
				continue
			}
			if n++; j.EndedAt != "" {
				count <- n
				return
			}
		}
	}()
	time.Sleep(200 * time.Millisecond) // the stream listens
	at := time.Now()
	u := b.begin(b.d, 1, int64(len(all)), "ask")
	for i := range 3 {
		if err := b.piece(u, "video.mp4", all, i); err != nil {
			t.Fatal(err)
		}
	}
	b.dev.Do("files.upload.finish", M{"upload": u.ID, "path": "video.mp4", "size": len(all), "sha256": whole(all)}, "", nil)
	b.dev.Do("files.upload.end", M{"upload": u.ID}, "", nil)
	n, most := <-count, 10+int(time.Since(at)/(100*time.Millisecond))
	t.Log(n, "messages in", time.Since(at))
	if n < 2 || n > most {
		t.Errorf("%d messages, at most %d expected", n, most)
	}
}

func TestFIL04_T02_ContinuesAfterRestart(t *testing.T) {
	state, home := t.TempDir(), t.TempDir()
	all := big()
	var u begun
	t.Run("before", func(t *testing.T) {
		b := startIn(t, state, home)
		u = b.begin(b.d, 1, int64(len(all)), "ask")
		if err := b.piece(u, "v", all, 1); err != nil {
			t.Fatal(err)
		}
		// The connection breaks in the middle of a piece.
		c := b.dev.Stream("files.upload.piece", M{"upload": u.ID, "path": "v", "size": len(all), "index": 0, "sha256": sum(all[:filapi.PieceSize])})
		_, _ = c.Write(all[:100_000])
		c.Close()
	})
	b := startIn(t, state, home)
	var st []fileState
	b.dev.Do("files.upload.state", M{"upload": u.ID, "paths": []string{"v", "other"}}, "", &st)
	if !slices.Equal(st[0].Have, []int{1}) || st[0].State != "partial" || st[1].State != "none" {
		t.Fatalf("%+v", st)
	}
	for _, i := range []int{0, 2} {
		if err := b.piece(u, "v", all, i); err != nil {
			t.Fatal(err)
		}
	}
	b.dev.Do("files.upload.finish", M{"upload": u.ID, "path": "v", "size": len(all), "sha256": whole(all)}, "", nil)
	b.want("v", string(all))
	b.dev.Do("files.upload.end", M{"upload": u.ID}, "", nil)
	if n := b.names(""); len(n) != 1 {
		t.Error(n)
	}
}

func TestFIL04_T02_AbandonedAfterADay(t *testing.T) {
	b := start(t)
	all := big()
	u := b.begin(b.d, 1, int64(len(all)), "ask")
	if err := b.piece(u, "v", all, 0); err != nil {
		t.Fatal(err)
	}
	b.skew.Store(int64(23 * time.Hour))
	b.m.tidy(context.Background())
	if len(b.names("")) != 2 {
		t.Error("too early:", b.names(""))
	}
	b.skew.Store(int64(25 * time.Hour))
	b.m.tidy(context.Background())
	if len(b.names("")) != 0 {
		t.Error(b.names(""))
	}
	b.WaitJob(u.Job.ID)
}

func TestFIL04_T04_Damaged(t *testing.T) {
	b := start(t)
	all := big()
	u := b.begin(b.d, 1, int64(len(all)), "ask")
	err := b.pieceAs(u, "video.mp4", int64(len(all)), 0, append([]byte("x"), all[1:filapi.PieceSize]...), sum(all[:filapi.PieceSize]))
	if f := fault.From(err); f.Code != "FIL-04-E3" || !strings.Contains(f.Message, "video.mp4") {
		t.Error(err)
	}
	if err := b.pieceAs(u, "video.mp4", int64(len(all)), 0, all[:100], sum(all[:filapi.PieceSize])); err == nil {
		t.Error("a short piece was taken")
	}
	b.dev.Refused("files.upload.finish", M{"upload": u.ID, "path": "video.mp4", "size": len(all), "sha256": whole(all)}, "", "FIL-04-E3")
	out, err := b.pack(u, sent{"good", "good", ""}, sent{"bad", "bad", sum([]byte("other"))})
	if err != nil || len(out.Files) != 2 {
		t.Fatal(out, err)
	}
	b.want("good", "good")
	if b.get("bad") != "(missing)" || b.get("video.mp4") != "(missing)" {
		t.Error("a damaged file is visible")
	}
}

func TestFIL04_T05_ManySmallFiles(t *testing.T) {
	b := start(t)
	n := 4000
	files := []sent{}
	for i := range n {
		files = append(files, sent{fmt.Sprintf("tree/%d/f%d", i%40, i), fmt.Sprint("content ", i), ""})
	}
	u := b.begin(b.d, n, int64(n*12), "ask")
	at := time.Now()
	out, err := b.pack(u, files...)
	if err != nil || len(out.Files) != n {
		t.Fatal(len(out.Files), err)
	}
	t.Logf("%d files in %v", n, time.Since(at))
	b.want("tree/39/f3999", "content 3999")
	var end uploadEnd
	b.dev.Do("files.upload.end", M{"upload": u.ID}, "", &end)
	if end.Files != n {
		t.Error(end.Files)
	}
	b.undo(end.undone.Undo)
	if len(b.names("")) != 0 {
		t.Error(b.names(""))
	}
}

func TestFIL04_T07_ConflictsAndLimits(t *testing.T) {
	b := start(t)
	b.put("a.txt", "old")
	var chk filapi.UploadCheck
	b.dev.Do("files.upload.check", M{"folder": b.d, "paths": []string{"a.txt", "b.txt", "no/c"}, "bytes": 3}, "", &chk)
	if len(chk.Conflicts) != 1 {
		t.Error(chk)
	}
	do := func(conflict string) (filapi.UploadedFile, uploadEnd) {
		u := b.begin(b.d, 1, 3, conflict)
		out, err := b.pack(u, sent{"a.txt", conflict, ""})
		if err != nil {
			t.Fatal(err)
		}
		var end uploadEnd
		b.dev.Do("files.upload.end", M{"upload": u.ID}, "", &end)
		return out.Files[0], end
	}
	if f, _ := do("ask"); f.State != "conflict" {
		t.Error(f)
	}
	if f, _ := do("skip"); f.State != "skipped" {
		t.Error(f)
	}
	b.want("a.txt", "old")
	if f, _ := do("keepBoth"); f.Final.Base() == "a.txt" {
		t.Error(f)
	}
	b.want("a.txt", "old")
	_, end := do("replace")
	b.want("a.txt", "replace")
	b.undo(end.undone.Undo)
	b.want("a.txt", "old")
	b.dev.Refused("files.upload.begin", M{"folder": b.d, "files": 1, "bytes": 3, "largest": 3, "conflict": "maybe"}, "", "INVALID")
	b.dev.Refused("files.upload.begin", M{"folder": b.d, "files": 1, "bytes": int64(2e14), "largest": int64(2e14), "conflict": "ask"}, "", "FIL-UPLOAD-LIMIT")
	b.dev.Refused("files.upload.begin", M{"folder": b.d, "files": 5000, "bytes": int64(1e17), "largest": 1, "conflict": "ask"}, "", "FIL-07-E1")
	// Another person cannot send into it.
	u := b.begin(b.d, 1, 3, "ask")
	b.As("Owner").Refused("files.upload.end", M{"upload": u.ID}, "", "FIL-NO-UPLOAD")
}

func TestFIL04_T07_BrokenPackLeavesNothing(t *testing.T) {
	b := start(t)
	u := b.begin(b.d, 2, 200, "ask")
	raw := packed(sent{"one", "1", ""}, sent{"two", strings.Repeat("2", 5000), ""})
	c := b.dev.Stream("files.upload.pack", M{"upload": u.ID})
	_, _ = c.Write(raw[:len(raw)-100])
	time.Sleep(100 * time.Millisecond)
	c.Close()
	for end := time.Now().Add(5 * time.Second); len(b.names("")) > 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal(b.names(""))
		}
	}
}

func TestFIL05_T01_Archives(t *testing.T) {
	b := start(t)
	b.put("p/a.txt", "aaa")
	b.put("p/sub/b.txt", "bbb")
	b.put("p/node_modules/x/i.js", "x")
	b.put("p/.env", "K=v")
	os.Symlink("/etc/passwd", b.d+"/p/link")
	b.put("p/evil\\..\\..\\x", "w")
	h, body, err := b.download(M{"paths": []string{b.d + "/p"}, "leaveOut": []string{"dependencies"}})
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatal(h, err)
	}
	got := map[string]string{}
	for _, f := range z.File {
		if strings.HasPrefix(f.Name, "/") || strings.Contains(f.Name, "..\\") || slices.Contains(strings.Split(f.Name, "/"), "..") {
			t.Errorf("unsafe name %q", f.Name)
		}
		r, _ := f.Open()
		x, _ := io.ReadAll(r)
		got[f.Name] = string(x)
	}
	if got["p/a.txt"] != "aaa" || got["p/sub/b.txt"] != "bbb" || got["p/link"] != "/etc/passwd" {
		t.Errorf("%q", got)
	}
	for n := range got {
		if strings.Contains(n, "node_modules/x") {
			t.Error(n)
		}
	}
	_, body, err = b.download(M{"paths": []string{b.d + "/p"}, "format": "tar"})
	if err != nil {
		t.Fatal(err)
	}
	g, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r := tar.NewReader(g)
	link := false
	for {
		h, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		link = link || (h.Typeflag == tar.TypeSymlink && h.Linkname == "/etc/passwd")
	}
	if !link {
		t.Error("the link was not kept as a link")
	}
	if n := b.audit("files.download", "done"); n != 2 {
		t.Error("records:", n)
	}
	b.dev.Refused("files.list", M{"path": b.d, "x": 1}, "", "INVALID")
}

func TestFIL05_T02_SomeMayNotBeRead(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root may read everything")
	}
	b := start(t)
	b.put("p/a", "a")
	os.Chmod(b.put("p/no", "x"), 0)
	_, body, err := b.download(M{"paths": []string{b.d + "/p"}})
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range z.File {
		if strings.Contains(f.Name, "please read") {
			r, _ := f.Open()
			x, _ := io.ReadAll(r)
			if !strings.Contains(string(x), "p/no") {
				t.Errorf("%s", x)
			}
			return
		}
	}
	t.Error("no list in the archive")
}

func TestFIL06_T01_Batch(t *testing.T) {
	b := start(t)
	for i := range 5 {
		b.put(fmt.Sprintf("photo%d.jpg", i+1), fmt.Sprint(i+1))
	}
	items := []M{}
	for i := range 4 {
		items = append(items, M{"from": fmt.Sprintf("photo%d.jpg", i+1), "to": fmt.Sprintf("photo%d.jpg", i+2)})
	}
	items = append(items, M{"from": "photo5.jpg", "to": "photo1.jpg"}) // a circle
	var out renamed
	b.dev.Do("files.rename", M{"folder": b.d, "items": items, "pattern": "counter"}, "", &out)
	for i := range 4 {
		b.want(fmt.Sprintf("photo%d.jpg", i+2), fmt.Sprint(i+1))
	}
	b.want("photo1.jpg", "5")
	b.undo(out.undone.Undo)
	for i := range 5 {
		b.want(fmt.Sprintf("photo%d.jpg", i+1), fmt.Sprint(i+1))
	}
	if len(b.names("")) != 5 {
		t.Error(b.names(""))
	}
}

func TestFIL06_T02_Plan(t *testing.T) {
	b := start(t)
	b.put("a1.jpg", "")
	b.put("a2.jpg", "")
	b.put("taken.jpg", "keep")
	plan := func(p M) (out []filapi.Planned) {
		b.dev.Do("files.rename.plan", M{"folder": b.d, "names": []string{"a1.jpg", "a2.jpg"}, "pattern": p}, "", &out)
		return out
	}
	if p := plan(M{"mode": "counter", "text": "photo-", "start": 9, "digits": 2, "keepEnding": true}); p[0].To != "photo-09.jpg" || p[1].To != "photo-10.jpg" || p[0].Problem != "" {
		t.Errorf("%+v", p)
	}
	if p := plan(M{"mode": "replace", "find": "a1", "with": "a2", "keepEnding": true}); p[0].Problem == "" || p[0].Suggestion == "" {
		t.Errorf("%+v", p)
	}
	if p := plan(M{"mode": "replace", "find": "a1", "with": "taken", "keepEnding": true}); p[0].Problem != "taken" {
		t.Errorf("%+v", p)
	}
	if p := plan(M{"mode": "replace", "find": "a", "with": "x/", "keepEnding": true}); p[0].Problem != "invalid" {
		t.Errorf("%+v", p)
	}
	if _, err := b.dev.Try("files.rename", M{"folder": b.d, "items": []M{{"from": "a1.jpg", "to": "x.jpg"}, {"from": "a2.jpg", "to": "taken.jpg"}}}, ""); err == nil {
		t.Error("renamed over a file")
	}
	b.want("taken.jpg", "keep")
	if !slices.Equal(b.names(""), []string{"a1.jpg", "a2.jpg", "taken.jpg"}) {
		t.Error("half a batch:", b.names(""))
	}
}

func TestFIL06_T04_LetterCase(t *testing.T) {
	b := start(t)
	b.put("readme", "x")
	b.dev.Do("files.rename", M{"folder": b.d, "items": []M{{"from": "readme", "to": "README"}}}, "", nil)
	if !slices.Equal(b.names(""), []string{"README"}) {
		t.Error(b.names(""))
	}
}

func TestFIL07_T01_CopyMoveUndo(t *testing.T) {
	b := start(t)
	b.put("src/a", "a")
	b.put("src/deep/b", "b")
	os.Symlink("a", b.d+"/src/l")
	os.Chmod(b.d+"/src/a", 0o600)
	os.Mkdir(b.d+"/to", 0o755)
	j := b.job("files.transfer", M{"paths": []string{b.d + "/src"}, "to": b.d + "/to"}, "")
	if j.State != "succeeded" {
		t.Fatal(j.State, j.Error)
	}
	b.want("to/src/deep/b", "b")
	if l, _ := os.Readlink(b.d + "/to/src/l"); l != "a" {
		t.Error("link:", l)
	}
	if st, err := os.Stat(b.d + "/to/src/a"); err != nil || st.Mode().Perm() != 0o600 {
		t.Error("mode")
	}
	b.undo(result[transferred](t, j).undone.Undo)
	if len(b.names("to")) != 0 {
		t.Error(b.names("to"))
	}
	j = b.job("files.transfer", M{"paths": []string{b.d + "/src"}, "to": b.d + "/to", "move": true}, "")
	b.want("to/src/a", "a")
	b.want("src/a", "(missing)")
	b.undo(result[transferred](t, j).undone.Undo)
	b.want("src/a", "a")
	if n := b.audit("files.transfer", ""); n < 2 {
		t.Error("records:", n)
	}
}

func TestFIL07_T04_IntoItself(t *testing.T) {
	b := start(t)
	b.put("p/q/a", "a")
	for _, mv := range []bool{true, false} {
		if _, err := b.dev.Try("files.transfer", M{"paths": []string{b.d + "/p"}, "to": b.d + "/p/q", "move": mv}, ""); err == nil {
			t.Error("move", mv)
		}
	}
	os.Symlink("p/q", b.d+"/alias")
	if _, err := b.dev.Try("files.transfer", M{"paths": []string{b.d + "/p"}, "to": b.d + "/alias", "move": true}, ""); err == nil {
		t.Error("through a link")
	}
	b.want("p/q/a", "a")
}

func TestFIL07_T06_Conflicts(t *testing.T) {
	b := start(t)
	b.put("s/d/new", "new")
	b.put("s/d/same", "from")
	b.put("t/d/same", "there")
	b.put("t/d/own", "own")
	in := func(c, inside string) M {
		m := M{"paths": []string{b.d + "/s/d"}, "to": b.d + "/t", "conflict": c}
		if inside != "" {
			m["inside"] = inside
		}
		return m
	}
	f := b.dev.Refused("files.transfer", in("", ""), "", "FIL-NAMES-TAKEN")
	if f.Data["count"] != 1 {
		t.Error(f.Data)
	}
	b.dev.Refused("files.transfer", in("maybe", ""), "", "INVALID")
	b.job("files.transfer", in("skip", ""), "")
	b.want("t/d/new", "(missing)")
	j := b.job("files.transfer", in("merge", "skip"), "")
	b.want("t/d/new", "new")
	b.want("t/d/same", "there")
	b.want("t/d/own", "own")
	if j.State != "succeeded" {
		t.Error(j.Error)
	}
	j = b.job("files.transfer", in("replace", ""), "")
	b.want("t/d/own", "(missing)")
	b.want("t/d/same", "from")
	b.undo(result[transferred](t, j).undone.Undo)
	b.want("t/d/own", "own")
	b.want("t/d/same", "there")
	b.job("files.transfer", in("keepBoth", ""), "")
	if len(b.names("t")) != 2 {
		t.Error(b.names("t"))
	}
}

func TestFIL07_T03_StopAndContinue(t *testing.T) {
	b := start(t)
	n := 300
	if runtime.GOOS == "linux" {
		n = 3000 // copies faster
	}
	for i := range n {
		b.put(fmt.Sprintf("s/%d/f%d", i%30, i), strings.Repeat("x", 3000))
	}
	os.Mkdir(b.d+"/t", 0o755)
	var j core.JobInfo
	b.dev.Do("files.transfer", M{"paths": []string{b.d + "/s"}, "to": b.d + "/t", "verify": true}, "", &j)
	for range 200 { // in the middle, if possible
		if i, _ := b.Jobs.Get(context.Background(), j.ID); i.Done > 0 || i.EndedAt != "" {
			break
		}
		time.Sleep(time.Millisecond)
	}
	_, _ = b.dev.Try("jobs.stop", M{"id": j.ID}, "")
	j = b.WaitJob(j.ID)
	t.Log(j.State, j.Done, "of", j.Total)
	if j.State != "stopped" {
		t.Skip("was faster than the stop:", j.State)
	}
	if n := b.names("t"); slices.Contains(n, "s") {
		t.Error("an unfinished copy is visible as finished")
	}
	var list []unfinished
	b.dev.Do("files.transfer.unfinished", M{}, "", &list)
	if len(list) != 1 {
		t.Fatal(list)
	}
	b.As("Owner").Refused("files.transfer.continue", M{"id": list[0].ID}, "", "FIL-NO-TRANSFER")
	j = b.job("files.transfer.continue", M{"id": list[0].ID}, "")
	if j.State != "succeeded" {
		t.Fatal(j.State, j.Error)
	}
	b.want("t/s/29/f299", strings.Repeat("x", 3000))
	if len(b.names("t")) != 1 {
		t.Error(b.names("t"))
	}
	b.dev.Do("files.transfer.unfinished", M{}, "", &list)
	if len(list) != 0 {
		t.Error(list)
	}
}

func TestFIL08_T01_TrashAndRestore(t *testing.T) {
	b := start(t)
	b.put("p/a", "a")
	os.Chmod(b.d+"/p/a", 0o640)
	var out trashed
	b.dev.Do("files.trash", M{"paths": []string{b.d + "/p"}}, "", &out)
	if len(b.names("")) != 0 {
		t.Fatal(b.names(""))
	}
	var l trashList
	b.dev.Do("files.trash.list", M{}, "", &l)
	if len(l.Entries) != 1 || l.Entries[0].Path != Name(b.d+"/p") || l.KeepDays != 30 || l.Percent != 10 {
		t.Fatalf("%+v", l)
	}
	ref := M{"id": l.Entries[0].ID, "root": l.Entries[0].Root}
	b.dev.Do("files.trash.restore", M{"entries": []M{ref}}, "", nil)
	b.want("p/a", "a")
	if st, _ := os.Stat(b.d + "/p/a"); st.Mode().Perm() != 0o640 {
		t.Error("mode")
	}
	b.dev.Do("files.trash", M{"paths": []string{b.d + "/p"}}, "", &out)
	b.undo(out.undone.Undo)
	b.want("p/a", "a")
}

func TestFIL08_T03_OldPlaceIsGone(t *testing.T) {
	b := start(t)
	b.put("x/y/f", "f")
	var out trashed
	b.dev.Do("files.trash", M{"paths": []string{b.d + "/x/y/f"}}, "", &out)
	os.RemoveAll(b.d + "/x")
	ref := []M{{"id": out.Entries[0].ID, "root": out.Entries[0].Root}}
	b.dev.Refused("files.trash.restore", M{"entries": ref}, "", "FIL-08-E2")
	b.dev.Do("files.trash.restore", M{"entries": ref, "createFolder": true}, "", nil)
	b.want("x/y/f", "f")
	b.dev.Do("files.trash", M{"paths": []string{b.d + "/x/y/f"}}, "", &out)
	b.put("x/y/f", "newer")
	ref = []M{{"id": out.Entries[0].ID, "root": out.Entries[0].Root}}
	if _, err := b.dev.Try("files.trash.restore", M{"entries": ref}, ""); err == nil {
		t.Error("restored over a newer file")
	}
	b.want("x/y/f", "newer")
	b.dev.Do("files.trash.restore", M{"entries": ref, "conflict": "keepBoth"}, "", nil)
	b.want("x/y/f", "newer")
	if len(b.names("x/y")) != 2 {
		t.Error(b.names("x/y"))
	}
}

func TestFIL08_T06_ForeignTrash(t *testing.T) {
	b := start(t)
	b.put("v/files/abcdefghijklmnop1", "victim")
	for _, r := range []string{b.d + "/v", b.d, "/etc", b.home + "/.local/share/nova/trash/../../../../work/v"} {
		for _, id := range []string{"abcdefghijklmnop1", "../../../work/v/files/abcdefghijklmnop1"} {
			if _, err := b.dev.Try("files.trash.restore", M{"entries": []M{{"id": id, "root": r}}, "to": b.d}, ""); err == nil {
				t.Error("restored from", r)
			}
			var j core.JobInfo
			if raw, err := b.dev.Confirmed().Try("files.trash.empty", M{"entries": []M{{"id": id, "root": r}}}, "trash"); err == nil {
				_ = json.Unmarshal(raw, &j)
				b.WaitJob(j.ID)
			}
		}
	}
	b.want("v/files/abcdefghijklmnop1", "victim")
	// Open to others: not used as a trash.
	os.MkdirAll(b.home+"/.local/share/nova/trash", 0o777)
	os.Chmod(b.home+"/.local/share/nova/trash", 0o777)
	b.put("f", "f")
	var out trashed
	if raw, err := b.dev.Try("files.trash", M{"paths": []string{b.d + "/f"}}, ""); err == nil {
		_ = json.Unmarshal(raw, &out)
		if strings.HasPrefix(string(out.Entries[0].Root), b.home+"/.local") {
			t.Error("used a trash that is open to others")
		}
		b.undo(out.undone.Undo)
	}
}

func TestFIL08_T09_NightlySweep(t *testing.T) {
	b := start(t)
	b.put("old", "o")
	b.put("new", "n")
	var out trashed
	b.dev.Do("files.trash", M{"paths": []string{b.d + "/old"}}, "", &out)
	p := string(out.Entries[0].Root) + "/info/" + out.Entries[0].ID + ".json"
	raw, _ := os.ReadFile(p)
	var in map[string]any
	_ = json.Unmarshal(raw, &in)
	in["deletedAt"] = time.Now().Add(-31 * 24 * time.Hour)
	raw, _ = json.Marshal(in)
	os.WriteFile(p, raw, 0o600)
	b.dev.Do("files.trash", M{"paths": []string{b.d + "/new"}}, "", nil)
	b.m.sweepOnce(context.Background(), "2026-01-01")
	b.m.sweepOnce(context.Background(), "2026-01-01")
	var l trashList
	b.dev.Do("files.trash.list", M{}, "", &l)
	if len(l.Entries) != 1 || l.Entries[0].Path.Base() != "new" {
		t.Errorf("%+v", l.Entries)
	}
	if b.audit("files.trash.sweep", "") != 1 {
		t.Error("record")
	}
}

func TestFIL09_T01_NeedsNameAndIdentity(t *testing.T) {
	b := start(t)
	b.put("p/a", "a")
	b.put("keep/b", "b")
	os.Symlink(b.d+"/keep", b.d+"/p/link")
	in := M{"paths": []string{b.d + "/p"}}
	if _, err := b.dev.Try("files.delete", in, "p"); err == nil {
		t.Error("without identity check")
	}
	if _, err := b.dev.Confirmed().Try("files.delete", in, "q"); err == nil {
		t.Error("with a wrong name")
	}
	b.want("p/a", "a")
	j := b.job("files.delete", in, "p")
	out := result[filapi.DeletedOut](t, j)
	if j.State != "succeeded" || len(out.Gone) != 1 {
		t.Error(j.State, out)
	}
	b.want("p/a", "(missing)")
	b.want("keep/b", "b")
	b.put("many/a", "a")
	b.put("many/b", "b")
	b.job("files.delete", M{"paths": []string{b.d + "/many/a", b.d + "/many/b"}}, "many")
	if len(b.names("many")) != 0 {
		t.Error(b.names("many"))
	}
	b.put("t", "t")
	b.dev.Do("files.trash", M{"paths": []string{b.d + "/t"}}, "", nil)
	if j := b.job("files.trash.empty", M{}, "trash"); j.State != "succeeded" {
		t.Error(j.Error)
	}
	b.dev.Confirmed().Refused("files.trash.empty", M{}, "trash", "FIL-TRASH-EMPTY")
}

func TestFIL09_T04_ProtectedFolders(t *testing.T) {
	b := start(t)
	for _, p := range []string{"/", "/etc", "/usr", "/usr/bin", "/bin", b.home, filepath.Dir(b.home)} {
		if _, err := b.dev.Confirmed().Try("files.delete", M{"paths": []string{p}}, Name(p).Base().Display()); err == nil {
			t.Error("deleting", p)
		}
		if _, err := b.dev.Try("files.trash", M{"paths": []string{p}}, ""); err == nil {
			t.Error("trashed", p)
		}
	}
	time.Sleep(300 * time.Millisecond)
	if _, err := os.Stat(b.d); err != nil {
		t.Fatal(err)
	}
}

func TestFIL09_T05_Stopped(t *testing.T) {
	b := start(t)
	for i := range 6000 {
		b.put(fmt.Sprintf("s/%d/f%d", i%30, i), "x")
	}
	var j core.JobInfo
	b.dev.Confirmed().Do("files.delete", M{"paths": []string{b.d + "/s"}}, "s", &j)
	b.dev.Do("jobs.stop", M{"id": j.ID}, "", nil)
	j = b.WaitJob(j.ID)
	out := result[filapi.DeletedOut](t, j)
	left := 0
	filepath.WalkDir(b.d+"/s", func(_ string, e os.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			left++
		}
		return nil
	})
	if j.State != "stopped" && j.State != "succeeded" {
		t.Error(j.State, j.Error)
	}
	if j.State == "stopped" && int(out.Files)+left != 6000 {
		// Folders may be counted as well.
		if int(out.Files)+left < 6000 || int(out.Files)+left > 6031 {
			t.Error(out.Files, left)
		}
	}
	t.Log(j.State, j.Error, out.Files, "gone,", left, "left")
}
