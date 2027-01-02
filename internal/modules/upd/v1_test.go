package upd

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	data "github.com/nova-desktop/nova/internal/db/wire"
	"github.com/nova-desktop/nova/internal/fault"
	helper "github.com/nova-desktop/nova/internal/helper/upd"
	"github.com/nova-desktop/nova/internal/modules/alr/sender"
	names "github.com/nova-desktop/nova/internal/names/wire"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/repair"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/safemode"
	"github.com/nova-desktop/nova/internal/updater"
)

func stored(versions ...string) updater.Status {
	st := offered(updater.Version{Version: "0.2.0", Security: true})
	for i, v := range versions {
		p := updater.Previous{Version: v, At: time.Now().Add(-time.Duration(i+1) * 24 * time.Hour), Until: time.Now().Add(time.Hour)}
		if i == 0 {
			st.Previous = &p
		} else {
			st.Earlier = append(st.Earlier, p)
		}
	}
	return st
}

// The version of a test kernel is older than every release, so versions
// before it are needed here.
const older, oldest = "0.0.0-beta", "0.0.0-alpha"

func TestUPD03_T01_ChoosesAChannel(t *testing.T) {
	st := offered(updater.Version{Version: "0.2.0"})
	st.List.Versions = append(st.List.Versions, updater.Version{Version: "0.3.0", Channel: "early", Share: 100})
	k := start(t, st)
	o := k.As("Owner")
	var l []Channel
	o.Do("upd.channels", struct{}{}, "", &l)
	if len(l) != 4 || !l[0].Chosen || l[0].Offer.Version != "0.2.0" || l[2].Offer.Version != "0.3.0" || l[1].Newest != nil {
		t.Fatalf("%+v", l)
	}
	o.Do("upd.set-channel", channelIn{"early"}, "", &l)
	var s Status
	o.Do("upd.status", struct{}{}, "", &s)
	if s.Channel != "early" || s.Offer.Version != "0.3.0" {
		t.Fatalf("%+v", s)
	}
	es, err := k.Audit.Query(t.Context(), `WHERE action='upd.set-channel' AND phase='done'`)
	if err != nil || len(es) != 1 || !strings.Contains(string(es[0].Detail), "early") {
		t.Fatalf("%v %+v", err, es)
	}
	for _, c := range []string{"", "Stable", "beta", "stable\n"} {
		o.Refused("upd.set-channel", channelIn{c}, "", "INVALID")
	}
	k.As("Developer").Refused("upd.set-channel", channelIn{"early"}, "", "NO-PERMISSION")
}

func TestUPD03_T02_NeverMovesBackwards(t *testing.T) {
	st := updater.Status{List: &updater.List{Versions: []updater.Version{{Version: oldest, Channel: "long-term", Share: 100}}}}
	k := start(t, st)
	var l []Channel
	k.As("Owner").Do("upd.set-channel", channelIn{"long-term"}, "", &l)
	if !l[1].Chosen || !l[1].Behind || l[1].Offer != nil || l[1].Message != "Your version is newer than this channel. It takes effect as soon as the channel catches up." {
		t.Fatalf("%+v", l[1])
	}
}

func TestUPD03_T04_SupportEndsSoon(t *testing.T) {
	for days, want := range map[int]bool{89: true, 91: false} {
		end := time.Now().Add(time.Duration(days) * 24 * time.Hour)
		st := offered(updater.Version{Version: "0.0.0-test", SupportedUntil: end})
		st.List.Ends = map[string]time.Time{"stable": end}
		k := start(t, st)
		var s Status
		k.As("Owner").Do("upd.status", struct{}{}, "", &s)
		if s.SupportEnds != want {
			t.Errorf("%d days: %v", days, s.SupportEnds)
		}
		var l []Channel
		k.As("Owner").Do("upd.channels", struct{}{}, "", &l)
		if l[0].Ends == nil {
			t.Error("the end of the channel is not shown")
		}
	}
}

func TestUPD07_T01_GoesBackAndPauses(t *testing.T) {
	k := start(t, stored(older, oldest))
	<-k.asked // the security version installs itself first
	put(t, k.d, "state.json", updater.State{ID: "0", Phase: updater.Returned, To: "0.2.0", Started: time.Now()})
	o := k.As("Owner")
	in := BackIn{Version: older, Records: "translated", Reason: "a page is slow"}
	o.Refused("upd.back", in, older, "IDENTITY")
	o.Confirmed().Refused("upd.back", BackIn{Version: "0.0.1"}, "0.0.1", "UPD-NO-WAY-BACK")
	o.Confirmed().Refused("upd.back", BackIn{Version: older, Records: "/etc"}, older, "INVALID")
	o.Confirmed().Refused("upd.back", BackIn{Version: older, Reason: strings.Repeat("x", 301)}, older, "INVALID")
	k.As("Developer").Refused("upd.back", in, older, "NO-PERMISSION")
	var s Status
	o.Do("upd.status", struct{}{}, "", &s)
	if len(s.Earlier) != 2 || s.Earlier[1].Version != oldest || s.Paused {
		t.Fatalf("%+v", s.Earlier)
	}
	var err error
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if _, err = o.Confirmed().Try("upd.back", in, older); err == nil {
			break
		}
		if time.Now().After(end) { // the first job has to end
			t.Fatal(err)
		}
	}
	if a := <-k.asked; a.Do != updater.DoBack || a.Version != older || a.Records != updater.Translated || a.Why != "a page is slow" {
		t.Fatalf("%+v", a)
	}
	put(t, k.d, "state.json", updater.State{ID: "1", Phase: updater.Kept, Back: true, From: "0.0.0-test", To: older, Why: "a page is slow", Lost: &updater.Loss{Days: 11, People: 2, Projects: 1}, Started: time.Now()})
	o.Do("upd.check", struct{}{}, "", nil)
	ev := k.events("nova.downgraded")
	if len(ev) != 1 || ev[0]["from"] != "0.0.0-test" || ev[0]["to"] != older || ev[0]["reason"] != "a page is slow" {
		t.Fatalf("%+v", ev)
	}
	es, err := k.Audit.Query(t.Context(), `WHERE action='upd.back' AND person_name='NOVA'`)
	if err != nil || len(es) != 1 || !strings.Contains(string(es[0].Detail), `"lostDays":11`) {
		t.Fatalf("%v %+v", err, es)
	}
	if o.Do("upd.status", struct{}{}, "", &s); !s.Paused {
		t.Fatal("updates by themselves are not paused")
	}
	s = Status{}
	if o.Do("upd.go-on", struct{}{}, "", &s); s.Paused {
		t.Fatal("still paused")
	}
}

func TestUPD07_PausedUpdatesDoNotStart(t *testing.T) {
	dir := stored()
	k := start(t, updater.Status{})
	if err := k.Tx(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO upd_facts VALUES ('paused','1') ON CONFLICT DO UPDATE SET value='1'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	put(t, k.d, "status.json", dir)
	k.As("Owner").Do("upd.check", struct{}{}, "", nil)
	k.none("while it is paused")
	k.As("Owner").Do("upd.go-on", struct{}{}, "", nil)
	k.As("Owner").Do("upd.check", struct{}{}, "", nil)
	<-k.asked
}

func attacked() updater.Status {
	st := stored(older)
	st.List = nil
	return warned(st, updater.Notice{ID: "N-9", Severity: "critical", Title: "Sign-in", Before: "0.0.0-c"})
}

func TestUPD07_T03_HoleNeedsAnotherYesAndTheTunnel(t *testing.T) {
	k := start(t, attacked())
	closed := 0
	k.Provide("ins.tunnel-only", func(context.Context) error { closed++; return nil })
	o := k.As("Owner")
	if f := o.Confirmed().Refused("upd.back", BackIn{Version: older}, older, "UPD-07-E2"); f.Message != "This version has a hole that is being attacked." || closed != 0 {
		t.Fatal(f.Message, closed)
	}
	o.Confirmed().Do("upd.back", BackIn{Version: older, Hole: true}, older, nil)
	if a := <-k.asked; closed != 1 || !a.Tunnel {
		t.Fatal("NOVA is still open")
	}
}

func TestUPD07_HoleIsRefusedWhileOpenToOutside(t *testing.T) {
	k := start(t, attacked())
	k.Provide("ins.public", func() bool { return true })
	k.As("Owner").Confirmed().Refused("upd.back", BackIn{Version: older, Hole: true}, older, "UPD-07-E2")
	k.none("open to outside")
}

func TestUPD07_T02_LookTellsWhatIsLost(t *testing.T) {
	st := stored(older)
	st.List = nil
	k := start(t, st)
	go func() {
		a := <-k.asked
		put(t, k.d, "look.json", updater.Look{Version: a.Version, At: time.Now().Add(time.Second), Lost: &updater.Loss{Days: 3}, Reason: "newer form"})
	}()
	var l LookOut
	k.As("Owner").Do("upd.look-back", versionIn{older}, "", &l)
	if l.Translated || l.Lost.Days != 3 || l.Message != "These records cannot be read by the older version. Only the state of that time can be used, and its age is shown." {
		t.Fatalf("%+v", l)
	}
	k.As("Owner").Refused("upd.look-back", versionIn{"../x"}, "", "UPD-NO-WAY-BACK")
}

// healthy gives the module parts that answer as the test wants.
func healthy(t *testing.T, sick map[string]error) (*coretest.Kit, *module, chan string) {
	t.Helper()
	var m *module
	k := coretest.New(t, Register, func(k *core.Kernel) error {
		x, _ := core.Use[SupportFacts](k, "upd.facts")
		m = x.(*module)
		m.self.ask = func(_ context.Context, p string) error { return sick[p] }
		m.self.awake = func(string) bool { return true }
		return nil
	})
	restarted := make(chan string, 9)
	ops.Handle(k.Helper, helper.OpRestart, func(_ *ops.Call, in helper.RestartIn) (struct{}, error) { restarted <- in.Part; return struct{}{}, nil })
	ops.Handle(k.Helper, "ins.repair-check", func(*ops.Call, struct{}) (repair.Report, error) {
		return repair.Report{Version: "1", Files: 3, Findings: []repair.Finding{}, Kept: []string{}}, nil
	})
	return k, m, restarted
}

func count(t *testing.T, k *coretest.Kit, name string) (n int) {
	t.Helper()
	if err := k.Volatile.Read().QueryRow(`SELECT count(*) FROM events WHERE name=?`, name).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestUPD05_T02_SilentPartIsRestartedAndToldOnce(t *testing.T) {
	sick := map[string]error{"broker": errors.New("timeout"), "web": errors.New("nothing listens")}
	k, m, restarted := healthy(t, sick)
	for range 3 {
		m.self.tick(t.Context())
	}
	if len(restarted) != 1 || <-restarted != "broker" || count(t, k, "nova.unhealthy") != 2 {
		t.Fatalf("%d restarts, %d events", len(restarted), count(t, k, "nova.unhealthy"))
	}
	var s Self
	k.As("Owner").Do("upd.self", SelfIn{Details: true}, "", &s)
	i := slices.IndexFunc(s.Parts, func(p Part) bool { return p.ID == "broker" })
	if s.OK || s.Parts[i].State != silent || s.Parts[i].Message != "The part for container access does not answer." || s.Parts[i].Detail == "" {
		t.Fatalf("%+v", s.Parts[i])
	}
	delete(sick, "broker")
	m.self.tick(t.Context())
	sick["broker"] = errors.New("again")
	m.self.tick(t.Context())
	if len(restarted) != 1 {
		t.Fatal("a second outage is not handled")
	}
	k.As("Developer").Refused("upd.self", SelfIn{}, "", "NO-PERMISSION")
}

func TestUPD05_SleepingPartsAreNotWoken(t *testing.T) {
	_, m, _ := healthy(t, nil)
	asked := map[string]int{}
	m.self.ask = func(_ context.Context, p string) error { asked[p]++; return nil }
	m.self.awake = func(string) bool { return false }
	m.self.tick(t.Context())
	if asked["records"] != 1 || asked["helper"]+asked["broker"]+asked["data"] != 0 {
		t.Fatal(asked)
	}
	m.self.rested = time.Now().Add(-time.Hour)
	if m.self.tick(t.Context()); asked["broker"] != 1 {
		t.Fatal("sleeping parts are never asked")
	}
}

func TestUPD05_RealQuestionToTheRecords(t *testing.T) {
	_, m, _ := healthy(t, nil)
	if err := m.self.question(t.Context(), "records"); err != nil {
		t.Fatal(err)
	}
}

// The parts without tickets answer in their own way, and that is no silence.
func TestUPD05_RealQuestionToTheOtherParts(t *testing.T) {
	_, m, _ := healthy(t, nil)
	// The name of a socket has to be short.
	dir, err := os.MkdirTemp("/tmp", "nv-upd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	m.k.Dirs.Run = dir
	me := uint32(os.Getuid()) //nolint:gosec // never negative here
	listen := func(part string) net.Listener {
		l, err := rpc.Listen(filepath.Join(m.k.Dirs.Run, part+".sock"), 0o600)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	a, b, c := listen("sender"), listen("data"), listen("names")
	go func() { _ = sender.Serve(t.Context(), a, sender.New(), me, slog.Default(), true) }()
	go func() { _ = data.Serve(t.Context(), b, me, slog.Default(), true) }()
	go func() { _ = names.Serve(t.Context(), c, me, slog.Default(), names.Options{Dev: true, Proofs: t.TempDir()}) }()
	for _, part := range []string{"sender", "data", "names"} {
		if err := m.self.question(t.Context(), part); err != nil {
			t.Errorf("%s: %v", part, err)
		}
	}
	_ = a.Close()
	if err := m.self.question(t.Context(), "sender"); err == nil {
		t.Error("nobody listens, and it counts as an answer")
	}
}

func TestUPD05_RestartsOnlyPartsOnDemand(t *testing.T) {
	k, _, restarted := healthy(t, nil)
	o := k.As("Owner")
	o.Refused("upd.restart-part", PartIn{"broker"}, "", "CONFIRM")
	for _, p := range []string{"web", "helper", "ssh.service", "records"} {
		o.Refused("upd.restart-part", PartIn{p}, p, "INVALID")
	}
	o.Do("upd.restart-part", PartIn{"broker"}, "broker", nil)
	if <-restarted != "broker" {
		t.Fatal("another part")
	}
}

func TestUPD05_T03_NamesTheCauseOfMemory(t *testing.T) {
	_, m, _ := healthy(t, nil)
	proc := t.TempDir()
	m.self.proc = proc
	process := func(pid, comm, arg string, kb string) {
		d := filepath.Join(proc, pid)
		_ = os.MkdirAll(d, 0o755)
		_ = os.WriteFile(filepath.Join(d, "comm"), []byte(comm+"\n"), 0o600)
		_ = os.WriteFile(filepath.Join(d, "cmdline"), []byte("/usr/bin/nova\x00"+arg+"\x00"), 0o600)
		_ = os.WriteFile(filepath.Join(d, "status"), []byte("Name:\tx\nRssAnon:\t  "+kb+" kB\n"), 0o600)
	}
	process("10", "nova", "core", "40960")
	process("11", "postgres", "", "999999")
	by, shells := m.self.used()
	if x := m.self.memory(t.Context(), by, shells, 0); x.Over || x.Used != 40*mb || x.Promised != 110*mb {
		t.Fatalf("%+v", x)
	}
	process("10", "nova", "core", "204800")
	by, shells = m.self.used()
	if x := m.self.memory(t.Context(), by, shells, 300*mb); !x.Over || x.Cause != "history" {
		t.Fatalf("%+v", x)
	}
	if x := m.self.memory(t.Context(), by, shells, 0); x.Cause != "core" {
		t.Fatalf("%+v", x)
	}
	process("12", "nova-keeper", "", "204800")
	by, shells = m.self.used()
	if x := m.self.memory(t.Context(), by, shells, 0); x.Cause != "shells" || x.Shells != 1 {
		t.Fatalf("%+v", x)
	}
}

func TestUPD06_StateAndRecord(t *testing.T) {
	dir := t.TempDir()
	d := paths.Dev(dir)
	if err := os.MkdirAll(d.Core(), 0o700); err != nil {
		t.Fatal(err)
	}
	since := time.Now().Add(-time.Hour).UTC()
	if err := safemode.Save(d, safemode.Mark{Last: &safemode.Span{Since: since, Until: since.Add(time.Minute), By: "anna", Reason: "the page hangs"}, Off: []safemode.Off{{Module: "CTR", Note: "hangs"}}}); err != nil {
		t.Fatal(err)
	}
	k := coretest.NewIn(t, dir, Register, func(k *core.Kernel) error {
		k.Provide("aut.missed", func(_ context.Context, a, b time.Time) ([]string, error) { return []string{"Nightly report"}, nil })
		return nil
	})
	var s SafeState
	k.As("Owner").Do("upd.safe-mode", struct{}{}, "", &s)
	if s.Active || s.Last == nil || len(s.Off) != 1 || len(s.Missed) != 1 || s.On == nil || s.Broken == nil {
		t.Fatalf("%+v", s)
	}
	es, err := k.Audit.Query(t.Context(), `WHERE action='upd.safe-mode-end'`)
	if err != nil || len(es) != 1 || !strings.Contains(string(es[0].Detail), "the page hangs") {
		t.Fatalf("%v %+v", err, es)
	}
	k.As("Viewer").Refused("upd.safe-mode", struct{}{}, "", "NO-PERMISSION")
}

func TestUPD10_T01_NothingLeavesUnseen(t *testing.T) {
	k, m, _ := healthy(t, map[string]error{"broker": errors.New("x")})
	if _, err := k.Records.Exec(t.Context(), `CREATE TABLE iam_identity (id TEXT, name TEXT, login TEXT, account TEXT, state TEXT, created_at TEXT);
INSERT INTO iam_identity VALUES ('1','Anna Lee','anna','alee','active','1')`); err != nil {
		t.Fatal(err)
	}
	m.k.Log.Error("a file cannot be opened", "path", "/home/alee/Tax 2025.ods", "by", "Anna Lee", "from", "203.0.113.9", "password", "password=hunter2hunter2")
	m.k.Log.Info("unimportant /srv/info")
	o := k.As("Owner")
	var f Facts
	o.Do("upd.facts.collect", FactsIn{Contains: []string{"versions", "states", "settings", "errors"}}, "", &f)
	all, lost := "", false
	for _, p := range f.Parts {
		all += p.Text + p.Missing + "\n"
		lost = lost || p.Missing == "The part of container access is missing."
	}
	for _, bad := range []string{"Anna", "alee", "Tax", "203.0.113.9", "hunter2", "/srv/info"} {
		if strings.Contains(all, bad) {
			t.Errorf("%q is in the package:\n%s", bad, all)
		}
	}
	if !lost || !strings.Contains(all, "[person 1]") || f.Hours != 24 {
		t.Errorf("%v\n%s", lost, all)
	}
	if l, _ := m.StoredFacts(t.Context()); len(l) != 0 {
		t.Fatal("it was stored before anybody saw it")
	}
	o.Refused("upd.facts.store", StoreIn{ID: f.ID, Parts: []string{"secrets"}}, "", "INVALID")
	o.Refused("upd.facts.store", StoreIn{ID: f.ID, Parts: []string{"versions"}, Without: []string{" "}}, "", "INVALID")
	k.As("Administrator").Refused("upd.facts.store", StoreIn{ID: f.ID, Parts: []string{"versions"}}, "", "UPD-FACTS-GONE")
	var file FactFile
	o.Do("upd.facts.store", StoreIn{ID: f.ID, Parts: []string{"versions", "errors"}, Without: []string{"CANNOT be opened"}}, "", &file)
	x, err := m.FactsText(t.Context(), file.Name)
	if err != nil || strings.Contains(x.Text, "cannot be opened") || strings.Contains(x.Text, "== states ==") || !strings.Contains(x.Text, "== versions ==") {
		t.Fatalf("%v\n%s", err, x.Text)
	}
	for _, n := range []string{"../records.db", "nova-facts-20260101-000000.txt", "", "/etc/passwd"} {
		o.Refused("upd.facts.get", fileIn{n}, "", fault.NotFound().Code)
		o.Refused("upd.facts.delete", fileIn{n}, "", fault.NotFound().Code)
	}
	var l []FactFile
	o.Do("upd.facts.delete", fileIn{file.Name}, "", &l)
	if len(l) != 0 {
		t.Fatal("still there")
	}
}

func TestUPD10_T05_UnfittingValues(t *testing.T) {
	k, _, _ := healthy(t, nil)
	o := k.As("Owner")
	for _, in := range []FactsIn{{Hours: -1}, {Hours: 169}, {Contains: []string{"secrets"}}} {
		o.Refused("upd.facts.collect", in, "", "INVALID")
	}
	k.As("Developer").Refused("upd.facts.collect", FactsIn{}, "", "NO-PERMISSION")
}

func TestINS15_RepairIsAnnouncedOnce(t *testing.T) {
	k := start(t, updater.Status{})
	if err := repair.Note(k.d, repair.Done{ID: "1", Found: []repair.Finding{{Name: "/usr/bin/nova"}}, PutBack: []repair.Finding{{Name: "/usr/bin/nova"}}}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		k.As("Owner").Do("upd.check", struct{}{}, "", nil)
	}
	if ev := k.events("install.repaired"); len(ev) != 1 || ev[0]["putBack"].([]any)[0] != "/usr/bin/nova" {
		t.Fatalf("%+v", ev)
	}
}
