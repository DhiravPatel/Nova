package sec

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/netip"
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
	"github.com/nova-desktop/nova/internal/helper/pkg/pkgapi"
	"github.com/nova-desktop/nova/internal/helper/prm/prmapi"
	"github.com/nova-desktop/nova/internal/helper/sec/secapi"
	"github.com/nova-desktop/nova/internal/modules/cld/cloud"
	"github.com/nova-desktop/nova/internal/modules/sec/weak"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/redact"
	"github.com/nova-desktop/nova/internal/rpc"
	worker "github.com/nova-desktop/nova/internal/worker/sec"
)

// center answers for the parts that the other sections of the Security Center
// ask: accounts, sign-ins, packages, files, the provider and the sender.
type center struct {
	*bench
	mu       sync.Mutex
	accounts secapi.Accounts
	locked   []string
	unlocks  []prmapi.UnlockIn
	groups   []prmapi.GroupsIn
	identity secapi.Identity
	sets     []secapi.IdentitySet
	signins  []secapi.Signins
	asked    []secapi.SigninsIn
	gaps     secapi.Gaps
	spans    []secapi.Span
	look     map[string]pkgapi.Look
	scan     worker.Scan
	roots    []worker.Root
	rights   []worker.RightsIn
	still    bool
	self     cloud.Self
	service  string
	newer    int
	details  []weak.Detail
	attacks  map[string]string
	matched  []weak.MatchIn
	silent   bool
	lost     bool // the records do not know a mark any more
	files    map[string]string
	prints   redact.Prints
}

func (b *center) in() func() { b.mu.Lock(); return b.mu.Unlock }

// do changes what the stand-in answers while the product may be asking it.
func (b *center) do(change func()) { defer b.in()(); change() }

// seen is a copy of what the stand-in was asked until now.
func seen[T any](b *center, l *[]T) []T { defer b.in()(); return slices.Clone(*l) }

// The provider.
func (b *center) Self() (cloud.Self, bool) { defer b.in()(); return b.self, b.self.Provider != "" }
func (b *center) Service() (string, bool)  { defer b.in()(); return b.service, b.service != "" }
func (b *center) Newer(*core.Ctx) error    { defer b.in()(); b.newer++; return nil }

// The projects.
type shop struct{ *center }

func (shop) All() []core.Object {
	return []core.Object{{Kind: "project", ID: "p1", Name: "shop", Project: "p1"}}
}
func (shop) Folder(string) string  { return "/home/robin/shop" }
func (shop) Account(string) string { return coretest.Account }
func (s shop) Of(p string) (core.Object, bool) {
	return s.All()[0], strings.HasPrefix(p, "/home/robin/shop/")
}
func (s shop) PrintsOf(context.Context, string) (redact.Prints, error) {
	defer s.in()()
	return s.prints, nil
}

func account(name string, uid int, kind string, strong ...string) secapi.Account {
	return secapi.Account{Name: name, UID: uid, Kind: kind, Shell: "/bin/bash", Login: true, Password: "set", Groups: []string{}, Strong: append([]string{}, strong...)}
}

func newCenter(t *testing.T, dir string) *center {
	t.Helper()
	b := &center{files: map[string]string{}, look: map[string]pkgapi.Look{}, attacks: map[string]string{}}
	b.accounts = secapi.Accounts{Accounts: []secapi.Account{account("root", 0, secapi.KindRoot, "uid"), account("robin", 1000, secapi.KindPerson, "sudo"), account("kim", 1001, secapi.KindPerson, "group:docker"), account("backup", 34, secapi.KindService)}, Rules: []secapi.Rule{}, Files: []string{}}
	b.accounts.Accounts[2].Groups = []string{"docker", "users"}
	b.accounts.Accounts[3].Login = false
	b.look[pkgapi.LookState] = pkgapi.Look{State: &pkgapi.State{ListsAt: time.Now(), Auto: pkgapi.Auto{On: true}}}
	b.look[pkgapi.LookRunning] = pkgapi.Look{Running: &pkgapi.Running{}}
	b.gaps.Lasting = true
	socks, err := os.MkdirTemp("/tmp", "nk")
	if err != nil {
		t.Fatal(err)
	}
	l, err := rpc.Listen(filepath.Join(socks, "s"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	b.bench = setupIn(t, dir, func(k *core.Kernel) error {
		k.Provide("cld", b)
		k.Provide("prj.where", shop{b})
		k.Provide("scr", shop{b})
		return nil
	})
	b.m.dial = rpc.Unix(filepath.Join(socks, "s"))
	b.m.read = func(n string) ([]byte, error) {
		defer b.in()()
		if s, ok := b.files[n]; ok {
			return []byte(s), nil
		}
		return nil, os.ErrNotExist
	}
	ctx, cancel := context.WithCancel(context.Background())
	srv := &rpc.Server{Allow: rpc.AllowUIDs(uint32(os.Getuid())), Handler: b.sender, Log: b.Log}
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(ctx, l) }()
	t.Cleanup(func() { cancel(); <-done; os.RemoveAll(socks) })

	h := b.Helper
	ops.Handle(h, secapi.OpAccounts, func(*ops.Call, struct{}) (secapi.Accounts, error) {
		defer b.in()()
		out := b.accounts
		out.Accounts = slices.Clone(out.Accounts)
		return out, nil
	})
	find := func(n string) *secapi.Account {
		for i := range b.accounts.Accounts {
			if b.accounts.Accounts[i].Name == n {
				return &b.accounts.Accounts[i]
			}
		}
		return nil
	}
	ops.Handle(h, prmapi.OpLock, func(_ *ops.Call, in prmapi.LockIn) (prmapi.Locked, error) {
		defer b.in()()
		if len(b.locked) > 0 && b.locked[0] == "last" {
			return prmapi.Locked{}, fault.New(409, "PRM-LAST-ADMIN-ACCOUNT", "This is the last one.", "")
		}
		b.locked = append(b.locked, in.Account)
		find(in.Account).Ended, find(in.Account).Locked = true, true
		return prmapi.Locked{Locked: true, Until: 20500}, nil
	})
	ops.Handle(h, prmapi.OpUnlock, func(_ *ops.Call, in prmapi.UnlockIn) (prmapi.Locked, error) {
		defer b.in()()
		b.unlocks = append(b.unlocks, in)
		find(in.Account).Ended = false
		return prmapi.Locked{}, nil
	})
	ops.Handle(h, prmapi.OpGroups, func(_ *ops.Call, in prmapi.GroupsIn) (prmapi.Groups, error) {
		defer b.in()()
		b.groups = append(b.groups, in)
		find(in.Account).Groups = in.Groups
		return prmapi.Groups{Groups: in.Groups, FullControl: []string{}}, nil
	})
	ops.Handle(h, secapi.OpIdentity, func(*ops.Call, struct{}) (secapi.Identity, error) { defer b.in()(); return b.identity, nil })
	ops.Handle(h, secapi.OpIdentitySet, func(_ *ops.Call, in secapi.IdentitySet) (secapi.Identity, error) {
		defer b.in()()
		b.sets = append(b.sets, in)
		b.identity.Present = true
		return b.identity, nil
	})
	ops.Handle(h, secapi.OpSignins, func(_ *ops.Call, in secapi.SigninsIn) (secapi.Signins, error) {
		defer b.in()()
		b.asked = append(b.asked, in)
		if b.lost && in.After != "" {
			return secapi.Signins{}, fault.Invalid("after", "This mark is not one of the records.")
		}
		out := secapi.Signins{Mark: "m" + itoa(len(b.asked))}
		if len(b.signins) > 0 {
			out.Signins, out.Ended, out.Tried = b.signins[0].Signins, b.signins[0].Ended, b.signins[0].Tried
			b.signins = b.signins[1:]
		}
		return out, nil
	})
	ops.Handle(h, secapi.OpGaps, func(_ *ops.Call, in secapi.GapsIn) (secapi.Gaps, error) {
		defer b.in()()
		b.spans = in.Spans
		return b.gaps, nil
	})
	ops.Handle(h, pkgapi.OpLook, func(_ *ops.Call, in pkgapi.LookIn) (pkgapi.Look, error) { defer b.in()(); return b.look[in.What], nil })
	ops.Handle(b.Worker, worker.OpScan, func(_ *ops.Call, in worker.ScanIn) (worker.Scan, error) {
		defer b.in()()
		b.roots = append(b.roots, in.Roots...)
		return b.scan, nil
	})
	ops.Handle(b.Worker, worker.OpScanRights, func(_ *ops.Call, in worker.RightsIn) (worker.RightsOut, error) {
		defer b.in()()
		b.rights = append(b.rights, in)
		return worker.RightsOut{Before: "0644", Still: b.still}, nil
	})
	return b
}

func (b *center) sender(_ context.Context, _ rpc.Peer, r rpc.Request, _ *rpc.Stream) (any, error) {
	defer b.in()()
	if b.silent {
		return nil, fault.New(502, "SEC-WEAK-SILENT", "The source did not answer.", "")
	}
	switch r.Op {
	case weak.OpMatch:
		var in weak.MatchIn
		_ = json.Unmarshal(r.Params, &in)
		b.matched = append(b.matched, in)
		out := weak.Matched{}
		for _, p := range in.Packages {
			l := []weak.Mark{}
			for _, d := range b.details {
				if _, ok := d.Fixed[p.Name]; ok {
					l = append(l, weak.Mark{ID: d.ID, Modified: "1"})
				}
			}
			out.Marks = append(out.Marks, l)
		}
		return out, nil
	case weak.OpDetails:
		var in weak.DetailsIn
		_ = json.Unmarshal(r.Params, &in)
		out := weak.Details{}
		for _, d := range b.details {
			if slices.Contains(in.IDs, d.ID) {
				out.Details = append(out.Details, d)
			}
		}
		return out, nil
	case weak.OpAttacks:
		return weak.Attacks{Date: "2026-12-30", Days: maps.Clone(b.attacks)}, nil
	}
	return nil, fault.NotFound()
}

// ---- SEC-12 -----------------------------------------------------------------------

func TestSEC12_T01_AccountsWithTheirWays(t *testing.T) {
	b := newCenter(t, t.TempDir())
	b.do(func() { b.accounts.Accounts[3].Login, b.accounts.Accounts[3].Password = true, "set" })
	b.do(func() { b.accounts.Accounts = append(b.accounts.Accounts, account("www", 33, secapi.KindService)) })
	b.do(func() { b.accounts.Accounts[4].Login = false })
	o := b.As("Owner")
	var l Accounts
	o.Do("security.accounts.list", map[string]any{}, "", &l)
	names := []string{}
	for _, a := range l.Accounts {
		names = append(names, a.Name)
	}
	// Services with a shell are shown among the people too.
	if fmt.Sprint(names) != "[root robin kim backup]" || l.Accounts[1].People[0].Name != "Robin" || l.Accounts[0].Fixed != "root" || l.Accounts[3].Marks[0] != "service-with-shell" {
		t.Fatalf("%+v", l.Accounts)
	}
	l = Accounts{}
	o.Do("security.accounts.list", map[string]any{"show": "services"}, "", &l)
	if len(l.Accounts) != 2 {
		t.Errorf("%+v", l.Accounts)
	}
	o.Refused("security.accounts.list", map[string]any{"show": "everybody"}, "", "INVALID") // T05
	b.As("Developer").Refused("security.accounts.list", map[string]any{}, "", "NO-PERMISSION")
	b.As("Developer").Confirmed().Refused("security.accounts.lock", map[string]any{"account": "kim"}, "kim", "NO-PERMISSION") // T06
}

func TestSEC12_T02_RuleWithNamesThatAreGone(t *testing.T) {
	b := newCenter(t, t.TempDir())
	no := []string{}
	b.do(func() {
		b.accounts.Rules = []secapi.Rule{{Kind: "user", Name: "ghost", Missing: true, All: true, Root: true, Accounts: no, As: no, Hosts: no, Commands: []secapi.Command{}, Files: []string{"/etc/sudoers.d/old"}},
			{Kind: "user", Name: "kim", Root: true, Accounts: []string{"kim"}, As: no, Hosts: no, Files: no, Commands: []secapi.Command{{Text: "/usr/bin/vim", Root: "starts"}}}}
	})
	var l Accounts
	b.As("Owner").Do("security.accounts.list", map[string]any{}, "", &l)
	if l.Problem == nil || l.Problem.Message != "This rule uses names that do not exist any more." {
		t.Fatalf("%+v", l.Problem)
	}
	c, cancel := b.m.system(context.Background(), "security.checks", "SEC-12")
	defer cancel()
	f, err := b.m.checkRules(c)
	if err != nil || len(f) != 2 || f[0].Check != "sudo-dangling" || f[1].Check != "sudo-hidden-root" {
		t.Errorf("%+v %v", f, err)
	}
	b.do(func() { b.accounts.RulesProblem = "syntax" })
	if _, err := b.m.checkRules(c); err == nil {
		t.Error("rules that could not be read count as good")
	}
}

func TestSEC12_T04_T08_T09_LockAndBackAfterRestart(t *testing.T) {
	dir := t.TempDir()
	var id string
	t.Run("lock", func(t *testing.T) {
		b := newCenter(t, dir)
		o := b.As("Owner").Confirmed()
		o.Refused("security.accounts.lock", map[string]any{"account": "root"}, "root", "SEC-ACCOUNT-SYSTEM")
		o.Confirmed().Refused("security.accounts.lock", map[string]any{"account": "nobody-here"}, "nobody-here", "NOT-FOUND")
		b.do(func() {
			b.accounts.Accounts = append(b.accounts.Accounts, account(coretest.Account, 1005, secapi.KindPerson))
		})
		o.Confirmed().Refused("security.accounts.lock", map[string]any{"account": coretest.Account}, coretest.Account, "SEC-ACCOUNT-OWN")
		b.do(func() { b.locked = []string{"last"} })
		o.Confirmed().Refused("security.accounts.lock", map[string]any{"account": "kim"}, "kim", "PRM-LAST-ADMIN-ACCOUNT")
		b.do(func() { b.locked = nil })
		var d accountDone
		o.Confirmed().Do("security.accounts.lock", map[string]any{"account": "kim"}, "kim", &d)
		id = d.ID
		if e := b.heard("account.changed"); e.Data["account"] != "kim" || e.Data["change"] != "locked" {
			t.Errorf("%+v", e)
		}
	})
	t.Run("back", func(t *testing.T) {
		b := newCenter(t, dir)
		b.do(func() { b.accounts.Accounts[2].Ended = true })
		o := b.As("Owner").Confirmed()
		o.Refused("security.accounts.back", map[string]any{"id": id, "account": "robin"}, "robin", "NOT-FOUND")
		o.Confirmed().Do("security.accounts.back", map[string]any{"id": id, "account": "kim"}, "kim", nil)
		if len(seen(b, &b.unlocks)) != 1 || seen(b, &b.unlocks)[0].Until != 20500 {
			t.Errorf("%+v", seen(b, &b.unlocks))
		}
		o.Confirmed().Refused("security.accounts.back", map[string]any{"id": id, "account": "kim"}, "kim", "NOT-FOUND")
		var d accountDone
		o.Confirmed().Do("security.accounts.group-remove", map[string]any{"account": "kim", "group": "docker"}, "kim", &d)
		o.Confirmed().Refused("security.accounts.group-remove", map[string]any{"account": "kim", "group": "docker"}, "kim", "INVALID")
		o.Confirmed().Do("security.accounts.back", map[string]any{"id": d.ID, "account": "kim"}, "kim", nil)
		if n := len(seen(b, &b.groups)); n != 2 || seen(b, &b.groups)[0].Strong || fmt.Sprint(seen(b, &b.groups)[0].Groups) != "[users]" || !seen(b, &b.groups)[1].Strong || !slices.Contains(seen(b, &b.groups)[1].Groups, "docker") {
			t.Errorf("%+v", seen(b, &b.groups))
		}
	})
}

func TestSEC12_UnusedOnlyAfterThreeMonths(t *testing.T) {
	b := newCenter(t, t.TempDir())
	a := account("old", 1009, secapi.KindPerson)
	now := b.now()
	has := func(seen, since string) bool {
		return slices.ContainsFunc(b.m.marksOf(a, []Somebody{{ID: "x"}}, seen, since), func(f Finding) bool { return f.Check == "account-unused" })
	}
	long, short := core.FormatTime(now.Add(-100*24*time.Hour)), core.FormatTime(now.Add(-10*24*time.Hour))
	if has("", "") || has("", short) || !has("", long) || has(short, long) || !has(long, long) {
		t.Error("an account is called unused without knowing it")
	}
	a.Password = "empty"
	if f := b.m.marksOf(a, nil, "", ""); f[0].Check != "account-empty-password" || f[0].Severity != Critical {
		t.Errorf("%+v", f)
	}
}

func TestSEC12_FullControlIsAnnounced(t *testing.T) {
	b := newCenter(t, t.TempDir())
	b.m.noteFull(context.Background())
	b.do(func() {
		b.accounts.Accounts = append(b.accounts.Accounts, account("eve", 1010, secapi.KindPerson, "sudo"))
	})
	b.m.noteFull(context.Background())
	if e := b.heard("account.changed"); e.Data["account"] != "eve" || e.Data["change"] != "got-full-control" {
		t.Errorf("%+v", e)
	}
}

func TestCLD10_ConsoleAccounts(t *testing.T) {
	b := newCenter(t, t.TempDir())
	c, cancel := b.m.system(context.Background(), "security.checks", "SEC-12")
	defer cancel()
	b.do(func() { b.accounts.Accounts[2].Password = "none" })
	if l, err := b.m.ConsoleAccounts(c); err != nil || fmt.Sprint(l) != "[root robin]" {
		t.Error(l, err)
	}
	b.do(func() { b.accounts.Accounts[2].Password = "unknown" })
	if _, err := b.m.ConsoleAccounts(c); err == nil {
		t.Error("something is claimed that is not known")
	}
}

// ---- SEC-17 -----------------------------------------------------------------------

func TestSEC17_IdentityOfTheMachine(t *testing.T) {
	b := newCenter(t, t.TempDir())
	o := b.As("Owner").Confirmed()
	set := func(allow string, more ...any) map[string]any {
		m := map[string]any{"allow": allow, "accounts": []string{}, "known": []string{}, "reason": "why"}
		for i := 0; i < len(more); i += 2 {
			m[more[i].(string)] = more[i+1]
		}
		return m
	}
	o.Refused("security.identity.set", set("nobody"), "identity", "SEC-NO-IDENTITY-SERVICE")
	b.do(func() { b.service, b.self = "aws", cloud.Self{Provider: "aws", RoleKnown: true, Older: "yes"} })
	var i Identity
	o.Do("security.identity.get", struct{}{}, "", &i)
	if i.State != "none" {
		t.Errorf("T04: %+v", i)
	}
	o.Confirmed().Refused("security.identity.set", set("nobody"), "identity", "SEC-NO-IDENTITY")
	b.do(func() { b.self.Role = "web-role" })
	b.do(func() { b.identity = secapi.Identity{Usable: true, Seen: []string{"backup", "root"}} })
	o.Confirmed().Refused("security.identity.set", set("some"), "identity", "INVALID") // T05
	o.Confirmed().Refused("security.identity.set", set("chosen"), "identity", "INVALID")
	b.As("Developer").Confirmed().Refused("security.identity.set", set("nobody"), "identity", "NO-PERMISSION") // T06
	if f := o.Confirmed().Refused("security.identity.set", set("nobody"), "identity", "SEC-17-E1"); f.Message != `"backup" uses the cloud identity.` {
		t.Error(f.Message) // T02
	}
	if len(seen(b, &b.sets)) != 0 {
		t.Error("something was changed all the same")
	}
	o.Confirmed().Do("security.identity.set", set("chosen", "accounts", []string{"backup"}), "identity", nil)
	if s := seen(b, &b.sets)[0]; s.Mode != secapi.IdentityGuard || fmt.Sprint(s.Accounts) != "[backup]" || s.Containers {
		t.Errorf("%+v", s)
	}
	// After a restart of the server the table is loaded again.
	b.do(func() { b.identity.Present = false })
	b.m.guardIdentity(context.Background())
	if len(seen(b, &b.sets)) != 2 || fmt.Sprint(seen(b, &b.sets)[1]) != fmt.Sprint(seen(b, &b.sets)[0]) {
		t.Errorf("%+v", seen(b, &b.sets))
	}
	b.m.guardIdentity(context.Background())
	if len(seen(b, &b.sets)) != 2 {
		t.Error("the table is loaded without a need")
	}
	o.Confirmed().Do("security.identity.set", set("nobody", "known", []string{"backup"}), "identity", nil)
	o.Confirmed().Do("security.identity.set", set("all"), "identity", nil) // T08
	if s := seen(b, &b.sets)[3]; s.Mode != secapi.IdentityWatch {
		t.Errorf("%+v", s)
	}
	o.Confirmed().Do("security.identity.newer", struct{}{}, "identity", nil)
	if newer := func() int { defer b.in()(); return b.newer }(); newer != 1 {
		t.Error("T03")
	}
}

// ---- SEC-07 -----------------------------------------------------------------------

func ssh(at time.Time, account, from, ref string) secapi.Signin {
	return secapi.Signin{Ref: ref, Kind: secapi.ViaSSH, At: at, Account: account, From: netip.MustParseAddr(from), Method: "publickey", Fingerprint: print1}
}

func TestSEC07_T01_T03_VisitsMarksAndFolding(t *testing.T) {
	b := newCenter(t, t.TempDir())
	ctx := context.Background()
	day := b.now().Add(-48 * time.Hour).UTC().Truncate(24 * time.Hour).Add(9 * time.Hour)
	var old []secapi.Signin
	for i := range 30 {
		old = append(old, ssh(day.Add(time.Duration(i)*time.Minute), "robin", "203.0.113.5", "r"+itoa(i)))
	}
	b.do(func() {
		b.signins = []secapi.Signins{{Signins: old, Ended: []secapi.Ended{{Ref: "r29", At: day.Add(time.Hour)}}, Tried: []secapi.Tried{{Day: day.Format(time.DateOnly), From: netip.MustParseAddr("192.0.2.1"), Count: 7}}}}
	})
	b.m.readVisits(ctx)
	o := b.As("Owner")
	var v Visits
	o.Do("security.signins.list", map[string]any{}, "", &v)
	if len(v.Visits) != 1 || v.Visits[0].Count != 30 || v.Visits[0].Ended == "" || len(v.Visits[0].Marks) != 0 || v.Visits[0].Name != "Robin" || len(v.Failures) != 1 || v.Failures[0].Count != 7 {
		t.Fatalf("%+v", v)
	}
	if seen(b, &b.asked)[0].Since.IsZero() {
		t.Error("the first look has no beginning")
	}
	// Another place, another account, raised rights.
	b.do(func() {
		b.signins = []secapi.Signins{{Signins: []secapi.Signin{ssh(b.now().Add(-time.Hour), "robin", "198.51.100.77", "x1"), ssh(b.now().Add(-time.Minute), "robin", "203.0.113.200", "x2"),
			{Ref: "x3", Kind: secapi.ViaRaise, At: b.now(), Account: "robin", As: "root", Program: "/usr/bin/apt"}}}}
	})
	b.m.readVisits(ctx)
	if seen(b, &b.asked)[1].After != "m1" {
		t.Errorf("%+v", seen(b, &b.asked))
	}
	e := b.heard("login.unusual")
	if e.Data["account"] != "robin" || e.Data["origin"] != "198.51.100.77" || fmt.Sprint(e.Data["reason"]) != "[new-place]" {
		t.Errorf("%+v", e)
	}
	if e := b.heard("login.unusual"); fmt.Sprint(e.Data["reason"]) != "[first-raise]" {
		t.Errorf("%+v", e)
	}
	v = Visits{}
	o.Do("security.signins.list", map[string]any{"show": "all", "period": "year"}, "", &v)
	if len(v.Visits) != 4 {
		t.Errorf("%+v", v.Visits)
	}
	o.Refused("security.signins.list", map[string]any{"show": "some"}, "", "INVALID") // T05
	o.Refused("security.signins.list", map[string]any{"period": "century"}, "", "INVALID")
	b.As("Developer").Refused("security.signins.list", map[string]any{}, "", "NO-PERMISSION") // T06
	// Only the person concerned answers.
	o.Refused("security.signins.other", map[string]any{"id": v.Visits[0].ID}, "", "NOT-FOUND")
	robin := b.Person(core.Person{ID: "p7", Name: "Robin", Account: "robin", Roles: []string{"Viewer"}})
	robin.Do("security.signins.other", map[string]any{"id": v.Visits[0].ID}, "", nil)
	c, cancel := b.m.system(ctx, "security.checks", "SEC-07")
	defer cancel()
	if f, err := b.m.checkSignins(c); err != nil || len(f) != 1 || f[0].Check != "sign-in-denied" {
		t.Errorf("%+v %v", f, err)
	}
}

// When the records do not know the mark any more, the last days are read once
// more. What was counted then does not count twice.
func TestSEC07_ReadAgainCountsOnce(t *testing.T) {
	b := newCenter(t, t.TempDir())
	day := b.now().Add(-24 * time.Hour).UTC().Format(time.DateOnly)
	tried := func(ip string, n int) secapi.Tried {
		return secapi.Tried{Day: day, From: netip.MustParseAddr(ip), Count: n}
	}
	read := func(l ...secapi.Tried) int {
		b.do(func() { b.signins = []secapi.Signins{{Tried: l}} })
		b.m.readVisits(t.Context())
		var v Visits
		b.As("Owner").Do("security.signins.list", map[string]any{}, "", &v)
		if len(v.Failures) != 1 {
			t.Fatalf("%+v", v.Failures)
		}
		return v.Failures[0].Count
	}
	if n := read(tried("192.0.2.1", 7)); n != 7 {
		t.Fatal(n)
	}
	b.do(func() { b.lost = true })
	if n := read(tried("192.0.2.1", 9), tried("192.0.2.2", 1)); n != 10 {
		t.Errorf("%d attempts instead of 10", n)
	}
	b.do(func() { b.lost = false })
	if n := read(tried("192.0.2.1", 2)); n != 12 { // new ones are added as before
		t.Errorf("%d attempts instead of 12", n)
	}
}

func TestSEC07_T02_Gap(t *testing.T) {
	b := newCenter(t, t.TempDir())
	ctx := context.Background()
	for range 3 {
		b.m.readVisits(ctx)
		b.pass(10 * time.Minute)
	}
	b.pass(time.Hour)
	b.do(func() { b.gaps.Since = b.now().Add(-90 * 24 * time.Hour) })
	b.m.lookForGaps(ctx)
	if len(seen(b, &b.spans)) != 3 {
		t.Fatalf("%+v", seen(b, &b.spans))
	}
	b.do(func() { b.gaps.Empty = b.spans[1:] })
	b.m.lookForGaps(ctx)
	var v Visits
	b.As("Owner").Do("security.signins.list", map[string]any{}, "", &v)
	want := "There are no records between " + b.gaps.Empty[0].From.Local().Format("15:04") + " and " + b.gaps.Empty[1].To.Local().Format("15:04") + "."
	if v.Problem == nil || v.Problem.Code != "SEC-07-E1" || v.Problem.Message != want || len(v.Gaps) != 1 {
		t.Fatalf("%+v", v.Problem)
	}
	// Nearly all records are gone at once.
	b.do(func() { b.gaps.Empty, b.gaps.Since = nil, b.now().Add(-time.Hour) })
	b.m.lookForGaps(ctx)
	v = Visits{}
	b.As("Owner").Do("security.signins.list", map[string]any{}, "", &v)
	if len(v.Gaps) != 2 || !slices.ContainsFunc(v.Gaps, func(g Gap) bool { return g.Start }) {
		t.Errorf("%+v", v.Gaps)
	}
}

// ---- SEC-08 -----------------------------------------------------------------------

const status = `Package: libssl3t64
Status: install ok installed
Source: openssl
Version: 3.0.13-0ubuntu3.1

Package: openssl
Status: install ok installed
Version: 3.0.13-0ubuntu3.1

Package: gone
Status: deinstall ok config-files
Version: 1

Package: linux-modules-6.8.0-51-generic
Status: install ok installed
Source: linux
Version: 6.8.0-51.52

Package: bash
Status: install ok installed
Version: 5.2.21-2ubuntu4
`

func (b *center) ubuntu() {
	b.do(func() {
		b.files["/etc/os-release"] = "ID=ubuntu\nVERSION_ID=\"24.04\"\nVERSION=\"24.04.1 LTS (Noble Numbat)\"\n"
	})
	b.do(func() { b.files["/var/lib/dpkg/status"] = status })
	b.do(func() {
		b.details = []weak.Detail{{ID: "UBUNTU-CVE-2024-1111", Names: []string{"CVE-2024-1111"}, Title: "A hole", Severity: "high", Fixed: map[string]string{"openssl": "3.0.13-0ubuntu3.4"}},
			{ID: "USN-1", Names: []string{"CVE-2024-1111"}, Severity: "moderate", Fixed: map[string]string{"openssl": "3.0.13-0ubuntu3.4"}},
			{ID: "UBUNTU-CVE-2024-2222", Names: []string{"CVE-2024-2222"}, Severity: "low", Fixed: map[string]string{"bash": ""}}}
	})
	b.do(func() { b.attacks["CVE-2024-1111"] = "2024-07-01" })
	b.do(func() {
		b.look[pkgapi.LookUpdates] = pkgapi.Look{Updates: []pkgapi.Update{{Name: "libssl3t64", From: "3.0.13-0ubuntu3.1", To: "3.0.13-0ubuntu3.4", Kind: pkgapi.Security}, {Name: "zlib1g", From: "1", To: "2", Kind: pkgapi.Version}}}
	})
	b.do(func() {
		b.look[pkgapi.LookRunning] = pkgapi.Look{Running: &pkgapi.Running{Users: map[string][]pkgapi.User{"libssl3t64": {{Kind: "service", Name: "caddy.service"}}}, Stale: []pkgapi.Stale{{User: pkgapi.User{Kind: "service", Name: "postgresql.service"}, Programs: []string{"postgres"}}}}}
	})
}

func (b *center) compare() {
	b.T.Helper()
	var j core.JobInfo
	b.As("Owner").Do("security.weak.check", struct{}{}, "", &j)
	if r := b.WaitJob(j.ID); r.State != "succeeded" {
		b.T.Fatalf("%+v", r)
	}
}

func TestSEC08_T01_T03_WhatIsUrgent(t *testing.T) {
	b := newCenter(t, t.TempDir())
	b.ubuntu()
	o := b.As("Owner")
	b.compare()
	if len(seen(b, &b.matched)) != 0 {
		t.Fatal("somebody was asked without a consent")
	}
	var w Weak
	o.Do("security.weak.get", struct{}{}, "", &w)
	if len(w.Entries) != 2 || w.Entries[0].Fix != "update" && w.Entries[1].Fix != "update" || !w.Supported {
		t.Fatalf("%+v", w.Entries)
	}
	o.Do("security.weak.settings", map[string]any{"outside": true, "urgent": []string{"attacked", "reachable", "severe"}}, "", nil)
	b.compare()
	if in := seen(b, &b.matched)[0]; in.System != "Ubuntu:24.04:LTS" || len(in.Packages) != 2 || slices.ContainsFunc(in.Packages, func(p weak.Package) bool { return p.Name == "linux" || p.Name == "gone" }) {
		t.Errorf("%+v", in)
	}
	w = Weak{}
	o.Do("security.weak.get", struct{}{}, "", &w)
	e := w.Entries[0]
	if e.Name != "openssl" || e.Urgency != "now" || e.Count != 1 || e.Severity != High || fmt.Sprint(e.Attacked) != "[CVE-2024-1111]" || e.Fix != "update" || fmt.Sprint(e.Packages) != "[libssl3t64]" || fmt.Sprint(e.Users) != "[caddy]" || e.Running != "yes" {
		t.Errorf("%+v", e)
	}
	if e := w.Entries[1]; e.Fix != "restart" || e.Name != "postgresql" || fmt.Sprint(e.Programs) != "[postgres]" || e.Urgency != "soon" {
		t.Errorf("T03: %+v", e)
	}
	if e := w.Entries[2]; e.Name != "bash" || e.Fix != "none" || e.Urgency != "later" {
		t.Errorf("T04: %+v", e)
	}
	if e := b.heard("weakness.urgent"); e.Data["software"] != "openssl" || e.Data["fix"] != "update" {
		t.Errorf("%+v", e)
	}
	if f, ok := core.Use[func(context.Context) map[string]bool](b.Kernel, "sec.attacked"); !ok || !f(context.Background())["libssl3t64"] {
		t.Error("the list of updates does not learn about the attacks")
	}
	// Put aside, and taken up again.
	in := map[string]any{"key": e.Key, "until": b.now().AddDate(0, 1, 0).Format(time.DateOnly), "reason": "behind a filter"}
	o.Refused("security.weak.aside", map[string]any{"key": e.Key, "until": "never", "reason": "behind"}, "", "INVALID")
	o.Refused("security.weak.aside", map[string]any{"key": e.Key, "until": in["until"], "reason": ""}, "", "INVALID")
	o.Do("security.weak.aside", in, "", nil)
	w = Weak{}
	o.Do("security.weak.get", struct{}{}, "", &w)
	if w.Entries[0].Aside == nil {
		t.Error("nothing was put aside")
	}
	o.Do("security.weak.aside-off", in, "", nil)
	o.Refused("security.weak.aside-off", in, "", "NOT-FOUND")
}

func TestSEC08_T02_OldData(t *testing.T) {
	b := newCenter(t, t.TempDir())
	b.ubuntu()
	o := b.As("Owner")
	o.Do("security.weak.settings", map[string]any{"outside": true, "urgent": []string{"attacked"}}, "", nil)
	b.compare()
	b.do(func() { b.silent = true })
	b.pass(8*24*time.Hour + time.Hour)
	b.compare()
	var w Weak
	o.Do("security.weak.get", struct{}{}, "", &w)
	if w.Problem == nil || w.Problem.Message != "The weakness data are 8 days old." || w.Trouble == "" || w.Entries[0].Name != "openssl" {
		t.Errorf("%+v", w)
	}
	c, cancel := b.m.system(context.Background(), "security.checks", "SEC-08")
	defer cancel()
	if _, err := b.m.checkWeak(c); err == nil {
		t.Error("old data count as good")
	}
	o.Refused("security.weak.settings", map[string]any{"outside": true, "urgent": []string{"everything"}}, "", "INVALID") // T05
	o.Refused("security.weak.settings", map[string]any{"outside": true, "urgent": []string{}}, "", "INVALID")
	b.As("Developer").Refused("security.weak.get", struct{}{}, "", "NO-PERMISSION") // T06
}

func TestSEC08_Weigh(t *testing.T) {
	all := []string{ifAttacked, ifReachable, ifSevere}
	for _, x := range []struct {
		e    Entry
		by   []string
		want string
	}{
		{Entry{Attacked: []string{"a"}, Running: "yes", World: "no", Fix: "update"}, all, urgentNow},
		{Entry{Attacked: []string{"a"}, Running: "no", World: "no", Fix: "update"}, all, urgentSoon},
		{Entry{Severity: High, World: "yes", Fix: "update"}, all, urgentNow},
		{Entry{Severity: High, World: "no", Fix: "update"}, all, urgentSoon},
		{Entry{Severity: High, World: "no", Fix: "none"}, all, urgentLater},
		{Entry{Severity: Low, World: "yes", Fix: "update"}, all, urgentSoon},
		{Entry{Severity: Low, World: "no", Fix: "update"}, all, urgentLater},
		{Entry{Severity: Critical, World: "no", Fix: "update"}, []string{ifSevere}, urgentNow},
		{Entry{Severity: Critical, World: "unknown", Fix: "update"}, []string{ifReachable}, urgentLater},
	} {
		if weigh(&x.e, x.by); x.e.Urgency != x.want {
			t.Errorf("%+v by %v, expected %s", x.e, x.by, x.want)
		}
	}
}

// ---- SEC-10 -----------------------------------------------------------------------

func TestSEC10_T01_T02_CloseWhatEverybodyCanFetch(t *testing.T) {
	b := newCenter(t, t.TempDir())
	prints := redact.NewPrints()
	prints.Add("password", b.Plant("stored secret"))
	b.do(func() { b.prints = *prints })
	env := "/home/robin/shop/public/.env"
	b.do(func() {
		b.scan = worker.Scan{Files: 12, Fine: 2, Found: []worker.Exposed{
			{Root: "/home/robin/shop", Path: env, Kinds: []string{"password"}, Line: 3, Who: "internet", URL: "https://shop.example/.env", Asked: true, Quiet: true, Mine: true, Mark: "m1"},
			{Root: "/home/robin/shop", Path: "/home/robin/shop/config.js", Kinds: []string{"token"}, Who: "internet", Asked: true, Mine: true, Mark: "m2"},
			{Root: "/home/robin/shop", Path: "/home/robin/shop/.env.example", Kinds: []string{"password"}, Who: "internet", Quiet: true, Mine: true, Example: true, Mark: "m3"}}}
	})
	o := b.As("Owner")
	var j core.JobInfo
	o.Refused("security.secrets.scan", map[string]any{"where": []string{"everywhere"}}, "", "INVALID") // T05
	b.As("Developer").Refused("security.secrets.scan", map[string]any{}, "", "NO-PERMISSION")          // T06
	o.Do("security.secrets.scan", map[string]any{}, "", &j)
	if r := b.WaitJob(j.ID); r.State != "succeeded" {
		t.Fatalf("%+v", r)
	}
	if len(seen(b, &b.rights)) != 1 || seen(b, &b.rights)[0].Path != env || seen(b, &b.rights)[0].Mode != "" {
		t.Fatalf("only the file that no page needs is closed at once: %+v", seen(b, &b.rights))
	}
	if !slices.ContainsFunc(seen(b, &b.roots), func(r worker.Root) bool { return r.Kind == worker.RootProject && r.Prints != nil }) || slices.ContainsFunc(seen(b, &b.roots), func(r worker.Root) bool { return r.Kind == worker.RootHome }) {
		t.Errorf("%+v", seen(b, &b.roots))
	}
	var f Finds
	o.Do("security.secrets.get", struct{}{}, "", &f)
	if len(f.Finds) != 3 || f.Problem == nil || f.Problem.Message != `This file can be downloaded by anyone: "config.js" of "shop".` || f.Last == nil || f.Last.Files != 12 {
		t.Fatalf("%+v", f)
	}
	for range 2 {
		if e := b.heard("secret.exposed"); e.Data["place"] != env && e.Data["place"] != "/home/robin/shop/config.js" {
			t.Errorf("%+v", e)
		}
	}
	o.Do("security.secrets.close", map[string]any{"id": "m2"}, "", nil)
	o.Do("security.secrets.back", map[string]any{"id": "m2"}, "", nil)
	if n := len(seen(b, &b.rights)); n != 3 || seen(b, &b.rights)[2].Mode != "0644" {
		t.Errorf("%+v", seen(b, &b.rights))
	}
	// T03: harmless, and the mark can be removed.
	in := map[string]any{"key": "m2", "until": b.now().AddDate(0, 2, 0).Format(time.DateOnly), "reason": "a public key"}
	o.Do("security.secrets.harmless", in, "", nil)
	f = Finds{}
	o.Do("security.secrets.get", struct{}{}, "", &f)
	if f.Problem != nil {
		t.Errorf("%+v", f.Problem)
	}
	c, cancel := b.m.system(context.Background(), "security.checks", "SEC-10")
	defer cancel()
	l, err := b.m.checkSecrets(c)
	if err != nil || len(l) != 1 || l[0].Check != "secret-was-public" {
		t.Errorf("a secret that was public has to be changed: %+v %v", l, err)
	}
	o.Do("security.secrets.harmless-off", in, "", nil)
	// What is gone leaves the list; what was closed stays until somebody decides.
	b.do(func() { b.scan.Found = nil })
	b.pass(time.Minute)
	o.Do("security.secrets.scan", map[string]any{}, "", &j)
	b.WaitJob(j.ID)
	f = Finds{}
	o.Do("security.secrets.get", struct{}{}, "", &f)
	if len(f.Finds) != 1 || f.Finds[0].ID != "m1" {
		t.Errorf("%+v", f.Finds)
	}
	b.NoLeaks() // T08
}

// gates stands for DOM: it has a say over shop.example only.
type gates map[string]string

func (g gates) Block(_ *core.Ctx, key, address string) (string, error) {
	if !strings.HasPrefix(address, "https://shop.example/") {
		return "", nil
	}
	g[key] = "shop.example"
	return g[key], nil
}
func (g gates) Unblock(_ *core.Ctx, key string) error { delete(g, key); return nil }
func (g gates) Blocked() map[string]string            { return maps.Clone(g) }

// The file of another account cannot be closed by its rights, so its path is
// refused at the address (T10); everything else waits for a person.
func TestSEC10_T10_PathIsRefused(t *testing.T) {
	b := newCenter(t, t.TempDir())
	g := gates{}
	b.Provide("dom.paths", g)
	b.do(func() {
		b.scan = worker.Scan{Files: 3, Found: []worker.Exposed{
			{Root: "/srv/shop", Path: "/srv/shop/.env", Kinds: []string{"password"}, Who: "internet", URL: "https://shop.example/.env", Asked: true, Quiet: true, Mark: "m1"},
			{Root: "/srv/shop", Path: "/srv/shop/config.js", Kinds: []string{"token"}, Who: "internet", URL: "https://shop.example/config.js", Asked: true, Mark: "m2"},
			{Root: "/srv/blog", Path: "/srv/blog/.env", Kinds: []string{"token"}, Who: "internet", URL: "https://blog.example/.env", Asked: true, Quiet: true, Mark: "m3"}}}
	})
	o := b.As("Owner")
	var j core.JobInfo
	o.Do("security.secrets.scan", map[string]any{}, "", &j)
	if r := b.WaitJob(j.ID); r.State != "succeeded" {
		t.Fatalf("%+v", r)
	}
	if len(seen(b, &b.rights)) != 0 || len(g) != 1 || g["m1"] == "" {
		t.Fatalf("%+v %+v", seen(b, &b.rights), g)
	}
	look := func() map[string]Find {
		var f Finds
		o.Do("security.secrets.get", struct{}{}, "", &f)
		out := map[string]Find{}
		for _, x := range f.Finds {
			out[x.ID] = x
		}
		return out
	}
	if l := look(); l["m1"].Blocked != "shop.example" || l["m1"].public() || !l["m2"].public() || !l["m2"].Blocks || !l["m2"].Other {
		t.Fatalf("%+v", l)
	}
	o.Do("security.secrets.block", map[string]any{"id": "m2"}, "", nil)
	if l := look(); l["m2"].Blocked == "" {
		t.Fatalf("%+v", l)
	}
	o.Refused("security.secrets.block", map[string]any{"id": "m3"}, "", "SEC-NOT-OUR-ADDRESS")
	o.Refused("security.secrets.block", map[string]any{"id": "zz"}, "", "NOT-FOUND")
	b.As("Viewer").Refused("security.secrets.block", map[string]any{"id": "m2"}, "", "NO-PERMISSION")
	c, cancel := b.m.system(context.Background(), "security.checks", "SEC-10")
	defer cancel()
	l, err := b.m.checkSecrets(c)
	if err != nil || len(l) != 3 || l[0].Check != "secret-public" || l[0].Object.ID != "m3" && l[1].Check != "secret-was-public" {
		t.Errorf("%+v %v", l, err)
	}
	o.Do("security.secrets.unblock", map[string]any{"id": "m2"}, "", nil)
	if l := look(); l["m2"].Blocked != "" || !l["m2"].public() {
		t.Fatalf("%+v", l)
	}
}

func TestSEC10_Weekly(t *testing.T) {
	b := newCenter(t, t.TempDir())
	b.m.weekly(context.Background())
	n := len(seen(b, &b.roots))
	if n == 0 {
		t.Fatal("nothing was searched")
	}
	b.m.weekly(context.Background())
	if len(seen(b, &b.roots)) != n {
		t.Error("searched twice in a week")
	}
}

// ---- SEC-01 -----------------------------------------------------------------------

func (b *center) check() Score {
	b.T.Helper()
	o := b.As("Owner")
	var j core.JobInfo
	o.Do("security.score.check", struct{}{}, "", &j)
	if r := b.WaitJob(j.ID); r.State != "succeeded" {
		b.T.Fatalf("%+v", r)
	}
	var s Score
	o.Do("security.score.get", struct{}{}, "", &s)
	return s
}

func TestSEC01_T01_T02_ScoreIsNeverInvented(t *testing.T) {
	b := newCenter(t, t.TempDir())
	var s Score
	b.As("Owner").Do("security.score.get", struct{}{}, "", &s)
	if s.At != "" || s.Score != nil {
		t.Fatalf("a score before the first check: %+v", s)
	}
	s = b.check()
	if s.Problem == nil || s.Problem.Code != "SEC-01-E1" || s.Problem.Message != fmt.Sprintf("%d of %d checks could not run.", len(s.Missing), s.Checks) || len(s.Missing) != 3 {
		t.Fatalf("%+v %+v", s.Problem, s.Missing)
	}
	for _, m := range s.Missing {
		if m.Why == "" {
			t.Errorf("%s has no reason", m.Name)
		}
	}
	if s.Score == nil || *s.Score > 40 || s.Open[0].Check != "door-open" || s.Open[0].Severity != Critical || s.Level != levelPersonal {
		t.Errorf("%+v", s)
	}
	b.As("Developer").Refused("security.score.get", struct{}{}, "", "NO-PERMISSION") // T06
}

func TestSEC01_T03_T04_ExceptionsAndCauses(t *testing.T) {
	b := newCenter(t, t.TempDir())
	s := b.check()
	o := b.As("Owner")
	first := *s.Score
	in := map[string]any{"key": s.Open[0].Key, "until": b.now().AddDate(0, 3, 0).Format(time.DateOnly), "reason": "the office needs it"}
	o.Refused("security.score.aside", map[string]any{"key": s.Open[0].Key, "until": "", "reason": "x y z"}, "", "INVALID") // T05
	o.Refused("security.score.aside", map[string]any{"key": "nothing", "until": in["until"], "reason": "x y z"}, "", "NOT-FOUND")
	b.pass(time.Second)
	o.Do("security.score.aside", in, "", nil)
	s = Score{}
	o.Do("security.score.get", struct{}{}, "", &s)
	if *s.Score <= first || len(s.Aside) != 1 || s.Aside[0].Aside.By != "Owner" || !s.Past[0].Why.Aside {
		t.Errorf("%+v", s)
	}
	b.heard("security.score-changed")
	b.do(func() { b.accounts.Accounts[2].Password = "empty" })
	b.pass(time.Minute)
	before := *s.Score
	s = b.check()
	if *s.Score >= before || len(s.Past[0].Why.New) != 1 || s.Past[0].Why.New[0].Check != "account-empty-password" {
		t.Errorf("%+v", s.Past)
	}
	if e := b.heard("security.score-changed"); e.Data["from"] != before || e.Data["to"] != *s.Score {
		t.Errorf("%+v", e.Data)
	}
	// The exception ends by itself.
	b.pass(100 * 24 * time.Hour)
	s = Score{}
	o.Do("security.score.get", struct{}{}, "", &s)
	if len(s.Aside) != 0 || s.Open[0].Severity != Critical {
		t.Errorf("%+v", s.Aside)
	}
}

func TestSEC01_ACheckThatFailsSolvesNothing(t *testing.T) {
	b := newCenter(t, t.TempDir())
	b.do(func() { b.accounts.Accounts[2].Password = "empty" })
	s := b.check()
	before := *s.Score
	ops.Handle(b.Worker, "nothing", func(*ops.Call, struct{}) (struct{}, error) { return struct{}{}, nil })
	b.m.mu.Lock()
	for i := range b.m.checks {
		if b.m.checks[i].Name == "accounts" {
			b.m.checks[i].Run = func(*core.Ctx) ([]Finding, error) { return nil, fault.Unavailable("The helper") }
		}
	}
	b.m.mu.Unlock()
	b.pass(time.Minute)
	s = b.check()
	i := slices.IndexFunc(s.Open, func(p Point) bool { return p.Check == "account-empty-password" })
	if *s.Score > before || i < 0 || !s.Open[i].Old {
		t.Errorf("the score rises from %d to %d, because a check failed", before, *s.Score)
	}
}

func TestSEC01_Levels(t *testing.T) {
	b := newCenter(t, t.TempDir())
	s := b.check()
	if !slices.ContainsFunc(s.Lower, func(p Point) bool { return p.Check == "ssh-methods" }) {
		t.Errorf("%+v", s.Lower)
	}
	if _, err := b.Settings.Set(context.Background(), "Owner", "", setLevel, "strict"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Settings.Set(context.Background(), "Owner", "", setLevel, "paranoid"); err == nil {
		t.Error("T05")
	}
	n := *s.Score
	s = Score{}
	b.As("Owner").Do("security.score.get", struct{}{}, "", &s)
	if len(s.Lower) != 0 || *s.Score > n || !s.Own || s.Level != "strict" {
		t.Errorf("%+v", s)
	}
	// Every check that counts later exists under this name.
	if number(nil) != 100 {
		t.Error("nothing open is not full marks")
	}
}
