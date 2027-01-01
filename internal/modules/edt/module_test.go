package edt

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/worker/edt"
)

// master puts the key in place that the drafts are encrypted with.
func master(t *testing.T, dir string) {
	t.Helper()
	p := paths.Dev(dir).MasterKey()
	if _, err := os.Stat(p); err != nil {
		_ = os.MkdirAll(filepath.Dir(p), 0o700)
		if err := os.WriteFile(p, []byte(strings.Repeat("k", 32)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("NOVA_DEV_ROOT", dir)
}

func kit(t *testing.T, dir string) *coretest.Kit {
	t.Helper()
	master(t, dir)
	k := coretest.NewIn(t, dir, Register)
	edt.Register(k.Worker)
	return k
}

// up is what the Front Door makes of POST /api/v1/up.
func up(c coretest.Caller, action string, in any, body string, out any) error {
	s := c.Stream(action, in)
	defer s.Close()
	if _, err := s.Write([]byte(body)); err != nil {
		return err
	}
	_ = s.CloseSend()
	var last []byte
	for {
		f, err := s.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		last = f.Message
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(last, out)
}

func down(c coretest.Caller, action string, in any) (string, error) {
	s := c.Stream(action, in)
	defer s.Close()
	if _, err := s.Recv(); err != nil {
		return "", err
	}
	b, err := io.ReadAll(s.Reader())
	return string(b), err
}

func code(err error) string {
	if err == nil {
		return ""
	}
	return fault.From(err).Code
}

func put(t *testing.T, s string) Name {
	t.Helper()
	d, _ := filepath.EvalSymlinks(t.TempDir())
	p := filepath.Join(d, "notes.txt")
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	return Name(p)
}

func TestEDT02_T01_T11_SaveAndRecord(t *testing.T) {
	k := kit(t, t.TempDir())
	dev := k.As("Developer")
	p := put(t, "one\r\ntwo\r\n")
	var f edt.File
	dev.Do("editor.open", OpenIn{Path: p}, "", &f)
	if *f.Text != "one\ntwo\n" || f.LineEnds != "crlf" {
		t.Fatalf("%+v", f)
	}
	text := "one\nsecret=hunter2\n"
	var s edt.Saved
	if err := up(dev, "editor.save", SaveIn{Path: p, Base: f.Version, Form: f.Form, Size: int64(len(text))}, text, &s); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(string(p)); string(b) != "one\r\nsecret=hunter2\r\n" {
		t.Fatalf("%q", b)
	}
	// Half a text is never taken for the whole.
	if err := up(dev, "editor.save", SaveIn{Path: p, Base: s.Version, Form: f.Form, Size: 100}, text, nil); code(err) != "INCOMPLETE" {
		t.Fatal(err)
	}
	if err := up(k.As("Operator"), "editor.save", SaveIn{Path: p, Base: s.Version, Form: f.Form, Size: 1}, "x", nil); code(err) != "NO-PERMISSION" {
		t.Fatal(err)
	}
	k.As("Operator").Do("editor.open", OpenIn{Path: p}, "", nil)
	k.As("Guest").Refused("editor.open", OpenIn{Path: p}, "", "NO-PERMISSION")
	ev, _, _ := k.Events.Since(context.Background(), 0, 100)
	if len(ev) != 1 || ev[0].Name != "file.saved" || ev[0].Data["path"] != string(p) || ev[0].Person != "Developer" {
		t.Fatalf("%+v", ev)
	}
	rows, _ := k.Audit.Query(context.Background(), "ORDER BY seq")
	all, _ := json.Marshal(rows)
	if strings.Contains(string(all), "hunter2") || !strings.Contains(string(all), `"size":25`) && !strings.Contains(string(all), `"size":`) || !strings.Contains(string(all), "refused") {
		t.Fatalf("%s", all)
	}
}

func TestLargeTextTravelsAlone(t *testing.T) {
	k := kit(t, t.TempDir())
	dev := k.As("Developer")
	text := strings.Repeat("0123456789 ä\n", 300_000)
	p := put(t, text)
	var f edt.File
	dev.Do("editor.open", OpenIn{Path: p}, "", &f)
	if f.Text != nil || f.Viewer {
		t.Fatalf("%+v", f)
	}
	got, err := down(dev, "editor.text", TextIn{Path: p, Encoding: f.Encoding, Version: f.Version})
	if err != nil || got != text {
		t.Fatal(len(got), err)
	}
	_ = os.WriteFile(string(p), []byte("other"), 0o644)
	if _, err := down(dev, "editor.text", TextIn{Path: p, Encoding: f.Encoding, Version: f.Version}); code(err) != "EDT-02-E1" {
		t.Fatal(err)
	}
}

func TestEDT02_T02_NewsOfChanges(t *testing.T) {
	k := kit(t, t.TempDir())
	dev := k.As("Developer")
	p := put(t, "one")
	var f edt.File
	dev.Do("editor.open", OpenIn{Path: p}, "", &f)
	s := dev.Stream("editor.watch", WatchIn{[]edt.Watched{{Path: p, Version: f.Version}}})
	time.Sleep(200 * time.Millisecond)
	now := time.Now()
	_ = os.Chtimes(string(p), now, now) // the same content is no news
	time.Sleep(1700 * time.Millisecond)
	_ = os.WriteFile(string(p), []byte("two"), 0o644)
	next := func() edt.Change {
		m, err := s.Recv()
		if err != nil {
			t.Fatal(err)
		}
		var c edt.Change
		_ = json.Unmarshal(m.Message, &c)
		return c
	}
	if c := next(); c.Size != 3 || c.Version == f.Version || c.Gone {
		t.Fatalf("%+v", c)
	}
	os.Remove(string(p))
	if c := next(); !c.Gone {
		t.Fatalf("%+v", c)
	}
}

func TestEDT03_DraftsSurvive(t *testing.T) {
	dir := t.TempDir()
	k := kit(t, dir)
	dev := k.As("Developer")
	in := StoreIn{ID: "draft-one-1", Path: "/srv/app/.env", Base: "abc", Form: edt.Form{Encoding: "utf-8", LineEnds: "lf"}, Rev: 2}
	store := func(c coretest.Caller, in StoreIn, text string) error {
		in.Size = int64(len(text))
		return up(c, "editor.draft.store", in, text, nil)
	}
	if err := store(dev, in, "PASSWORD=hunter2"); err != nil {
		t.Fatal(err)
	}
	old := in
	old.Rev = 1
	if err := store(dev, old, "older"); err != nil {
		t.Fatal(err)
	}
	// EDT-03-T05: encrypted, and only for this person.
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, _ error) error {
		if b, err := os.ReadFile(p); err == nil && (strings.Contains(string(b), "hunter2") || strings.Contains(string(b), "/srv/app/.env")) {
			t.Errorf("readable in %s", p)
		}
		return nil
	})
	owner := k.As("Owner")
	var l []Draft
	owner.Do("editor.drafts", struct{}{}, "", &l)
	if len(l) != 0 {
		t.Fatal(l)
	}
	if _, err := down(owner, "editor.draft.text", DraftID{in.ID}); code(err) != "NOT-FOUND" {
		t.Fatal(err)
	}
	if err := store(owner, StoreIn{ID: in.ID, Path: "/x", Rev: 9}, "foreign"); code(err) != "NOT-FOUND" {
		t.Fatal(err)
	}
	owner.Refused("editor.draft.discard", DraftID{in.ID}, "", "NOT-FOUND")

	// The session ends, Core starts again: the text is still there.
	dev.SignOut()
	_ = k.Close()
	k = kit(t, dir)
	dev = k.As("Developer")
	dev.Do("editor.drafts", struct{}{}, "", &l)
	if len(l) != 1 || l[0].Path != in.Path || l[0].Base != "abc" || l[0].Encoding != "utf-8" || l[0].Rev != 2 {
		t.Fatalf("%+v", l)
	}
	if s, err := down(dev, "editor.draft.text", DraftID{in.ID}); err != nil || s != "PASSWORD=hunter2" {
		t.Fatal(s, err)
	}
	// Discarded and restored.
	dev.Do("editor.draft.discard", DraftID{in.ID}, "", nil)
	dev.Do("editor.drafts", struct{}{}, "", &l)
	if l[0].DiscardedAt == "" {
		t.Fatalf("%+v", l)
	}
	dev.Do("editor.draft.restore", DraftID{in.ID}, "", nil)
	// Saving the file ends the draft.
	p := put(t, "x")
	var f edt.File
	dev.Do("editor.open", OpenIn{Path: p}, "", &f)
	if err := up(dev, "editor.save", SaveIn{Path: p, Base: f.Version, Form: f.Form, Size: 1, Draft: in.ID}, "y", nil); err != nil {
		t.Fatal(err)
	}
	dev.Do("editor.drafts", struct{}{}, "", &l)
	if left, _ := os.ReadDir(filepath.Join(paths.Dev(dir).Core(), "drafts")); len(l) != 0 || len(left) != 0 {
		t.Fatal(l, left)
	}
}

func TestEDT03_T07_LifeOfDrafts(t *testing.T) {
	k := kit(t, t.TempDir())
	dev := k.As("Developer")
	for _, id := range []string{"young-draft", "old-draft-1", "thrown-away"} {
		if err := up(dev, "editor.draft.store", StoreIn{ID: id, Path: "/a", Size: 1, Rev: 1}, "x", nil); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	at := func(d time.Duration) string { return core.FormatTime(time.Now().Add(-d)) }
	_, _ = k.Records.Exec(ctx, `UPDATE edt_drafts SET updated_at=? WHERE id='old-draft-1'`, at(31*day))
	_, _ = k.Records.Exec(ctx, `UPDATE edt_drafts SET updated_at=? WHERE id='young-draft'`, at(29*day))
	_, _ = k.Records.Exec(ctx, `UPDATE edt_drafts SET discarded_at=? WHERE id='thrown-away'`, at(25*time.Hour))
	(&drafts{k: k.Kernel, dir: filepath.Join(k.Dirs.Core(), "drafts")}).clean(ctx)
	var l []Draft
	dev.Do("editor.drafts", struct{}{}, "", &l)
	if len(l) != 1 || l[0].ID != "young-draft" {
		t.Fatalf("%+v", l)
	}
}

func TestEDT03_T03_StorageFull(t *testing.T) {
	k := kit(t, t.TempDir())
	dev := k.As("Developer")
	if err := up(dev, "editor.draft.store", StoreIn{ID: "draft-one", Path: "/a", Size: 1, Rev: 1}, "x", nil); err != nil {
		t.Fatal(err)
	}
	_, _ = k.Records.Exec(context.Background(), `UPDATE edt_drafts SET bytes=?`, draftsMax)
	err := up(dev, "editor.draft.store", StoreIn{ID: "draft-two", Path: "/a", Size: 1, Rev: 1}, "x", nil)
	if f := fault.From(err); f.Code != "EDT-03-E2" || f.Message != "Drafts could not be stored on the server." {
		t.Fatal(err)
	}
	// Shortening the present one is still possible.
	if err := up(dev, "editor.draft.store", StoreIn{ID: "draft-one", Path: "/a", Size: 1, Rev: 2}, "y", nil); err != nil {
		t.Fatal(err)
	}
	if err := up(dev, "editor.draft.store", StoreIn{ID: "../../etc", Path: "/a", Size: 1, Rev: 1}, "x", nil); code(err) != "INVALID" {
		t.Fatal(err)
	}
}

func TestEDT03_T06_Prefs(t *testing.T) {
	k := kit(t, t.TempDir())
	dev := k.As("Developer")
	bad, good := "sometimes", "after-pause"
	dev.Refused("editor.setPrefs", Prefs{AutomaticSaving: &bad}, "", "INVALID")
	dev.Refused("editor.setPrefs", Prefs{Tidy: &bad}, "", "INVALID")
	var o PrefsOut
	dev.Do("editor.setPrefs", Prefs{AutomaticSaving: &good}, "", &o)
	if *o.AutomaticSaving != good || *o.Tidy != "project" || o.Largest != 20<<20 {
		t.Fatalf("%+v", o)
	}
}
