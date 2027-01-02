package setmod

import (
	"database/sql"
	"slices"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

const zone = keyZone

func (x *kit) look(role string, in BackIn) BackPlan {
	x.T.Helper()
	var p BackPlan
	x.As(role).Do("settings.back.look", in, "", &p)
	return p
}

func (x *kit) server(key string, v any) {
	x.T.Helper()
	if _, err := x.Settings.Change(x.T.Context(), core.SettingWish{By: "Owner", Key: key, Value: v}); err != nil {
		x.T.Fatal(err)
	}
}

func (x *kit) write(q string) {
	x.T.Helper()
	if err := x.Tx(x.T.Context(), func(tx *sql.Tx) error { _, err := tx.Exec(q); return err }); err != nil {
		x.T.Fatal(err)
	}
}

func value(t *testing.T, x *kit, key string) any {
	t.Helper()
	v, _ := x.Settings.Get("", key)
	return v
}

func TestSET05_T01_OneValueAndLaterChanges(t *testing.T) {
	x := start(t, t.TempDir())
	x.server(measure, 10)
	x.server(measure, 20)
	x.server(measure, 30)
	var h HistoryOut
	x.As("Owner").Do("settings.history", HistoryIn{Scope: "server"}, "", &h)
	in := BackIn{Area: "server", To: toBefore, Scope: "one", ID: h.Changes[1].ID} // 10 → 20
	p := x.look("Owner", in)
	if len(p.Items) != 1 || p.Items[0].Value != 10.0 && p.Items[0].Value != 10 || p.Items[0].Later != 1 || !p.Light {
		t.Fatalf("%+v", p)
	}
	var out BackOut
	x.As("Owner").Do("settings.back.server", BackDo{in, p.Mark, "It worked yesterday"}, "", &out)
	if out.Done != 1 || out.Copy == "" || value(t, x, measure) != 10 {
		t.Fatalf("%+v %v", out, value(t, x, measure))
	}
	// The history stays true: this is a fourth change and not a missing one.
	x.As("Owner").Do("settings.history", HistoryIn{Scope: "server"}, "", &h)
	if len(h.Changes) != 4 || h.Changes[0].Batch == "" || h.Changes[0].Reason != "It worked yesterday" {
		t.Fatalf("%+v", h.Changes)
	}
}

func TestSET05_T02_SinceAMoment(t *testing.T) {
	x := start(t, t.TempDir())
	x.server(measure, 10)
	time.Sleep(5 * time.Millisecond)
	moment := core.Now()
	time.Sleep(5 * time.Millisecond)
	x.server(measure, 20)
	x.server("t.networks", "10.0.0.0/16")
	in := BackIn{Area: "server", To: toBefore, Scope: "since", Since: moment}
	p := x.look("Administrator", in)
	if len(p.Items) != 2 || p.Light {
		t.Fatalf("%+v", p)
	}
	// An important one among them needs the confirmation for all.
	x.As("Owner").Refused("settings.back.server", BackDo{in, p.Mark, ""}, "", "SET-IMPORTANT")
	x.As("Owner").Refused("settings.back.important", BackDo{in, p.Mark, ""}, "settings of this server", "IDENTITY")
	x.As("Owner").Confirmed().Do("settings.back.important", BackDo{in, p.Mark, ""}, "settings of this server", nil)
	if value(t, x, measure) != 10 || value(t, x, "t.networks") != "10.0.0.0/8" {
		t.Fatal(value(t, x, measure), value(t, x, "t.networks"))
	}
}

func TestSET05_E1_TheOldValueIsGone(t *testing.T) {
	x := start(t, t.TempDir())
	x.server(measure, 10)
	x.server(measure, 20)
	// An older version allowed more.
	x.write(`UPDATE settings_history SET old='90' WHERE new='20'`)
	x.write(`INSERT INTO settings_history(person,key,old,new,by_person,at,reason,batch) SELECT '','x.gone',old,new,by_person,at,'','' FROM settings_history LIMIT 1`)
	p := x.look("Owner", BackIn{Area: "server", To: toBefore, Scope: "since", Since: "2000-01-01T00:00:00Z"})
	if len(p.Left) != 1 || p.Left[0].Why != "gone" {
		t.Fatalf("%+v", p)
	}
	var h HistoryOut
	x.As("Owner").Do("settings.history", HistoryIn{Scope: "server"}, "", &h)
	for _, c := range h.Changes {
		if string(c.Old) == "90" {
			p = x.look("Owner", BackIn{Area: "server", To: toBefore, Scope: "one", ID: c.ID})
		}
	}
	if len(p.Items) != 1 || !p.Items[0].Nearest || p.Items[0].Value != 60.0 && p.Items[0].Value != 60 {
		t.Fatalf("%+v", p)
	}
}

func TestSET05_T03_PairsGoTogether(t *testing.T) {
	x := start(t, t.TempDir())
	x.server(absolute, 100)
	x.server(absolute, 720)
	x.server(idle, 25000)
	// 100 hours do not hold 25,000 minutes, so the idle limit goes along.
	var h HistoryOut
	x.As("Owner").Do("settings.history", HistoryIn{Scope: "server", Key: absolute}, "", &h)
	in := BackIn{Area: "server", To: toBefore, Scope: "one", ID: h.Changes[0].ID}
	p := x.look("Owner", in)
	if len(p.Items) != 2 || p.Items[1].Key != idle || p.Items[1].With != absolute || p.Light {
		t.Fatalf("%+v", p)
	}
	x.As("Owner").Confirmed().Do("settings.back.important", BackDo{in, p.Mark, ""}, "settings of this server", nil)
	if value(t, x, absolute) != 100 || value(t, x, idle) != 720 {
		t.Fatal(value(t, x, absolute), value(t, x, idle))
	}
	// With the standard, 1 hour would not fit either: then it says so.
	x.server(idle, 60)
	x.server(absolute, 1)
	x.server(absolute, 720)
	x.server(idle, 720)
	x.As("Owner").Do("settings.history", HistoryIn{Scope: "server", Key: absolute}, "", &h)
	x.As("Owner").Refused("settings.back.look", BackIn{Area: "server", To: toBefore, Scope: "one", ID: h.Changes[0].ID}, "", "SET-02-E1")
}

func TestSET05_T04_ChangedInTheMeantime(t *testing.T) {
	x := start(t, t.TempDir())
	x.server(measure, 10)
	in := BackIn{Area: "server", To: toStart, Scope: "all"}
	p := x.look("Owner", in)
	x.server(measure, 20)
	x.As("Owner").Refused("settings.back.server", BackDo{in, p.Mark, ""}, "", "SET-PLAN-CHANGED")
	if value(t, x, measure) != 20 {
		t.Fatal("changed all the same")
	}
}

func TestSET05_T05_OnlyOnesOwnArea(t *testing.T) {
	x := start(t, t.TempDir())
	x.As("Viewer").Refused("settings.back.look", BackIn{Area: "server", To: toStart, Scope: "all"}, "", "NO-PERMISSION")
	x.As("Viewer").Refused("settings.copies", AreaIn{"server"}, "", "NO-PERMISSION")
	x.As("Viewer").Refused("settings.back.server", BackDo{BackIn: BackIn{Area: "server", To: toStart, Scope: "all"}}, "", "NO-PERMISSION")
	x.As("Viewer").Refused("settings.back.own", BackDo{BackIn: BackIn{Area: "server", To: toStart, Scope: "all"}}, "", "INVALID")
	// The change of another person is not found, even with its number.
	x.As("Developer").Do("settings.personal.set", SetIn{Key: hidden, Value: raw(true)}, "", nil)
	x.As("Viewer").Refused("settings.back.look", BackIn{Area: "own", To: toBefore, Scope: "one", ID: 1}, "", "NOT-FOUND")
}

func TestSET10_T01_StandardAndTheWayBack(t *testing.T) {
	x := start(t, t.TempDir())
	dev := x.As("Developer")
	dev.Do("settings.personal.set", SetIn{Key: hidden, Value: raw(true)}, "", nil)
	dev.Do("settings.personal.set", SetIn{Key: keyClock, Value: raw("12")}, "", nil)
	in := BackIn{Area: "own", To: toStart, Scope: "group", Group: "FIL"}
	if p := x.look("Developer", in); len(p.Items) != 1 {
		t.Fatalf("%+v", p)
	}
	in = BackIn{Area: "own", To: toStart, Scope: "all"}
	p := x.look("Developer", in)
	if len(p.Items) != 2 {
		t.Fatalf("%+v", p)
	}
	var out BackOut
	dev.Do("settings.back.own", BackDo{in, p.Mark, ""}, "", &out)
	if s := x.settings("Developer"); s[hidden].Value != false || s[keyClock].Value != "24" {
		t.Fatalf("%+v", s)
	}
	// Everything again, from the copy.
	var l struct{ Copies []Kept }
	dev.Do("settings.copies", AreaIn{"own"}, "", &l)
	if len(l.Copies) != 1 || l.Copies[0].ID != out.Copy || l.Copies[0].Count != 2 || l.Copies[0].By != "Developer" {
		t.Fatalf("%+v", l)
	}
	in = BackIn{Area: "own", To: toCopy, Scope: "all", Copy: out.Copy}
	p = x.look("Developer", in)
	dev.Do("settings.back.own", BackDo{in, p.Mark, ""}, "", nil)
	if s := x.settings("Developer"); s[hidden].Value != true || s[keyClock].Value != "12" {
		t.Fatalf("%+v", s)
	}
	x.As("Viewer").Refused("settings.back.look", in, "", "NOT-FOUND")
}

func TestSET10_T02_TheConnectionStaysOut(t *testing.T) {
	x := start(t, t.TempDir())
	if err := x.Setting(core.SettingDef{Key: "iam.never-block", Kind: core.Text, Default: "", Max: 200, Name: "Never", Meaning: "Never", Module: "IAM"}); err != nil {
		t.Fatal(err)
	}
	x.server("iam.never-block", "192.0.2.1")
	in := BackIn{Area: "server", To: toStart, Scope: "all"}
	if p := x.look("Owner", in); len(p.Items) != 0 || len(p.Left) != 1 || p.Left[0].Why != "connection" {
		t.Fatalf("%+v", p)
	}
	if p := x.look("Owner", BackIn{Area: "server", To: toStart, Scope: "one", Key: "iam.never-block"}); len(p.Items) != 1 {
		t.Fatalf("%+v", p)
	}
	in.Connection = true
	if p := x.look("Owner", in); len(p.Items) != 1 {
		t.Fatalf("%+v", p)
	}
}

func TestSET10_E1_WithoutTheRight(t *testing.T) {
	x := start(t, t.TempDir())
	if err := x.Setting(core.SettingDef{Key: "t.owners", Kind: core.Bool, Default: false, Permission: "no.such.right", Name: "Owners", Meaning: "Only", Module: "IAM"}); err != nil {
		t.Fatal(err)
	}
	x.server("t.owners", true)
	x.server(measure, 9)
	p := x.look("Administrator", BackIn{Area: "server", To: toStart, Scope: "all"})
	if p.Held == nil || p.Held.Code != "SET-10-E1" || len(p.Left) != 1 || p.Left[0].Why != "right" || len(p.Items) != 1 {
		t.Fatalf("%+v", p)
	}
}

func TestSET10_T03_OnlyTenCopies(t *testing.T) {
	x := start(t, t.TempDir())
	in := BackIn{Area: "own", To: toStart, Scope: "all"}
	for range copiesKept + 2 {
		x.As("Developer").Do("settings.personal.set", SetIn{Key: hidden, Value: raw(true)}, "", nil)
		x.As("Developer").Do("settings.back.own", BackDo{in, x.look("Developer", in).Mark, ""}, "", nil)
	}
	var n int
	if err := x.DB().QueryRow(`SELECT count(*) FROM set_copy`).Scan(&n); err != nil || n != copiesKept {
		t.Fatal(n, err)
	}
	x.As("Developer").Refused("settings.back.own", BackDo{in, x.look("Developer", in).Mark, ""}, "", "SET-NOTHING")
}

func TestSET06_T01_OffViewAndOn(t *testing.T) {
	dir := t.TempDir()
	x := start(t, dir)
	owner := x.As("Owner")
	x.As("Developer").Refused("settings.modules.set", SwitchIn{States: map[string]string{"STO": "off"}}, "", "NO-PERMISSION")
	owner.Refused("settings.modules.set", SwitchIn{States: map[string]string{"AUD": "off"}}, "", "SET-NEEDED")
	owner.Refused("settings.modules.set", SwitchIn{States: map[string]string{"STO": "maybe"}}, "", "INVALID")
	var out SwitchOut
	owner.Do("settings.modules.set", SwitchIn{States: map[string]string{"STO": "off", "CTR": "view"}}, "", &out)
	if out.Before["STO"] != "on" || out.Before["CTR"] != "on" {
		t.Fatalf("%+v", out)
	}
	see := &core.Action{Name: "t.look", Feature: "CTR-01", Risk: core.View}
	change := &core.Action{Name: "t.change", Feature: "CTR-02", Risk: core.Change}
	if err := x.m.allows(see); err != nil {
		t.Fatal(err)
	}
	if f := fault.From(x.m.allows(change)); f.Code != "MODULE-VIEW" || f.Data["module"] != "CTR" {
		t.Fatalf("%+v", f)
	}
	if f := fault.From(x.m.allows(&core.Action{Feature: "STO-01"})); f.Code != "MODULE-OFF" {
		t.Fatalf("%+v", f)
	}
	d := x.m.look()
	if off, _ := d["off"].([]string); len(off) != 1 || off[0] != "STO" {
		t.Fatalf("%+v", d)
	}
	// It lasts over a restart.
	_ = x.Kernel.Close()
	x = start(t, dir)
	if x.m.allows(change) == nil {
		t.Fatal("forgotten")
	}
	x.As("Owner").Do("settings.modules.set", SwitchIn{States: map[string]string{"STO": "on", "CTR": "on"}}, "", nil)
	if x.m.allows(change) != nil || len(x.m.states()) != 0 {
		t.Fatal("still off")
	}
}

func TestSET06_E1_AnotherNeedsIt(t *testing.T) {
	x := start(t, t.TempDir())
	f := x.As("Owner").Refused("settings.modules.set", SwitchIn{States: map[string]string{"DOM": "off"}}, "", "SET-06-E1")
	l, _ := f.Data["missing"].([]Missing)
	if !slices.Equal(l, []Missing{{"APP", "DOM"}, {"DEP", "DOM"}}) {
		t.Fatalf("%+v", f.Data)
	}
	x.As("Owner").Do("settings.modules.set", SwitchIn{States: map[string]string{"DOM": "off", "DEP": "off", "APP": "off"}}, "", nil)
	x.As("Owner").Refused("settings.modules.set", SwitchIn{States: map[string]string{"DEP": "on"}}, "", "SET-06-E1")
}

func TestSET07_T01_Region(t *testing.T) {
	x := start(t, t.TempDir())
	dev := x.As("Developer")
	for key, bad := range map[string][]string{zone: {"Mars/Olympus", "../../etc/passwd", "/etc/localtime", "Local"}, keyRegion: {"xx", "DEU"}, keyClock: {"13"}} {
		for _, v := range bad {
			dev.Refused("settings.personal.set", SetIn{Key: key, Value: raw(v)}, "", "INVALID")
		}
	}
	dev.Do("settings.personal.set", SetIn{Key: zone, Value: raw("Asia/Kolkata")}, "", nil)
	dev.Do("settings.personal.set", SetIn{Key: keyRegion, Value: raw("DE")}, "", nil)
	x.server(keyServerZone, "Europe/London")
	var out RegionOut
	dev.Do("settings.region.get", struct{}{}, "", &out)
	if out != (RegionOut{"DE", "Asia/Kolkata", "24", "region", "region", "Europe/London"}) {
		t.Fatalf("%+v", out)
	}
	x.As("Viewer").Do("settings.region.get", struct{}{}, "", &out)
	if out.Zone != "" {
		t.Fatal("somebody else's zone")
	}
}
