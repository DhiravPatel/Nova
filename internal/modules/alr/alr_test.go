package alr

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/alr/sender"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/mon"
	"github.com/nova-desktop/nova/internal/modules/mon/meter"
	"github.com/nova-desktop/nova/internal/rpc"
)

type fakeMon struct {
	r     mon.Reading
	usual float64 // 0: no experience
	left  time.Duration
}

func (f *fakeMon) Now() (mon.Reading, bool)                        { return f.r, !f.r.Sample.At.IsZero() }
func (f *fakeMon) Usual(string) (float64, bool)                    { return f.usual, f.usual > 0 }
func (f *fakeMon) Cause(string) *mon.Use                           { return nil }
func (f *fakeMon) OnReading(func(mon.Reading))                     {}
func (f *fakeMon) Day(string, time.Duration) (time.Duration, bool) { return f.left, f.left > 0 }
func (f *fakeMon) AddFindings(func(context.Context) []mon.Finding) {}

type bench struct {
	*coretest.Kit
	m    *Module
	mon  *fakeMon
	now  time.Time
	cpu  float64
	mem  float64
	disk float64
	inod float64

	mu    sync.Mutex
	posts []sender.Post
	clock atomic.Int64
	mails []sender.Mail
	fail  *fault.Fault
}

func setup(t testing.TB) *bench { return setupIn(t, t.TempDir()) }

func setupIn(t testing.TB, dir string) *bench {
	b := &bench{now: time.Now().Truncate(time.Second), cpu: 20, disk: 40, inod: 10, mon: &fakeMon{}}
	socks, err := os.MkdirTemp("/tmp", "na")
	if err != nil {
		t.Fatal(err)
	}
	l, err := rpc.Listen(filepath.Join(socks, "s"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	srv := &rpc.Server{Allow: rpc.AllowUIDs(uint32(os.Getuid())), Handler: func(_ context.Context, _ rpc.Peer, r rpc.Request, _ *rpc.Stream) (any, error) {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.fail != nil {
			return nil, b.fail
		}
		if r.Op == sender.OpMail {
			var v sender.Mail
			_ = json.Unmarshal(r.Params, &v)
			b.mails = append(b.mails, v)
		} else {
			var v sender.Post
			_ = json.Unmarshal(r.Params, &v)
			b.posts = append(b.posts, v)
		}
		return struct{}{}, nil
	}}
	done := make(chan struct{})
	go func() { _ = srv.Serve(ctx, l); close(done) }()
	t.Cleanup(func() { cancel(); <-done; os.RemoveAll(socks) })
	b.pass(0)
	b.m = &Module{now: func() time.Time { return time.Unix(0, b.clock.Load()) }, dial: rpc.Unix(filepath.Join(socks, "s")), mon: b.mon, manual: true}
	b.Kit = coretest.NewIn(t, dir, dsk.Register, b.m.register)
	b.As("Owner").Do("notifications.list", map[string]any{}, "", nil) // so that a person is known
	return b
}

func (b *bench) pass(d time.Duration) {
	b.now = b.now.Add(d)
	b.clock.Store(b.now.UnixNano())
}

func (b *bench) sent() []sender.Post {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.posts)
}

func (b *bench) step() {
	b.mon.r = mon.Reading{Interval: 5 * time.Second, Machine: meter.Machine{Pressure: true},
		Sample:      meter.Sample{At: b.now, Values: make([]float64, len(meter.Fixed))},
		FileSystems: []meter.FileSystem{{Mount: "/", Total: 1000, Used: uint64(b.disk * 10), Free: uint64(1000 - b.disk*10), Files: 1000, FilesFree: uint64(1000 - b.inod*10)}}}
	for i, n := range meter.Fixed {
		switch n {
		case meter.CPU:
			b.mon.r.Sample.Values[i] = b.cpu
		case meter.PressMem:
			b.mon.r.Sample.Values[i] = b.mem
		}
	}
	b.m.evaluate(context.Background())
}

func (b *bench) run(d time.Duration) {
	look := 5 * time.Second
	if d > 10*time.Minute { // long waits need no fine steps
		look = 20 * time.Second
	}
	for end := b.now.Add(d); b.now.Before(end); b.pass(look) {
		b.step()
		for id, l := range b.m.due(context.Background()) {
			b.m.channelTurn(context.Background(), id, l)
		}
	}
}

func (b *bench) overview() (o overview) {
	b.T.Helper()
	b.As("Owner").Do("alerts.overview", nil, "", &o)
	return o
}

func (b *bench) notes() (l []struct{ Title, Body, Severity string }) {
	b.T.Helper()
	var out struct {
		Items []struct{ Title, Body, Severity string }
	}
	b.As("Owner").Do("notifications.list", map[string]any{}, "", &out)
	return out.Items
}

const hook = "https://hooks.example.org/services/T0/SECRETPART"

// proven adds a channel and confirms it.
func (b *bench) proven(kind, severity string, c Config, s Secret) *Channel {
	b.T.Helper()
	var ch Channel
	b.As("Owner").Confirmed().Do("alerts.channel.save", channelIn{Name: "Way " + kind, Kind: kind, Severity: severity, Config: c, Secret: &s}, "", &ch)
	b.As("Owner").Do("alerts.channel.test", channelRef{ID: ch.ID}, "", nil)
	var code string
	if err := b.DB().QueryRow(`SELECT code FROM alr_channel WHERE id=?`, ch.ID).Scan(&code); err != nil {
		b.T.Fatal(err)
	}
	b.As("Owner").Do("alerts.channel.confirm", map[string]string{"id": ch.ID, "code": code}, "", &ch)
	if ch.State != "works" {
		b.T.Fatalf("%+v", ch)
	}
	b.mu.Lock()
	b.posts, b.mails = nil, nil
	b.mu.Unlock()
	return &ch
}

func TestALR01_T01_DiskAlertAndItsEnd(t *testing.T) {
	b := setup(t)
	b.proven("slack", Warning, Config{}, Secret{URL: hook})
	b.run(time.Minute)
	if o := b.overview(); len(o.Open) != 0 {
		t.Fatalf("%+v", o.Open[0])
	}
	b.disk = 96
	b.run(90 * time.Second)
	o := b.overview()
	if len(o.Open) != 1 {
		t.Fatalf("%d alerts", len(o.Open))
	}
	a := o.Open[0]
	if a.Rule != diskFull || a.Severity != Critical || a.Object.Name != "/" || a.First == "" || a.Began == "" || !strings.Contains(a.Title, "96 percent") {
		t.Fatalf("%+v", a) // ALR-R1
	}
	if n := b.notes(); !slices.ContainsFunc(n, func(x struct{ Title, Body, Severity string }) bool { return x.Title == a.Title }) {
		t.Fatalf("%+v", n)
	}
	b.run(time.Minute)
	if len(b.sent()) != 1 || !strings.Contains(string(b.sent()[0].Body), "96 percent") {
		t.Fatalf("%d messages", len(b.sent()))
	}
	// Just below the limit nothing changes; well below it the alert ends and
	// the same channel hears about it (ALR-R2).
	b.disk = 94
	b.run(3 * time.Minute)
	if o := b.overview(); len(o.Open) != 1 {
		t.Fatal("ended at the limit")
	}
	b.disk = 60
	b.run(2 * time.Minute)
	if o := b.overview(); len(o.Open) != 0 || len(o.Recent) != 1 || o.Recent[0].State != Resolved {
		t.Fatalf("%+v", o)
	}
	if len(b.sent()) != 2 || !strings.Contains(string(b.sent()[1].Body), "Solved") {
		t.Fatalf("%d messages", len(b.sent()))
	}
}

func TestALR01_ReturningAlertKeepsItsHistory(t *testing.T) {
	b := setup(t)
	b.disk = 97
	b.run(2 * time.Minute)
	id := b.overview().Open[0].ID
	b.disk = 50
	b.run(2 * time.Minute)
	b.disk = 97
	b.run(2 * time.Minute)
	o := b.overview()
	if len(o.Open) != 1 || o.Open[0].ID != id || o.Open[0].Returned != 1 {
		t.Fatalf("%+v", o.Open)
	}
	var d detail
	b.As("Viewer").Do("alerts.get", alertRef{id}, "", &d)
	if len(d.History) != 3 || d.History[2].Note == "" {
		t.Fatalf("%+v", d.History)
	}
	// After one hour of peace it is a new alert.
	b.disk = 50
	b.run(2 * time.Hour)
	b.disk = 97
	b.run(2 * time.Minute)
	if o := b.overview(); o.Open[0].ID == id {
		t.Fatal("same alert")
	}
}

func TestALR01_NoFlood(t *testing.T) {
	b := setup(t)
	b.proven("slack", Notice, Config{}, Secret{URL: hook})
	// A value that jumps around the limit every ten seconds.
	for i := range 360 {
		b.disk = []float64{96, 94.2}[i%2]
		b.run(10 * time.Second)
	}
	if n := len(b.sent()); n != 1 {
		t.Fatalf("%d messages in one hour", n)
	}
	// Peaks shorter than the time of the rule are no alert.
	b = setup(t)
	for range 20 {
		b.mem = 50
		b.run(2 * time.Minute)
		b.mem = 0
		b.run(3 * time.Minute)
	}
	if o := b.overview(); len(o.Open)+len(o.Recent) != 0 {
		t.Fatalf("%+v", o)
	}
	b.mem = 50
	b.run(6 * time.Minute)
	if o := b.overview(); len(o.Open) != 1 || o.Open[0].Rule != memPress {
		t.Fatalf("%+v", o)
	}
}

func TestALR01_StrongerRuleCoversTheWeaker(t *testing.T) {
	b := setup(t)
	b.disk = 85
	b.run(70 * time.Minute)
	o := b.overview()
	if len(o.Open) != 1 || o.Open[0].Rule != diskWill || o.Open[0].Severity == Critical {
		t.Fatalf("%+v", o.Open)
	}
	b.disk = 97
	b.run(3 * time.Minute)
	if o = b.overview(); len(o.Open) != 1 || o.Open[0].Rule != diskFull {
		t.Fatalf("%+v", o.Open)
	}
}

func TestALR01_LoadNeedsExperience(t *testing.T) {
	b := setup(t)
	b.cpu = 100
	b.run(30 * time.Minute)
	if o := b.overview(); len(o.Open) != 0 {
		t.Fatal("judged without experience")
	}
	b.mon.usual = 97 // always so: nothing unusual
	b.run(30 * time.Minute)
	if o := b.overview(); len(o.Open) != 0 {
		t.Fatal("judged the usual")
	}
	b.mon.usual = 30
	b.run(16 * time.Minute)
	if o := b.overview(); len(o.Open) != 1 || o.Open[0].Rule != cpuBusy {
		t.Fatalf("%+v", o.Open)
	}
}

func TestALR01_UnknownIsNotGood(t *testing.T) {
	b := setup(t)
	b.mem = 50
	b.run(6 * time.Minute)
	b.mem = math.NaN()
	b.run(10 * time.Minute)
	if o := b.overview(); len(o.Open) != 1 {
		t.Fatal("an alert ended without a measurement")
	}
}

func TestALR01_T02_RulesCanBeChangedAndUndone(t *testing.T) {
	b := setup(t)
	b.step()
	var r rulesOut
	b.As("Viewer").Do("alerts.rules", nil, "", &r)
	if r.Effective != Normal || r.Missing == 0 {
		t.Fatalf("%+v", r)
	}
	find := func(id string) *ruleOut {
		for i := range r.Rules {
			if r.Rules[i].ID == id {
				return &r.Rules[i]
			}
		}
		return nil
	}
	if find(diskFull) == nil || !find(cpuBusy).Learning || find(channelBad) == nil {
		t.Fatalf("%+v", r.Rules)
	}
	// Nobody supplies these here, so they are not shown.
	if find(svcFailed) != nil || find(unhealthy) != nil || find(urgent) != nil {
		t.Fatal("a rule is shown that can never fire")
	}
	b.As("Viewer").Refused("alerts.rule.set", ruleIn{ID: diskFull}, "", "NO-PERMISSION")
	b.As("Developer").Refused("alerts.rule.set", ruleIn{ID: diskFull, On: true, Threshold: 200}, "", "INVALID")
	var u map[string]ruleIn
	b.As("Developer").Do("alerts.rule.set", ruleIn{ID: diskFull, On: true, Threshold: 60}, "", &u)
	b.disk = 65
	b.run(2 * time.Minute)
	if o := b.overview(); len(o.Open) != 1 {
		t.Fatal("the changed limit does not count")
	}
	b.As("Developer").Do("alerts.rule.set", u["before"], "", nil)
	b.run(2 * time.Minute)
	if o := b.overview(); len(o.Open) != 0 {
		t.Fatal("the undo does not count")
	}
	b.As("Developer").Do("alerts.set.choose", map[string]string{"set": Strict}, "", nil)
	b.As("Viewer").Do("alerts.rules", nil, "", &r)
	if r.Effective != Strict || find(diskFull).Threshold != 90 {
		t.Fatalf("%+v", r)
	}
	// Switching a rule off ends its alert.
	b.disk = 96
	b.run(2 * time.Minute)
	b.As("Developer").Do("alerts.rule.set", ruleIn{ID: diskFull}, "", nil)
	b.As("Developer").Do("alerts.rule.set", ruleIn{ID: diskWill}, "", nil)
	b.run(10 * time.Second)
	if o := b.overview(); len(o.Open) != 0 {
		t.Fatalf("%+v", o.Open[0])
	}
}

func TestALR01_TestServerIsCalm(t *testing.T) {
	b := setup(t)
	b.Provide("server.look", func() core.Data { return core.Data{"name": "box", "label": "test"} })
	if b.m.set() != Calm {
		t.Fatal(b.m.set())
	}
}

func TestALR01_E1_ReminderUntilAChannelIsProven(t *testing.T) {
	b := setup(t)
	if o := b.overview(); o.Outside || o.Reminder == nil || o.Reminder.Code != "ALR-01-E1" {
		t.Fatalf("%+v", o)
	}
	b.m.regular(context.Background())
	b.m.regular(context.Background())
	if n := b.notes(); len(n) != 1 {
		t.Fatalf("%+v", n)
	}
	b.proven("slack", Warning, Config{}, Secret{URL: hook})
	if o := b.overview(); !o.Outside || o.Reminder != nil || o.LastTest == "" {
		t.Fatalf("%+v", o)
	}
}

func TestALR01_EventsOfOtherModules(t *testing.T) {
	b := setup(t)
	wait := func(rule string, want bool) {
		t.Helper()
		for range 200 {
			b.run(5 * time.Second)
			if slices.ContainsFunc(b.overview().Open, func(a *Alert) bool { return a.Rule == rule }) == want {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("%s: not %v", rule, want)
	}
	s := core.Object{Kind: "service", ID: "x.service", Name: "x.service"}
	b.Emit("service.failed", s, core.Data{})
	wait(svcFailed, true)
	b.Emit("service.state-changed", s, core.Data{"to": "active"})
	wait(svcFailed, false)
	c := core.Object{Kind: "container", ID: "c1", Name: "web"}
	for range 3 {
		b.Emit("container.state-changed", c, core.Data{"to": "exited", "by": "Robin"})
		b.Emit("container.state-changed", c, core.Data{"to": "running"})
	}
	time.Sleep(50 * time.Millisecond)
	b.run(time.Minute)
	if o := b.overview(); len(o.Open) != 0 {
		t.Fatalf("a wanted stop is an alert: %+v", o.Open[0])
	}
	for range 3 {
		b.Emit("container.state-changed", c, core.Data{"to": "exited", "exitCode": 1})
		time.Sleep(3 * time.Millisecond)
	}
	wait(restarting, true)
	b.Emit("memory.emergency-stop", core.Object{Kind: "server", ID: "server"}, core.Data{})
	wait(stopped, true)
	b.run(61 * time.Minute) // a moment is over by itself
	wait(stopped, false)
}

func TestALR01_SourceDecides(t *testing.T) {
	b := setup(t)
	var list []Condition
	var bad error
	b.m.AddSource([]string{svcFailed}, func(context.Context) ([]Condition, error) { return list, bad })
	list = []Condition{{Rule: svcFailed, Object: core.Object{Kind: "service", ID: "a", Name: "a.service"}}}
	b.run(2 * time.Minute)
	if o := b.overview(); len(o.Open) != 1 || o.Open[0].Title != `The service "a" has failed.` {
		t.Fatalf("%+v", o)
	}
	bad = fault.Unavailable("Services")
	b.run(5 * time.Minute)
	if len(b.overview().Open) != 1 {
		t.Fatal("ended although nobody knows")
	}
	bad, list = nil, nil
	b.run(2 * time.Minute)
	if len(b.overview().Open) != 0 {
		t.Fatal("did not end")
	}
}

func TestALR05_TakePostponeClose(t *testing.T) {
	b := setup(t)
	b.disk = 96
	b.run(2 * time.Minute)
	id := b.overview().Open[0].ID
	b.As("Viewer").Refused("alerts.take", alertRef{id}, "", "NO-PERMISSION")
	b.As("Developer").Refused("alerts.close", map[string]string{"id": id}, "", "ALR-REASON")
	b.As("Developer").Do("alerts.postpone", map[string]any{"id": id, "minutes": 30}, "", nil)
	b.run(29 * time.Minute)
	if a := b.overview().Open[0]; a.State != Postponed {
		t.Fatalf("%+v", a)
	}
	b.run(2 * time.Minute)
	if a := b.overview().Open[0]; a.State != Open {
		t.Fatalf("%+v", a)
	}
	// It becomes much worse before the time is up.
	b.disk = 90
	b.As("Owner").Do("alerts.rule.set", ruleIn{ID: diskFull, On: true, Threshold: 85}, "", nil)
	b.run(10 * time.Second)
	b.As("Developer").Do("alerts.postpone", map[string]any{"id": id, "minutes": 600}, "", nil)
	b.disk = 96
	b.run(10 * time.Second)
	if a := b.overview().Open[0]; a.State != Open {
		t.Fatalf("%+v", a)
	}
	b.As("Developer").Do("alerts.take", alertRef{id}, "", nil)
	b.As("Owner").Refused("alerts.take", alertRef{id}, "", "ALR-05-E1")
	b.disk = 10
	b.run(2 * time.Minute)
	b.As("Developer").Do("alerts.close", map[string]string{"id": id, "note": "Old backups removed."}, "", nil)
	if r := b.overview().Recent; len(r) != 1 || r[0].State != Closed || r[0].Note == "" {
		t.Fatalf("%+v", r)
	}
}

func TestALR05_CriticalAlertIsRepeated(t *testing.T) {
	b := setup(t)
	b.proven("slack", Warning, Config{}, Secret{URL: hook})
	b.disk = 96
	b.run(4*time.Hour + 3*time.Minute)
	if len(b.sent()) != 2 || !strings.Contains(string(b.sent()[1].Body), "still open") {
		t.Fatalf("%d messages", len(b.sent()))
	}
	b.As("Owner").Do("alerts.take", alertRef{b.overview().Open[0].ID}, "", nil)
	b.run(5 * time.Hour)
	// Everybody hears once who takes care.
	if s := b.sent(); len(s) != 3 || !strings.Contains(string(s[2].Body), "takes care") {
		t.Fatalf("%d messages", len(s))
	}
}

func TestALR01_SurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	var id string
	t.Run("before", func(t *testing.T) {
		b := setupIn(t, dir)
		b.disk = 96
		b.run(2 * time.Minute)
		id = b.overview().Open[0].ID
	})
	b := setupIn(t, dir)
	if o := b.overview(); len(o.Open) != 1 || o.Open[0].ID != id {
		t.Fatalf("%+v", o)
	}
	b.disk = 96
	b.run(2 * time.Minute)
	if o := b.overview(); len(o.Open) != 1 || o.Open[0].ID != id {
		t.Fatal("told twice")
	}
}

func TestALR03_T01_OnlyAConfirmedChannelCounts(t *testing.T) {
	b := setup(t)
	in := channelIn{Name: "Team", Kind: "slack", Severity: Warning, Secret: &Secret{URL: hook}}
	b.As("Developer").Refused("alerts.channel.save", in, "", "NO-PERMISSION")
	if _, err := b.As("Owner").Try("alerts.channel.save", in, ""); err == nil {
		t.Fatal("no fresh proof of identity was asked for")
	}
	var ch Channel
	b.As("Owner").Confirmed().Do("alerts.channel.save", in, "", &ch)
	b.disk = 96
	b.run(2 * time.Minute)
	if len(b.sent()) != 0 || b.overview().Outside {
		t.Fatal("an unproven channel is used")
	}
	b.As("Owner").Do("alerts.channel.test", channelRef{ID: ch.ID}, "", &ch)
	if ch.State != "asked" || ch.Notice == nil || ch.Notice.Code != "ALR-03-E2" || len(b.sent()) != 1 {
		t.Fatalf("%+v", ch)
	}
	b.As("Owner").Refused("alerts.channel.confirm", map[string]string{"id": ch.ID, "code": "12"}, "", "INVALID")
	if b.overview().Outside {
		t.Fatal("proven by a wrong number")
	}
}

func TestALR03_SecretsNeverComeBack(t *testing.T) {
	b := setup(t)
	b.proven("slack", Warning, Config{}, Secret{URL: hook})
	b.proven("email", Warning, Config{Host: "mail.example.org", Port: 587, Security: "starttls", User: "nova", From: "nova@example.org", To: []string{"a@example.org"}}, Secret{Password: "HIDDENWORD"})
	raw, err := b.As("Owner").Try("alerts.channels", nil, "")
	if err != nil || strings.Contains(string(raw), "SECRETPART") || strings.Contains(string(raw), "HIDDENWORD") || !strings.Contains(string(raw), "hooks.example.org") {
		t.Fatalf("%s %v", raw, err)
	}
	// Not in the database, and not in the audit log.
	var n int
	for _, q := range []string{`SELECT count(*) FROM alr_channel WHERE instr(secret, CAST('HIDDENWORD' AS BLOB)) + instr(secret, CAST('SECRETPART' AS BLOB)) + instr(config,'HIDDENWORD') > 0`} {
		if err := b.DB().QueryRow(q).Scan(&n); err != nil || n != 0 {
			t.Fatal(n, err)
		}
	}
	// A new server does not get the old password.
	var l []Channel
	_ = json.Unmarshal(raw, &l)
	i := slices.IndexFunc(l, func(c Channel) bool { return c.Kind == "email" })
	c := l[i].Config
	c.Host = "evil.example.org"
	b.As("Owner").Confirmed().Refused("alerts.channel.save", channelIn{ID: l[i].ID, Name: "x", Kind: "email", Severity: Warning, Config: c}, "", "INVALID")
}

func TestALR03_T03_RetriesWithGrowingPauses(t *testing.T) {
	b := setup(t)
	bad := b.proven("slack", Warning, Config{}, Secret{URL: hook})
	good := b.proven("ntfy", Warning, Config{Target: "my-topic"}, Secret{})
	b.disk = 96
	b.run(70 * time.Second)
	b.disk = 96
	b.mu.Lock()
	b.posts, b.fail = nil, fault.New(503, "ALR-UNREACHABLE", "Nobody answers.", "").With("again", true)
	b.mu.Unlock()
	if err := b.m.enqueue(context.Background(), bad.ID, b.m.message("alert", []told{{*b.overview().Open[0], "open"}})); err != nil {
		t.Fatal(err)
	}
	list := func(id string) (l []delivery) {
		b.As("Owner").Do("alerts.deliveries", map[string]string{"channel": id}, "", &l)
		return l
	}
	b.run(30 * time.Second)
	if d := list(bad.ID)[0]; d.State != "waiting" || d.Attempts != 2 || d.NextAt == "" || len(d.Error) == 0 {
		t.Fatalf("%+v", d)
	}
	b.run(90 * time.Minute)
	if d := list(bad.ID); !slices.ContainsFunc(d, func(d delivery) bool { return d.State == "waiting" && d.Attempts == 6 }) {
		t.Fatalf("%+v", d) // a night without a network costs no alert
	}
	// The failing channel is itself an alert (ALR-R5) on the others.
	if !slices.ContainsFunc(b.overview().Open, func(a *Alert) bool { return a.Rule == channelBad && a.Object.ID == bad.ID }) {
		t.Fatal("no alert about the channel")
	}
	if !slices.ContainsFunc(list(good.ID), func(d delivery) bool { return strings.Contains(d.Title, "no longer arrive") }) {
		t.Fatal("the other channel was not told")
	}
	if slices.ContainsFunc(list(bad.ID), func(d delivery) bool { return strings.Contains(d.Title, "Way slack") }) {
		t.Fatal("the failing channel was told about itself")
	}
	b.mu.Lock()
	b.fail = nil
	b.mu.Unlock()
	b.As("Owner").Do("alerts.channel.test", channelRef{ID: bad.ID}, "", nil)
	b.run(10 * time.Second)
	if slices.ContainsFunc(b.overview().Open, func(a *Alert) bool { return a.Object.ID == bad.ID }) {
		t.Fatal("the alert stays although the channel works")
	}
}

func TestALR03_LimitPerHourJoins(t *testing.T) {
	b := setup(t)
	ch := b.proven("slack", Notice, Config{}, Secret{URL: hook})
	send := func(i int, sev string) {
		a := Alert{ID: core.NewID(), Rule: diskWill, Severity: sev, Title: "Number " + string(rune('A'+i)), Began: core.FormatTime(b.now), First: "x"}
		if err := b.m.enqueue(context.Background(), ch.ID, b.m.message("alert", []told{{a, "open"}})); err != nil {
			t.Fatal(err)
		}
		b.run(10 * time.Second)
	}
	for i := range 20 {
		send(i, Warning)
	}
	if len(b.sent()) != 10 {
		t.Fatalf("%d messages", len(b.sent()))
	}
	send(20, Critical) // never held back
	if len(b.sent()) != 11 {
		t.Fatalf("%d messages", len(b.sent()))
	}
	b.run(time.Hour)
	if len(b.sent()) != 12 || !strings.Contains(string(b.sent()[11].Body), "Number K") || !strings.Contains(string(b.sent()[11].Body), "Number T") {
		t.Fatalf("%d messages", len(b.sent()))
	}
}

func TestALR03_T04_EveryMonthAgain(t *testing.T) {
	b := setup(t)
	b.proven("slack", Warning, Config{}, Secret{URL: hook})
	b.pass(29 * 24 * time.Hour)
	b.m.regular(context.Background())
	b.run(10 * time.Second)
	if len(b.sent()) != 0 {
		t.Fatal("too early")
	}
	b.pass(2 * 24 * time.Hour)
	b.m.regular(context.Background())
	b.m.regular(context.Background())
	b.run(10 * time.Second)
	if len(b.sent()) != 1 || !strings.Contains(string(b.sent()[0].Body), "test message") {
		t.Fatalf("%d", len(b.sent()))
	}
}

func TestALR03_RemoveAndRestore(t *testing.T) {
	b := setup(t)
	ch := b.proven("slack", Warning, Config{}, Secret{URL: hook})
	b.As("Owner").Confirmed().Do("alerts.channel.remove", channelRef{ID: ch.ID}, "", nil)
	if b.overview().Outside {
		t.Fatal("still there")
	}
	b.As("Owner").Do("alerts.channel.restore", channelRef{ID: ch.ID}, "", nil)
	if !b.overview().Outside {
		t.Fatal("not back")
	}
}

func TestALR03_FormsOfTheKinds(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	a := Alert{ID: "a1", Rule: diskFull, Severity: Critical, Title: "The disk <!channel> is full.", Began: core.FormatTime(now), First: "Clean up", Object: core.Object{Kind: "disk", ID: "/", Name: "/"}}
	msg := Message{Kind: "alert", Server: "box", Label: "production", Severity: Critical, Alerts: []AlertInMail{inMail(told{a, "open"})}}
	key := "0123456789abcdef0123456789abcdef"
	for _, kind := range channelKinds[1:] {
		l, err := posts(kind, Config{Server: "https://ntfy.sh", Target: "t"}, Secret{URL: hook, Key: key}, msg, "id", now)
		if err != nil || len(l) != 1 || !json.Valid(l[0].Body) {
			t.Fatal(kind, err)
		}
		if strings.Contains(string(l[0].Body), "SECRETPART") {
			t.Fatal("the message contains the address")
		}
		if kind == "slack" && strings.Contains(string(l[0].Body), "<!channel>") {
			t.Fatal("a name can call everybody")
		}
		if kind == "webhook" {
			m := hmac.New(sha256.New, []byte(key))
			m.Write([]byte(l[0].Headers["X-Nova-Time"] + "."))
			m.Write(l[0].Body)
			if l[0].Headers["X-Nova-Signature"] != "sha256="+hex.EncodeToString(m.Sum(nil)) {
				t.Fatal("signature")
			}
		}
	}
	a.Title = "Line\r\nBcc: evil@example.org"
	msg.Alerts = []AlertInMail{inMail(told{a, "open"})}
	m, err := mailBody(msg, "id", "nova@example.org", []string{"Kim <kim@example.org>"}, now)
	if err != nil || strings.Contains(string(m), "\nBcc:") {
		t.Fatalf("%s %v", m, err)
	}
}

func TestALR03_WrongInput(t *testing.T) {
	b := setup(t)
	for _, in := range []channelIn{
		{Name: "", Kind: "slack", Severity: Warning, Secret: &Secret{URL: hook}},
		{Name: "a", Kind: "sms", Severity: Warning, Secret: &Secret{URL: hook}},
		{Name: "a", Kind: "slack", Severity: "loud", Secret: &Secret{URL: hook}},
		{Name: "a", Kind: "slack", Severity: Warning, Secret: &Secret{URL: "http://hooks.example.org/x"}},
		{Name: "a", Kind: "webhook", Severity: Warning, Secret: &Secret{URL: "https://169.254.169.254/latest"}},
		{Name: "a", Kind: "telegram", Severity: Warning, Config: Config{Target: "../x"}, Secret: &Secret{Key: "1:2"}},
		{Name: "a", Kind: "email", Severity: Warning, Config: Config{Host: "m.example.org", Port: 22, Security: "tls", From: "a@b.c", To: []string{"a@b.c"}}},
		{Name: "a", Kind: "email", Severity: Warning, Config: Config{Host: "m.example.org", Port: 25, Security: "none", From: "a@b.c", To: []string{"a@b.c"}}},
	} {
		if _, err := b.As("Owner").Confirmed().Try("alerts.channel.save", in, ""); err == nil {
			t.Errorf("accepted: %+v", in)
		}
	}
}
