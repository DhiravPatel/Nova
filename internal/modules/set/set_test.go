package setmod

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/modules/dsk"
)

type kit struct {
	*coretest.Kit
	m *module
}

func start(t testing.TB, dir string) *kit {
	t.Helper()
	x := &kit{}
	x.Kit = coretest.NewIn(t, dir, dsk.Register, func(k *core.Kernel) (err error) {
		for _, d := range []core.SettingDef{
			{Key: "iam.idle-limit-in-a-tunnel", Kind: core.Int, Default: 720, Min: 5, Max: 43200, Unit: "min"},
			{Key: "iam.absolute-limit-in-a-tunnel", Kind: core.Int, Default: 720, Min: 1, Max: 2160, Unit: "h"},
			{Key: "mon.measuring-interval", Kind: core.Int, Default: 5, Min: 1, Max: 60, Unit: "s"},
			{Key: "fil.hidden-files", Kind: core.Bool, Default: false, Personal: true},
			{Key: "t.networks", Kind: core.Text, Default: "10.0.0.0/8", Max: 200, Name: "Networks", Meaning: "Trusted", Module: "IAM"},
		} {
			if err := k.Setting(d); err != nil {
				return err
			}
		}
		x.m, err = register(k)
		return err
	})
	return x
}

func raw(v any) json.RawMessage { b, _ := json.Marshal(v); return b }

func (x *kit) settings(role string) map[string]Setting {
	x.T.Helper()
	var l ListOut
	x.As(role).Do("settings.list", struct{}{}, "", &l)
	out := map[string]Setting{}
	for _, s := range l.Settings {
		out[s.Key] = s
	}
	return out
}

const (
	idle     = "iam.idle-limit-in-a-tunnel"
	absolute = "iam.absolute-limit-in-a-tunnel"
	hidden   = "fil.hidden-files"
	measure  = "mon.measuring-interval"
)

func TestSET01_T01_Personal(t *testing.T) {
	dir := t.TempDir()
	x := start(t, dir)
	dev := x.As("Developer")
	var out SetOut
	dev.Do("settings.personal.set", SetIn{Key: hidden, Value: raw(true)}, "", &out)
	if out.Value != true || out.Before != nil && string(out.Before) != "null" {
		t.Fatalf("%+v", out)
	}
	if s := x.settings("Developer")[hidden]; s.Value != true || !s.Changed || s.By == nil || *s.By != "Developer" || s.At == "" {
		t.Fatalf("%+v", s)
	}
	if s := x.settings("Viewer")[hidden]; s.Value != false || s.By != nil {
		t.Fatalf("a personal setting reached somebody else: %+v", s)
	}
	// T05: unfitting values, and the wrong level.
	dev.Refused("settings.personal.set", SetIn{Key: hidden, Value: raw("yes")}, "", "INVALID")
	dev.Refused("settings.personal.set", SetIn{Key: measure, Value: raw(10)}, "", "INVALID")
	dev.Refused("settings.personal.set", SetIn{Key: "no.such", Value: raw(1)}, "", "NOT-FOUND")
	// T07: back to the start.
	dev.Do("settings.personal.set", SetIn{Key: hidden, Value: raw(nil)}, "", &out)
	if out.Value != false || string(out.Before) != "true" {
		t.Fatalf("%+v", out)
	}
	var h HistoryOut
	dev.Do("settings.history", HistoryIn{Scope: "own"}, "", &h)
	if len(h.Changes) != 2 || string(h.Changes[0].Old) != "true" || h.Changes[0].New != nil || h.Changes[0].Name != "Hidden files" {
		t.Fatalf("%+v", h)
	}
}

func TestSET01_T04_TheLastWins(t *testing.T) {
	x := start(t, t.TempDir())
	for _, v := range []bool{true, false, true} {
		x.As("Developer").Do("settings.personal.set", SetIn{Key: hidden, Value: raw(v)}, "", nil)
	}
	if s := x.settings("Developer")[hidden]; s.Value != true {
		t.Fatal(s)
	}
}

func TestSET02_T01_ServerSetting(t *testing.T) {
	dir := t.TempDir()
	x := start(t, dir)
	heard := make(chan core.Event, 10)
	x.On("setting.changed", func(_ context.Context, e core.Event) { heard <- e })
	name := x.settings("Owner")[idle].Name
	in := SetIn{Key: idle, Value: raw(60), Reason: "Shared room"}
	x.As("Owner").Refused("settings.server.set", in, name, "IDENTITY")
	x.As("Owner").Confirmed().Refused("settings.server.set", in, "", "CONFIRM")
	x.As("Developer").Confirmed().Refused("settings.server.set", in, name, "NO-PERMISSION") // T07
	x.As("Owner").Refused("settings.server.adjust", in, "", "SET-IMPORTANT")
	at := time.Now()
	x.As("Owner").Confirmed().Do("settings.server.set", in, name, nil)
	if d := time.Since(at); d > 2*time.Second || x.Settings.Int(idle) != 60 {
		t.Fatal(d, x.Settings.Int(idle)) // T08
	}
	if e := <-heard; e.Data["key"] != idle || fmt.Sprint(e.Data["new"]) == "" || e.Module != "SET" {
		t.Fatalf("%+v", e)
	}
	// T10: the record.
	l, err := x.Audit.Query(t.Context(), `WHERE action='settings.server.set' AND phase='done'`)
	if err != nil || len(l) != 1 {
		t.Fatal(l, err)
	}
	if s := string(l[0].Detail); !strings.Contains(s, `"old":720`) || !strings.Contains(s, `"new":60`) || !strings.Contains(s, "Shared room") || l[0].Object.Name != name {
		t.Fatal(s, l[0].Object)
	}
	// T09: from the history, also after a restart.
	var h HistoryOut
	x.As("Administrator").Do("settings.history", HistoryIn{Scope: "server"}, "", &h)
	if len(h.Changes) != 1 || h.Changes[0].ByName != "Owner" || h.Changes[0].Reason != "Shared room" || h.Changes[0].Old != nil {
		t.Fatalf("%+v", h)
	}
	_ = x.Kernel.Close()
	y := start(t, dir)
	if y.Settings.Int(idle) != 60 {
		t.Fatal("lost")
	}
	y.As("Owner").Confirmed().Do("settings.server.set", SetIn{Key: idle, Value: h.Changes[0].Old}, name, nil)
	if y.Settings.Int(idle) != 720 {
		t.Fatal("not put back")
	}
	y.As("Developer").Refused("settings.history", HistoryIn{Scope: "server"}, "", "NO-PERMISSION")
}

func TestSET02_T02_Contradiction(t *testing.T) {
	x := start(t, t.TempDir())
	own := x.As("Owner").Confirmed
	d := x.settings("Owner")
	own().Do("settings.server.set", SetIn{Key: absolute, Value: raw(12)}, d[absolute].Name, nil) // exactly the same length
	f := own().Refused("settings.server.set", SetIn{Key: idle, Value: raw(721)}, d[idle].Name, "SET-02-E1")
	if f.Data["idleMin"] != 721.0 || f.Data["absoluteHours"] != 12.0 {
		t.Fatalf("%+v", f)
	}
	own().Refused("settings.server.set", SetIn{Key: absolute, Value: raw(11)}, d[absolute].Name, "SET-02-E1")
	own().Do("settings.server.set", SetIn{Key: idle, Value: raw(30)}, d[idle].Name, nil)
	own().Do("settings.server.set", SetIn{Key: absolute, Value: raw(11)}, d[absolute].Name, nil)
	// Putting the start back is checked as well.
	own().Refused("settings.server.set", SetIn{Key: idle}, d[idle].Name, "SET-02-E1")
}

func TestSET02_T04_TwoAdministrators(t *testing.T) {
	x := start(t, t.TempDir())
	x.As("Owner").Do("settings.server.adjust", SetIn{Key: measure, Value: raw(10), Expect: raw(5)}, "", nil)
	f := x.As("Administrator").Refused("settings.server.adjust", SetIn{Key: measure, Value: raw(20), Expect: raw(5)}, "", "SET-CHANGED")
	if fmt.Sprint(f.Data["value"]) != "10" || f.Data["by"] != "Owner" || x.Settings.Int(measure) != 10 {
		t.Fatalf("%+v", f)
	}
}

func TestSET02_T06_Unfitting(t *testing.T) {
	x := start(t, t.TempDir())
	for _, v := range []any{0, 61, 5.5, "5", true, []int{5}, map[string]int{"a": 1}} {
		x.As("Owner").Refused("settings.server.adjust", SetIn{Key: measure, Value: raw(v)}, "", "INVALID")
	}
	x.As("Owner").Refused("settings.server.adjust", SetIn{Key: measure, Value: raw(6), Reason: strings.Repeat("x", 501)}, "", "INVALID")
	secret := x.Plant("password")
	x.As("Owner").Do("settings.server.adjust", SetIn{Key: measure, Value: raw(6), Reason: "password=" + secret}, "", nil)
	x.As("Owner").Confirmed().Refused("settings.server.set", SetIn{Key: "t.networks", Value: raw("password=" + secret)}, "t.networks", "INVALID")
	x.NoLeaks()
}

func TestSET03_T04_VisibleWithReason(t *testing.T) {
	x := start(t, t.TempDir())
	l := x.settings("Viewer")
	if s := l[measure]; s.May || s.Value != 5.0 || s.By != nil {
		t.Fatalf("%+v", s)
	}
	if s := l["t.networks"]; !s.Hidden || s.Value != nil || s.Default != nil {
		t.Fatalf("%+v", s)
	}
	if s := x.settings("Owner")["t.networks"]; s.Hidden || s.Value != "10.0.0.0/8" || !s.May || s.Light {
		t.Fatalf("%+v", s)
	}
	at := time.Now()
	x.settings("Viewer")
	if d := time.Since(at); d > 50*time.Millisecond {
		t.Log("slow under load:", d)
	}
	var r struct{ Results []dsk.Found }
	x.As("Viewer").Do("search.query", map[string]any{"text": "measuring"}, "", &r)
	if len(r.Results) != 1 || r.Results[0].Kind != "setting" || r.Results[0].ID != measure {
		t.Fatalf("%+v", r)
	}
}

func TestSET08_LowMemory(t *testing.T) {
	x := start(t, t.TempDir())
	size := uint64(1024 * mib)
	x.m.memory = func() (uint64, uint64) { return size, 30 * mib }
	x.m.total = size
	x.m.apply(t.Context())
	var o MemoryOut
	x.As("Owner").Do("settings.memory.get", struct{}{}, "", &o)
	if !o.Low || !x.m.low() || o.Mode != "automatic" || o.Short == nil || o.Short.Message != "The server has only 30 MB left." || o.Decisions[0].Low != 15 {
		t.Fatalf("%+v", o)
	}
	if look, _ := core.Use[func() core.Data](x.Kernel, "server.look"); look()["lowMemory"] != true {
		t.Fatal("the monitor does not hear about it")
	}
	x.As("Owner").Do("settings.memory.set", ModeIn{"off"}, "", &o)
	if o.Low || x.m.low() {
		t.Fatal("still small") // T08
	}
	size = 4096 * mib
	x.m.total = size
	x.As("Owner").Do("settings.memory.set", ModeIn{"on"}, "", &o)
	if !o.Low || o.Suggest != "automatic" || !x.m.low() {
		t.Fatalf("%+v", o) // T03
	}
	o = MemoryOut{}
	x.As("Owner").Do("settings.memory.set", ModeIn{"automatic"}, "", &o)
	if o.Low || o.Suggest != "" || x.m.low() {
		t.Fatalf("%+v", o)
	}
	x.As("Owner").Refused("settings.memory.set", ModeIn{"tiny"}, "", "INVALID")
	x.As("Developer").Refused("settings.memory.set", ModeIn{"on"}, "", "NO-PERMISSION")
	// Where nothing can be measured, nobody claims to know.
	x.m.total = 0
	if _, ok := x.m.look()["lowMemory"]; ok {
		t.Fatal("guessed")
	}
}

func TestUPD09_UsageData(t *testing.T) {
	dir := t.TempDir()
	x := start(t, dir)
	x.m.system = func() (string, string) { return "ubuntu", "24.04" }
	var o UsageOut
	x.As("Owner").Do("settings.usage.get", struct{}{}, "", &o)
	if o.Choice != usageNothing || !o.Ask || o.Sending || o.Bytes >= 1024 || len(o.Added) != 0 {
		t.Fatalf("%+v", o)
	}
	name := x.m.mark.Name
	if strings.Contains(o.Content, name) || !strings.Contains(o.Content, `"ubuntu 24.04"`) {
		t.Fatal(o.Content)
	}
	x.As("Owner").Do("settings.usage.set", UsageIn{usageNothing}, "", &o)
	if o.Ask || o.At == "" {
		t.Fatal("a no is asked again")
	}
	// T03: the content grows.
	fields = append(fields, "containers")
	defer func() { fields = fields[:len(fields)-1] }()
	x.As("Owner").Do("settings.usage.get", struct{}{}, "", &o)
	if !o.Ask || len(o.Added) != 1 || o.Added[0] != "containers" {
		t.Fatalf("%+v", o)
	}
	x.As("Owner").Do("settings.usage.set", UsageIn{usageFacts}, "", &o)
	if o.Ask || o.Choice != usageFacts || o.Sending {
		t.Fatalf("%+v", o)
	}
	x.As("Owner").Refused("settings.usage.set", UsageIn{"everything"}, "", "INVALID")
	x.As("Developer").Refused("settings.usage.set", UsageIn{usageNothing}, "", "NO-PERMISSION")
	for n, want := range map[uint64]int{0: 0, 1: 1, 2: 2, 3: 2, 5: 4, 7: 8, 12: 8, 13: 16, 16: 16} {
		if about(n) != want {
			t.Error(n, about(n))
		}
	}
}

func TestDSK11_Mark(t *testing.T) {
	dir := t.TempDir()
	x := start(t, dir)
	heard := make(chan core.Event, 10)
	x.On("server.labelled", func(_ context.Context, e core.Event) { heard <- e })
	first := x.m.mark
	if first.Label != "personal" || first.Name == "" {
		t.Fatalf("%+v", first)
	}
	var out struct{ Before Mark }
	x.As("Owner").Do("server.label.set", Mark{Name: " web-1 ", Label: "Production"}, "", &out)
	if out.Before != first {
		t.Fatalf("%+v", out)
	}
	if e := <-heard; e.Data["colour"] != "red" || e.Data["name"] != "web-1" {
		t.Fatalf("%+v", e)
	}
	if l := x.m.look(); l["production"] != true || l["name"] != "web-1" {
		t.Fatalf("%+v", l)
	}
	for _, in := range []Mark{{"", "test", "red"}, {strings.Repeat("a", 41), "test", "red"}, {"a", "", "red"}, {"a", strings.Repeat("ü", 21), "red"}, {"a", "test", "pink"}, {"a\nb", "test", "red"}, {"a\u202eb", "test", "red"}} {
		x.As("Owner").Refused("server.label.set", in, "", "INVALID")
	}
	x.As("Developer").Refused("server.label.set", Mark{"a", "test", "red"}, "", "NO-PERMISSION")
	_ = x.Kernel.Close()
	if y := start(t, dir); y.m.mark != (Mark{"web-1", "production", "red"}) {
		t.Fatalf("%+v", y.m.mark)
	}
}
