package sto

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	wsto "github.com/nova-desktop/nova/internal/worker/sto"
	"github.com/nova-desktop/nova/internal/worker/sto/disks"
	"github.com/nova-desktop/nova/internal/worker/sto/stoapi"
)

type M = map[string]any

const gb = int64(1_000_000_000)

type bed struct {
	*coretest.Kit
	m     *module
	home  string
	mu    sync.Mutex // the invented disk changes while the module looks at it
	facts stoapi.Facts
	built int
}

// start uses an invented disk that is mounted where the test folder is.
func start(t *testing.T) *bed {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b := &bed{home: home}
	b.facts = stoapi.Facts{Disks: []disks.Disk{{ID: "8:1", Device: "sda1", Mount: Name(home), Type: "ext4", Kind: "ssd", System: true, Total: 100 * gb, Used: 40 * gb, Free: 55 * gb, Reserved: 5 * gb, Files: 1000, FilesFree: 900}},
		Unmounted: []disks.Part{}, Deleted: []disks.OpenDeleted{{Program: "nginx", PID: 7, Size: gb, Dev: "8:1", Path: "/secret/name"}},
		Reserve: stoapi.Reserve{Possible: true, Size: 200_000_000, Want: 200_000_000}}
	b.Kit = coretest.NewIn(t, home+"/nova", func(k *core.Kernel) error {
		var err error
		b.m, err = register(k)
		return err
	})
	ops.Handle(b.Helper, "sto.disks", func(*ops.Call, struct{}) (stoapi.Facts, error) {
		b.mu.Lock()
		defer b.mu.Unlock()
		f := b.facts
		f.Disks = slices.Clone(f.Disks)
		return f, nil
	})
	ops.Handle(b.Helper, "sto.reserve-release", func(*ops.Call, struct{}) (stoapi.Reserve, error) {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.facts.Reserve.Size = 0
		return b.facts.Reserve, nil
	})
	ops.Handle(b.Helper, "sto.reserve-build", func(*ops.Call, struct{}) (stoapi.Reserve, error) {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.built++
		b.facts.Reserve.Size = b.facts.Reserve.Want
		return b.facts.Reserve, nil
	})
	wsto.NewFor(Name(home+"/me"), Name(home+"/log")).Register(b.Worker)
	os.MkdirAll(home+"/me", 0o755)
	time.Sleep(50 * time.Millisecond) // the first look
	return b
}

func (b *bed) level(used int64) {
	b.mu.Lock()
	d := &b.facts.Disks[0]
	d.Used, d.Free = used, d.Total-d.Reserved-used
	b.mu.Unlock()
	b.m.stale()
}

func (b *bed) builds() int { b.mu.Lock(); defer b.mu.Unlock(); return b.built }

func (b *bed) events(name string) (n int) {
	if err := b.Volatile.Read().QueryRow(`SELECT count(*) FROM events WHERE name=?`, name).Scan(&n); err != nil {
		b.T.Fatal(err)
	}
	return n
}

func (b *bed) sample(days ...int64) {
	for i, u := range days {
		day := time.Now().UTC().AddDate(0, 0, i-len(days)).Format("2006-01-02") + "T10"
		if _, err := b.Volatile.Exec(context.Background(), `INSERT OR REPLACE INTO sto_samples VALUES (?,?,?)`, key(b.facts.Disks[0]), day, u); err != nil {
			b.T.Fatal(err)
		}
	}
}

func TestSTO01_T01_ADateInsteadOfAPercentage(t *testing.T) {
	b := start(t)
	// One GB a day, with an imported database of 20 GB in between.
	b.sample(10*gb, 11*gb, 12*gb, 13*gb, 33*gb, 34*gb, 35*gb, 36*gb, 37*gb, 38*gb, 39*gb)
	b.Volatile.Exec(context.Background(), `DELETE FROM sto_samples WHERE used=?`, 40*gb)
	var out listOut
	b.As("Viewer").Do("disks.list", M{}, "", &out)
	d := out.Disks[0]
	want := time.Now().AddDate(0, 0, 55).Format("2006-01-02")
	if d.Forecast.PerDay != gb || d.Forecast.FullAt != want {
		t.Errorf("%+v, expected %s", d.Forecast, want)
	}
	if d.Percent < 42 || d.Percent > 43 || d.Reserved != 5*gb {
		t.Error(d.Percent)
	}
	if len(d.Held) != 1 || d.Held[0].Program != "nginx" {
		t.Error(d.Held)
	}
	raw, _ := b.As("Viewer").Try("disks.list", M{}, "")
	if strings.Contains(string(raw), "/secret/name") {
		t.Error("names of files of other people are shown")
	}
	u, ok := core.Use[Usage](b.Kernel, "sto.usage")
	if !ok {
		t.Fatal("not provided")
	}
	if d, ok := u.For(context.Background(), Name(b.home+"/a/b")); !ok || d.Device != "sda1" {
		t.Error(d, ok)
	}
	if _, ok := u.For(context.Background(), "/elsewhere"); ok {
		t.Error("found a disk for another place")
	}
}

func TestSTO01_T01_NoGuessFromLittle(t *testing.T) {
	b := start(t)
	b.sample(10*gb, 20*gb)
	var out listOut
	b.As("Viewer").Do("disks.list", M{}, "", &out)
	if f := out.Disks[0].Forecast; f.FullAt != "" {
		t.Errorf("%+v", f)
	}
}

func TestSTO01_T02_NoMoreFiles(t *testing.T) {
	b := start(t)
	b.mu.Lock()
	b.facts.Disks[0].FilesFree = 1
	b.mu.Unlock()
	b.m.stale()
	var out listOut
	b.As("Viewer").Do("disks.list", M{}, "", &out)
	if !out.Disks[0].NoMoreFiles || !out.Disks[0].Warn {
		t.Errorf("%+v", out.Disks[0])
	}
}

func TestSTO01_T05_T06(t *testing.T) {
	b := start(t)
	for _, n := range []int{6, 91, -1} {
		b.As("Viewer").Refused("disks.list", M{"days": n}, "", "INVALID")
	}
	for _, a := range []string{"disks.list", "disks.map", "disks.map.start"} {
		in := M{}
		if a != "disks.list" {
			in["path"] = b.home
		}
		b.As("Guest").Refused(a, in, "", "NO-PERMISSION")
	}
	for _, p := range []string{"", "x", "../x", "/a/../b"} {
		b.As("Viewer").Refused("disks.map.start", M{"path": p}, "", "INVALID")
	}
}

func TestSTO01_T08_WarnsOnce(t *testing.T) {
	b := start(t)
	look := func(used int64) {
		b.level(used)
		b.m.look(context.Background())
		time.Sleep(30 * time.Millisecond)
	}
	look(80 * gb) // 84 percent
	look(81 * gb)
	if n := b.events("disk.filling"); n != 1 {
		t.Error("filling:", n)
	}
	look(75 * gb) // 79 percent: still close
	look(80 * gb)
	if n := b.events("disk.filling"); n != 1 {
		t.Error("flutters:", n)
	}
	look(50 * gb)
	look(94 * gb)
	if n := b.events("disk.filling"); n != 2 {
		t.Error("filling:", n)
	}
	if n := b.events("disk.emergency"); n != 1 {
		t.Error("emergency:", n)
	}
}

func TestSTO04_EverybodyLearnsThatTheDiskIsFull(t *testing.T) {
	b := start(t)
	full, ok := core.Use[func() bool](b.Kernel, "sto.full")
	if !ok {
		t.Fatal("not offered")
	}
	for _, x := range []struct {
		used int64
		want bool
	}{{50 * gb, false}, {94 * gb, true}, {50 * gb, false}} {
		b.level(x.used)
		b.m.look(context.Background())
		if full() != x.want {
			t.Errorf("%d GB used: want %v", x.used/gb, x.want)
		}
	}
}

func TestSTO04_NoticesAFastCopy(t *testing.T) {
	b := start(t)
	full, _ := core.Use[func() bool](b.Kernel, "sto.full")
	b.level(50 * gb)
	b.m.look(context.Background()) // now nothing would be read for five minutes
	b.mu.Lock()
	b.facts.Disks[0].Used, b.facts.Disks[0].Free = 94*gb, 1<<20
	l := slices.Clone(b.facts.Disks)
	l[0].ReadOnly = true // as Core sees it on an installed server
	b.mu.Unlock()
	b.m.local = func() (*stoapi.Facts, error) { return &stoapi.Facts{Disks: l}, nil }
	b.m.mu.Lock()
	b.m.at = b.m.at.Add(-20 * time.Second)
	b.m.mu.Unlock()
	b.m.look(context.Background())
	if !full() {
		t.Fatal("not noticed at the next look")
	}
}

func TestSTO02_T01_MapAndGrowth(t *testing.T) {
	b := start(t)
	v := b.As("Viewer")
	put := func(p string, n int) {
		os.MkdirAll(filepath.Dir(b.home+"/data/"+p), 0o755)
		if err := os.WriteFile(b.home+"/data/"+p, []byte(strings.Repeat("x", n)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	in := M{"path": b.home + "/data"}
	count := func() (out mapOut) {
		var j core.JobInfo
		v.Do("disks.map.start", in, "", &j)
		if j = b.WaitJob(j.ID); j.State != "succeeded" {
			t.Fatal(j.Error)
		}
		v.Do("disks.map", in, "", &out)
		return out
	}
	var none mapOut
	v.Do("disks.map", in, "", &none)
	if none.State != "none" {
		t.Error(none.State)
	}
	put("shop/db", 60<<20)
	if m := count(); m.State != "done" || !m.Done || m.Since != "" || m.Tree.Size < 60<<20 {
		t.Fatalf("%+v", m)
	}
	time.Sleep(5 * time.Millisecond)
	put("shop/new", 90<<20)
	m := count()
	if m.Since == "" || m.Tree.Growth == nil || *m.Tree.Growth < 89<<20 {
		t.Fatalf("%+v", m.Tree)
	}
	b.As("Owner").Do("disks.map", in, "", &none)
	if none.State != "none" {
		t.Error("another person sees the count")
	}
}

func TestSTO04_Rescue(t *testing.T) {
	b := start(t)
	o := b.As("Owner")
	os.MkdirAll(b.home+"/me/.cache", 0o755)
	os.WriteFile(b.home+"/me/.cache/x", make([]byte, 3<<20), 0o644)
	b.As("Developer").Refused("disks.rescue", M{}, "", "NO-PERMISSION")
	b.As("Developer").Refused("disks.reserve.release", M{}, "", "NO-PERMISSION")
	o.Refused("disks.reserve.release", M{}, "", "STO-NOT-FULL")
	in := M{"mount": b.home, "ids": []string{"x"}}
	if _, err := o.Try("disks.clean", in, b.home); err == nil || fault.From(err).Code != "IDENTITY" {
		t.Error("without identity check:", err)
	}
	o.Confirmed().Refused("disks.clean", in, b.home, "STO-NOT-FULL")

	b.level(94 * gb) // 98.9 percent
	var r rescueOut
	o.Do("disks.rescue", M{}, "", &r)
	if !r.Open || !r.ReserveHere || len(r.Gains) != 1 || r.Gains[0].Kind != "cache" {
		t.Fatalf("%+v", r)
	}
	o.Do("disks.reserve.release", M{}, "", nil)
	o.Refused("disks.reserve.release", M{}, "", "STO-NO-RESERVE")
	b.level(92 * gb) // 96.8 percent: the rescue goes on
	in["ids"] = []string{r.Gains[0].ID}
	if _, err := o.Confirmed().Try("disks.clean", in, "other"); fault.From(err).Code != "CONFIRM" {
		t.Error("without the name:", err)
	}
	var c stoapi.Cleaned
	o.Confirmed().Do("disks.clean", in, b.home, &c)
	if c.Freed < 3<<20 || c.Files != 1 {
		t.Errorf("%+v", c)
	}
	l, err := b.Audit.Query(context.Background(), "WHERE action='disks.clean' AND phase='done'")
	if err != nil || len(l) != 1 || !strings.Contains(string(l[0].Detail), `"freed"`) {
		t.Error(l, err)
	}
	if b.builds() != 0 {
		t.Error("built the reserve on a full disk")
	}
	b.level(50 * gb)
	b.m.look(context.Background())
	if b.builds() != 1 {
		t.Error("the reserve was not built again")
	}
	o.Confirmed().Refused("disks.clean", in, b.home, "STO-NOT-FULL")
}
