package upd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	helper "github.com/nova-desktop/nova/internal/helper/upd"
	"github.com/nova-desktop/nova/internal/install"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/updater"
)

// The version of a test kernel is 0.0.0-test.

type kit struct {
	*coretest.Kit
	d     paths.Dirs
	asked chan updater.Task
}

func start(t *testing.T, st updater.Status) *kit {
	t.Helper()
	dir := t.TempDir()
	d := paths.Dev(dir)
	for _, p := range []string{d.Lib, updater.Dir(d)} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := install.WriteJSON(filepath.Join(d.Lib, "release.json"), install.Release{Channel: "stable"}, 0o644); err != nil {
		t.Fatal(err)
	}
	put(t, d, "status.json", st)
	k := &kit{d: d, asked: make(chan updater.Task, 4)}
	k.Kit = coretest.NewIn(t, dir, Register, func(ck *core.Kernel) error {
		// A stand-in for the module that a warning closes.
		core.Handle(ck, core.Action{Name: "prv.list", Feature: "PRV-01", Permission: core.SignedIn, Risk: core.View}, func(*core.Ctx, struct{}) (string, error) { return "open", nil })
		return nil
	})
	ops.Handle(k.Helper, helper.OpFetch, func(*ops.Call, helper.FetchIn) (struct{}, error) { return struct{}{}, nil })
	ops.Handle(k.Helper, helper.OpExchange, func(_ *ops.Call, in updater.Task) (struct{}, error) { k.asked <- in; return struct{}{}, nil })
	return k
}

func put(t *testing.T, d paths.Dirs, name string, v any) {
	t.Helper()
	if err := install.WriteJSON(filepath.Join(updater.Dir(d), name), v, 0o644); err != nil {
		t.Fatal(err)
	}
}

func offered(v updater.Version) updater.Status {
	v.Channel, v.Share = "stable", 100
	return updater.Status{VersionsAt: time.Now(), List: &updater.List{Versions: []updater.Version{v}}}
}

func warned(st updater.Status, n ...updater.Notice) updater.Status {
	st.Notices = &updater.Notices{Notices: n}
	return st
}

func (k *kit) events(name string) (out []map[string]any) {
	k.T.Helper()
	rows, err := k.Volatile.Read().Query(`SELECT data FROM events WHERE name=?`, name)
	if err != nil {
		k.T.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			k.T.Fatal(err)
		}
		m := map[string]any{}
		_ = json.Unmarshal([]byte(s), &m)
		out = append(out, m)
	}
	return out
}

func (k *kit) none(what string) {
	k.T.Helper()
	select {
	case v := <-k.asked:
		k.T.Fatalf("%s: an update to %s began", what, v.Version)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestUPD01_T01_OffersAndTellsOnce(t *testing.T) {
	k := start(t, offered(updater.Version{Version: "0.2.0", Notes: []updater.Text{{Kind: "changed", Text: "Logs are kept longer."}, {Kind: "new", Text: "A new wallpaper."}}}))
	var s Status
	k.As("Owner").Do("upd.check", struct{}{}, "", &s)
	k.As("Owner").Do("upd.check", struct{}{}, "", &s)
	if s.Offer == nil || s.Offer.Version != "0.2.0" {
		t.Fatalf("%+v", s)
	}
	ev := k.events("update.nova-available")
	if len(ev) != 1 || ev[0]["urgency"] != "normal" || len(ev[0]["reasons"].([]any)) != 1 {
		t.Fatalf("%+v", ev)
	}
	k.none("an ordinary version")
}

func TestUPD01_T02_ListCannotBeFetched(t *testing.T) {
	st := offered(updater.Version{Version: "0.2.0"})
	st.VersionsAt, st.VersionsError = time.Now().Add(-9*24*time.Hour-time.Hour), "no route"
	var s Status
	start(t, st).As("Owner").Do("upd.status", struct{}{}, "", &s)
	if s.Problem != "The list of versions was last seen 9 days ago." {
		t.Fatal(s.Problem)
	}
}

func TestUPD01_T03_NoLongerSupported(t *testing.T) {
	st := offered(updater.Version{Version: "0.0.0-test", SupportedUntil: time.Now().Add(-time.Hour)})
	var s Status
	start(t, st).As("Owner").Do("upd.status", struct{}{}, "", &s)
	if !s.Unsupported || s.SupportedUntil == nil {
		t.Fatalf("%+v", s)
	}
}

func TestUPD_T06_Rights(t *testing.T) {
	k := start(t, updater.Status{})
	dev := k.As("Developer")
	dev.Refused("upd.status", struct{}{}, "", "NO-PERMISSION")
	dev.Refused("upd.check", struct{}{}, "", "NO-PERMISSION")
	dev.Refused("upd.install", installIn{Version: "0.2.0"}, "0.2.0", "NO-PERMISSION")
	dev.Refused("upd.lift", noticeIn{"x"}, "", "NO-PERMISSION")
}

func TestUPD02_T01_InstallNeedsNameAndIdentity(t *testing.T) {
	k := start(t, offered(updater.Version{Version: "0.2.0"}))
	o := k.As("Owner")
	o.Refused("upd.install", installIn{Version: "0.2.0"}, "", "CONFIRM")
	o.Refused("upd.install", installIn{Version: "0.2.0"}, "0.2.0", "IDENTITY")
	o.Confirmed().Refused("upd.install", installIn{Version: "0.3.0"}, "0.3.0", "UPD-NOT-OFFERED")
	o.Confirmed().Refused("upd.install", installIn{Version: "0.2.0", WatchMinutes: 61}, "0.2.0", "INVALID")
	var j core.JobInfo
	o.Confirmed().Do("upd.install", installIn{Version: "0.2.0"}, "0.2.0", &j)
	if a := <-k.asked; a != (updater.Task{Do: "install", Version: "0.2.0", WatchMin: 5}) {
		t.Fatalf("%+v", a)
	}
	put(t, k.d, "state.json", updater.State{ID: "1", Phase: updater.Kept, From: "0.0.0", To: "0.2.0", Started: time.Now()})
	if i := k.WaitJob(j.ID); i.State != "succeeded" {
		t.Fatalf("%+v", i)
	}
	if ev := k.events("nova.updated"); len(ev) != 1 || ev[0]["result"] != "kept" {
		t.Fatalf("%+v", ev)
	}
}

func TestUPD02_T03_ReturnIsReported(t *testing.T) {
	k := start(t, offered(updater.Version{Version: "0.2.0"}))
	var j core.JobInfo
	k.As("Owner").Confirmed().Do("upd.install", installIn{Version: "0.2.0"}, "0.2.0", &j)
	<-k.asked
	put(t, k.d, "state.json", updater.State{ID: "1", Phase: updater.Returned, To: "0.2.0", Started: time.Now(), Code: "UPD-02-E2", Reason: "nova-core.service is failed"})
	i := k.WaitJob(j.ID)
	if i.Error == nil || i.Error.Code != "UPD-02-E2" || i.Error.Message != "NOVA returned to the version before." || i.Error.Detail == "" {
		t.Fatalf("%+v", i.Error)
	}
	if es, err := k.Audit.Query(t.Context(), `WHERE action=? AND person_name='NOVA'`, jobKind); err != nil || len(es) != 1 {
		t.Fatalf("the result is not in the audit log: %v %v", es, err)
	}
}

func TestSecurityVersionsInstallThemselvesOnce(t *testing.T) {
	k := start(t, offered(updater.Version{Version: "0.2.0", Security: true}))
	if a := <-k.asked; a.Version != "0.2.0" {
		t.Fatalf("%+v", a)
	}
	put(t, k.d, "state.json", updater.State{ID: "1", Phase: updater.Returned, To: "0.2.0", Started: time.Now(), Code: "UPD-02-E2"})
	k.As("Owner").Do("upd.check", struct{}{}, "", nil)
	k.none("after a return")
}

var hole = updater.Notice{ID: "N-1", Severity: "critical", Title: "Previews can be read", Before: "0.2.0", Close: []string{"PRV", "IAM"}, CloseAs: "Previews"}

func TestUPD04_T02_ClosesUntilTheCorrectionExists(t *testing.T) {
	k := start(t, warned(updater.Status{}, hole))
	v := k.As("Viewer")
	f := v.Refused("prv.list", struct{}{}, "", "UPD-04-E1")
	if f.Message != "There is no correction yet. Previews were switched off as a precaution." {
		t.Fatal(f.Message)
	}
	k.As("Owner").Do("upd.lift", noticeIn{"N-1"}, "", nil)
	v.Do("prv.list", struct{}{}, "", nil)
	ev := k.events("nova.security-notice")
	if len(ev) != 1 || ev[0]["severity"] != "critical" || ev[0]["measure"] != "closed" {
		t.Fatalf("%+v", ev)
	}
}

func TestUPD04_ACorrectionIsInstalledAtOnce(t *testing.T) {
	n := hole
	n.Fixed = "0.2.0"
	k := start(t, warned(offered(updater.Version{Version: "0.2.0"}), n))
	if a := <-k.asked; a.Version != "0.2.0" {
		t.Fatalf("%+v", a)
	}
	k.As("Viewer").Do("prv.list", struct{}{}, "", nil)
}

func TestUPD04_T03_NotAffectedIsSaidWithTheReason(t *testing.T) {
	old, other := hole, hole
	old.Before = "0.0.0-a"
	other.ID, other.Settings = "N-2", []updater.Need{{Key: keyCheck, Values: []string{"weekly"}}}
	k := start(t, warned(updater.Status{}, old, other))
	var s Status
	k.As("Owner").Do("upd.status", struct{}{}, "", &s)
	for _, n := range s.Notices {
		if n.Concerned || n.Closed || !strings.HasPrefix(n.Why, "This server is not affected, because") {
			t.Fatalf("%+v", n)
		}
	}
	if _, err := k.Settings.Set(context.Background(), "", "", keyCheck, "weekly"); err != nil {
		t.Fatal(err)
	}
	k.As("Owner").Do("upd.status", struct{}{}, "", &s)
	if !s.Notices[1].Concerned {
		t.Fatal("the needed setting is on now")
	}
}

func TestUPD04_T04_LowerBehindATunnel(t *testing.T) {
	k := start(t, warned(updater.Status{}, hole))
	var s Status
	k.As("Owner").Do("upd.status", struct{}{}, "", &s)
	if n := s.Notices[0]; n.Urgency != "high" || !strings.Contains(n.Why, "tunnel") {
		t.Fatalf("%+v", n)
	}
}

func TestUPD04_TellMeOnly(t *testing.T) {
	k := start(t, updater.Status{})
	if _, err := k.Settings.Set(context.Background(), "", "", keyCritical, tellMe); err != nil {
		t.Fatal(err)
	}
	put(t, k.d, "status.json", warned(offered(updater.Version{Version: "0.2.0"}), hole))
	k.As("Owner").Do("upd.check", struct{}{}, "", nil)
	k.As("Viewer").Do("prv.list", struct{}{}, "", nil)
	k.none("only telling was chosen")
	if _, err := k.Settings.Set(context.Background(), "", "", keyCritical, "ignore"); fault.From(err).Code != "INVALID" {
		t.Fatal(err)
	}
}
