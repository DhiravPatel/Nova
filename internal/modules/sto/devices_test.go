package sto

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/iam"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/worker/sto/stoapi"
)

// rack stands for the helper, which has its own tests with real devices.
type rack struct {
	mu   sync.Mutex
	got  map[string]any
	fail error
	own  stoapi.SwapIn
}

func (r *rack) saw(op string) any { r.mu.Lock(); defer r.mu.Unlock(); return r.got[op] }

func devices(t *testing.T) (*bed, *rack) {
	b := start(t)
	r := &rack{got: map[string]any{}}
	ops.Handle(b.Helper, stoapi.OpDevices, func(_ *ops.Call, in stoapi.DevicesIn) (stoapi.Devices, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		return stoapi.Devices{Kinds: []string{"ext4", "xfs"}, Blocks: []stoapi.Block{
			{Name: "sda1", Kind: "part", Parent: "sda", Size: 100 * gb, Content: "ext4", Mounts: []Name{"/"}, System: true, Mark: "m1", Grow: &stoapi.Grow{More: 50 * gb, Steps: []string{"partition", "filesystem"}}},
			{Name: "sdb", Kind: "disk", Size: 200 * gb, Content: "empty", Mark: "m2"},
			{Name: "sdc", Kind: "disk", Size: 200 * gb, Content: "xfs", Mounts: []Name{"/srv/projects"}, Mark: "m3"},
		}, Swap: stoapi.Swap{Possible: true, Own: r.own.Size, Rare: r.own.Rare, Total: 1 << 30, Memory: 2<<30 - 60<<20, Most: 8 << 30, Free: 55 * gb}}, nil
	})
	took := func(op string, in any) error { r.mu.Lock(); defer r.mu.Unlock(); r.got[op] = in; return r.fail }
	ops.Handle(b.Helper, stoapi.OpFormat, func(_ *ops.Call, in stoapi.FormatIn) (stoapi.Mounted, error) {
		return stoapi.Mounted{Device: in.Device, Size: in.Size, Kind: in.Kind, Place: in.Place}, took(stoapi.OpFormat, in)
	})
	ops.Handle(b.Helper, stoapi.OpMount, func(_ *ops.Call, in stoapi.MountIn) (stoapi.Mounted, error) {
		return stoapi.Mounted{Device: in.Device, Size: in.Size, Kind: "ext4", Place: in.Place, Corrected: true}, took(stoapi.OpMount, in)
	})
	ops.Handle(b.Helper, stoapi.OpUnmount, func(_ *ops.Call, in stoapi.UnmountIn) (stoapi.Mounted, error) {
		return stoapi.Mounted{Device: "sdc", Place: in.Place}, took(stoapi.OpUnmount, in)
	})
	ops.Handle(b.Helper, stoapi.OpGrow, func(_ *ops.Call, in stoapi.GrowIn) (stoapi.Grown, error) {
		return stoapi.Grown{Device: in.Device, Before: 100 * gb, After: 150 * gb, Place: "/"}, took(stoapi.OpGrow, in)
	})
	ops.Handle(b.Helper, stoapi.OpSwap, func(_ *ops.Call, in stoapi.SwapIn) (stoapi.Swap, error) {
		err := took(stoapi.OpSwap, in)
		r.mu.Lock()
		defer r.mu.Unlock()
		if err == nil {
			r.own = in
		}
		return stoapi.Swap{Possible: true, Own: in.Size, Rare: in.Rare}, err
	})
	return b, r
}

// records returns the details of finished and failed wishes.
func (b *bed) records(action, phase string) string {
	l, err := b.Audit.Query(context.Background(), "WHERE action='"+action+"' AND phase='"+phase+"'")
	if err != nil {
		b.T.Fatal(err)
	}
	var s strings.Builder
	for _, x := range l {
		s.Write(x.Detail)
	}
	return s.String()
}

func has(t *testing.T, s string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(s, p) {
			t.Errorf("%q is missing in %s", p, s)
		}
	}
}

func TestSTO05_T01_T10_AddsADisk(t *testing.T) {
	b, r := devices(t)
	o := b.As("Owner")
	var d devicesOut
	b.As("Viewer").Do("disks.devices", M{}, "", &d)
	if d.Places[""] != "/srv/disk1" || d.Places["projects"] != "/srv/projects2" || d.Places["copies"] != "/srv/copies" {
		t.Errorf("places: %v", d.Places)
	}
	in := M{"device": "sdb", "size": 200 * gb, "mark": "m2", "kind": "ext4", "place": "/srv/copies", "use": "copies"}
	if _, err := o.Try("disks.add", in, "sdb"); fault.From(err).Code != "IDENTITY" {
		t.Error("without a fresh identity:", err)
	}
	if _, err := o.Confirmed().Try("disks.add", in, "sda"); fault.From(err).Code != "CONFIRM" {
		t.Error("with the name of another disk:", err)
	}
	if r.saw(stoapi.OpFormat) != nil {
		t.Fatal("the helper was asked too early")
	}
	var j core.JobInfo
	o.Confirmed().Do("disks.add", in, "sdb", &j)
	if j = b.WaitJob(j.ID); j.State != "succeeded" {
		t.Fatal(j.Error)
	}
	got := r.saw(stoapi.OpFormat).(stoapi.FormatIn)
	if got.Mark != "m2" || got.Size != 200*gb || got.Account == "" {
		t.Errorf("%+v", got)
	}
	has(t, b.records("disks.add", "done"), `"device":"sdb"`, `"size":200000000000`, `"fileSystem":"ext4"`, `/srv/copies`)
	if b.events("disk.added") != 1 {
		t.Error("nothing was announced")
	}
	// Databases and containers bring their own accounts: the folder is of root.
	in["use"], in["place"] = "databases", "/srv/databases"
	o.Confirmed().Do("disks.add", in, "sdb", &j)
	b.WaitJob(j.ID)
	if got := r.saw(stoapi.OpFormat).(stoapi.FormatIn); got.Account != "" {
		t.Errorf("owner %q", got.Account)
	}
}

func TestSTO05_T02_RefusalsOfTheHelperArrive(t *testing.T) {
	b, r := devices(t)
	r.fail = fault.Spec("STO-05-E1").With("content", "xfs")
	var j core.JobInfo
	b.As("Owner").Confirmed().Do("disks.add", M{"device": "sdb", "size": 200 * gb, "mark": "m2", "kind": "ext4", "place": "/srv/x"}, "sdb", &j)
	j = b.WaitJob(j.ID)
	if j.State != "failed" || j.Error == nil || j.Error.Code != "STO-05-E1" || j.Error.Message != "This disk contains data from another server." {
		t.Fatalf("%+v", j)
	}
	has(t, b.records("disks.add", "failed"), `STO-05-E1`, `"device":"sdb"`)
	if b.events("disk.added") != 0 {
		t.Error("announced a disk that was not added")
	}
}

func TestSTO05_MountAndUnmount(t *testing.T) {
	b, r := devices(t)
	o := b.As("Owner")
	var j core.JobInfo
	o.Confirmed().Do("disks.mount", M{"device": "sdb", "size": 200 * gb, "mark": "m2", "place": "/srv/old"}, "sdb", &j)
	if j = b.WaitJob(j.ID); j.State != "succeeded" {
		t.Fatal(j.Error)
	}
	has(t, b.records("disks.mount", "done"), `"corrected":true`, `/srv/old`)
	o.Confirmed().Refused("disks.unmount", M{"place": "/srv/projects"}, "sdc", "CONFIRM")
	o.Confirmed().Do("disks.unmount", M{"place": "/srv/projects"}, "/srv/projects", nil)
	if r.saw(stoapi.OpUnmount).(stoapi.UnmountIn).Place != "/srv/projects" {
		t.Error("not unmounted")
	}
}

func TestSTO06_T01_T09_Grows(t *testing.T) {
	b, r := devices(t)
	o := b.As("Owner")
	in := M{"device": "sda1", "mark": "m1", "place": "/"}
	// The typed name has to belong to the device.
	wrong := M{"device": "sda1", "mark": "m1", "place": "/srv/projects"}
	o.Confirmed().Refused("disks.grow", wrong, "/srv/projects", "STO-CHANGED")
	var j core.JobInfo
	o.Confirmed().Do("disks.grow", in, "/", &j)
	if j = b.WaitJob(j.ID); j.State != "succeeded" {
		t.Fatal(j.Error)
	}
	if got := r.saw(stoapi.OpGrow).(stoapi.GrowIn); got.More != 0 || got.Mark != "m1" {
		t.Errorf("%+v", got)
	}
	has(t, b.records("disks.grow", "done"), `"before":100000000000`, `"after":150000000000`)
	if b.events("disk.grown") != 1 {
		t.Error("nothing was announced")
	}
}

func TestSTO08_T01_T08_T09_Swap(t *testing.T) {
	b, r := devices(t)
	o := b.As("Owner")
	var d devicesOut
	o.Do("disks.devices", M{}, "", &d)
	if d.Advice != 2<<30 {
		t.Errorf("advice %d for a server with almost 2 GB", d.Advice)
	}
	set := func(size int64, rare bool) (out swapOut) {
		t.Helper()
		var j core.JobInfo
		o.Do("disks.swap", M{"size": size, "rare": rare}, "", &j)
		if j = b.WaitJob(j.ID); j.State != "succeeded" {
			t.Fatal(j.Error)
		}
		if err := json.Unmarshal(j.Result, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if out := set(2<<30, true); out.Own != 2<<30 || out.Before.Size != 0 {
		t.Errorf("%+v", out)
	}
	if out := set(1<<30, false); out.Before.Size != 2<<30 || !out.Before.Rare {
		t.Errorf("the way back: %+v", out)
	}
	has(t, b.records("disks.swap", "done"), `"size":2147483648`, `"onlyInEmergency":true`)
	r.fail = fault.Spec("STO-08-E1")
	var j core.JobInfo
	o.Do("disks.swap", M{"size": 8 << 30, "rare": true}, "", &j)
	if j = b.WaitJob(j.ID); j.Error == nil || j.Error.Code != "STO-08-E1" {
		t.Errorf("%+v", j.Error)
	}
}

func TestSTO08_T04_ConstantUse(t *testing.T) {
	b, _ := devices(t)
	now := time.Now()
	// A module of its own: the one of the bed already looks by itself.
	m := &module{k: b.m.k, now: func() time.Time { return now }}
	ctx := context.Background()
	used := int64(600 << 20)
	m.swapNow = func() (int64, int64, bool) { return used, 1 << 30, true }
	for range 30 {
		m.noteSwap(ctx)
		now = now.Add(time.Hour)
	}
	if w := m.week(ctx, 1<<30); !w.Constant || w.Hours != 30 || w.Most != used {
		t.Errorf("%+v", w)
	}
	// Peaks that go away within the hour are what swap is for.
	now = now.Add(8 * 24 * time.Hour)
	for range 30 {
		used = 900 << 20
		m.noteSwap(ctx)
		used = 0
		m.noteSwap(ctx)
		now = now.Add(time.Hour)
	}
	if w := m.week(ctx, 1<<30); w.Constant || w.Busy != 0 || w.Most != 900<<20 {
		t.Errorf("%+v", w)
	}
}

func TestSTO05_06_08_RightsAndUnfittingValues(t *testing.T) {
	b, r := devices(t)
	o, dev := b.As("Owner").Confirmed(), b.As("Developer").Confirmed()
	disk := func(more M) M {
		in := M{"device": "sdb", "size": 200 * gb, "mark": "m2", "kind": "ext4", "place": "/srv/x"}
		for k, v := range more {
			in[k] = v
		}
		return in
	}
	dev.Refused("disks.add", disk(nil), "sdb", "NO-PERMISSION")
	dev.Refused("disks.mount", M{"device": "sdb", "size": gb, "mark": "m2", "place": "/srv/x"}, "sdb", "NO-PERMISSION")
	dev.Refused("disks.unmount", M{"place": "/srv/projects"}, "/srv/projects", "NO-PERMISSION")
	dev.Refused("disks.grow", M{"device": "sda1", "mark": "m1", "place": "/"}, "/", "NO-PERMISSION")
	dev.Refused("disks.swap", M{"size": 1 << 30, "rare": true}, "", "NO-PERMISSION")
	for _, x := range []M{{"kind": ""}, {"kind": "zfs"}, {"kind": "ext4 -F"}, {"use": "other"}, {"place": ""}, {"place": "srv"}, {"place": "/"}, {"place": "/srv/../etc"}, {"place": "/srv/x/"}, {"size": 0}, {"size": -1}, {"mark": ""}} {
		o.Refused("disks.add", disk(x), "sdb", "INVALID")
	}
	for _, d := range []string{"../sda", "/dev/sdb", "a b", "..", strings.Repeat("a", 65)} {
		o.Refused("disks.add", disk(M{"device": d}), d, "INVALID")
	}
	for _, n := range []int64{1, 255 << 20, 8<<30 + 1<<20, -1, 1<<30 + 1} {
		o.Refused("disks.swap", M{"size": n, "rare": true}, "", "INVALID")
	}
	o.Refused("disks.grow", M{"device": "sda1", "mark": "m1", "place": "/", "more": -5}, "/", "INVALID")
	if len(r.got) != 0 {
		t.Errorf("the helper was asked: %v", r.got)
	}
}

func TestSTO03_T01_T02_T06_T09_CleansUp(t *testing.T) {
	b := start(t)
	o := b.As("Owner")
	b.level(80 * gb) // 84 percent of 95 GB
	os.MkdirAll(b.home+"/me/.cache", 0o755)
	os.WriteFile(b.home+"/me/.cache/x", make([]byte, 3<<20), 0o644)
	b.As("Developer").Refused("disks.cleanup.look", M{}, "", "NO-PERMISSION")
	b.As("Developer").Confirmed().Refused("disks.cleanup.run", M{"mount": b.home, "level": "harmless", "ids": []string{"x"}}, b.home, "NO-PERMISSION")
	var l tidyOut
	o.Do("disks.cleanup.look", M{}, "", &l)
	if len(l.Items) != 1 || l.Possible < 3<<20 || l.Need != 4*gb {
		t.Fatalf("%+v", l)
	}
	in := M{"mount": b.home, "level": "harmless", "ids": []string{l.Items[0].ID}}
	if _, err := o.Try("disks.cleanup.run", in, b.home); fault.From(err).Code != "IDENTITY" {
		t.Error("without a fresh identity:", err)
	}
	for _, x := range []string{"all", "HARMLESS", "x\n"} {
		o.Refused("disks.cleanup.look", M{"level": x}, "", "INVALID")
		o.Confirmed().Refused("disks.cleanup.run", M{"mount": b.home, "level": x, "ids": []string{"a"}}, b.home, "INVALID")
	}
	var j core.JobInfo
	o.Confirmed().Do("disks.cleanup.run", in, b.home, &j)
	if j = b.WaitJob(j.ID); j.State != "succeeded" {
		t.Fatalf("%+v", j)
	}
	has(t, b.records("disks.cleanup.run", "done"), `"kind":"cache"`, `"freed":`, `/me/.cache`)
	if b.events("disk.cleaned") != 1 {
		t.Error("nothing was announced")
	}
	if _, err := os.Stat(b.home + "/me/.cache/x"); err == nil {
		t.Error("still there")
	}
}

type crowd []iam.PersonInfo

func (c crowd) People(context.Context) ([]iam.PersonInfo, error) { return c, nil }

func TestSTO03_T04_ByItselfOnlyHarmless(t *testing.T) {
	b := start(t)
	b.As("Owner") // now both are known
	b.As("Developer")
	b.Provide("iam", crowd{{ID: "Developer", Account: "other"}, {ID: "Owner", Account: coretest.Account}, {ID: "Owner", Account: coretest.Account}})
	fill := func() {
		os.MkdirAll(b.home+"/me/.cache", 0o755)
		os.MkdirAll(b.home+"/log", 0o755)
		os.WriteFile(b.home+"/me/.cache/x", make([]byte, 3<<20), 0o644)
		os.WriteFile(b.home+"/log/a.log.1", make([]byte, 3<<20), 0o644)
		old := time.Now().Add(-100 * time.Hour)
		os.Chtimes(b.home+"/log/a.log.1", old, old)
	}
	there := func(p string) bool { _, err := os.Stat(b.home + p); return err == nil }
	fill()
	ctx := context.Background()
	b.m.weekly(ctx)
	if !there("/me/.cache/x") {
		t.Fatal("cleaned although nobody allowed it")
	}
	if _, err := b.Settings.Set(ctx, "Owner", "", weekly, true); err != nil {
		t.Fatal(err)
	}
	b.m.weekly(ctx)
	if there("/me/.cache/x") || !there("/log/a.log.1") {
		t.Fatal("the cache has to go and the log has to stay")
	}
	has(t, b.records("disks.cleanup.week", "done"), `"kind":"cache"`)
	fill()
	b.m.weekly(ctx)
	if !there("/me/.cache/x") {
		t.Error("cleaned twice in a week")
	}
}
