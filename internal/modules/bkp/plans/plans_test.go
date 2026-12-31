package plans_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/carry"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/bkp"
	"github.com/nova-desktop/nova/internal/modules/bkp/plans"
	"github.com/nova-desktop/nova/internal/modules/prj"
	"github.com/nova-desktop/nova/internal/modules/prj/prjtest"
	"github.com/nova-desktop/nova/internal/vault"
)

type M = prjtest.M

func TestMain(m *testing.M) { prjtest.Main(m) }

// cloud plays targets by the name of their bucket.
type cloud struct {
	onGet func() // called once, before something is read
	mu    sync.Mutex
	l     map[string]map[string][]byte
	at    map[string]time.Time
	down  map[string]bool
	kept  map[string]bool
	now   func() time.Time
	put   int
}

type bucket struct {
	c *cloud
	n string
}

func (b bucket) in() (map[string][]byte, error) {
	if b.c.down[b.n] {
		return nil, fault.New(502, "BKP-UNREACHABLE", "The target does not answer.", "").With("again", true)
	}
	if b.c.l[b.n] == nil {
		b.c.l[b.n] = map[string][]byte{}
	}
	return b.c.l[b.n], nil
}

func (b bucket) Put(_ context.Context, name string, data []byte) error {
	b.c.mu.Lock()
	defer b.c.mu.Unlock()
	l, err := b.in()
	if err == nil {
		l[name], b.c.at[b.n+name] = slices.Clone(data), b.c.now()
		b.c.put += len(data)
	}
	return err
}

func (b bucket) Get(_ context.Context, name string, off, n int64) ([]byte, error) {
	b.c.mu.Lock()
	if f := b.c.onGet; f != nil {
		b.c.onGet = nil
		b.c.mu.Unlock()
		f()
		b.c.mu.Lock()
	}
	defer b.c.mu.Unlock()
	l, err := b.in()
	if err != nil {
		return nil, err
	}
	d, ok := l[name]
	if !ok {
		return nil, vault.ErrAbsent
	}
	if n < 0 {
		n = int64(len(d)) - off
	}
	return slices.Clone(d[off : off+n]), nil
}

func (b bucket) List(_ context.Context, prefix string, each func(vault.Object) error) error {
	b.c.mu.Lock()
	l, err := b.in()
	out := []vault.Object{}
	for n, d := range l {
		if strings.HasPrefix(n, prefix) {
			out = append(out, vault.Object{Name: n, Size: int64(len(d)), At: b.c.at[b.n+n]})
		}
	}
	b.c.mu.Unlock()
	for _, o := range out {
		err = errors.Join(err, each(o))
	}
	return err
}

func (b bucket) Delete(_ context.Context, name string) error {
	b.c.mu.Lock()
	defer b.c.mu.Unlock()
	l, err := b.in()
	if err != nil {
		return err
	}
	if b.c.kept[b.n] {
		return vault.ErrKept
	}
	delete(l, name)
	return nil
}

func (c *cloud) set(fn func()) { c.mu.Lock(); fn(); c.mu.Unlock() }

// boss shows before every action that it is them.
type boss struct{ coretest.Caller }

func (b boss) Do(action string, in any, confirm string, out any) {
	b.Confirmed().Do(action, in, confirm, out)
}
func (b boss) Refused(action string, in any, confirm, code string) *fault.Fault {
	return b.Confirmed().Refused(action, in, confirm, code)
}

type bed struct {
	*prjtest.Bed
	m     *plans.Module
	cloud *cloud
	mu    sync.Mutex
	clock time.Time
	admin boss
	shop  string
	words []string
	plan  string
}

func start(t *testing.T, c *cloud, o prjtest.Options) *bed {
	t.Setenv("NOVA_DEV_ROOT", t.TempDir())
	b := &bed{cloud: c, clock: time.Now()}
	now := func() time.Time { b.mu.Lock(); defer b.mu.Unlock(); return b.clock }
	if c == nil {
		b.cloud = &cloud{l: map[string]map[string][]byte{}, at: map[string]time.Time{}, down: map[string]bool{}, kept: map[string]bool{}, now: now}
	}
	o.Also = append(o.Also, bkp.Register, func(k *core.Kernel) (err error) {
		if b.m, err = plans.New(k); err == nil {
			b.m.Play(now, func(p carry.Place) vault.Store { return bucket{b.cloud, p.Bucket} }, func(_ context.Context, p carry.Place) (carry.Look, error) {
				b.cloud.mu.Lock()
				defer b.cloud.mu.Unlock()
				_, err := bucket{b.cloud, p.Bucket}.in()
				return carry.Look{Deletes: !b.cloud.kept[p.Bucket], Up: 10 << 20, Down: 10 << 20, Free: -1, Total: -1, Region: "eu"}, err
			})
		}
		return err
	})
	b.Bed = prjtest.Start(t, o)
	t.Cleanup(b.StopAll)
	b.admin = boss{b.As("Administrator")}
	return b
}

func (b *bed) pass(d time.Duration) { b.mu.Lock(); b.clock = b.clock.Add(d); b.mu.Unlock() }

func (b *bed) target(name string) (t plans.Target) {
	b.T.Helper()
	b.admin.Do("backups.target.set", M{"name": name, "place": M{"kind": "s3", "endpoint": "https://s3.example.net", "bucket": strings.ToLower(name), "accessKey": "AK", "secretKey": b.Plant("password")}}, name, &t)
	return t
}

func (b *bed) key() {
	b.T.Helper()
	var k plans.MadeKey
	b.admin.Do("backups.key.make", M{}, "Backup key", &k)
	b.words = k.Words
	in := M{}
	for _, n := range k.Ask {
		in[fmt.Sprint(n)] = k.Words[n-1]
	}
	b.admin.Do("backups.key.confirm", M{"words": in}, "", nil)
}

// ready makes a project with a database, a target, a key and a plan with its
// first copy.
func ready(t *testing.T) *bed {
	b := start(t, nil, prjtest.Options{})
	b.Put("shop/data.txt", "first")
	b.Put("shop/src/a.txt", "a one")
	for i := range 60 {
		b.Put(fmt.Sprintf("shop/many/%02d.txt", i), fmt.Sprint("file ", i))
	}
	s, err := core.OpenStore(b.Home + "/shop/app.db")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(context.Background(), "x", []string{`CREATE TABLE orders (id INTEGER PRIMARY KEY); INSERT INTO orders VALUES (1),(2),(3);`}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	b.shop = b.bring("shop")
	b.Dev.Do("projects.edit", M{"project": b.shop, "parts": []M{{"id": "web", "name": "web", "command": "exec sleep 100"}}}, "", nil)
	b.Dev.Do("projects.variables.set", M{"project": b.shop, "name": "COLOR", "value": "red"}, "", nil)
	b.target("Alpha")
	b.key()
	b.plan = b.makePlan(M{"records": true}).Plan.ID
	return b
}

func (b *bed) bring(name string) string {
	b.T.Helper()
	b.Dev.Do("projects.import", M{"source": "folder", "dir": b.Home + "/" + name, "trusted": true}, "", nil)
	var l prj.ListOut
	b.Dev.Do("projects.list", M{}, "", &l)
	for _, p := range l.Projects {
		if p.Name == name {
			return p.ID
		}
	}
	b.T.Fatal("no project")
	return ""
}

func (b *bed) makePlan(in M) (o plans.PlanOut) {
	b.T.Helper()
	x := M{"name": "All", "everything": true}
	for k, v := range in {
		x[k] = v
	}
	if x["targets"] == nil {
		ids := []string{}
		for _, t := range b.look().Targets {
			ids = append(ids, t.ID)
		}
		x["targets"] = ids
	}
	b.admin.Do("backups.plan.set", x, "", &o)
	if o.Job != nil {
		b.well(b.End(o.Job.ID))
	}
	return o
}

func (b *bed) look() (o plans.Overview) {
	b.T.Helper()
	b.admin.Do("backups.overview", M{}, "", &o)
	return o
}

func (b *bed) well(j core.JobInfo) core.JobInfo {
	b.T.Helper()
	if j.State != "succeeded" {
		b.T.Fatalf("%s: %s %+v", j.Kind, j.State, j.Error)
	}
	return j
}

// free waits until no job of the backups runs.
func (b *bed) free() {
	b.T.Helper()
	l, err := b.Jobs.List(context.Background(), `ORDER BY started_at`)
	if err != nil {
		b.T.Fatal(err)
	}
	for _, j := range l {
		b.End(j.ID)
	}
}

func (b *bed) run(in M) *plans.Copy {
	b.T.Helper()
	b.pass(time.Minute)
	if in == nil {
		in = M{"plan": b.plan}
	}
	b.free() // a restore test may just have become due
	j := b.well(b.Job(b.admin.Confirmed(), "backups.run", in, ""))
	var c plans.Copy
	if err := json.Unmarshal(j.Result, &c); err != nil {
		b.T.Fatal(err)
	}
	return &c
}

// runs lets the scheduler work until n runs have ended.
func (b *bed) runs(n int) {
	b.T.Helper()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		b.m.Tick()
		l, err := b.Jobs.List(context.Background(), `ORDER BY started_at`)
		if err != nil {
			b.T.Fatal(err)
		}
		l = slices.DeleteFunc(l, func(j core.JobInfo) bool { return j.Kind != "backups.run" || j.EndedAt == "" })
		if len(l) >= n {
			return
		}
		if time.Now().After(end) {
			all, _ := b.Jobs.List(context.Background(), `ORDER BY started_at`)
			for _, j := range all {
				b.T.Logf("%s %s %s to %s %+v", j.Kind, j.State, j.StartedAt, j.EndedAt, j.Error)
			}
			for _, p := range b.look().Plans {
				b.T.Logf("next %s, next test %s", p.NextAt, p.NextTest)
			}
			b.T.Fatalf("%d runs instead of %d", len(l), n)
		}
	}
}

func (b *bed) list(in M) (o plans.ListOut) {
	b.T.Helper()
	b.admin.Do("backups.copies", in, "", &o)
	return o
}

func moment(c *plans.Copy) string { return core.ParseTime(c.At).Local().Format("2006-01-02 15:04") }

func (b *bed) read(p string) string {
	x, err := os.ReadFile(b.Home + "/" + p)
	if err != nil {
		return "(" + err.Error() + ")"
	}
	return string(x)
}

func result[T any](t testing.TB, j core.JobInfo) (v T) {
	t.Helper()
	if err := json.Unmarshal(j.Result, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestBKP01_FromNothingToProven(t *testing.T) {
	b := start(t, nil, prjtest.Options{})
	b.Put("shop/data.txt", "x")
	b.shop = b.bring("shop")
	if o := b.look(); len(o.Open) != 1 || o.Open[0].ID != b.shop || o.Key != nil {
		t.Fatalf("%+v", o)
	}
	b.admin.Refused("backups.plan.set", M{"name": "All"}, "", "BKP-01-E1")
	b.target("Alpha")
	b.admin.Refused("backups.plan.set", M{"name": "All", "targets": []string{b.look().Targets[0].ID}}, "", "BKP-NO-KEY")
	b.key()
	o := b.makePlan(M{"records": true})
	b.plan = o.Plan.ID
	v := b.look()
	p := v.Plans[0]
	if p.Health != "untested" || p.Copies != 1 || len(p.Covers) != 2 || len(v.Open) != 0 || p.LastGood == nil || p.LastGood.Parts[1].Files != 1 {
		t.Fatalf("%+v", p)
	}
	b.well(b.Job(b.admin.Confirmed(), "backups.test", M{"plan": b.plan}, ""))
	if p := b.look().Plans[0]; p.Health != "healthy" || p.LastTest == nil || !p.LastTest.OK || len(p.LastTest.Checks) != 2 {
		t.Fatalf("%s %v %+v", p.Health, p.Reasons, p.LastTest)
	}
	// A project that comes later is included by itself.
	b.Put("blog/x.txt", "x")
	b.bring("blog")
	if c := b.run(nil); len(c.Parts) != 3 || c.New > 200<<10 {
		t.Errorf("%+v", c)
	}
	b.NoLeaks()
}

func TestBKP07_FilesComeBack(t *testing.T) {
	b := ready(t)
	b.Put("shop/src/a.txt", "a two, longer")
	c2 := b.run(nil)
	b.Put("shop/src/a.txt", "a three")
	os.Remove(b.Home + "/shop/data.txt")
	first := b.list(M{}).Copies[1]

	var br plans.BrowseOut
	b.Dev.Do("backups.browse", M{"copy": first.ID, "kind": "project", "id": b.shop}, "", &br)
	names := []string{}
	for _, e := range br.Entries {
		names = append(names, string(e.Name))
	}
	if fmt.Sprint(names) != "[app.db data.txt many src]" {
		t.Error(names)
	}
	var h plans.HistoryOut
	b.Dev.Do("backups.history", M{"path": b.Home + "/shop/src/a.txt"}, "", &h)
	if len(h.Moments) != 2 || h.Moments[0].Size != 13 || h.Moments[1].Size != 5 {
		t.Errorf("%+v", h)
	}
	b.Dev.Do("backups.history", M{"path": b.Home + "/shop/data.txt"}, "", &h)
	if one := b.list(M{"copy": first.ID}).Copies; len(one) != 1 || one[0].ID != first.ID {
		t.Errorf("%+v", one)
	}
	if u := b.look().Usual; u.Daily != 7 || u.Weekly != 4 || u.Monthly != 6 {
		t.Errorf("%+v", u)
	}
	if len(h.Moments) != 1 || h.Moments[0].Copy != first.ID || h.Moments[0].What != "file" {
		t.Errorf("%+v", h)
	}
	var v plans.ViewOut
	b.Dev.Do("backups.view", M{"copy": first.ID, "kind": "project", "id": b.shop, "path": "src/a.txt"}, "", &v)
	if v.Text != "a one" || v.Binary || v.Cut {
		t.Errorf("%+v", v)
	}

	in := M{"copy": first.ID, "name": moment(first), "kind": "project", "id": b.shop, "paths": []string{"src/a.txt"}, "how": "beside"}
	b.Dev.Refused("backups.restore.files", in, moment(first), "NO-PERMISSION")
	o := result[plans.FilesOut](t, b.well(b.Job(b.admin.Confirmed(), "backups.restore.files", in, moment(first))))
	if len(o.Names) != 1 || b.read("shop/src/a.txt") != "a three" {
		t.Fatalf("%+v", o)
	}
	if x, _ := os.ReadFile(string(o.Names[0])); string(x) != "a one" {
		t.Errorf("%q", x)
	}
	in["copy"], in["name"], in["how"] = c2.ID, moment(c2), "replace"
	o = result[plans.FilesOut](t, b.well(b.Job(b.admin.Confirmed(), "backups.restore.files", in, moment(c2))))
	if b.read("shop/src/a.txt") != "a two, longer" || o.Undo == "" {
		t.Errorf("%+v", o)
	}
	b.admin.Do("files.undo", M{"id": o.Undo}, "", nil)
	if b.read("shop/src/a.txt") != "a three" {
		t.Error(b.read("shop/src/a.txt"))
	}
	in["paths"], in["to"] = []string{"data.txt"}, b.Home+"/found"
	b.well(b.Job(b.admin.Confirmed(), "backups.restore.files", in, moment(c2)))
	if b.read("found/data.txt") != "first" {
		t.Error(b.read("found/data.txt"))
	}
	// NOVA's records hold the key of all secrets.
	b.admin.Refused("backups.browse", M{"copy": first.ID, "kind": "records", "id": "records"}, "", "BKP-RECORDS")
	b.admin.Refused("backups.view", M{"copy": first.ID, "kind": "records", "id": "records", "path": "master.key"}, "", "BKP-RECORDS")
	for _, p := range []string{"../x", "/etc/passwd", ""} {
		in["paths"] = []string{p}
		b.admin.Refused("backups.restore.files", in, moment(c2), "INVALID")
	}
}

func TestBKP09_Project(t *testing.T) {
	b := ready(t)
	secret := b.Plant("password")
	b.Dev.Do("projects.variables.set", M{"project": b.shop, "name": "PAY_KEY", "value": secret, "secret": true}, "", nil)
	c := b.run(M{"project": b.shop, "note": "before the change"})
	if c.Note == "" || c.Until == "" || c.Plan != "" {
		t.Errorf("%+v", c)
	}
	b.Put("shop/src/new.txt", "made later")
	b.Put("shop/data.txt", "second")
	b.Dev.Do("projects.variables.set", M{"project": b.shop, "name": "COLOR", "value": "blue"}, "", nil)
	today := b.Plant("password")
	b.Dev.Do("projects.variables.set", M{"project": b.shop, "name": "PAY_KEY", "value": today, "secret": true}, "", nil)

	in := M{"copy": c.ID, "name": moment(c), "project": b.shop, "as": "copy", "start": true}
	o := result[plans.ProjectOut](t, b.well(b.Job(b.admin.Confirmed(), "backups.restore.project", in, moment(c))))
	if o.Name != "shop-copy" || o.Project == b.shop || !slices.Contains(o.Notes, "secrets-today") || o.Start != nil {
		t.Fatalf("%+v %+v", o, o.Start)
	}
	if b.read("projects/shop-copy/data.txt") != "first" || !strings.HasPrefix(b.read("projects/shop-copy/src/new.txt"), "(") {
		t.Error("files")
	}
	var env prj.EnvironmentOut
	b.admin.Do("projects.environment", M{"project": o.Project}, "", &env)
	got := map[string]string{}
	for _, r := range env.Rows {
		got[r.Name] = r.From + r.Value
	}
	if got["COLOR"] != "novared" || got["PAY_KEY"] != "secret" {
		t.Error(got)
	}
	// In place: exactly the state of that moment, and the present one can come back.
	in["as"], in["files"], in["settings"], in["start"] = "place", true, true, false
	o = result[plans.ProjectOut](t, b.well(b.Job(b.admin.Confirmed(), "backups.restore.project", in, moment(c))))
	if b.read("shop/data.txt") != "first" || !strings.HasPrefix(b.read("shop/src/new.txt"), "(") {
		t.Logf("%+v", o)
		if b.read("shop/data.txt") != "first" {
			t.Error("not in place")
		}
	}
	b.Dev.Do("projects.environment", M{"project": b.shop}, "", &env)
	for _, r := range env.Rows {
		if r.Name == "COLOR" && r.Value != "red" {
			t.Errorf("%+v", r)
		}
	}
	b.NoLeaks()
}

func TestBKP05_TargetAway(t *testing.T) {
	b := ready(t)
	b.cloud.set(func() { b.cloud.down["alpha"] = true })
	b.Put("shop/data.txt", "written while the target was away")
	c := b.run(M{"project": b.shop})
	if o := b.look(); o.Waiting != 1 || o.Targets[0].Error == nil {
		t.Fatalf("%+v", o)
	}
	// It can be read although no target answers.
	var v plans.ViewOut
	b.Dev.Do("backups.view", M{"copy": c.ID, "kind": "project", "id": b.shop, "path": "data.txt"}, "", &v)
	if v.Text != "written while the target was away" {
		t.Errorf("%+v", v)
	}
	b.cloud.set(func() { b.cloud.down["alpha"] = false })
	for end := time.Now().Add(5 * time.Second); b.look().Waiting > 0; time.Sleep(20 * time.Millisecond) {
		b.m.Tick()
		if time.Now().After(end) {
			t.Fatalf("still waiting %+v", b.look().Targets[0].Error)
		}
	}
	b.Dev.Do("backups.view", M{"copy": c.ID, "kind": "project", "id": b.shop, "path": "data.txt"}, "", &v)
	if v.Text != "written while the target was away" || b.look().Targets[0].Copies != 2 || b.look().Targets[0].Error != nil {
		t.Errorf("%+v %+v", v, b.look().Targets[0])
	}
}

func TestBKP11_DamageIsFoundAndHealed(t *testing.T) {
	b := ready(t)
	b.cloud.set(func() {
		for n, d := range b.cloud.l["alpha"] {
			if strings.HasPrefix(n, vault.Contents+"/") {
				for i := 100; i < len(d); i += 50 {
					d[i] ^= 1
				}
			}
		}
	})
	j := b.Job(b.admin.Confirmed(), "backups.test", M{"plan": b.plan}, "")
	if j.State != "failed" || j.Error.Code != "BKP-11-E1" {
		t.Fatalf("%s %+v", j.State, j.Error)
	}
	o := b.look().Plans[0]
	if o.Health != "failed" || o.LastTest.OK || !slices.Contains(o.Reasons, "test-failed") {
		t.Errorf("%s %v", o.Health, o.Reasons)
	}
	if l, err := b.m.Conditions(); err != nil || len(l) == 0 || l[len(l)-1].Rule != "restore-test-failed" {
		t.Errorf("%+v %v", l, err)
	}
	// The next copy is due at once and stores again what is damaged.
	b.pass(time.Minute)
	b.runs(2)
	j = b.Job(b.admin.Confirmed(), "backups.test", M{"plan": b.plan}, "")
	b.well(j)
	if l, _ := b.m.Conditions(); len(l) != 0 {
		t.Errorf("%+v", l)
	}
}

func TestBKP12_Watch(t *testing.T) {
	b := ready(t)
	// The server was off for three days: the run is made up for, and nothing is
	// reported as missing.
	b.pass(26 * time.Hour)
	b.m.Tick()
	b.runs(2)
	if l, _ := b.m.Conditions(); len(l) != 0 {
		t.Errorf("%+v", l)
	}
	// The target does not answer: that is reported once the time is over.
	b.cloud.set(func() { b.cloud.down["alpha"] = true })
	b.pass(27 * time.Hour)
	b.m.Tick()
	b.runs(3)
	if l, _ := b.m.Conditions(); len(l) != 1 || l[0].Rule != "backup-missing" || !strings.Contains(l[0].Detail, "No target") {
		t.Fatalf("%+v", l)
	}
	b.cloud.set(func() { b.cloud.down["alpha"] = false })
	b.pass(20 * time.Minute)
	b.m.Tick()
	b.runs(4)
	if l, _ := b.m.Conditions(); len(l) != 0 {
		t.Errorf("%+v", l)
	}
	// Nearly everything has changed: the copies from before stay.
	for i := range 60 {
		b.Put(fmt.Sprintf("shop/many/%02d.txt", i), fmt.Sprint("encrypted ", i))
	}
	c := b.run(nil)
	if !strings.HasPrefix(c.Unusual, "changed:") {
		t.Fatalf("%+v", c)
	}
	n := 0
	for _, x := range b.list(M{"plan": b.plan}).Copies {
		if x.Protect == "attack" {
			n++
			b.admin.Refused("backups.copy.remove", M{"copy": x.ID, "name": moment(x)}, moment(x), "BKP-PROTECTED")
		}
	}
	if l, _ := b.m.Conditions(); n != 3 || len(l) != 1 || l[0].Rule != "backup-unusual" {
		t.Errorf("%d %+v", n, l)
	}
	b.admin.Do("backups.copy.protect", M{"plan": b.plan}, "", nil)
	if l, _ := b.m.Conditions(); len(l) != 0 {
		t.Errorf("%+v", l)
	}
	os.RemoveAll(b.Home + "/shop/many")
	b.Put("shop/large.bin", strings.Repeat("0123456789abcdef", 400<<10))
	for range 3 {
		b.run(nil)
	}
	os.Remove(b.Home + "/shop/large.bin")
	if c := b.run(nil); !strings.HasPrefix(c.Unusual, "small:") {
		t.Errorf("%q", c.Unusual)
	}
}

func TestBKP06_Keep(t *testing.T) {
	b := ready(t)
	for i := range 6 {
		b.pass(24 * time.Hour)
		b.Put("shop/data.txt", strings.Repeat(fmt.Sprint("day ", i), 1000))
		b.run(nil)
	}
	less := M{"daily": 2, "atLeast": 1}
	b.admin.Refused("backups.plan.set", M{"plan": b.plan, "keep": less}, "", "BKP-KEEP-LESS")
	var o plans.KeepOut
	b.admin.Do("backups.keep.look", M{"plan": b.plan, "keep": less}, "", &o)
	if len(o.Less) < 4 {
		t.Fatalf("%+v", o)
	}
	l := b.list(M{"plan": b.plan}).Copies
	b.admin.Do("backups.copy.protect", M{"copy": l[len(l)-1].ID, "on": true, "why": "year end"}, "", nil)
	b.admin.Do("backups.keep", M{"plan": b.plan, "name": "All", "keep": less}, "All", nil)
	b.m.Forget()
	b.run(nil)
	l = b.list(M{"plan": b.plan}).Copies
	if len(l) != 3 || l[2].Protect != "year end" {
		t.Fatalf("%d", len(l))
	}
	// The storage has the last word.
	b.cloud.set(func() { b.cloud.kept["alpha"] = true })
	b.admin.Refused("backups.copy.remove", M{"copy": l[1].ID, "name": moment(l[1])}, moment(l[1]), "BKP-06-E1")
	b.cloud.set(func() { b.cloud.kept["alpha"] = false })
	b.admin.Do("backups.copy.remove", M{"copy": l[1].ID, "name": moment(l[1])}, moment(l[1]), nil)
	var v plans.ViewOut
	b.Dev.Do("backups.view", M{"copy": l[2].ID, "kind": "project", "id": b.shop, "path": "data.txt"}, "", &v)
	if v.Text != "first" {
		t.Errorf("%+v", v)
	}
}

func TestBKP04_AnotherServerWithTheWords(t *testing.T) {
	b := ready(t)
	n := start(t, b.cloud, prjtest.Options{})
	n.target("Alpha")
	var look plans.LookOut
	n.admin.Do("backups.target.look", M{"target": n.look().Targets[0].ID, "name": "Alpha", "place": M{"kind": "s3", "endpoint": "https://s3.example.net", "bucket": "alpha", "accessKey": "AK"}}, "", &look)
	if look.Foreign != 1 {
		t.Errorf("%+v", look)
	}
	id := n.look().Targets[0].ID
	bad := slices.Clone(b.words)
	bad[0], bad[1] = bad[1], bad[0]
	n.admin.Refused("backups.key.enter", M{"text": strings.Join(bad, " "), "target": id}, "Backup key", "BKP-WORDS")
	var e plans.EnteredOut
	n.admin.Do("backups.key.enter", M{"text": strings.ToUpper(strings.Join(b.words, "  ")), "target": id}, "Backup key", &e)
	if e.Copies != 1 {
		t.Fatalf("%+v", e)
	}
	c := n.list(M{}).Copies[0]
	in := M{"copy": c.ID, "name": moment(c), "project": b.shop, "as": "copy"}
	o := result[plans.ProjectOut](t, n.well(n.Job(n.admin.Confirmed(), "backups.restore.project", in, moment(c))))
	if o.Name != "shop" || n.read("projects/shop/data.txt") != "first" {
		t.Errorf("%+v", o)
	}
	// Its own plan works beside the foreign copies and does not touch them.
	n.key()
	n.plan = n.makePlan(nil).Plan.ID
	n.m.Forget()
	n.pass(100 * 24 * time.Hour)
	n.run(nil)
	b.well(b.Job(b.admin.Confirmed(), "backups.test", M{"plan": b.plan}, ""))
}

func TestBKP04_NewKey(t *testing.T) {
	b := ready(t)
	b.admin.Refused("backups.key.make", M{}, "Backup key", "BKP-KEY-EXISTS")
	old := b.words
	b.admin.Do("backups.key.confirm", M{"text": strings.Join(old, " ")}, "", nil)
	var k plans.MadeKey
	b.admin.Do("backups.key.make", M{"change": true, "password": "eight letters"}, "Backup key", &k)
	b.admin.Refused("backups.key.confirm", M{"words": M{"1": "wrong"}}, "", "BKP-WORDS")
	b.run(nil)
	o := b.look()
	if o.Key == nil || !o.Key.Password || o.Key.ConfirmedAt != "" || len(o.Old) != 1 || o.Old[0].Copies != 1 || !slices.Contains(o.Plans[0].Reasons, "key") {
		t.Errorf("%+v", o)
	}
	for _, c := range b.list(M{}).Copies { // both keys open their copies
		var v plans.ViewOut
		b.Dev.Do("backups.view", M{"copy": c.ID, "kind": "project", "id": b.shop, "path": "data.txt"}, "", &v)
		if v.Text != "first" {
			t.Errorf("%+v", v)
		}
	}
}

func TestBKP02_Targets(t *testing.T) {
	b := ready(t)
	id := b.look().Targets[0].ID
	place := M{"kind": "s3", "endpoint": "https://other.example.net", "bucket": "alpha", "accessKey": "AK"}
	// Access data are never sent to another address.
	visited := false
	b.m.Play(time.Now, func(p carry.Place) vault.Store { return bucket{b.cloud, p.Bucket} }, func(_ context.Context, p carry.Place) (carry.Look, error) {
		visited = true
		if p.SecretKey != "" {
			t.Error("the access data went to another address")
		}
		return carry.Look{}, fault.New(403, "BKP-LOGIN", "No.", "")
	})
	b.admin.Refused("backups.target.look", M{"target": id, "name": "Alpha", "place": place}, "", "BKP-LOGIN")
	if !visited {
		t.Error("not visited")
	}
	b.admin.Refused("backups.target.remove", M{"target": id, "name": "Alpha"}, "Alpha", "BKP-ONLY-TARGET")
	for _, p := range []M{{"kind": "s3", "endpoint": "http://a.example", "bucket": "b", "accessKey": "x"}, {"kind": "folder", "folder": "rel"}, {"kind": "sftp", "host": "a b", "user": "x"}, {"kind": "x"}, {"kind": "folder", "folder": "/x", "prefix": "../a"}} {
		b.admin.Refused("backups.target.look", M{"name": "New", "place": p}, "", "INVALID")
	}
	for _, x := range []struct {
		p    carry.Place
		l    *carry.Look
		m    string
		want plans.Rating
	}{
		{carry.Place{Kind: "s3", Endpoint: "https://fsn1.your-objectstorage.com"}, &carry.Look{Deletes: true}, "hetzner", plans.Rating{Machine: "yes", Provider: "no", Mistake: "no", Attack: "no", Same: "Hetzner"}},
		{carry.Place{Kind: "s3", Endpoint: "https://s3.eu.amazonaws.com"}, &carry.Look{Deletes: false}, "hetzner", plans.Rating{Machine: "yes", Provider: "yes", Mistake: "yes", Attack: "yes"}},
		{carry.Place{Kind: "folder", Folder: "/mnt"}, &carry.Look{SameDisk: true, Deletes: true}, "", plans.Rating{Machine: "no", Provider: "no", Mistake: "no", Attack: "no"}},
	} {
		if r := plans.Rate(x.p, x.l, x.m); r != x.want {
			t.Errorf("%+v: %+v", x.p, r)
		}
	}
}

func TestBKP_Rights(t *testing.T) {
	b := ready(t)
	c := b.list(M{}).Copies[0]
	v := b.As("Viewer").Confirmed()
	for a, in := range map[string]M{
		"backups.run": {"plan": b.plan}, "backups.plan.set": {"plan": b.plan}, "backups.test": {"plan": b.plan}, "backups.size": {"project": b.shop},
		"backups.key.confirm": {}, "backups.target.look": {"name": "x"}, "backups.copy.protect": {"copy": c.ID}, "backups.keep.look": {"plan": b.plan},
	} {
		v.Refused(a, in, "", "NO-PERMISSION")
	}
	p := b.look().Plans[0]
	b.admin.Refused("backups.plan.set", M{"plan": b.plan, "folders": []M{{"account": "root", "dir": "/root"}}}, "", "BKP-ACCOUNT")
	b.admin.Do("backups.plan.remove", M{"plan": b.plan, "name": "All"}, "", nil)
	if o := b.look(); len(o.Plans) != 0 || len(o.Open) != 1 || b.list(M{}).Copies[0].Until == "" {
		t.Errorf("%+v", o)
	}
	b.admin.Do("backups.plan.back", M{"plan": p.Plan}, "", nil)
	if o := b.look(); len(o.Plans) != 1 || o.Plans[0].ID != b.plan || o.Plans[0].Copies != 1 {
		t.Errorf("%+v", o)
	}
}

func TestBKP06_Fates(t *testing.T) {
	now := time.Date(2026, 7, 15, 12, 0, 0, 0, time.Local)
	l := []*plans.Copy{}
	for d := range 400 {
		at := now.AddDate(0, 0, -d)
		l = append(l, &plans.Copy{ID: at.Format("2006-01-02"), State: "complete", At: core.FormatTime(at), Held: []plans.Held{{State: "there", CheckedAt: "x"}}})
	}
	count := map[string]int{}
	for _, f := range plans.Fates(l, plans.Keep{Daily: 7, Weekly: 4, Monthly: 6, AtLeast: 3}, now) {
		count[f.Why]++
	}
	if count["least"] != 3 || count["daily"] != 4 || count["weekly"] < 2 || count["monthly"] < 4 || count["rule"] < 380 {
		t.Error(count)
	}
	// Bad copies never push out good ones, and without a proven newer copy
	// nothing goes.
	for i, c := range l[:20] {
		if c.State = "damaged"; i == 0 {
			c.Protect = "person"
		}
	}
	for i, f := range plans.Fates(l, plans.Keep{Daily: 2, AtLeast: 1}, now) {
		if (f.Stays) != (i == 0 || i == 20 || i == 21) {
			t.Errorf("%d %+v", i, f)
		}
	}
	for _, c := range l {
		c.Held = nil
	}
	for i, f := range plans.Fates(l, plans.Keep{Daily: 2, AtLeast: 1}, now) {
		if i >= 20 && !f.Stays {
			t.Fatalf("%+v", f)
		}
	}
}

func TestBKP01_NextOverClockChange(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip(err)
	}
	old := time.Local
	time.Local = berlin
	defer func() { time.Local = old }()
	for _, p := range []*plans.Plan{{Every: "day", At: 150}, {Every: "hour", At: 30}, {Every: "week", At: 60, Weekday: 0}} {
		at := time.Date(2026, 3, 27, 12, 0, 0, 0, berlin)
		for range 10 {
			n := p.Next(at)
			if d := n.Sub(at); d <= 0 || p.Every == "day" && d > 26*time.Hour || p.Every == "hour" && d > 61*time.Minute {
				t.Errorf("%s: %s after %s", p.Every, n, at)
			}
			at = n
		}
	}
}

// The lost server had two targets. The same words open both, and a copy that
// lies at both is one copy.
func TestBKP04_TwoTargetsOfOneLostServer(t *testing.T) {
	b := ready(t)
	b.target("Beta")
	ids := []string{b.look().Targets[0].ID, b.look().Targets[1].ID}
	b.admin.Do("backups.plan.set", M{"plan": b.plan, "targets": ids, "later": true}, "", nil)
	b.run(nil)

	n := start(t, b.cloud, prjtest.Options{})
	n.target("Alpha")
	n.target("Beta")
	in := M{"text": strings.Join(b.words, " ")}
	for i, x := range n.look().Targets {
		want := 1 // the first copy was made before the second target
		if x.Name == "Alpha" {
			want = 2
		}
		in["target"] = x.ID
		var e plans.EnteredOut
		n.admin.Do("backups.key.enter", in, "Backup key", &e)
		if e.Copies != want {
			t.Errorf("%d: %s has %d copies, not %d", i, x.Name, e.Copies, want)
		}
	}
	held := 0
	l := n.list(M{}).Copies
	for _, c := range l {
		held += len(c.Held)
	}
	if len(l) != 2 || held != 3 || len(n.look().Old) != 1 {
		t.Errorf("%d copies at %d places, %d keys", len(l), held, len(n.look().Old))
	}
}

// The index on the server is only a help. Without it, or with one that is
// older than the target, everything is still there.
func TestBKP07_LostIndex(t *testing.T) {
	b := ready(t)
	c := b.list(M{}).Copies[0]
	in := M{"copy": c.ID, "kind": "project", "id": b.shop, "path": "data.txt"}
	if err := b.m.LoseIndex(false); err != nil {
		t.Fatal(err)
	}
	// What cannot be reached is not called damaged.
	b.cloud.set(func() { b.cloud.down["alpha"] = true })
	b.Dev.Refused("backups.view", in, "", "BKP-UNREACHABLE")
	b.cloud.set(func() { b.cloud.down["alpha"] = false })
	var v plans.ViewOut
	b.Dev.Do("backups.view", in, "", &v)
	if v.Text != "first" {
		t.Errorf("%+v", v)
	}
	if err := b.m.LoseIndex(false); err != nil {
		t.Fatal(err)
	}
	before := b.cloud.put
	b.run(nil)
	if n := b.cloud.put - before; n > int(c.New)/2 {
		t.Errorf("%d bytes were sent again, of %d", n, c.New)
	}

	// An index that does not know what it lacks notices it at the first use.
	if err := b.m.LoseIndex(true); err != nil {
		t.Fatal(err)
	}
	b.Dev.Refused("backups.view", in, "", "BKP-07-E2")
	b.Dev.Do("backups.view", in, "", &v)
	b.pass(100 * 24 * time.Hour)
	b.m.Forget()
	b.run(nil)
	b.well(b.Job(b.admin.Confirmed(), "backups.test", M{"plan": b.plan}, ""))
}

// A test takes long and then fails, because the target went away. What was
// decided about the next backup meanwhile stays.
func TestBKP11_TestKeepsTheTimetable(t *testing.T) {
	b := ready(t)
	next := ""
	b.cloud.set(func() {
		b.cloud.onGet = func() {
			at := 13 * 60
			if b.look().Plans[0].At == at {
				at += 60
			}
			b.admin.Do("backups.plan.set", M{"plan": b.plan, "at": at}, "", nil)
			next = b.look().Plans[0].NextAt
			b.cloud.set(func() { b.cloud.down["alpha"] = true })
		}
	})
	before := b.look().Plans[0].NextAt
	if j := b.Job(b.admin.Confirmed(), "backups.test", M{"plan": b.plan}, ""); j.State != "failed" {
		t.Fatalf("%s %+v", j.State, j.Error)
	}
	if now := b.look().Plans[0].NextAt; next == before || now != next {
		t.Errorf("before %s, chosen %s, now %s", before, next, now)
	}
}
