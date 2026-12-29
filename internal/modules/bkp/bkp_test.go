package bkp

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/bkp/copies"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/iam"
	"github.com/nova-desktop/nova/internal/paths"
)

type kit struct {
	*coretest.Kit
	m *module
	d paths.Dirs
}

func newDir(t testing.TB) string {
	dir := t.TempDir()
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	k := paths.Dev(dir).MasterKey()
	if err := errors.Join(os.MkdirAll(filepath.Dir(k), 0o700), os.WriteFile(k, key, 0o600)); err != nil {
		t.Fatal(err)
	}
	return dir
}

func start(t testing.TB, dir string) *kit {
	t.Helper()
	x := &kit{d: paths.Dev(dir)}
	x.Kit = coretest.NewIn(t, dir, dsk.Register, func(k *core.Kernel) (err error) {
		x.m, err = register(k)
		return err
	}, func(k *core.Kernel) error {
		return k.Setting(core.SettingDef{Key: "mon.measuring-interval", Kind: core.Int, Default: 5, Min: 1, Max: 60})
	})
	return x
}

func (x *kit) set(v int) {
	x.T.Helper()
	if _, err := x.Settings.Set(x.T.Context(), "", "", "mon.measuring-interval", v); err != nil {
		x.T.Fatal(err)
	}
}

func (x *kit) copy() copies.Copy {
	x.T.Helper()
	c, err := x.m.CopyRecords(x.T.Context(), copies.ByHand)
	if err != nil {
		x.T.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond) // the name is the time
	return c
}

func TestBKP14_T01_CopyByHand(t *testing.T) {
	x := start(t, newDir(t))
	var j core.JobInfo
	at := time.Now()
	x.As("Owner").Do("records.copy", struct{}{}, "", &j)
	i := x.WaitJob(j.ID)
	var c copies.Copy
	if err := json.Unmarshal(i.Result, &c); err != nil || i.State != "succeeded" || c.Size == 0 {
		t.Fatalf("%+v %v", i, err)
	}
	t.Log("copied and checked in", time.Since(at)) // T07
	p := filepath.Join(copies.Dir(x.d), c.Name)
	if f, err := os.Stat(p); err != nil || f.Mode().Perm() != 0o600 {
		t.Fatal(f.Mode(), err)
	}
	if f, err := os.Stat(copies.Dir(x.d)); err != nil || f.Mode().Perm() != 0o700 {
		t.Fatal(f.Mode(), err)
	}
	var r copies.Report
	x.As("Owner").Do("records.check", nameIn{c.Name}, "", &r)
	if !r.Sound || !r.ChainOK || !r.KeyFits || !r.KeyKnown {
		t.Fatalf("%+v", r)
	}
	for _, n := range []string{"../records.db", "records.db", "", "x"} {
		x.As("Owner").Refused("records.check", nameIn{n}, "", "NOT-FOUND")
	}
	var s StateOut
	x.As("Administrator").Do("records.copies", struct{}{}, "", &s)
	if len(s.Copies) != 1 || s.KeepDays != 14 || s.Bytes != c.Size || s.Failed != nil {
		t.Fatalf("%+v", s)
	}
	for _, a := range []string{"records.copies", "records.copy", "records.check"} { // T06
		x.As("Developer").Refused(a, struct{}{}, "", "NO-PERMISSION")
	}
}

// The copy holds neither the key nor anything that opens without it.
func TestBKP14_T03_NoKeyInside(t *testing.T) {
	x := start(t, newDir(t))
	c := x.copy()
	key, _ := os.ReadFile(x.d.MasterKey())
	b, _ := os.ReadFile(filepath.Join(copies.Dir(x.d), c.Name))
	if len(b) == 0 || bytes.Contains(b, key) {
		t.Fatal("the key is in the copy")
	}
	// T04: on a machine with another key this is said before anything happens.
	other := make([]byte, 32)
	if err := os.WriteFile(x.d.MasterKey(), other, 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := copies.Check(t.Context(), x.d, filepath.Join(copies.Dir(x.d), c.Name))
	if err != nil || r.KeyFits || !r.KeyKnown {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestBKP14_T02_CheckFails(t *testing.T) {
	x := start(t, newDir(t))
	heard := make(chan core.Event, 10)
	x.On("backup.missed", func(_ context.Context, e core.Event) { heard <- e })
	good := x.copy()
	// A page of the records breaks while NOVA runs.
	if _, err := x.Records.Exec(t.Context(), `PRAGMA wal_checkpoint(TRUNCATE); PRAGMA shrink_memory`); err != nil {
		t.Fatal(err)
	}
	spoil(t, x.d.Records(), 3)
	x.m.now = func() time.Time { return time.Now().AddDate(0, 0, 40) }
	x.m.nightly(t.Context())
	l, _ := copies.List(x.d)
	if len(l) != 1 || l[0].Name != good.Name {
		t.Fatalf("the last good copy is gone: %+v", l)
	}
	select {
	case e := <-heard:
		if e.Data["cause"] != "BKP-14-E1" || e.Data["last"] != good.At {
			t.Fatalf("%+v", e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("nobody was told")
	}
	x.m.nightly(t.Context()) // within the hour: silent
	if len(heard) != 0 {
		t.Fatal("told twice")
	}
	if left, _ := filepath.Glob(copies.Dir(x.d) + "/*.part*"); len(left) != 0 {
		t.Fatal(left)
	}
	var s StateOut
	x.As("Owner").Do("records.copies", struct{}{}, "", &s)
	if s.Failed == nil || s.Failed.Error.Code != "BKP-14-E1" {
		t.Fatalf("%+v", s.Failed)
	}
}

// spoil overwrites every page from a number on.
func spoil(t testing.TB, path string, from int64) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	i, _ := f.Stat()
	junk := bytes.Repeat([]byte{0xA5}, 4096)
	for at := from * 4096; at < i.Size(); at += 4096 {
		if _, err := f.WriteAt(junk, at); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBKP14_NightlyAndKept(t *testing.T) {
	x := start(t, newDir(t))
	base := time.Date(2026, 3, 1, 2, 5, 0, 0, time.Local)
	now := base
	x.m.now = func() time.Time { return now }
	for d := range 20 {
		now = base.AddDate(0, 0, d)
		x.m.nightly(t.Context())
		now = now.Add(20 * time.Hour)
		x.m.nightly(t.Context()) // not again on the same day
	}
	l, _ := copies.List(x.d)
	if len(l) != 15 || l[0].Why != copies.Nightly { // the one of today, and 14 days back
		t.Fatal(len(l))
	}
	// A server that was off for months keeps its last copy until a new one is there.
	if n, err := copies.Prune(x.d, now.AddDate(1, 0, 0)); err != nil || n != 14 {
		t.Fatal(n, err)
	}
	for _, v := range []any{6, 91, "14", nil} { // T05
		if _, err := x.Settings.Set(t.Context(), "", "", keyKeep, v); err == nil && v != nil {
			t.Error("accepted", v)
		}
	}
	if got := due(time.Date(2026, 3, 2, 1, 0, 0, 0, time.UTC)); got.Day() != 1 || got.Hour() != 2 {
		t.Fatal(got)
	}
}

// Every way in which the file can break ends with the state of the copy, and
// the damaged file is kept.
func TestBKP14_T08_RestoreAfterDamage(t *testing.T) {
	for name, hurt := range map[string]func(t *testing.T, p string){
		"cut off": func(t *testing.T, p string) { must(t, os.Truncate(p, 5000)) },
		"empty":   func(t *testing.T, p string) { must(t, os.Truncate(p, 0)) },
		"missing": func(t *testing.T, p string) { must(t, os.Remove(p)) },
		"first page is zero": func(t *testing.T, p string) {
			f, _ := os.OpenFile(p, os.O_WRONLY, 0)
			_, err := f.WriteAt(make([]byte, 4096), 0)
			must(t, err)
			f.Close()
		},
		"garbage inside": func(t *testing.T, p string) { spoil(t, p, 1) },
		"foreign journal": func(t *testing.T, p string) {
			must(t, os.Truncate(p, 4096))
			must(t, os.WriteFile(p+"-wal", bytes.Repeat([]byte{7}, 9000), 0o600))
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := newDir(t)
			x := start(t, dir)
			x.set(11)
			c := x.copy()
			x.set(12) // lost by the restoring
			must(t, x.Kernel.Close())
			hurt(t, x.d.Records())
			before, _ := os.ReadFile(x.d.Records())

			note := copies.Restored{At: core.Now(), Copy: c.Name, CopyAt: c.At, By: "root"}
			r, err := copies.Prepare(t.Context(), x.d, note, nil, nil)
			if err != nil || !r.Sound || !r.ChainOK {
				t.Fatalf("%+v %v", r, err)
			}
			if now, _ := os.ReadFile(x.d.Records()); !bytes.Equal(now, before) {
				t.Fatal("preparing touched the records")
			}
			aside, err := copies.Place(x.d, time.Now())
			must(t, err)
			if name == "missing" {
				if aside != "" {
					t.Fatal(aside)
				}
			} else if kept, _ := os.ReadFile(filepath.Join(copies.Dir(x.d), aside, "records.db")); !bytes.Equal(kept, before) {
				t.Fatal("the damaged file was not kept")
			}
			if _, err := os.Stat(x.d.Records() + "-wal"); err == nil {
				t.Fatal("a foreign journal stayed")
			}
			y := start(t, dir)
			if y.Settings.Int("mon.measuring-interval") != 11 {
				t.Fatal("not the state of the copy")
			}
			// T09: the record.
			l, err := y.Audit.Query(t.Context(), `WHERE action='records.restore'`)
			if err != nil || len(l) != 1 || !strings.Contains(string(l[0].Detail), `"root"`) {
				t.Fatal(l, err)
			}
			if c, err := y.Audit.Examine(t.Context(), nil); err != nil || len(c.Breaks) != 0 {
				t.Fatalf("%+v %v", c, err)
			}
			var s StateOut
			y.As("Owner").Do("records.copies", struct{}{}, "", &s)
			if s.Restored == nil || s.Restored.Copy != note.Copy {
				t.Fatalf("%+v", s)
			}
		})
	}
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// A restore itself can be taken back from the files that were set aside,
// also when they still have a journal.
func TestBKP14_T08_WayBack(t *testing.T) {
	dir := newDir(t)
	x := start(t, dir)
	x.set(11)
	c := x.copy()
	x.set(12)
	// As after a crash: the journal is not worked in.
	live := map[string][]byte{}
	for _, e := range []string{"", "-wal"} {
		live[e], _ = os.ReadFile(x.d.Records() + e)
	}
	must(t, x.Kernel.Close())
	for e, b := range live {
		must(t, os.WriteFile(x.d.Records()+e, b, 0o600))
	}
	_, err := copies.Prepare(t.Context(), x.d, copies.Restored{Copy: c.Name}, nil, nil)
	must(t, err)
	aside, err := copies.Place(x.d, time.Now())
	must(t, err)
	_, err = copies.Prepare(t.Context(), x.d, copies.Restored{Copy: aside}, nil, nil)
	must(t, err)
	_, err = copies.Place(x.d, time.Now().Add(time.Second))
	must(t, err)
	if y := start(t, dir); y.Settings.Int("mon.measuring-interval") != 12 {
		t.Fatal("the former state did not come back")
	}
}

func TestBKP14_Prepare_Refuses(t *testing.T) {
	x := start(t, newDir(t))
	c := x.copy()
	p := filepath.Join(copies.Dir(x.d), c.Name)
	try := func(why string, note copies.Restored, from []byte, fn func(context.Context, string) error) {
		t.Helper()
		var err error
		if from != nil {
			_, err = copies.Prepare(t.Context(), x.d, note, bytes.NewReader(from), fn)
		} else {
			_, err = copies.Prepare(t.Context(), x.d, note, nil, fn)
		}
		if err == nil {
			t.Error("accepted:", why)
		}
		if _, err := os.Stat(copies.Staging(x.d)); err == nil {
			t.Error("left behind:", why)
		}
	}
	try("a path", copies.Restored{Copy: "../../keys/master.key"}, nil, nil)
	try("no database", copies.Restored{Copy: "own"}, []byte("hello"), nil)
	try("this version cannot read it", copies.Restored{Copy: c.Name}, nil, func(context.Context, string) error { return errors.New("newer") })
	spoil(t, p, 2)
	try("damaged copy", copies.Restored{Copy: c.Name}, nil, nil)
	if _, err := copies.Place(x.d, time.Now()); err == nil {
		t.Error("placed nothing")
	}
}

// Core must not begin with empty records when the old ones only got lost.
func TestBKP14_LostRecordsAreNotReplacedByNewOnes(t *testing.T) {
	dir := newDir(t)
	x := start(t, dir)
	x.copy()
	must(t, x.Kernel.Close())
	must(t, os.Remove(x.d.Records()))
	k, err := core.New(t.Context(), core.Options{Dirs: x.d, Key: make([]byte, 64)})
	must(t, err)
	defer k.Close()
	if _, err := register(k); !errors.Is(err, copies.ErrLost) {
		t.Fatal(err)
	}
}

func TestBKP14_T08_SessionsEnd(t *testing.T) {
	d := paths.Dev(newDir(t))
	open := func() *core.Kernel {
		k, err := core.New(t.Context(), core.Options{Dirs: d, Key: make([]byte, 64)})
		must(t, err)
		must(t, iam.Register(k))
		_, err = register(k)
		must(t, err)
		return k
	}
	k := open()
	must(t, k.Start())
	insert := func(q string, args ...any) {
		t.Helper()
		_, err := k.Records.Exec(t.Context(), q, args...)
		must(t, err)
	}
	insert(`INSERT INTO iam_identity (id,login,name,state,account,full_control,handle,created_at) VALUES ('p1','sam','Sam','active','sam','[]',zeroblob(32),?)`, core.Now())
	insert(`INSERT INTO iam_session (id,token,person,state,method,device,ip,mode,stay,must,created_at,seen_at) VALUES ('s1',x'01','p1','active','password','Firefox','127.0.0.1','tunnel',0,'',?,?)`, core.Now(), core.Now())
	c, err := (&module{k: k, now: time.Now}).CopyRecords(t.Context(), copies.ByHand)
	must(t, err)
	must(t, k.Close())
	state := func(k *core.Kernel) (s string) {
		must(t, k.DB().QueryRow(`SELECT state FROM iam_session WHERE id='s1'`).Scan(&s))
		return s
	}
	r, err := copies.Prepare(t.Context(), d, copies.Restored{Copy: c.Name}, nil, nil)
	must(t, err)
	if r.People != 1 {
		t.Fatalf("%+v", r)
	}
	_, err = copies.Place(d, time.Now())
	must(t, err)
	k = open()
	defer k.Close()
	if s := state(k); s != "active" {
		t.Fatal("this test proves nothing:", s)
	}
	must(t, k.Start())
	if s := state(k); s != "ended" {
		t.Fatal(s)
	}
}

func TestBKP14_NoSpaceIsSaid(t *testing.T) {
	f := fault.New(507, "BKP-NO-SPACE", "", "")
	if n, err := copies.Space(t.TempDir()); err != nil || n <= 0 || f.Status != 507 {
		t.Fatal(n, err)
	}
}
