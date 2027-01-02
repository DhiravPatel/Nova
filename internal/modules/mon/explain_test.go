package mon

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/modules/mon/ask"
	"github.com/nova-desktop/nova/internal/modules/mon/history"
	"github.com/nova-desktop/nova/internal/modules/mon/meter"
	"github.com/nova-desktop/nova/internal/modules/mon/procs"
	"github.com/nova-desktop/nova/internal/rpc"
)

// world is a server with two projects and something that belongs to nobody.
type world struct {
	*bench
	mu   sync.Mutex
	say  ask.Out
	fail bool
	last ask.In
	n    int
}

type owners map[string]string

func (n owners) Label(u procs.Unit) (string, string, string, bool) {
	p, ok := n[u.Name]
	return "", p, strings.ToUpper(p), ok
}

func newWorld(t testing.TB) *world {
	w := &world{bench: &bench{now: time.Now().UTC().Truncate(24 * time.Hour).Add(-50 * time.Hour)}, say: ask.Out{OK: true, Total: 20}}
	w.sim = meter.NewSim(func() time.Time { return w.now })
	calm(w.sim)
	w.sp = &simPrograms{src: w.sim}
	dir, err := os.MkdirTemp("/tmp", "nm")
	if err != nil {
		t.Fatal(err)
	}
	l, err := rpc.Listen(filepath.Join(dir, "s"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	srv := &rpc.Server{Allow: rpc.AllowUIDs(uint32(os.Getuid())), Handler: func(_ context.Context, _ rpc.Peer, r rpc.Request, _ *rpc.Stream) (any, error) {
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.fail || r.Op != ask.Op {
			return nil, fmt.Errorf("broken")
		}
		w.last = ask.In{}
		_ = json.Unmarshal(r.Params, &w.last)
		w.n++
		return w.say, nil
	}}
	go func() { _ = srv.Serve(ctx, l); close(done) }()
	t.Cleanup(func() { cancel(); <-done; os.RemoveAll(dir) })
	w.Kit = coretest.New(t, func(k *core.Kernel) error {
		k.Provide("prj.labels", owners{"shop.service": "a", "blog.service": "b"})
		k.Locate("project", func(_ context.Context, _ *core.Person, o core.Object) ([]core.Object, bool) {
			return []core.Object{{Kind: "project", ID: o.ID, Name: strings.ToUpper(o.ID), Project: o.ID}}, o.ID == "a" || o.ID == "b"
		})
		w.m = &Module{k: k, src: w.sim, scan: w.sp, now: func() time.Time { return w.now }, wake: make(chan struct{}, 1), subs: map[chan struct{}]struct{}{}, usual: map[string]usualValue{}, manual: true}
		w.m.outside.root = t.TempDir()
		w.m.checks.dial = func(ctx context.Context) (net.Conn, error) { return rpc.Unix(filepath.Join(dir, "s"))(ctx) }
		err := w.m.register()
		w.m.checks.again = 0
		return err
	})
	w.Reaches(map[string]core.Reach{"mon.use": {Mode: core.ReachItself}, "mon.space.count": {Mode: core.ReachItself}, "mon.changes": {Mode: core.ReachItself}, "mon.checks": {Mode: core.ReachItself}, "mon.check.save": {Mode: core.ReachItself}, "mon.check.get": {Mode: core.ReachAt, At: []string{"check:id"}},
		"mon.check.remove": {Mode: core.ReachAt, At: []string{"check:id"}}})
	t.Cleanup(func() { w.m.store.Close() })
	return w
}

// work lets the units use something for a while: processor in cores, memory,
// traffic out in bytes per second.
func (w *world) work(d time.Duration, use map[string]meter.Group) {
	const look = 20 * time.Second
	for end := w.now.Add(d); w.now.Before(end); {
		w.now = w.now.Add(look)
		l := []meter.Group{}
		have := map[string]meter.Group{}
		for _, g := range w.sim.Units {
			have[g.Path] = g
		}
		card := uint64(0)
		for path, u := range use {
			g := have[path]
			g.Path, g.Memory, g.Net = path, u.Memory, u.Net
			g.CPU += time.Duration(float64(u.CPU) * look.Seconds())
			if u.Net { // nobody counts it for the others
				g.Out += u.Out * uint64(look.Seconds())
			}
			card += u.Out * uint64(look.Seconds())
			l = append(l, g)
		}
		w.sim.Units = l
		if len(w.sim.Nets) == 0 {
			w.sim.Nets = []meter.Card{{Name: "eth0", Kind: meter.Internet}}
		}
		w.sim.Nets[0].Out += card
		w.m.step(context.Background(), &w.c)
	}
}

const (
	shop = "/system.slice/shop.service"
	blog = "/system.slice/blog.service"
	data = "/system.slice/postgresql.service"
)

var usual = map[string]meter.Group{
	shop: {CPU: time.Second / 2, Memory: 300 << 20, Out: 3000, Net: true}, blog: {CPU: time.Second / 10, Memory: 100 << 20, Out: 1000, Net: true}, data: {CPU: time.Second / 5, Memory: 400 << 20, Out: 1000},
}

func limited(project string) core.Person {
	return core.Person{ID: "only-" + project, Name: "Lou", State: "active", Grants: []core.Grant{{Role: "Developer", Scope: core.Scope{Kind: core.ScopeProject, ID: project}}}}
}

// except has a role on the whole server with one exception.
func except(project string) core.Person {
	return core.Person{ID: "not-" + project, Name: "Kim", State: "active", Grants: []core.Grant{{Role: "Developer", Scope: core.Scope{Kind: core.ScopeEverything}, Except: []core.Scope{{Kind: core.ScopeProject, ID: project}}}}}
}

func TestMON08_T01_FairTable(t *testing.T) {
	w := newWorld(t)
	w.work(3*time.Hour, usual)
	var o useOut
	w.As("Viewer").Do("mon.use", useIn{}, "", &o)
	get := func(kind, id string) UseOf {
		for _, u := range o.List {
			if u.Kind == kind && u.ID == id {
				return u
			}
		}
		t.Fatalf("no %s %s in %+v", kind, id, o.List)
		return UseOf{}
	}
	a := get("project", "a")
	if math.Abs(a.CPU-5400) > 60 || math.Abs(a.Memory/(300<<20)-1) > 0.05 || a.Name != "A" || a.PeakAt == "" {
		t.Fatalf("%+v", a)
	}
	// MON-08-E1: what belongs to nobody is said openly.
	if o.Notice == nil || o.Notice.Code != "MON-08-E1" || !strings.Contains(o.Notice.Message, "percent belongs to no project") || len(o.Loose) != 1 || o.Loose[0].Unit != "service/postgresql.service" {
		t.Fatalf("%+v %+v", o.Notice, o.Loose)
	}
	// A database for two projects: separate, or divided by their own use.
	w.As("Viewer").Refused("mon.use.assign", assignment{"service/postgresql.service", []string{"a"}}, "", "NO-PERMISSION")
	w.As("Owner").Do("mon.use.assign", assignment{"service/postgresql.service", []string{"a", "b"}}, "", nil)
	w.As("Viewer").Do("mon.use", useIn{}, "", &o)
	if s := get("shared", "service/postgresql.service"); len(s.Projects) != 2 || get("project", "a").CPU != a.CPU {
		t.Fatalf("%+v", s)
	}
	w.As("Viewer").Do("mon.use", useIn{Shared: "divide"}, "", &o)
	if d := get("project", "a").CPU - a.CPU; math.Abs(d-1800) > 30 { // 5/6 of 2160 seconds
		t.Fatalf("%f", d)
	}
	o = useOut{}
	w.As("Owner").Do("mon.use.assign", assignment{Unit: "service/postgresql.service"}, "", nil)
	w.As("Viewer").Do("mon.use", useIn{}, "", &o)
	if o.Notice == nil {
		t.Fatal("the assignment cannot be taken back")
	}
	for _, in := range []assignment{{"", nil}, {"service/", nil}, {"file/x", nil}, {"service/shop.service", []string{"b"}}, {"service/nothing", []string{"a"}}, {"service/postgresql.service", []string{"zz"}}} {
		w.As("Owner").Refused("mon.use.assign", in, "", "INVALID")
	}
	w.As("Viewer").Refused("mon.use", useIn{Period: "century"}, "", "INVALID")
	w.As("Viewer").Refused("mon.use", useIn{Shared: "both"}, "", "INVALID")
	w.As("Guest").Refused("mon.use", useIn{}, "", "NO-PERMISSION")
}

// Others appear as a sum without a name (MON-R3).
func TestMON08_T04_OnlyOwnProjects(t *testing.T) {
	w := newWorld(t)
	w.work(time.Hour, usual)
	raw, err := w.Person(except("b")).Try("mon.use", useIn{}, "")
	if err != nil {
		t.Fatal(err)
	}
	var o useOut
	if err := json.Unmarshal(raw, &o); err != nil {
		t.Fatal(err)
	}
	if len(o.List) != 2 || o.List[0].ID != "a" || o.List[1].Kind != "others" || o.List[1].CPU == 0 {
		t.Fatalf("%+v", o.List)
	}
	for _, s := range []string{"blog", `"B"`, "postgres"} {
		if strings.Contains(string(raw), s) {
			t.Errorf("%s is told", s)
		}
	}
}

// Counters survive a restart of NOVA: nothing twice, nothing lost.
func TestMON07_T07_RestartOfNova(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.work(time.Hour, usual)
	sum := func() (out, cpu float64) {
		l, err := w.m.ledger.read(ctx, w.m.k, w.now.Add(-24*time.Hour), w.now.Add(time.Hour), "service")
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range l {
			if r.Name == "shop.service" {
				out, cpu = out+r.Out, cpu+r.CPU
			}
		}
		return out, cpu
	}
	before, _ := sum()
	if err := w.m.ledger.flush(ctx, w.m.k); err != nil {
		t.Fatal(err)
	}
	// A new process reads the counters; meanwhile traffic went on.
	w.m.ledger = ledger{}
	w.m.ledger.load(ctx, w.m.k)
	if out, _ := sum(); out != before {
		t.Fatalf("%f after, %f before", out, before)
	}
	for i := range w.sim.Units {
		if w.sim.Units[i].Path == shop {
			w.sim.Units[i].Out += 1_000_000
		}
	}
	w.work(time.Minute, usual)
	if out, _ := sum(); math.Abs(out-before-1_000_000-3000*60) > 1 {
		t.Fatalf("%f instead of %f", out-before, 1_000_000+3000.0*60)
	}
	// Old hours become days, with the same sums.
	now, cpu := sum()
	if err := w.m.ledger.flush(ctx, w.m.k); err != nil {
		t.Fatal(err)
	}
	if err := w.m.ledger.tidy(ctx, w.m.k, w.now.Add(70*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if out, c := sum(); math.Abs(out-now) > 1 || math.Abs(c-cpu) > 0.01 {
		t.Fatalf("%f %f instead of %f %f", out, c, now, cpu)
	}
}

func TestMON07_T01_Network(t *testing.T) {
	w := newWorld(t)
	w.work(3*time.Hour, usual)
	var o netOut
	w.As("Viewer").Do("mon.network", nil, "", &o)
	if o.Period != "live" || float64(o.Kinds[meter.Internet].Out) < 4900 {
		t.Fatalf("%+v", o)
	}
	o = netOut{}
	w.As("Viewer").Do("mon.network", map[string]string{"period": "day"}, "", &o)
	// The database has 1,000 of 5,000 bytes, and nobody counts them for it.
	if len(o.Shares) != 2 || o.Shares[0].ID != "a" || o.Notice == nil || o.Notice.Code != "MON-07-E1" || math.Abs(float64(o.Unassigned)-20) > 1 || !strings.Contains(o.Notice.Message, "20 percent") {
		t.Fatalf("%+v %+v", o.Shares, o.Notice)
	}
	w.As("Viewer").Refused("mon.network", map[string]string{"period": "ever"}, "", "INVALID")
}

func TestMON07_UnusualTraffic(t *testing.T) {
	w := newWorld(t)
	day := func(n int, out float64) {
		w.m.ledger.mu.Lock()
		w.m.ledger.row(useKey{hourOf(w.now.Add(-time.Duration(n)*24*time.Hour - time.Hour)), kindCard, meter.Internet, ""}).Out += out
		w.m.ledger.mu.Unlock()
	}
	day(0, 20<<30)
	for i := 1; i < 6; i++ {
		day(i, 1<<30)
	}
	if _, _, ok := w.m.UnusualTraffic(context.Background()); ok {
		t.Fatal("five days are too few")
	}
	for i := 6; i < 12; i++ {
		day(i, 1<<30)
	}
	if sent, usual, ok := w.m.UnusualTraffic(context.Background()); !ok || sent < 19<<30 || usual > 2<<30 {
		t.Fatalf("%f %f %v", sent, usual, ok)
	}
}

func TestMON05_MemoryExplained(t *testing.T) {
	w := newWorld(t)
	w.work(time.Hour, usual)
	var o memoryOut
	w.As("Viewer").Do("mon.memory", nil, "", &o)
	if o.View != "project" || o.Tight || o.Swap != "harmless" || len(o.Shares) < 3 || len(o.Advice) != 0 {
		t.Fatalf("%+v", o)
	}
	w.As("Viewer").Do("mon.memory", map[string]string{"view": "program"}, "", nil)
	w.As("Viewer").Do("mon.memory", map[string]string{"view": "kind"}, "", nil)
	w.As("Viewer").Refused("mon.memory", map[string]string{"view": "colour"}, "", "INVALID")
	w.As("Guest").Refused("mon.memory", nil, "", "NO-PERMISSION")
	// T02: the system stops a program.
	for i := range w.sim.Units {
		if w.sim.Units[i].Path == shop {
			w.sim.Units[i].Kills++
		}
	}
	w.sim.Kill()
	w.now = w.now.Add(5 * time.Second)
	w.m.step(context.Background(), &w.c)
	for range 400 {
		o = memoryOut{}
		if w.As("Viewer").Do("mon.memory", nil, "", &o); len(o.Stops) > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(o.Stops) != 1 || o.Stops[0].Notice.Code != "MON-05-E1" || !strings.Contains(o.Stops[0].Notice.Message, "because memory was used up") || o.Stops[0].Object.Project != "a" || o.Stops[0].Largest != "postgresql.service" {
		t.Fatalf("%+v", o.Stops)
	}
}

func TestMON05_T04_SteadyGrowth(t *testing.T) {
	line := func(v func(h int) float64) (q []history.Point) {
		for h := range 24 * 7 {
			q = append(q, history.Point{At: int64(h) * 3_600_000, Avg: v(h)})
		}
		return q
	}
	if r, ok := steady(line(func(h int) float64 { return 100 + float64(h) })); !ok || math.Abs(r-24) > 0.1 {
		t.Fatalf("%f %v", r, ok)
	}
	if r, ok := steady(line(func(h int) float64 { return 100 + float64(h%24) })); ok && r > 0 {
		t.Fatal("a daily rhythm is no growth")
	}
	if r, ok := steady(line(func(h int) float64 { return 100 + 500*math.Floor(float64(h)/100) })); ok && r > 0 {
		t.Fatal("one jump is no growth")
	}
}

func TestMON06_DiskSpeed(t *testing.T) {
	w := newWorld(t)
	w.work(10*time.Minute, usual)
	var o diskOut
	w.As("Viewer").Do("mon.disk", nil, "", &o)
	if o.For != "disk" || len(o.Disks) != 1 || o.Disks[0].Brake != "" || o.Slow {
		t.Fatalf("%+v", o)
	}
	w.As("Viewer").Do("mon.disk", map[string]string{"for": "program"}, "", &o)
	if o.Notice == nil || o.Notice.Code != "MON-06-E1" {
		t.Fatalf("%+v", o.Notice)
	}
	w.As("Viewer").Refused("mon.disk", map[string]string{"for": "moon"}, "", "INVALID")
}

// A flat line while work waits is a brake, a flat line without waiting is not.
func TestMON06_BrakeOfTheProvider(t *testing.T) {
	look := func(ops, wait, queue float64, wobble float64) []Drive {
		l := []meter.Sample{}
		for i := range 12 {
			o := ops * (1 + wobble*math.Sin(float64(i)))
			l = append(l, meter.Sample{Disks: []meter.Disk{{Name: "vda", Reads: o / 2, Saves: o / 2, Read: o * 4096, Write: 0, Wait: wait, Queue: queue, Busy: 99}}})
		}
		return drives(l, nil)
	}
	if d := look(3000, 12, 30, 0.01)[0]; d.Brake != "ops" || math.Abs(float64(d.At)-3000) > 60 || d.Sure {
		t.Fatalf("%+v", d)
	}
	if d := look(3000, 0.3, 0.5, 0.01)[0]; d.Brake != "" {
		t.Fatalf("%+v", d)
	}
	if d := look(3000, 12, 30, 0.4)[0]; d.Brake != "" {
		t.Fatalf("%+v", d)
	}
	left := 12.0
	l := []meter.Sample{{Disks: []meter.Disk{{Name: "vda", Reads: 500, Saves: 480}}}}
	if d := drives(l, map[string]DiskLimit{"vda": {Kind: "gp2", Ops: 1000, Left: &left}})[0]; d.Brake != "ops" || !d.Sure || d.Limit == nil {
		t.Fatalf("%+v", d)
	}
}

func TestMON09_Allowance(t *testing.T) {
	// Two cores at 10 percent base, 288 minutes at most (t3.micro).
	b, unlimited, ok := burstOf("t3.micro")
	if !ok || !unlimited || b.Base != 10 || b.Full != 288 {
		t.Fatalf("%+v", b)
	}
	points := func(n int, v float64) (l []history.Point) {
		for i := range n {
			l = append(l, history.Point{At: int64(i) * 60_000, Avg: v})
		}
		return l
	}
	if got := replay(b, 2, points(24*60, 0), 0); math.Abs(got-288) > 1 { // idle for a day fills it
		t.Fatal(got)
	}
	if got := replay(b, 2, points(61, 60), 288); math.Abs(got-(288-61)) > 1 { // 2 cores x 50 percent
		t.Fatal(got)
	}
	if got := replay(b, 2, points(24*60, 90), 288); got != 0 {
		t.Fatal(got)
	}
	for _, k := range []string{"m5.large", "t3.monster", "", "standard-pc"} {
		if _, _, ok := burstOf(k); ok {
			t.Error(k)
		}
	}
}

func TestMON09_T01_CloudPage(t *testing.T) {
	w := newWorld(t)
	w.work(2*time.Minute, usual)
	ctx := context.Background()
	var o cloudOut
	w.As("Viewer").Do("mon.cloud", nil, "", &o)
	if o.Shown || o.Allowance { // T03: nothing to say on a machine without one
		t.Fatalf("%+v", o)
	}
	w.sim.Hard = meter.Hardware{Vendor: "Amazon EC2", Product: "t3.micro"}
	w.sim.Set(meter.CPU, 60)
	w.work(26*time.Hour, usual)
	w.m.lookAtCloud(ctx)
	o = cloudOut{}
	w.As("Viewer").Do("mon.cloud", nil, "", &o)
	if !o.Shown || !o.Allowance || !o.Estimated || !o.Maybe || o.Notice == nil || o.Notice.Code != "MON-09-E1" || o.Credit != 0 {
		t.Fatalf("%+v", o)
	}
	// The brake itself: flat at the base while work waits.
	w.sim.Set(meter.CPU, 10)
	w.sim.Set(meter.PressCPU, 60)
	w.work(3*time.Minute, usual)
	w.m.lookAtCloud(ctx)
	w.work(2*time.Minute, usual)
	w.m.lookAtCloud(ctx)
	w.As("Viewer").Do("mon.cloud", nil, "", &o)
	if len(o.Brakes) != 1 || o.Brakes[0].Kind != "processor" || o.Brakes[0].Until == "" {
		t.Fatalf("%+v", o.Brakes)
	}
	if l := w.m.Troubles(); len(l) != 1 || l[0].Rule != "burst-allowance-nearly-used-up" {
		t.Fatalf("%+v", l)
	}
	if l, _, _ := w.Events.Since(ctx, 0, 1000); !slices.ContainsFunc(l, func(e core.Event) bool { return e.Name == "cloud.throttled" }) {
		t.Fatal("not announced")
	}
	for _, in := range []CloudWarn{{"hours", 1}, {"minutes", 0}, {"percent", 99}} {
		w.As("Owner").Refused("mon.cloud.warn", in, "", "INVALID")
	}
	w.As("Viewer").Refused("mon.cloud.warn", CloudWarn{"minutes", 10}, "", "NO-PERMISSION")
	w.As("Owner").Do("mon.cloud.warn", CloudWarn{"percent", 20}, "", nil)
}

// ---- checks ------------------------------------------------------------------------

func (w *world) answer(o ask.Out) { w.mu.Lock(); w.say = o; w.mu.Unlock() }

// asked tells how many questions the other part got, and the last one.
func (w *world) asked() (int, ask.In) { w.mu.Lock(); defer w.mu.Unlock(); return w.n, w.last }

// ask lets every check ask once.
func (w *world) ask(after time.Duration) {
	w.now = w.now.Add(after)
	w.m.checks.due(context.Background())
	w.m.checks.wg.Wait()
}

func TestMON13_T01_FailureAndAvailability(t *testing.T) {
	w := newWorld(t)
	var c Check
	w.As("Developer").Do("mon.check.save", Check{Target: "https://shop.example.org/"}, "", &c)
	if c.Kind != ask.Web || c.Every != 60 || c.From != "here" {
		t.Fatalf("%+v", c)
	}
	for range 60 {
		w.ask(time.Minute)
	}
	w.mu.Lock()
	w.n = 0
	w.mu.Unlock()
	w.answer(ask.Out{Reason: ask.Timeout})
	w.ask(time.Minute)
	if n, _ := w.asked(); n != 2 {
		t.Fatalf("asked %d times, the second attempt confirms", n)
	}
	if l := w.m.Troubles(); len(l) != 1 || l[0].Rule != "address-does-not-answer" || l[0].Object.ID != c.ID {
		t.Fatalf("%+v", l)
	}
	for range 5 {
		w.ask(time.Minute)
	}
	w.answer(ask.Out{OK: true, Total: 30})
	w.ask(time.Minute)
	if len(w.m.Troubles()) != 0 {
		t.Fatal("the trouble stays")
	}
	var o checkOut
	w.As("Developer").Do("mon.check.get", checkID{ID: c.ID}, "", &o)
	if len(o.Failures) != 1 || o.Failures[0].Ended == "" || o.Failures[0].Reason != ask.Timeout || o.Period.DownMs < 5*60_000 || o.Period.DownMs > 7*60_000 || o.Period.Percent >= 92 || o.Period.Percent < 88 {
		t.Fatalf("%+v %+v", o.Failures, o.Period)
	}
	if l, _, _ := w.Events.Since(context.Background(), 0, 1000); !slices.ContainsFunc(l, func(e core.Event) bool { return e.Name == "check.failed" && e.Data["reason"] == ask.Timeout }) {
		t.Fatal("not announced")
	}
	// Nobody asks for three hours: a gap, and no time of success.
	w.ask(3 * time.Hour)
	var p checkOut
	w.As("Developer").Do("mon.check.get", checkID{ID: c.ID}, "", &p)
	if p.Period.GapMs < 2*3_600_000 || p.Period.Percent != o.Period.Percent {
		t.Fatalf("%+v", p.Period)
	}
}

func TestMON13_NeverRoundedUp(t *testing.T) {
	if a := availability(2_592_000, 1, 2_592_000); a.Percent != 99.99 {
		t.Fatalf("%v", a.Percent)
	}
	if a := availability(0, 0, 3600); !math.IsNaN(float64(a.Percent)) || a.GapMs != 3_600_000 {
		t.Fatalf("%+v", a)
	}
}

func TestMON13_NovaCannotAsk(t *testing.T) {
	w := newWorld(t)
	w.As("Developer").Do("mon.check.save", Check{Target: "https://shop.example.org/"}, "", nil)
	w.mu.Lock()
	w.fail = true
	w.mu.Unlock()
	for range 5 {
		w.ask(time.Minute)
	}
	var o checksOut
	w.As("Developer").Do("mon.checks", nil, "", &o)
	if len(w.m.Troubles()) != 0 || o.List[0].State != checkUnknown || o.List[0].Notice == nil {
		t.Fatalf("%+v", o.List[0])
	}
}

func TestMON13_T02_RobotsAndOwnNetwork(t *testing.T) {
	w := newWorld(t)
	w.As("Developer").Do("mon.check.save", Check{Target: "https://one.example.org/"}, "", nil)
	w.As("Developer").Do("mon.check.save", Check{Target: "https://two.example.org/"}, "", nil)
	w.answer(ask.Out{Reason: ask.Robots, Status: 403})
	w.ask(time.Minute)
	w.ask(time.Minute)
	var o checksOut
	w.As("Developer").Do("mon.checks", nil, "", &o)
	if o.Network || o.List[0].Notice == nil || o.List[0].Notice.Code != "MON-13-E1" {
		t.Fatalf("%+v", o)
	}
	w.answer(ask.Out{Reason: ask.NoName})
	w.ask(time.Minute)
	w.As("Developer").Do("mon.checks", nil, "", &o)
	if !o.Network {
		t.Fatal("the own connection is not named")
	}
}

// The way to inner addresses needs the right on the whole server, also later.
func TestMON13_InnerAddresses(t *testing.T) {
	w := newWorld(t)
	in := Check{Kind: ask.Port, Target: "127.0.0.1", Port: 5432, Inner: true}
	for _, a := range []string{"mon.check.save", "mon.check.try"} {
		w.As("Developer").Refused(a, in, "", "NO-PERMISSION")
	}
	in.Inner = false
	w.As("Developer").Do("mon.check.try", in, "", nil)
	if _, q := w.asked(); q.Inner {
		t.Fatal("the sender was told that it may")
	}
	in.Inner = true
	var c Check
	w.As("Owner").Do("mon.check.save", in, "", &c)
	w.ask(time.Minute)
	if _, q := w.asked(); !q.Inner {
		t.Fatal("not asked")
	}
	c.Target = "10.0.0.1"
	w.As("Developer").Refused("mon.check.save", c, "", "NO-PERMISSION")
	c.Inner = false
	w.As("Developer").Refused("mon.check.save", c, "", "NO-PERMISSION")
	// Whoever made it loses the right: the questions end.
	w.As("Owner").SetRole("Viewer")
	n, _ := w.asked()
	w.ask(time.Minute)
	if now, _ := w.asked(); now != n {
		t.Fatal("still asks inside")
	}
}

func TestMON13_T05_UnfittingValues(t *testing.T) {
	w := newWorld(t)
	for _, c := range []Check{{Kind: "shell", Target: "x"}, {Target: "file:///etc/passwd"}, {Target: "https://x.example.org/", Every: 5}, {Target: "https://x.example.org/", Every: 7200}, {Target: "https://x.example.org/", From: "moon"}, {Target: "https://x.example.org/", From: "outside"},
		{Target: "https://x.example.org/", Project: "zz"}, {Target: "https://x.example.org/", Name: "a\nb"}, {Kind: ask.Port, Target: "x.example.org"}} {
		w.As("Owner").Refused("mon.check.save", c, "", "INVALID")
	}
	w.As("Viewer").Refused("mon.check.save", Check{Target: "https://x.example.org/"}, "", "NO-PERMISSION")
	for range triesAMinute {
		w.As("Owner").Do("mon.check.try", Check{Target: "https://x.example.org/"}, "", nil)
	}
	w.As("Owner").Refused("mon.check.try", Check{Target: "https://x.example.org/"}, "", "MON-CHECK-BUSY")
}

func TestMON13_T08_WayBackAndProjects(t *testing.T) {
	w := newWorld(t)
	var a, b Check
	lou := w.Person(limited("a"))
	lou.Do("mon.check.save", Check{Target: "https://a.example.org/", Project: "a"}, "", &a)
	w.As("Owner").Do("mon.check.save", Check{Target: "https://b.example.org/", Project: "b"}, "", &b)
	for _, c := range []Check{{Target: "https://x.example.org/"}, {Target: "https://x.example.org/", Project: "b"}, {ID: b.ID, Target: "https://x.example.org/", Project: "a"}} {
		if _, err := lou.Try("mon.check.save", c, ""); err == nil {
			t.Errorf("accepted %+v", c)
		}
	}
	if _, err := lou.Try("mon.check.get", checkID{ID: b.ID}, ""); err == nil {
		t.Error("sees a check of another project")
	}
	var o checksOut
	lou.Do("mon.checks", nil, "", &o)
	if len(o.List) != 1 || o.List[0].ID != a.ID {
		t.Fatalf("%+v", o.List)
	}
	lou.Do("mon.check.remove", checkID{ID: a.ID}, "", nil)
	w.As("Owner").Do("mon.check.restore", checkID{ID: a.ID}, "", nil)
	w.As("Owner").Do("mon.check.pause", checkID{ID: a.ID, Paused: true}, "", nil)
	// After a restart everything is as it was.
	w.m.checks.list = map[string]*running{}
	if err := w.m.checks.load(context.Background()); err != nil {
		t.Fatal(err)
	}
	o = checksOut{}
	w.As("Owner").Do("mon.checks", nil, "", &o)
	if len(o.List) != 2 || !slices.ContainsFunc(o.List, func(r checkRow) bool { return r.ID == a.ID && r.State == checkPaused }) {
		t.Fatalf("%+v", o.List)
	}
}

// ---- what changed --------------------------------------------------------------------

func TestMON14_T01_WhatChanged(t *testing.T) {
	w := newWorld(t)
	w.now = time.Now()
	w.Emit("deployment.switched", core.Object{Kind: "app", ID: "x", Name: "shop", Project: "a"}, core.Data{"by": "Sam"})
	w.Emit("deployment.switched", core.Object{Kind: "app", ID: "y", Name: "blog", Project: "b"}, core.Data{"by": "Sam"})
	for i := range 300 {
		w.Emit("container.state-changed", core.Object{Kind: "container", ID: fmt.Sprint(i), Name: fmt.Sprint("c", i), Project: "a"}, core.Data{"to": "exited"})
	}
	etc := filepath.Join(w.m.outside.root, "etc", "nginx")
	apt := filepath.Join(w.m.outside.root, "var/log/apt")
	for _, d := range []string{etc, apt} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(etc, "nginx.conf"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-20 * time.Minute).Format("2006-01-02  15:04:05")
	if err := os.WriteFile(filepath.Join(apt, "history.log"), []byte("\nStart-Date: "+at+"\nCommandline: apt install redis --password=geheim\nRequested-By: sam (1000)\nInstall: redis:amd64 (7.0), libjemalloc2:amd64 (5.3, automatic)\nEnd-Date: "+at+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var o Changes
	var raw json.RawMessage
	for range 400 {
		w.now = time.Now()
		w.As("Owner").Do("mon.changes", changesIn{}, "", &raw)
		o = Changes{}
		_ = json.Unmarshal(raw, &o)
		n := 0
		for _, c := range o.List {
			n += c.Count
		}
		if n >= 304 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	has := func(name string) *Change {
		for i := range o.List {
			if o.List[i].Name == name {
				return &o.List[i]
			}
		}
		t.Fatalf("no %s in %s", name, raw)
		return nil
	}
	if c := has("container.state-changed"); c.Count < 100 || len(o.List) > 20 { // T03: summed up
		t.Fatalf("%d lines, %+v", len(o.List), c)
	}
	if c := has("file.outside"); c.Source != "outside" || c.Object.Name != "/etc/nginx/nginx.conf" { // T04
		t.Fatalf("%+v", c)
	}
	if c := has("package.installed"); c.Object.Name != "redis" || c.By != "sam" || strings.Contains(string(raw), "geheim") || strings.Contains(string(raw), "libjemalloc") {
		t.Fatalf("%+v", c)
	}
	// A person of one project sees that project only.
	lou, err := w.Person(except("b")).Try("mon.changes", changesIn{}, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"blog", "nginx", "redis"} {
		if strings.Contains(string(lou), s) {
			t.Errorf("%s is told", s)
		}
	}
	for _, in := range []changesIn{{Show: []string{"gossip"}}, {Around: "yesterday"}, {Hours: 1000}} {
		w.As("Owner").Refused("mon.changes", in, "", "INVALID")
	}
	w.As("Guest").Refused("mon.changes", changesIn{}, "", "NO-PERMISSION")
}

func TestMON14_T02_NothingChanged(t *testing.T) {
	w := newWorld(t)
	w.now = time.Now()
	var o Changes
	w.As("Owner").Do("mon.changes", changesIn{Around: core.FormatTime(time.Now().Add(-100 * time.Hour))}, "", &o)
	if o.Notice == nil || o.Notice.Code != "MON-14-E1" {
		t.Fatalf("%+v", o)
	}
}
