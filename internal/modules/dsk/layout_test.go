package dsk

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
)

type obj = map[string]any

func layoutOf(windows int, mark string) obj {
	l := []obj{}
	for range windows {
		l = append(l, obj{"id": mark})
	}
	return obj{"v": 1, "desk": obj{"windows": l}}
}

func owner(t *testing.T, c *rpc.Call) (o Owner) {
	t.Helper()
	f, err := c.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(f.Message, &o); err != nil {
		t.Fatal(err)
	}
	return o
}

const pageA, pageB = "page-aaaa", "page-bbbb"

// Two devices: only one of them stores, and the other one learns of it.
func TestDSK06_T01_TakeOver(t *testing.T) {
	k := coretest.New(t, Register)
	me := k.As("Developer")
	a := me.Stream("desktop.continue", PageIn{pageA, "Firefox on Linux"})
	if o := owner(t, a); !o.Mine {
		t.Fatalf("%+v", o)
	}
	b := me.Stream("desktop.continue", PageIn{pageB, "Safari on iPhone"})
	if o := owner(t, b); o.Mine || o.Device != "Firefox on Linux" || o.Since == "" {
		t.Fatalf("%+v", o)
	}
	me.Do("desktop.layout.set", obj{"layout": layoutOf(1, "a"), "page": pageA}, "", nil)
	me.Refused("desktop.layout.set", obj{"layout": layoutOf(2, "b"), "page": pageB}, "", "DSK-ELSEWHERE")
	me.Do("desktop.take", PageIn{Page: pageB}, "", nil)
	if o := owner(t, a); o.Mine || o.Device != "Safari on iPhone" {
		t.Fatalf("%+v", o)
	}
	me.Refused("desktop.layout.set", obj{"layout": layoutOf(1, "a"), "page": pageA}, "", "DSK-ELSEWHERE")
	me.Do("desktop.layout.set", obj{"layout": layoutOf(2, "b"), "page": pageB}, "", nil)
	// Another person is not touched by any of it.
	if o := owner(t, k.As("Viewer").Stream("desktop.continue", PageIn{Page: pageA})); !o.Mine {
		t.Fatalf("%+v", o)
	}
	// The second device is closed: the first one may go on.
	b.Close()
	for o := owner(t, a); !o.Mine; o = owner(t, a) {
	}
	me.Do("desktop.layout.set", obj{"layout": layoutOf(1, "a"), "page": pageA}, "", nil)
	me.Refused("desktop.take", PageIn{Page: "x"}, "", "INVALID")
	me.Refused("desktop.take", PageIn{pageA, strings.Repeat("x", 61)}, "", "INVALID")
}

func TestDSK06_T03_EarlierLayouts(t *testing.T) {
	k := coretest.New(t, Register)
	me := k.As("Developer")
	for i := range 9 {
		me.Do("desktop.layout.set", obj{"layout": layoutOf(i+1, "a"), "keep": true}, "", nil)
	}
	var l struct{ Layouts []Earlier }
	me.Do("desktop.layouts", nil, "", &l)
	if len(l.Layouts) != layoutsKept || l.Layouts[0].Windows != 8 || l.Layouts[4].Windows != 4 {
		t.Fatalf("%+v", l)
	}
	var out LayoutOut
	me.Do("desktop.layouts.get", EarlierIn{l.Layouts[0].ID}, "", &out)
	if n, _ := countOf(string(out.Layout)); n != 8 {
		t.Fatalf("%s", out.Layout)
	}
	k.As("Viewer").Refused("desktop.layouts.get", EarlierIn{l.Layouts[0].ID}, "", "NOT-FOUND")
	// Moving windows for half an hour fills nothing.
	for i := range 3 {
		me.Do("desktop.layout.set", obj{"layout": layoutOf(i+1, "b")}, "", nil)
	}
	me.Do("desktop.layouts", nil, "", &l)
	if l.Layouts[0].Windows != 8 {
		t.Fatalf("%+v", l)
	}
	// A damaged one never keeps anybody out, and the earlier ones are there.
	if err := k.Tx(t.Context(), func(tx *sql.Tx) error { _, err := tx.Exec(`UPDATE dsk_layout SET layout='{"v":1,'`); return err }); err != nil {
		t.Fatal(err)
	}
	me.Do("desktop.layout.get", nil, "", &out)
	if !out.Damaged || string(out.Layout) != "null" {
		t.Fatalf("%+v", out)
	}
	me.Do("desktop.layout.set", obj{"layout": layoutOf(1, "c"), "keep": true}, "", nil)
	me.Do("desktop.layouts", nil, "", &l)
	if len(l.Layouts) != layoutsKept {
		t.Fatalf("%+v", l)
	}
}

func TestDSK10_T02_Picture(t *testing.T) {
	k := coretest.New(t, Register)
	me := k.As("Developer")
	put := func(b []byte) (id string, err error) {
		c := me.Stream("desktop.picture.set", nil)
		for len(b) > 0 {
			n := min(len(b), 32<<10)
			if _, err := c.Write(b[:n]); err != nil {
				break
			}
			b = b[n:]
		}
		_ = c.CloseSend()
		f, err := c.Recv()
		if err != nil {
			return "", err
		}
		var out PictureOut
		return out.ID, json.Unmarshal(f.Message, &out)
	}
	png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{7}, 100<<10)...)
	if id, err := put(png); err != nil || id == "" {
		t.Fatal(id, err)
	}
	c := me.Stream("desktop.picture", nil)
	f, err := c.Recv()
	if err != nil || !strings.Contains(string(f.Message), `"image/png"`) {
		t.Fatalf("%s %v", f.Message, err)
	}
	var got []byte
	for {
		f, err := c.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, f.Data...)
	}
	if !bytes.Equal(got, png) {
		t.Fatal(len(got))
	}
	if _, err := put([]byte(`<svg onload="alert(1)">`)); fault.From(err).Code != "INVALID" {
		t.Fatal(err)
	}
	if _, err := put(append([]byte("\xff\xd8\xff"), make([]byte, pictureMax)...)); fault.From(err).Code != "DSK-10-E1" {
		t.Fatal(err)
	}
	if _, err := k.As("Viewer").Stream("desktop.picture", nil).Recv(); fault.From(err).Code != "NOT-FOUND" {
		t.Fatal("the picture of somebody else", err)
	}
	me.Do("desktop.picture.remove", nil, "", nil)
	if _, err := me.Stream("desktop.picture", nil).Recv(); fault.From(err).Code != "NOT-FOUND" {
		t.Fatal(err)
	}
}

type thing struct {
	Thing string `json:"thing"`
}

func (in thing) Object() core.Object { return core.Object{Kind: "thing", ID: in.Thing, Name: "Shop"} }

func TestDSK16_E1_WhoDeletedIt(t *testing.T) {
	k := coretest.New(t, Register, func(k *core.Kernel) error {
		core.Handle(k, core.Action{Name: "things.delete", Feature: "DSK-16", Permission: core.SignedIn, Risk: core.Change}, func(*core.Ctx, thing) (struct{}, error) { return struct{}{}, nil })
		return nil
	})
	k.As("Developer").Do("things.delete", thing{"t1"}, "", nil)
	look := func(role string) (g Gone) {
		k.As(role).Do("desktop.link.look", ThingIn{"thing", "t1"}, "", &g)
		return g
	}
	if g := look("Owner"); !g.Deleted || g.By != "Developer" || g.At == "" || g.Name != "Shop" || !g.History {
		t.Fatalf("%+v", g)
	}
	if g := look("Developer"); !g.Deleted {
		t.Fatalf("their own deletion: %+v", g)
	}
	if g := look("Viewer"); g.Deleted || g.By != "" || g.History {
		t.Fatalf("says too much: %+v", g)
	}
}

func TestDSK13_E1_SendALink(t *testing.T) {
	k := coretest.New(t, Register)
	me := k.As("Developer")
	me.Do("desktop.link.send", LinkIn{"#/files?path=%2Fsrv", "Files: /srv"}, "", nil)
	l := list(me)
	if len(l.Items) != 1 || l.Items[0].Object == nil || l.Items[0].Object.ID != "#/files?path=%2Fsrv" {
		t.Fatalf("%+v", l)
	}
	if len(list(k.As("Viewer")).Items) != 0 {
		t.Fatal("somebody else got it")
	}
	for _, bad := range []string{"https://evil.example", "//evil.example", "javascript:alert(1)", "#/../x", "#/files?a b", ""} {
		me.Refused("desktop.link.send", LinkIn{bad, "x"}, "", "INVALID")
	}
	me.Refused("desktop.link.send", LinkIn{"#/files", " "}, "", "INVALID")
}

func TestDSK05_T07_WorkspaceOfAProject(t *testing.T) {
	k := coretest.New(t, Register, func(k *core.Kernel) error {
		k.Locate("project", func(_ context.Context, _ *core.Person, o core.Object) ([]core.Object, bool) {
			return []core.Object{{Kind: "project", ID: o.ID, Project: o.ID}}, true
		})
		return nil
	})
	in := func(v any) obj { return obj{"project": "p1", "workspace": v} }
	dev := k.As("Developer")
	dev.Do("desktop.workspace.set", in(obj{"name": "Release"}), "", nil)
	var out WorkspaceOut
	k.As("Viewer").Do("desktop.workspace.get", obj{"project": "p1"}, "", &out)
	if !strings.Contains(string(out.Workspace), "Release") || out.By != "Developer" {
		t.Fatalf("%+v", out)
	}
	k.As("Viewer").Refused("desktop.workspace.set", in(obj{}), "", "NO-PERMISSION")
	dev.Refused("desktop.workspace.set", in([]int{1}), "", "INVALID")
	dev.Refused("desktop.workspace.set", in(obj{"x": strings.Repeat("a", spaceMax)}), "", "TOO-LARGE")
	k.Emit("project.deleted", core.Object{Kind: "project", ID: "p1"}, nil)
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		out = WorkspaceOut{}
		dev.Do("desktop.workspace.get", obj{"project": "p1"}, "", &out)
		if out.Workspace == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatal("still there")
		}
	}
}
