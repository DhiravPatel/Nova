package fil

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/fil/protapi"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/fil/rights"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// FIL-13 in Core. What the helper does with a file is tested where it lives;
// here a stand-in keeps one file in memory.

const conf = "/etc/nginx/nginx.conf"

type stand struct {
	text  string
	got   protapi.WriteIn
	back  protapi.RestoreIn
	fails error
}

func (b *bed) stand() *stand {
	s := &stand{text: "worker_processes 1;\n"}
	about := protapi.About{Checker: "The web server", Service: "nginx.service", Package: "nginx-common"}
	ops.Handle(b.Helper, protapi.OpRead, func(_ *ops.Call, in protapi.ReadIn) (*protapi.File, error) {
		if in.Path != conf {
			return nil, fault.New(403, "FIL-REFUSED", "This file cannot be changed here.", "no")
		}
		return &protapi.File{Path: conf, Content: []byte(s.text), Version: "v1", Owner: "root", Group: "root", Mode: "0644", About: about}, nil
	})
	ops.Handle(b.Helper, protapi.OpWrite, func(_ *ops.Call, in protapi.WriteIn) (*protapi.Written, error) {
		s.got = in
		if s.fails != nil {
			return nil, s.fails
		}
		s.text = string(in.Content)
		return &protapi.Written{Path: conf, Version: "v2", Kept: "k1", Checked: "The web server", About: about, Diff: "+1 listen 80"}, nil
	})
	ops.Handle(b.Helper, protapi.OpVersions, func(*ops.Call, protapi.ReadIn) ([]protapi.Kept, error) {
		return []protapi.Kept{{ID: "k1", By: "x"}}, nil
	})
	ops.Handle(b.Helper, protapi.OpRestore, func(_ *ops.Call, in protapi.RestoreIn) (*protapi.Written, error) {
		s.back = in
		return &protapi.Written{Path: conf, Version: "v3", Kept: "k2", About: about}, nil
	})
	return s
}

func TestFIL13_T01_T09_T10_ThroughCore(t *testing.T) {
	b := start(t)
	s := b.stand()
	admin := b.As("Administrator")
	in := M{"path": conf, "version": "v1", "content": []byte("listen 80;\n"), "reason": " more room "}
	for a, x := range map[string]M{"files.elevated.read": {"path": conf}, "files.elevated.save": in, "files.elevated.restore": {"path": conf, "version": "v1", "id": "k1"}, "files.elevated.versions": {"path": conf}} {
		b.dev.Refused(a, x, "nginx.conf", "NO-PERMISSION") // T07
	}
	admin.Refused("files.elevated.read", M{"path": conf}, "", "IDENTITY")
	admin.Confirmed()
	var f protectedFile
	admin.Do("files.elevated.read", M{"path": conf}, "", &f)
	if string(f.Content) != s.text || f.Service != "nginx.service" || f.ReasonNeeded {
		t.Errorf("%+v", f)
	}
	admin.Refused("files.elevated.save", in, "", "CONFIRM")
	if s.got.Path != "" {
		t.Fatal("the helper was asked without a confirmation")
	}
	saved := make(chan core.Event, 1)
	b.On("file.elevated-saved", func(_ context.Context, e core.Event) { saved <- e })
	name := Name(conf).Base().Display()
	var w protapi.Written
	admin.Do("files.elevated.save", in, name, &w)
	if s.got.Reason != "more room" || s.got.By != "Administrator" || s.got.Keep != 20 || s.got.Unchecked || w.Version != "v2" || w.Diff != "" {
		t.Errorf("sent %+v, answer %+v", s.got, w)
	}
	select {
	case e := <-saved:
		if e.Data["service"] != "nginx.service" || e.Data["reason"] != "more room" {
			t.Errorf("event %+v", e.Data)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no event")
	}
	var n int
	if err := b.DB().QueryRow(`SELECT count(*) FROM audit WHERE action='files.elevated.save' AND detail LIKE '%more room%' AND detail LIKE '%listen 80%'`).Scan(&n); err != nil || n == 0 {
		t.Errorf("no reason and difference in the record: %v", err)
	}
	if b.audit("files.elevated.save", "refused") == 0 {
		t.Error("the refusals have no record")
	}
	// What the checker says arrives as it is, and nothing was saved.
	s.fails = fault.Spec("FIL-13-E1").WithStatus(422).With("line", 14)
	if x := admin.Confirmed().Refused("files.elevated.save", in, name, "FIL-13-E1"); x.Data["line"] == nil {
		t.Errorf("%+v", x)
	}
	var l []protapi.Kept
	admin.Do("files.elevated.versions", M{"path": conf}, "", &l)
	if len(l) != 1 {
		t.Errorf("%+v", l)
	}
	admin.Confirmed().Do("files.elevated.restore", M{"path": conf, "id": "k1", "version": "v2"}, name, &w)
	if s.back.ID != "k1" || s.back.Version != "v2" || s.back.Keep != 20 {
		t.Errorf("%+v", s.back)
	}
}

func TestFIL13_T06_Reason(t *testing.T) {
	b := start(t)
	s := b.stand()
	admin := b.As("Administrator").Confirmed()
	name := Name(conf).Base().Display()
	in := func(why string) M { return M{"path": conf, "version": "v1", "content": []byte("x"), "reason": why} }
	for _, bad := range []string{"a\nb", "a\x1b[2J", strings.Repeat("ä", 301)} {
		admin.Refused("files.elevated.save", in(bad), name, "INVALID")
	}
	b.Provide("server.look", func() core.Data { return core.Data{"production": true} })
	admin.Refused("files.elevated.save", in("  "), name, "INVALID")
	admin.Refused("files.elevated.restore", M{"path": conf, "id": "k1", "version": "v1"}, name, "INVALID")
	if s.got.Path != "" {
		t.Error("the helper was asked")
	}
	var f protectedFile
	admin.Do("files.elevated.read", M{"path": conf}, "", &f)
	if !f.ReasonNeeded {
		t.Error("the interface does not hear about the reason")
	}
	admin.Do("files.elevated.save", in("because"), name, nil)
}

// The content passes Core, but must not stay there.
func TestFIL13_NoSecretStays(t *testing.T) {
	b := start(t)
	s := b.stand()
	s.text = "password = " + b.Plant("password") + "\n"
	admin := b.As("Administrator").Confirmed()
	admin.Do("files.elevated.read", M{"path": conf}, "", nil)
	in := M{"path": conf, "version": "v1", "content": []byte("password = " + b.Plant("password"))}
	admin.Do("files.elevated.save", in, "nginx.conf", nil)
	s.fails = errors.New("broken")
	_, _ = admin.Try("files.elevated.save", in, "nginx.conf")
	b.NoLeaks()
}

// FIL-11 with raised rights: the same work, done by the helper.
func TestFIL11_Raised(t *testing.T) {
	b := start(t)
	p := b.put("a", "x")
	all := func(*safefs.Dir, safefs.Name, safefs.Info, bool) error { return nil }
	asked := 0
	ops.Stream(b.Helper, protapi.OpRights, func(c *ops.Call, in filapi.RightsIn, st *rpc.Stream) error {
		asked++
		ch, err := rights.Check(in)
		if err != nil {
			return err
		}
		return rights.Serve(c, st, all, false, func(w *rights.Work) error { return w.Do(ch) })
	})
	ops.Stream(b.Helper, protapi.OpBack, func(c *ops.Call, _ struct{}, st *rpc.Stream) error { return rights.ServeBack(c, st, all, false) })
	admin := b.As("Administrator").Confirmed()
	job := func(action string, in any, confirm string) rightsDone {
		t.Helper()
		var j core.JobInfo
		admin.Do(action, in, confirm, &j)
		if j = b.WaitJob(j.ID); j.State != "succeeded" {
			t.Fatalf("%s: %+v", action, j.Error)
		}
		return result[rightsDone](t, j)
	}
	out := job("files.rights.raised", M{"paths": []string{p}, "file": M{"mode": "0", "mask": "0077"}}, "a")
	if asked != 1 || !out.Raised || out.Changed != 1 || mode(t, p) != "600" {
		t.Fatalf("%+v %s", out, mode(t, p))
	}
	// A raised change is not taken back without raised rights.
	admin.Refused("files.rights.back", M{"id": out.Back}, "", "FIL-UNDONE")
	b.dev.Refused("files.rights.raised.back", M{"id": out.Back}, "", "NO-PERMISSION")
	job("files.rights.raised.back", M{"id": out.Back}, "")
	if mode(t, p) != "644" {
		t.Errorf("after the way back %s", mode(t, p))
	}
}

// places stands for the module with the projects.
type places struct{ dir string }

func (w places) All() []core.Object { return []core.Object{{Kind: "project", ID: "p1", Name: "Shop"}} }
func (w places) Folder(id string) string {
	if id == "p1" {
		return w.dir
	}
	return ""
}
func (w places) Of(path string) (core.Object, bool) {
	return w.All()[0], path == w.dir || strings.HasPrefix(path, w.dir+"/")
}

func TestFIL16_LabelsOfAProject(t *testing.T) {
	b := start(t)
	in, out := b.put("shop/a", ""), b.put("b", "")
	b.Provide("prj.where", places{b.d + "/shop"})
	limited := func(id, role, project string) coretest.Caller {
		return b.Person(core.Person{ID: id, Name: id, Account: coretest.Account, Grants: []core.Grant{{ID: id, Role: role, Scope: core.Scope{Kind: core.ScopeProject, ID: project}}}})
	}
	var l label
	b.dev.Do("files.label.save", M{"name": "Urgent", "colour": "red", "project": "p1"}, "", &l)
	b.dev.Do("files.label.set", M{"label": l.ID, "paths": []string{in}, "on": true}, "", nil)
	b.dev.Refused("files.label.set", M{"label": l.ID, "paths": []string{out}, "on": true}, "", "FIL-LABEL-ELSEWHERE")
	// Everybody who sees the project sees its labels.
	if m := b.marks(b.As("Administrator")); len(m.Labels) != 1 || len(m.Projects) != 1 {
		t.Errorf("%+v", m)
	}
	if m := b.marks(limited("mia", "Developer", "p1")); len(m.Labels) != 1 || len(m.Projects) != 1 {
		t.Errorf("member: %+v", m)
	}
	stranger := limited("tom", "Developer", "p2")
	if m := b.marks(stranger); len(m.Labels) != 0 || len(m.Projects) != 0 {
		t.Errorf("stranger: %+v", m)
	}
	stranger.Refused("files.label.items", M{"id": l.ID}, "", "NOT-FOUND")
	stranger.Refused("files.label.remove", M{"id": l.ID}, "", "NOT-FOUND")
	limited("vic", "Viewer", "p1").Refused("files.label.remove", M{"id": l.ID}, "", "NOT-FOUND")
}
