package aud

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/paths"
)

type thing struct {
	Name string `json:"name"`
}

func (t thing) Object() core.Object {
	return core.Object{Kind: "file", ID: "/srv/" + t.Name, Name: t.Name}
}

// fresh is something that gets its identity while it is made.
type fresh struct {
	Name string `json:"name"`
}

func (f fresh) Object() core.Object { return core.Object{Kind: "file", Name: f.Name} }

type kit struct {
	*coretest.Kit
	m    *module
	hold chan struct{}
}

func start(t testing.TB, dir string) *kit {
	t.Helper()
	x := &kit{hold: make(chan struct{})}
	x.Kit = coretest.NewIn(t, dir, dsk.Register, func(k *core.Kernel) (err error) {
		core.Handle(k, core.Action{Name: "t.make", Feature: "FIL-08"}, func(c *core.Ctx, in fresh) (struct{}, error) {
			c.Target = core.Object{Kind: "file", ID: "/srv/" + in.Name, Name: in.Name}
			return struct{}{}, nil
		})
		core.Handle(k, core.Action{Name: "t.trash", Feature: "FIL-08"}, func(c *core.Ctx, in thing) (struct{}, error) {
			switch in.Name {
			case "bad":
				return struct{}{}, fault.Spec("FIL-08-E1")
			case "slow":
				<-x.hold
			case "many":
				l := make([]string, 5000)
				for i := range l {
					l[i] = fmt.Sprint("/srv/many/", i)
				}
				c.Note("count", len(l))
				c.Note("paths", l[:200])
			}
			return struct{}{}, nil
		})
		core.Handle(k, core.Action{Name: "t.look", Feature: "FIL-02"}, func(*core.Ctx, thing) (struct{}, error) { return struct{}{}, nil })
		core.Handle(k, core.Action{Name: "t.reveal", Feature: "FIL-02", Sensitive: true}, func(*core.Ctx, thing) (struct{}, error) { return struct{}{}, nil })
		core.Handle(k, core.Action{Name: "t.console", Feature: "IAM-10", Permission: core.Local}, func(*core.Ctx, struct{}) (struct{}, error) { return struct{}{}, nil })
		x.m, err = register(k)
		return err
	})
	return x
}

func keyed(t testing.TB) string {
	dir := t.TempDir()
	d, b := paths.Dev(dir), make([]byte, 32)
	_, _ = rand.Read(b)
	if err := errors.Join(os.MkdirAll(filepath.Dir(d.MasterKey()), 0o700), os.WriteFile(d.MasterKey(), b, 0o600)); err != nil {
		t.Fatal(err)
	}
	return dir
}

func (x *kit) list(in ListIn) ListOut {
	x.T.Helper()
	var out ListOut
	x.As("Owner").Do("audit.list", in, "", &out)
	return out
}

func names(l ListOut) (out []string) {
	for _, e := range l.Entries {
		out = append(out, e.Object.Name+":"+e.Result)
	}
	return out
}

func TestAUD01_T01_CompleteStory(t *testing.T) {
	x := start(t, t.TempDir())
	dev := x.As("Developer")
	dev.Do("t.look", thing{"seen"}, "", nil) // an ordinary look leaves nothing
	dev.Do("t.reveal", thing{"secret"}, "", nil)
	dev.Do("t.trash", thing{"a"}, "", nil)
	dev.Refused("t.trash", thing{"bad"}, "", "FIL-08-E1")
	x.As("Viewer").Refused("t.trash", thing{"b"}, "", "NO-PERMISSION")
	if err := x.Audit.System(t.Context(), "t.sweep", "FIL-08", core.Object{Name: "old"}, nil); err != nil {
		t.Fatal(err)
	}
	l := x.list(ListIn{})
	if got := names(l); !slices.Equal(got, []string{"old:done", "b:refused", "bad:failed", "a:done", "secret:done"}) {
		t.Fatal(got)
	}
	e := l.Entries[3]
	if e.PersonName != "Developer" || e.Way != "screen" || e.IP != "127.0.0.1" || e.Module != "FIL" || e.Title != "Move to trash and restore" || e.EndedAt == "" || l.Entries[0].Way != "nova" {
		t.Fatalf("%+v", e)
	}
	if e := l.Entries[2]; e.Error != "FIL-08-E1" || e.Says == "" {
		t.Fatalf("%+v", e)
	}
	var one struct {
		Entry
		Steps []core.AuditEntry `json:"steps"`
	}
	x.As("Owner").Do("audit.get", map[string]string{"id": e.ID}, "", &one)
	if len(one.Steps) != 2 || one.Steps[0].Phase != "intent" || one.Steps[1].Phase != "done" || one.Steps[0].Hash == "" {
		t.Fatalf("%+v", one)
	}
}

func TestAUD01_T02_LogCannotBeWritten(t *testing.T) {
	x := start(t, t.TempDir())
	heard := make(chan core.Event, 10)
	x.On("audit.write-failed", func(_ context.Context, e core.Event) { heard <- e })
	if _, err := x.Records.Exec(t.Context(), `CREATE TRIGGER full BEFORE INSERT ON audit BEGIN SELECT RAISE(ABORT,'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	x.As("Developer").Do("t.trash", thing{"a"}, "", nil) // Change goes on, with a loud alert
	select {
	case e := <-heard:
		if e.Data["action"] != "t.trash" {
			t.Fatalf("%+v", e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("nobody was told")
	}
}

func TestAUD01_T03_CutOff(t *testing.T) {
	dir := t.TempDir()
	x := start(t, dir)
	x.As("Developer").Do("t.trash", thing{"whole"}, "", nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = x.As("Developer").Try("t.trash", thing{"slow"}, "")
	}()
	var l ListOut
	for end := time.Now().Add(5 * time.Second); len(l.Entries) == 0 && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		l = x.list(ListIn{Result: Running})
	}
	if got := names(l); !slices.Equal(got, []string{"slow:running"}) {
		t.Fatal(got)
	}
	if got := x.list(ListIn{Result: Unknown}); len(got.Entries) != 0 {
		t.Fatal("still running, so it is not unknown", names(got))
	}
	// The power goes: the file as it is now becomes the file of the next start.
	next := t.TempDir()
	if err := os.MkdirAll(filepath.Dir(paths.Dev(next).Records()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := x.Records.Copy(t.Context(), paths.Dev(next).Records()); err != nil {
		t.Fatal(err)
	}
	close(x.hold)
	<-done
	y := start(t, next)
	l = y.list(ListIn{})
	if got := names(l); !slices.Equal(got, []string{"slow:unknown", "whole:done"}) || l.Entries[0].Says != "The result of this action is unknown." {
		t.Fatal(got, l.Entries[0].Says)
	}
	if got := names(y.list(ListIn{Result: Unknown})); !slices.Equal(got, []string{"slow:unknown"}) {
		t.Fatal(got)
	}
	if got := names(y.list(ListIn{Result: Failed})); len(got) != 0 {
		t.Fatal(got)
	}
	if c, err := y.m.check(t.Context(), nil); err != nil || !c.OK {
		t.Fatalf("%+v %v", c, err)
	}
	// Without the entry of the restart, an intention alone says the same.
	e := y.m.join([]core.AuditEntry{{ID: "x", Phase: "intent", Feature: "FIL-08"}})
	if e.Result != Unknown {
		t.Fatal(e.Result)
	}
}

func TestAUD01_T04_OneEntryForManyFiles(t *testing.T) {
	x := start(t, t.TempDir())
	x.As("Developer").Do("t.trash", thing{"many"}, "", nil)
	l := x.list(ListIn{})
	var d struct {
		Count int
		Paths []string
	}
	if err := json.Unmarshal(l.Entries[0].Detail, &d); err != nil || len(l.Entries) != 1 || d.Count != 5000 || len(d.Paths) != 200 {
		t.Fatal(len(l.Entries), d.Count, len(d.Paths), err)
	}
}

func TestAUD01_T06_RecordLooks(t *testing.T) {
	x := start(t, t.TempDir())
	set := func(v string) {
		if _, err := x.Settings.Set(t.Context(), "", "", core.SettingLooks, v); err != nil {
			t.Fatal(err)
		}
	}
	dev := x.As("Developer")
	set(core.LooksAll)
	dev.Do("t.look", thing{"all"}, "", nil)
	set(core.LooksNone)
	dev.Do("t.reveal", thing{"none"}, "", nil)
	dev.Do("t.trash", thing{"always"}, "", nil)
	if got := names(x.list(ListIn{Object: "/srv/all"})); !slices.Equal(got, []string{"all:done"}) {
		t.Fatal(got)
	}
	if got := x.list(ListIn{Text: "none"}); len(got.Entries) != 0 {
		t.Fatal(names(got))
	}
	if got := x.list(ListIn{Text: "always"}); len(got.Entries) != 1 {
		t.Fatal(names(got))
	}
	for _, v := range []any{"everything", "", 3, true} {
		if _, err := x.Settings.Set(t.Context(), "", "", core.SettingLooks, v); err == nil {
			t.Error("accepted", v)
		}
	}
	for _, v := range []any{29, 3651, "30"} {
		if _, err := x.Settings.Set(t.Context(), "", "", keyKeep, v); err == nil {
			t.Error("accepted", v)
		}
	}
}

func TestAUD01_T07_Rights(t *testing.T) {
	x := start(t, t.TempDir())
	for _, r := range []string{"Developer", "Operator", "Viewer", "Guest"} {
		for _, a := range []string{"audit.list", "audit.state", "audit.choices", "audit.check"} {
			x.As(r).Refused(a, struct{}{}, "", "NO-PERMISSION")
		}
	}
	x.As("Administrator").Do("audit.list", ListIn{}, "", nil)
}

func TestAUD01_Filters(t *testing.T) {
	x := start(t, t.TempDir())
	x.As("Developer").Do("t.trash", thing{"100% sure_thing"}, "", nil)
	time.Sleep(3 * time.Millisecond)
	middle := time.Now().UTC().Format(time.RFC3339Nano)
	time.Sleep(3 * time.Millisecond)
	x.As("Owner").Do("t.trash", thing{"100 sureXthing"}, "", nil)
	x.As("Owner").Refused("t.trash", thing{"bad"}, "", "FIL-08-E1")
	for name, c := range map[string]struct {
		in   ListIn
		want []string
	}{
		"text is taken literally": {ListIn{Text: "% sure_"}, []string{"100% sure_thing:done"}},
		"text in the result":      {ListIn{Text: "FIL-08-E1"}, []string{"bad:failed"}},
		"actions of the browser":  {ListIn{Text: "no such word", Actions: []string{"t.trash"}, Person: "Developer"}, []string{"100% sure_thing:done"}},
		"person":                  {ListIn{Person: "Owner", Result: Done}, []string{"100 sureXthing:done"}},
		"module":                  {ListIn{Module: "FIL", Result: Failed}, []string{"bad:failed"}},
		"other module":            {ListIn{Module: "GIT"}, nil},
		"nova":                    {ListIn{Person: "nova"}, nil},
		"until":                   {ListIn{To: middle}, []string{"100% sure_thing:done"}},
		"from":                    {ListIn{From: middle, Result: Done}, []string{"100 sureXthing:done"}},
		"risk":                    {ListIn{Risk: "Destroy"}, nil},
	} {
		if got := names(x.list(c.in)); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v", name, got)
		}
	}
	for _, in := range []ListIn{{Result: "x"}, {From: "yesterday"}, {Module: "x' OR 1=1 --"}} {
		x.As("Owner").Refused("audit.list", in, "", "INVALID")
	}
	var c ChoicesOut
	x.As("Owner").Do("audit.choices", struct{}{}, "", &c)
	if len(c.People) != 2 || !slices.Contains(c.Modules, "FIL") {
		t.Fatalf("%+v", c)
	}
}

// Paging goes through everything exactly once, also while new entries arrive.
func TestAUD01_Pages(t *testing.T) {
	x := start(t, t.TempDir())
	var wg sync.WaitGroup
	for i := range 230 {
		wg.Go(func() { x.As("Developer").Do("t.trash", thing{fmt.Sprint("n", i)}, "", nil) })
	}
	wg.Wait()
	seen := map[string]bool{}
	in := ListIn{Limit: 50}
	for pages := 0; ; pages++ {
		l := x.list(in)
		for _, e := range l.Entries {
			if e.Object.Name[0] != 'n' {
				continue
			}
			if seen[e.ID] {
				t.Fatal("twice", e.Object.Name)
			}
			seen[e.ID] = true
		}
		x.As("Developer").Do("t.trash", thing{"later"}, "", nil)
		if l.Next == 0 {
			break
		}
		if in.Before = l.Next; pages > 20 {
			t.Fatal("endless")
		}
	}
	if len(seen) != 230 {
		t.Fatal(len(seen))
	}
}

func TestAUD04_BrokenChainIsAnnouncedOnce(t *testing.T) {
	x := start(t, keyed(t))
	heard := make(chan core.Event, 10)
	x.On("audit.chain-broken", func(_ context.Context, e core.Event) { heard <- e })
	for i := range 10 {
		x.As("Developer").Do("t.trash", thing{fmt.Sprint(i)}, "", nil)
	}
	x.As("Owner").Do("notifications.list", struct{}{}, "", nil) // has a desktop
	var j core.JobInfo
	x.As("Owner").Do("audit.check", struct{}{}, "", &j)
	var c Check
	if err := json.Unmarshal(x.WaitJob(j.ID).Result, &c); err != nil || !c.OK || c.Checked != 20 {
		t.Fatalf("%+v %v", c, err)
	}
	err := x.Tx(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`DROP TRIGGER audit_no_delete; DELETE FROM audit WHERE seq BETWEEN 5 AND 8;
			CREATE TRIGGER audit_no_delete BEFORE DELETE ON audit BEGIN SELECT RAISE(ABORT, 'the audit log cannot be changed'); END`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if c, err = x.m.check(t.Context(), nil); err != nil || c.OK || c.Missing != 4 || c.Breaks[0].Seq != 9 {
			t.Fatalf("%+v %v", c, err)
		}
	}
	select {
	case e := <-heard:
		if e.Data["missing"] != float64(4) && e.Data["missing"] != int64(4) {
			t.Fatalf("%+v", e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("not announced")
	}
	select {
	case <-heard:
		t.Fatal("announced twice")
	case <-time.After(50 * time.Millisecond):
	}
	var n struct{ Items []dsk.Notification }
	x.As("Owner").Do("notifications.list", struct{}{}, "", &n)
	if len(n.Items) != 1 || n.Items[0].Severity != dsk.Critical {
		t.Fatalf("%+v", n)
	}
	// The kept time does not touch the evidence.
	x.m.now = func() time.Time { return time.Now().Add(400 * day) }
	if err := x.m.remove(t.Context()); !errors.Is(err, core.ErrChain) {
		t.Fatal(err)
	}
}

func TestAUD06_KeptTime(t *testing.T) {
	x := start(t, keyed(t))
	for i := range 10 {
		x.As("Developer").Do("t.trash", thing{fmt.Sprint(i)}, "", nil)
	}
	x.m.daily(t.Context())
	if got := len(x.list(ListIn{}).Entries); got != 10 {
		t.Fatal(got)
	}
	x.m.now = func() time.Time { return time.Now().Add(366 * day) }
	x.m.daily(t.Context())
	l := x.list(ListIn{})
	if len(l.Entries) != 2 || l.Entries[0].Action != "audit.kept-time" {
		t.Fatal(names(l))
	}
	c, err := x.m.check(t.Context(), nil)
	if err != nil || !c.OK || c.Removed != 19 {
		t.Fatalf("%+v %v", c, err)
	}
	var s StateOut
	x.As("Owner").Do("audit.state", struct{}{}, "", &s)
	if s.Entries != 2 || s.KeepDays != 365 || s.Removed.Count != 19 || !s.Check.OK {
		t.Fatalf("%+v", s)
	}
}

// The size of an entry and the time of the search in a long log. The full
// length only with NOVA_MEASURE=1.
func TestAUD01_T08_LongLog(t *testing.T) {
	n := 4000
	if os.Getenv("NOVA_MEASURE") == "1" {
		n = 200_000
	}
	x := start(t, keyed(t))
	var wg sync.WaitGroup
	at := time.Now()
	for w := range 100 {
		wg.Go(func() {
			for i := range n / 100 {
				o := core.Object{Kind: "file", ID: fmt.Sprintf("/srv/shop/src/components/part-%d-%d.tsx", w, i), Name: fmt.Sprintf("part-%d-%d.tsx", w, i)}
				if err := x.Audit.System(context.Background(), "files.trash", "FIL-08", o, core.Data{"count": i, "size": 12345}); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	t.Logf("%d entries written in %v", n, time.Since(at))
	st, _ := os.Stat(x.Dirs.Records())
	wal, _ := os.Stat(x.Dirs.Records() + "-wal")
	t.Logf("about %d bytes for each entry (file %d, journal %d)", st.Size()/int64(n), st.Size(), wal.Size())
	for name, in := range map[string]ListIn{"newest": {}, "rare text": {Text: "part-0-7.tsx"}, "no hit": {Text: "zzz"}, "person without entries": {Person: "Owner"}} {
		at := time.Now()
		pages, found := 1, 0
		l := x.list(in)
		first := time.Since(at)
		for found = len(l.Entries); l.Next != 0 && name != "newest"; pages++ {
			in.Before = l.Next
			l = x.list(in)
			found += len(l.Entries)
		}
		t.Logf("%s: first answer after %v, all after %v in %d answers, %d found", name, first, time.Since(at), pages, found)
		if first > time.Second {
			t.Error("too slow")
		}
	}
	at = time.Now()
	c, err := x.m.check(t.Context(), nil)
	t.Logf("check of the chain: %v", time.Since(at))
	if err != nil || !c.OK {
		t.Fatalf("%+v %v", c, err)
	}
}

// A claim begins before anybody is signed in and ends with a person.
func TestAUD01_PersonKnownAtTheEnd(t *testing.T) {
	x := start(t, t.TempDir())
	begin := core.AuditEntry{ID: "c1", Phase: "intent", Action: "ins.claim.finish", Feature: "INS-05"}
	end := begin
	end.Phase, end.Person, end.PersonName = "done", "p1", "Robin"
	if e := x.m.join([]core.AuditEntry{begin, end}); e.Person != "p1" || e.PersonName != "Robin" || e.Way != "door" {
		t.Fatalf("%+v", e)
	}
	end.Phase, end.Person, end.PersonName = "failed", "", ""
	if e := x.m.join([]core.AuditEntry{begin, end}); e.PersonName != "" || e.Way != "door" {
		t.Fatalf("%+v", e)
	}
}
