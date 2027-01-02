package sec

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/safety"
	"github.com/nova-desktop/nova/internal/helper/sec/fw"
	"github.com/nova-desktop/nova/internal/helper/sec/secapi"
	"github.com/nova-desktop/nova/internal/modules/iam"
	"github.com/nova-desktop/nova/internal/ops"
)

const print1 = "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

// staff stands in for the sign-in.
type staff struct{ known []netip.Addr }

func (s *staff) Known(context.Context) ([]netip.Addr, error) { return s.known, nil }
func (s *staff) NeverBlocked() []netip.Prefix {
	return []netip.Prefix{netip.MustParsePrefix("198.51.100.0/24")}
}
func (s *staff) People(context.Context) ([]iam.PersonInfo, error) {
	return []iam.PersonInfo{{ID: "p7", Name: "Robin", Account: "robin"}}, nil
}

// bench is a module with a helper that only remembers.
type bench struct {
	*coretest.Kit
	m     *Module
	staff *staff
	clock time.Time

	mu      sync.Mutex
	own     fw.Own
	lost    []secapi.Lost
	changes []safety.Change
	sets    []secapi.Change
	blocks  []secapi.Block
	present bool
	doormen []secapi.Doorman
	tries   secapi.Attempts
	keys    []secapi.Key
	adds    []secapi.KeyAdd
	refused []secapi.Refuse
	listed  bool
	events  []core.Event
}

func (b *bench) now() time.Time { b.mu.Lock(); defer b.mu.Unlock(); return b.clock }
func (b *bench) pass(d time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.clock = b.clock.Add(d)
}

func (b *bench) doors() []secapi.Door {
	open, shut := fw.Reach{Who: fw.Everyone, V4: "open", V6: "open", From: []netip.Prefix{}, Except: []netip.Prefix{}}, fw.Reach{Who: fw.Nobody, V4: "closed", V6: "closed", From: []netip.Prefix{}, Except: []netip.Prefix{}}
	d := func(port int, program string, r fw.Reach) secapi.Door {
		return secapi.Door{Proto: "tcp", Port: port, Program: program, Listens: true, Addresses: []netip.Addr{}, Reach: r, Before: r}
	}
	return []secapi.Door{d(22, "sshd", open), d(443, "caddy", open), d(5432, "postgres", open), d(3000, "node", shut)}
}

func (b *bench) begin(what string, minutes int) safety.Change {
	c := safety.Change{ID: fmt.Sprintf("c%d", len(b.changes)+1), What: what, Object: "x", Began: b.clock, Until: b.clock.Add(time.Duration(minutes) * time.Minute), State: safety.Waiting}
	b.changes = append(b.changes, c)
	return c
}

func setup(t *testing.T) *bench { t.Helper(); return setupIn(t, t.TempDir()) }

// setupIn uses a given folder, for a restart, and further modules.
func setupIn(t *testing.T, dir string, more ...func(*core.Kernel) error) *bench {
	t.Helper()
	b := &bench{clock: time.Now(), staff: &staff{}, present: true}
	b.Kit = coretest.NewIn(t, dir, append(more, func(k *core.Kernel) error {
		k.Provide("iam", b.staff)
		var err error
		b.m, err = register(k)
		b.m.now = b.now
		k.On("*", func(_ context.Context, e core.Event) {
			b.mu.Lock()
			defer b.mu.Unlock()
			b.events = append(b.events, e)
		})
		return err
	})...)
	r := b.Helper
	lock := func() func() { b.mu.Lock(); return b.mu.Unlock }
	ops.Handle(r, secapi.OpFirewall, func(*ops.Call, struct{}) (secapi.Firewall, error) {
		defer lock()()
		return secapi.Firewall{Manager: secapi.ByNobody, Usable: true, Own: b.own, Doors: b.doors(), Rest: fw.Reach{Who: fw.Everyone, V4: "open", V6: "open"}, SSH: []int{22}, Peers: []netip.Addr{},
			Cards: []fw.Link{{Name: "eth0", Nets: []netip.Prefix{netip.MustParsePrefix("203.0.113.5/24"), netip.MustParsePrefix("2001:db8::5/64"), netip.MustParsePrefix("2001:db8::6/64"), netip.MustParsePrefix("10.0.0.3/8")}, Outer: true}}}, nil
	})
	plan := func(in secapi.Change) secapi.Plan {
		p := secapi.Plan{Before: b.own, After: fw.Own{Basis: b.own.Basis, Doors: slices.Clone(in.Set)}, Lost: []secapi.Lost{}, Blocked: []secapi.DoorKey{}, Closes: []secapi.DoorKey{}, Opens: []secapi.DoorKey{}}
		if in.Basis != nil {
			p.After.Basis = *in.Basis
		}
		if in.Whole != nil {
			p.After = *in.Whole
		}
		if p.Before.Doors == nil {
			p.Before.Doors = []fw.Door{}
		}
		if p.After.Doors == nil {
			p.After.Doors = []fw.Door{}
		}
		for _, l := range b.lost {
			if !p.After.Lets(l.Address, "tcp", l.Port, b.clock) {
				p.Lost = append(p.Lost, l)
			}
		}
		return p
	}
	ops.Handle(r, secapi.OpFirewallPlan, func(_ *ops.Call, in secapi.Change) (secapi.Plan, error) { defer lock()(); return plan(in), nil })
	ops.Handle(r, secapi.OpFirewallSet, func(_ *ops.Call, in secapi.Change) (secapi.Waiting, error) {
		defer lock()()
		p := plan(in)
		if len(p.Lost) > 0 {
			return secapi.Waiting{}, fault.Spec("SEC-02-E1").With("lost", p.Lost)
		}
		b.sets, b.own = append(b.sets, in), p.After
		c := b.begin(secapi.WhatFirewall, in.Minutes)
		return secapi.Waiting{ID: c.ID, Until: c.Until, Plan: p}, nil
	})
	ops.Handle(r, "safety.list", func(*ops.Call, struct{}) ([]safety.Change, error) {
		defer lock()()
		return slices.Clone(b.changes), nil
	})
	settle := func(op, state, reason string) {
		ops.Handle(r, op, func(c *ops.Call, in map[string]string) (safety.Change, error) {
			defer lock()()
			for i := range b.changes {
				if x := &b.changes[i]; x.ID == in["id"] && x.State == safety.Waiting {
					x.State, x.By, x.Reason, x.Settled = state, c.Claims.Person, reason, b.clock
					return *x, nil
				}
			}
			return safety.Change{}, fault.NotFound()
		})
	}
	settle("safety.confirm", safety.Confirmed, "")
	settle("safety.return", safety.Returned, "person")
	ops.Handle(r, secapi.OpBlock, func(_ *ops.Call, in secapi.Block) (secapi.Blocks, error) {
		defer lock()()
		b.blocks = append(b.blocks, in)
		out := secapi.Blocks{Usable: true, Present: b.present, Left: []netip.Prefix{}, Doormen: b.doormen}
		b.present = b.present || in.Whole
		return out, nil
	})
	ops.Handle(r, secapi.OpAttempts, func(_ *ops.Call, in secapi.AttemptsIn) (secapi.Attempts, error) {
		defer lock()()
		out := b.tries
		out.Mark = "m"
		b.tries = secapi.Attempts{}
		return out, nil
	})
	ops.Handle(r, secapi.OpSSH, func(*ops.Call, struct{}) (secapi.SSH, error) {
		return secapi.SSH{Present: true, Ports: []int{22}, Passwords: "allow", Root: "key", Methods: "compatible", Accounts: []secapi.SSHAccount{{Name: "robin"}}, Files: []secapi.SSHFile{}, Agents: []string{}, Uses: []secapi.Use{}}, nil
	})
	ops.Handle(r, secapi.OpSSHSet, func(_ *ops.Call, in secapi.SSHSet) (secapi.SSHWaiting, error) {
		defer lock()()
		c := b.begin(secapi.WhatSSH, in.Minutes)
		return secapi.SSHWaiting{ID: c.ID, Until: c.Until, Plan: secapi.SSHPlan{Before: secapi.Choice{Passwords: "allow", Root: "key", Methods: "compatible"}, After: in.Choice}}, nil
	})
	ops.Handle(r, secapi.OpKeys, func(*ops.Call, struct{}) (secapi.Keys, error) {
		defer lock()()
		return secapi.Keys{Keys: slices.Clone(b.keys), Listed: b.listed}, nil
	})
	ops.Handle(r, secapi.OpKeyAdd, func(_ *ops.Call, in secapi.KeyAdd) (secapi.KeyAdded, error) {
		defer lock()()
		b.adds = append(b.adds, in)
		b.keys = append(b.keys, secapi.Key{Fingerprint: print1, Kind: "ssh-ed25519", Bits: 256, Places: []secapi.Place{{Account: in.Account, Own: true, Options: []string{}}}})
		return secapi.KeyAdded{Fingerprint: print1, Kind: "ssh-ed25519", Bits: 256}, nil
	})
	ops.Handle(r, secapi.OpKeyDrop, func(_ *ops.Call, in secapi.KeyDrop) (struct{}, error) {
		defer lock()()
		b.keys = slices.DeleteFunc(b.keys, func(k secapi.Key) bool { return k.Fingerprint == in.Fingerprint })
		return struct{}{}, nil
	})
	ops.Handle(r, secapi.OpRefuse, func(_ *ops.Call, in secapi.Refuse) (secapi.Refused, error) {
		defer lock()()
		b.refused = append(b.refused, in)
		if !in.On || b.listed {
			return secapi.Refused{}, nil
		}
		b.listed = true
		c := b.begin(secapi.WhatSSH, in.Minutes)
		return secapi.Refused{Waiting: &secapi.SSHWaiting{ID: c.ID, Until: c.Until}}, nil
	})
	return b
}

// heard waits for an event.
func (b *bench) heard(name string) core.Event {
	b.T.Helper()
	for range 200 {
		b.mu.Lock()
		for i, e := range b.events {
			if e.Name == name {
				b.events = slices.Delete(b.events, i, i+1)
				b.mu.Unlock()
				return e
			}
		}
		b.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	b.T.Fatalf("%s was not announced", name)
	return core.Event{}
}

func wishFrom(b *bench, ip, host, action, in, confirm string) (any, error) {
	return b.Kernel.Do(context.Background(), core.Wish{Token: "Owner", Action: action, Input: []byte(in), Confirm: core.Confirm{Object: confirm},
		Meta: core.Meta{IP: netip.MustParseAddr(ip), Public: true, Host: host}})
}

func TestSEC02_ChangeAndConfirm(t *testing.T) {
	b := setup(t)
	o := b.As("Owner")
	var f Firewall
	o.Do("security.firewall.get", struct{}{}, "", &f)
	if len(f.Doors) != 4 || !f.Doors[2].Danger || f.Doors[0].Danger || f.Mine != "" {
		t.Fatalf("%+v", f.Doors)
	}
	in := map[string]any{"proto": "tcp", "port": 5432, "who": "list", "from": []string{"192.0.2.0/24"}, "reason": "the office"}
	o.Refused("security.firewall.set", in, "", "CONFIRM")
	var a Applied
	o.Confirmed().Do("security.firewall.set", in, "5432/tcp", &a)
	if a.ID == "" || a.Left < 100 || a.Left > 120 {
		t.Fatalf("%+v", a)
	}
	e := b.heard("firewall.changed")
	if e.Data["port"] != 5432 || e.Data["who"] != "list" || e.Data["reason"] != "the office" || fmt.Sprint(e.Data["from"]) != "[192.0.2.0/24]" {
		t.Errorf("%+v", e.Data)
	}
	var c Changes
	o.Do("security.changes", struct{}{}, "", &c)
	if len(c.Changes) != 1 || c.Changes[0].State != "waiting" || c.Changes[0].Kind != "firewall" || c.Minutes != 2 {
		t.Fatalf("%+v", c)
	}
	// The way back of a change that is still open is not the history.
	o.Confirmed().Refused("security.firewall.restore", map[string]any{"id": a.ID}, "firewall", "NOT-FOUND")
	o.Do("security.confirm", map[string]any{"id": a.ID}, "", nil)
	var h []Past
	o.Do("security.history", map[string]any{"kind": "firewall"}, "", &h)
	if len(h) != 1 || h[0].State != "confirmed" || len(h[0].Doors) != 1 || h[0].Name != "Owner" {
		t.Fatalf("%+v", h)
	}
	o.Confirmed().Do("security.firewall.restore", map[string]any{"id": a.ID}, "firewall", &a)
	b.mu.Lock()
	last := b.sets[len(b.sets)-1]
	b.mu.Unlock()
	if last.Whole == nil || len(last.Whole.Doors) != 0 || last.Minutes != 2 {
		t.Errorf("%+v", last)
	}
	o.Do("security.take-back", map[string]any{"id": a.ID}, "", nil)
	o.Refused("security.confirm", map[string]any{"id": "nothing"}, "", "NOT-FOUND")
}

// The timer takes a change back while nobody watches: it is announced and
// recorded once.
func TestSECR1_ReturnIsAnnouncedOnce(t *testing.T) {
	b := setup(t)
	var a Applied
	b.As("Owner").Confirmed().Do("security.firewall.set", map[string]any{"proto": "tcp", "port": 5432, "who": "nobody", "from": []string{}, "reason": ""}, "5432/tcp", &a)
	b.mu.Lock()
	b.changes[0].State, b.changes[0].Reason, b.changes[0].Settled = safety.Returned, "timer", b.clock
	b.changes = append(b.changes, safety.Change{ID: "other", What: "service.restart", State: safety.Returned, Reason: "timer"})
	b.mu.Unlock()
	for range 3 {
		b.m.askChanges(context.Background())
	}
	if e := b.heard("protection.reverted"); e.Data["reason"] != "timer" || e.Object.Kind != "firewall" {
		t.Errorf("%+v", e)
	}
	time.Sleep(50 * time.Millisecond)
	b.mu.Lock()
	n := 0
	for _, e := range b.events {
		if e.Name == "protection.reverted" {
			n++
		}
	}
	b.mu.Unlock()
	if n != 0 {
		t.Errorf("announced %d times too often", n)
	}
	var found int
	if err := b.DB().QueryRow(`SELECT count(*) FROM sec_change WHERE state = 'returned'`).Scan(&found); err != nil || found != 1 {
		t.Error(found, err)
	}
}

func TestSEC02_T02_OwnWayIn(t *testing.T) {
	b := setup(t)
	o := b.As("Owner")
	me := netip.MustParseAddr("192.0.2.9")
	b.mu.Lock()
	b.lost = []secapi.Lost{{Address: me, Port: 22}}
	b.mu.Unlock()
	in := map[string]any{"on": true, "open": []map[string]any{{"proto": "tcp", "port": 443}}}
	if f := o.Confirmed().Refused("security.firewall.basis", in, "firewall", "SEC-02-E1"); f.Message != "You would lose your own SSH connection." {
		t.Error(f.Message)
	}
	in["except"] = true
	var p secapi.Plan
	o.Do("security.firewall.basis-plan", in, "", &p)
	if len(p.Lost) != 0 {
		t.Fatalf("%+v", p)
	}
	o.Confirmed().Do("security.firewall.basis", in, "firewall", nil)
	b.mu.Lock()
	defer b.mu.Unlock()
	i := slices.IndexFunc(b.own.Doors, func(d fw.Door) bool { return d.Port == 22 })
	if !b.own.Basis || i < 0 || b.own.Doors[i].Who != fw.Private || !slices.Contains(b.own.Doors[i].From, netip.PrefixFrom(me, 32)) {
		t.Errorf("%+v", b.own)
	}
}

// Who uses NOVA through the internet has to keep their own web port.
func TestSEC02_MineAndWeb(t *testing.T) {
	b := setup(t)
	b.As("Owner").Confirmed()
	if _, err := wishFrom(b, "192.0.2.77", "nova.example.com:9443", "security.firewall.set", `{"proto":"tcp","port":9443,"who":"nobody","from":[],"reason":""}`, "9443/tcp"); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if s := b.sets[0]; len(s.Mine) != 1 || s.Mine[0].String() != "192.0.2.77" || !slices.Equal(s.Web, []int{9443}) {
		t.Errorf("%+v", s)
	}
}

func TestSEC02_T06_T07_Values(t *testing.T) {
	b := setup(t)
	o := b.As("Owner")
	good := func() map[string]any {
		return map[string]any{"proto": "tcp", "port": 80, "who": "private", "from": []string{}, "reason": ""}
	}
	for field, v := range map[string][]any{
		"proto": {"", "icmp", "tcp; drop"}, "port": {0, -1, 65536}, "who": {"", "all", "{ 0.0.0.0/0 }"}, "from": {[]string{"192.0.2.0/24"}},
		"reason": {"a\nb", strings.Repeat("x", 201)}, "until": {"2001-01-01T00:00:00Z", "2100-01-01T00:00:00Z"}, "minutes": {-1, 11},
	} {
		for _, x := range v {
			in := good()
			in[field] = x
			for _, a := range []string{"security.firewall.plan", "security.firewall.set"} {
				if _, err := o.Confirmed().Try(a, in, fmt.Sprintf("%v/%v", in["port"], in["proto"])); err == nil || fault.From(err).Status >= 500 {
					t.Errorf("%s with %s = %v: %v", a, field, x, err)
				}
			}
		}
	}
	for _, from := range [][]string{{}, {"0.0.0.0/0"}, {"::/0"}, {"192.0.2.1/24"}, {"::ffff:1.2.3.4/120"}} {
		in := good()
		in["who"], in["from"] = "list", from
		o.Confirmed().Refused("security.firewall.set", in, "80/tcp", "INVALID")
	}
	b.mu.Lock()
	if len(b.sets) > 0 {
		t.Error("a wrong value reached the helper")
	}
	b.mu.Unlock()
	d := b.As("Developer")
	d.Refused("security.firewall.get", struct{}{}, "", "NO-PERMISSION")
	d.Refused("security.firewall.set", good(), "80/tcp", "NO-PERMISSION")
	d.Refused("security.blocks.list", struct{}{}, "", "NO-PERMISSION")
	d.Refused("security.keys.list", struct{}{}, "", "NO-PERMISSION")
	d.Refused("security.outside.begin", map[string]any{"range": "usual"}, "", "NO-PERMISSION")
	d.Refused("security.ssh.get", struct{}{}, "", "NO-PERMISSION")
}

func TestDoorsForOthers(t *testing.T) {
	b := setup(t)
	d, ok := core.Use[Doors](b.Kernel, "sec.doors")
	if !ok {
		t.Fatal("not offered")
	}
	ctx := context.Background()
	if r, err := d.Reach(ctx, "tcp", 5432); err != nil || r.World != "yes" || !r.Listens {
		t.Errorf("%+v %v", r, err)
	}
	if r, err := d.Reach(ctx, "tcp", 3000); err != nil || r.World != "no" {
		t.Errorf("%+v %v", r, err)
	}
	if r, err := d.Reach(ctx, "udp", 53); err != nil || r.World != "yes" || r.Listens {
		t.Errorf("a door without a program follows the rest: %+v %v", r, err)
	}
	// Work of NOVA itself, or an action without an identity check, changes nothing.
	c := b.System(ctx, "security.firewall.get", "SEC-02")
	if _, err := d.Set(c, DoorIn{Proto: "tcp", Port: 80, Who: fw.Everyone}); err == nil {
		t.Error("a weak action has changed the firewall")
	}
}

func TestSEC03_Outside(t *testing.T) {
	b := setup(t)
	o := b.As("Owner")
	var s OutsideState
	o.Do("security.outside.get", struct{}{}, "", &s)
	if !slices.Equal(s.Addresses, []string{"203.0.113.5", "2001:db8::5"}) || s.Result != nil {
		t.Fatalf("%+v", s)
	}
	for _, a := range []string{"$(id)", "a b.example", "10.0.0.1", "127.0.0.1", "localhost", "x.example;id", "fe80::1%eth0", "'.example"} {
		o.Refused("security.outside.begin", map[string]any{"range": "usual", "address": a}, "", "INVALID")
	}
	o.Refused("security.outside.begin", map[string]any{"range": "some"}, "", "INVALID")
	var g Begun
	o.Do("security.outside.begin", map[string]any{"range": "usual"}, "", &g)
	mark := b.m.lastTrial(context.Background()).Mark
	if !strings.Contains(g.Command, mark) || !strings.Contains(g.Command, "[2001:db8::5]") || g.Ports < 30 {
		t.Fatal(g.Command)
	}
	line := func(s string) string { return "nova " + mark + " " + s + "\n" }
	o.Refused("security.outside.finish", map[string]any{"text": line("203.0.113.5 22 open 000")}, "", "INVALID")
	o.Refused("security.outside.finish", map[string]any{"text": "nova 0000000000000000 end"}, "", "INVALID")
	o.Refused("security.outside.finish", map[string]any{"text": line("end")}, "", "SEC-03-E1")
	var r Outside
	o.Do("security.outside.finish", map[string]any{"text": "$ sh\n" + line("203.0.113.5 22 open 000") + line("203.0.113.5 5432 open 000") + line("203.0.113.5 3000 open 200") + line("203.0.113.5 6379 open 000") + line("203.0.113.5 9 open 000") + line("192.0.2.1 22 open 000") + line("end")}, "", &r)
	got := map[int]string{}
	for _, d := range r.Doors {
		got[d.Port] = d.Verdict
	}
	want := map[int]string{22: fine, 443: shielded, 3000: unexpected, 5432: danger, 6379: stranger}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("%v, expected %v", got, want)
	}
	if len(r.Addresses) != 2 || !r.Addresses[0].Answered || r.Addresses[1].Answered {
		t.Errorf("the silent family has to be named: %+v", r.Addresses)
	}
	ports := []any{b.heard("exposure.found").Data["port"], b.heard("exposure.found").Data["port"]}
	if !slices.Contains(ports, any(3000)) || !slices.Contains(ports, any(5432)) {
		t.Errorf("%v", ports)
	}
	// The mark counts once.
	o.Refused("security.outside.finish", map[string]any{"text": line("203.0.113.5 22 open 000") + line("end")}, "", "SEC-LOOK-OVER")
	o.Do("security.outside.get", struct{}{}, "", &s)
	if s.Result == nil || len(s.Result.Doors) != 5 {
		t.Errorf("%+v", s.Result)
	}
}

// The command itself, against programs on this computer.
func TestSEC03_Command(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("no curl here")
	}
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	go func() {
		for {
			c, err := silent.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte("SSH-2.0-test\r\n"))
			c.Close()
		}
	}()
	gone, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	shut := gone.Addr().(*net.TCPAddr).Port
	gone.Close()
	open := silent.Addr().(*net.TCPAddr).Port
	out, err := exec.Command("sh", "-c", command(trial{Mark: "0123456789abcdef", Range: rangeUsual, Addresses: []string{"127.0.0.1"}, Ports: []int{open, shut}})).CombinedOutput()
	if want := fmt.Sprintf("nova 0123456789abcdef 127.0.0.1 %d open 000\nnova 0123456789abcdef end\n", open); err != nil || string(out) != want {
		t.Errorf("%v\n%q\n%q", err, out, want)
	}
	for l := range strings.Lines(string(out)) {
		if !resultLine.MatchString(strings.TrimSpace(l)) {
			t.Errorf("not understood: %q", l)
		}
	}
}

func TestSEC04_Set(t *testing.T) {
	b := setup(t)
	o := b.As("Owner")
	in := map[string]any{"passwords": "refuse", "root": "refuse", "methods": "modern", "except": []string{"robin"}, "rootFrom": []string{}}
	o.Refused("security.ssh.set", in, "SSH", "IDENTITY")
	var w Waiting
	o.Confirmed().Do("security.ssh.set", in, "SSH", &w)
	e := b.heard("ssh.settings-changed")
	if w.Kind != "ssh" || fmt.Sprint(e.Data["changed"]) != "[passwords root methods exceptions]" {
		t.Errorf("%+v %+v", w, e.Data)
	}
	o.Do("security.take-back", map[string]any{"id": w.ID}, "", nil)
	if e := b.heard("ssh.settings-changed"); e.Data["passwords"] != "allow" {
		t.Errorf("the way back is announced too: %+v", e.Data)
	}
	for field, v := range map[string]any{"passwords": "maybe", "root": "yes", "methods": "old", "rootFrom": []string{"0.0.0.0/0"}, "minutes": 60} {
		x := map[string]any{"passwords": "refuse", "root": "refuse", "methods": "modern", "except": []string{}, "rootFrom": []string{}}
		x[field] = v
		o.Confirmed().Refused("security.ssh.set", x, "SSH", "INVALID")
	}
}

func TestSEC05_Keys(t *testing.T) {
	b := setup(t)
	o := b.As("Owner")
	key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA old@comment"
	add := map[string]any{"account": "robin", "key": key, "person": "p7", "owner": "", "from": []string{"192.0.2.0/24"}, "tunnel": true}
	o.Confirmed().Refused("security.keys.add", map[string]any{"account": "robin", "key": key, "person": "", "owner": "", "from": []string{}, "tunnel": false}, "robin", "INVALID")
	o.Confirmed().Refused("security.keys.add", map[string]any{"account": "robin", "key": key, "person": "nobody", "owner": "", "from": []string{}, "tunnel": false}, "robin", "INVALID")
	o.Confirmed().Do("security.keys.add", add, "robin", nil)
	if e := b.heard("ssh.key-changed"); e.Data["owner"] != "Robin" || e.Data["account"] != "robin" || e.Data["fingerprint"] != print1 {
		t.Errorf("%+v", e.Data)
	}
	var l Keys
	o.Do("security.keys.list", struct{}{}, "", &l)
	if len(l.Keys) != 1 || l.Keys[0].Owner != "Robin" || l.Keys[0].Person != "p7" || !l.Keys[0].Removable || len(l.People) != 1 {
		t.Fatalf("%+v", l)
	}
	if k, err := b.m.KeysOf(context.Background(), "p7"); err != nil || len(k) != 1 || k[0].Accounts[0] != "robin" {
		t.Errorf("%+v %v", k, err)
	}
	// Removed and put back, with its limits.
	o.Confirmed().Do("security.keys.remove", map[string]any{"fingerprint": print1, "account": "robin"}, "robin", nil)
	o.Do("security.keys.list", struct{}{}, "", &l)
	if len(l.Keys) != 0 || len(l.Gone) != 1 || l.Gone[0].Way != "removed" {
		t.Fatalf("%+v", l)
	}
	o.Confirmed().Do("security.keys.back", map[string]any{"id": l.Gone[0].ID}, "SSH", nil)
	b.mu.Lock()
	x := b.adds[len(b.adds)-1]
	b.mu.Unlock()
	if x.Account != "robin" || !x.Tunnel || len(x.From) != 1 || x.Owner != "Robin" || strings.Contains(x.Key, "comment") {
		t.Errorf("%+v", x)
	}
	// Refused on the whole server: the first one needs a confirmation.
	var r Removed
	o.Confirmed().Do("security.keys.remove", map[string]any{"fingerprint": print1, "account": ""}, "SSH", &r)
	if r.Waiting == nil {
		t.Fatal("the change of the SSH server does not wait")
	}
	o.Do("security.confirm", map[string]any{"id": r.Waiting.ID}, "", nil)
	o.Do("security.keys.list", struct{}{}, "", &l)
	if len(l.Gone) != 1 || l.Gone[0].Way != "refused" || l.Gone[0].Accounts[0] != "robin" {
		t.Fatalf("%+v", l.Gone)
	}
	// After 30 days there is no way back.
	id := l.Gone[0].ID
	b.pass(31 * 24 * time.Hour)
	o.Confirmed().Refused("security.keys.back", map[string]any{"id": id}, "SSH", "NOT-FOUND")
	// The owner leaves NOVA.
	b.Emit("person.removed", core.Object{Kind: "person", ID: "p7"}, core.Data{"person": "p7"})
	for range 100 {
		if o.Do("security.keys.list", struct{}{}, "", &l); len(l.Keys) == 1 && l.Keys[0].Gone {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("the key of a removed person is not marked")
}

func (b *bench) fails(ip string, n int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	f := secapi.Failure{From: netip.MustParseAddr(ip), Accounts: 2}
	for i := range n {
		f.At = append(f.At, b.clock.Add(-time.Duration(i)*time.Second))
	}
	b.tries.Failures = append(b.tries.Failures, f)
}

func (b *bench) blocked() map[string]int {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := map[string]int{}
	for _, x := range b.blocks {
		for _, a := range x.Add {
			out[a.Net.String()] = a.Seconds
		}
	}
	b.blocks = nil
	return out
}

func TestSEC06_BlocksAndDoubles(t *testing.T) {
	b := setup(t)
	o, ctx := b.As("Owner"), context.Background()
	b.staff.known = []netip.Addr{netip.MustParseAddr("192.0.2.50")}
	b.fails("192.0.2.1", 10)
	b.fails("192.0.2.2", 9)            // below the limit
	b.fails("10.1.1.1", 50)            // private
	b.fails("192.0.2.50", 30)          // a person is signed in from there
	b.fails("198.51.100.7", 30)        // excepted
	b.fails("2001:db8:1:2::a", 5)      // together over the limit
	b.fails("2001:db8:1:2:ffff::b", 5) //
	b.m.watch(ctx)
	if got := b.blocked(); fmt.Sprint(got) != fmt.Sprint(map[string]int{"192.0.2.1/32": 3600, "2001:db8:1:2::/64": 3600}) {
		t.Fatalf("%v", got)
	}
	if e := b.heard("attacker.blocked"); e.Data["service"] != "ssh" || e.Data["until"] == "" {
		t.Errorf("%+v", e.Data)
	}
	var l Blocks
	o.Do("security.blocks.list", struct{}{}, "", &l)
	if l.Total != 2 || len(l.Spared) != 2 || !slices.ContainsFunc(l.Spared, func(s Spared) bool { return s.Net == "192.0.2.50/32" && s.Why == whyPerson }) {
		t.Fatalf("%+v", l)
	}
	// Whoever comes back is blocked for twice the time.
	for _, want := range []int{7200, 14400} {
		b.pass(5 * time.Hour)
		b.fails("192.0.2.1", 12)
		b.m.watch(ctx)
		if got := b.blocked()["192.0.2.1/32"]; got != want {
			t.Errorf("%d seconds, expected %d", got, want)
		}
	}
	// Released: at once, and the next block begins with an hour again.
	o.Do("security.blocks.release", map[string]any{"net": "192.0.2.1"}, "", nil)
	o.Refused("security.blocks.release", map[string]any{"net": "192.0.2.1"}, "", "NOT-FOUND")
	b.fails("192.0.2.1", 12)
	b.m.watch(ctx)
	if got := b.blocked()["192.0.2.1/32"]; got != 3600 {
		t.Errorf("after a release: %d", got)
	}
	// The kernel has lost its table: everything that counts is set again.
	b.mu.Lock()
	b.present, b.blocks = false, nil
	b.mu.Unlock()
	b.m.watch(ctx)
	b.mu.Lock()
	defer b.mu.Unlock()
	if x := b.blocks[len(b.blocks)-1]; !x.Whole || len(x.Add) != 1 || x.Add[0].Seconds < 3590 || x.Add[0].Seconds > 3600 {
		t.Errorf("%+v", x)
	}
}

func TestSEC06_T03_AnotherDoorman(t *testing.T) {
	b := setup(t)
	b.doormen = []secapi.Doorman{{Name: "fail2ban", List: []netip.Addr{netip.MustParseAddr("192.0.2.1")}}}
	var l Blocks
	b.As("Owner").Do("security.blocks.list", struct{}{}, "", &l)
	if len(l.Doormen) != 1 || l.Doormen[0].Name != "fail2ban" {
		t.Fatalf("%+v", l)
	}
	b.fails("192.0.2.1", 50)
	b.m.watch(context.Background())
	if got := b.blocked(); len(got) != 0 {
		t.Errorf("blocked twice: %v", got)
	}
	// The sign-in of NOVA is not in its care.
	for range 10 {
		b.Emit("session.refused", core.Object{Kind: "sign-in"}, core.Data{"ip": "192.0.2.3"})
	}
	for range 100 {
		b.m.watch(context.Background())
		if got := b.blocked(); got["192.0.2.3/32"] == 3600 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("failures at NOVA's own page do not count")
}

func TestSEC06_T04_ThousandsOfAddresses(t *testing.T) {
	b := setup(t)
	for i := range 300 {
		b.fails(fmt.Sprintf("192.0.%d.%d", 3+i/200, 1+i%200), 1)
	}
	b.m.watch(context.Background())
	b.mu.Lock()
	var slow []int
	for _, x := range b.blocks {
		slow = append(slow, x.Slow...)
	}
	b.mu.Unlock()
	if !slices.Equal(slow, []int{22}) {
		t.Errorf("no limit for the service: %v", slow)
	}
	l, err := b.m.underAttack(context.Background())
	if err != nil || len(l) != 1 || l[0].Value != 300 {
		t.Errorf("%+v %v", l, err)
	}
	b.pass(11 * time.Minute)
	b.m.watch(context.Background())
	if l, err := b.m.underAttack(context.Background()); err != nil || len(l) != 0 {
		t.Errorf("the attack does not end: %+v %v", l, err)
	}
}

func TestSEC06_ByHand(t *testing.T) {
	b := setup(t)
	o := b.As("Owner")
	o.Refused("security.blocks.add", map[string]any{"net": "10.0.0.1", "minutes": 60, "reason": ""}, "", "INVALID")
	o.Refused("security.blocks.add", map[string]any{"net": "192.0.2.0/24", "minutes": 60, "reason": ""}, "", "INVALID")
	o.Refused("security.blocks.add", map[string]any{"net": "192.0.2.1", "minutes": 5, "reason": ""}, "", "INVALID")
	o.Refused("security.blocks.add", map[string]any{"net": "198.51.100.1", "minutes": 60, "reason": ""}, "", "SEC-06-E1")
	if _, err := wishFrom(b, "192.0.2.77", "", "security.blocks.add", `{"net":"192.0.2.77","minutes":60,"reason":""}`, ""); fault.From(err).Code != "SEC-06-E1" {
		t.Errorf("the own address: %v", err)
	}
	o.Do("security.blocks.add", map[string]any{"net": "192.0.2.1", "minutes": 60, "reason": "too curious"}, "", nil)
	o.Refused("security.blocks.never", map[string]any{"net": "0.0.0.0/0", "note": "", "on": true}, "", "INVALID")
	o.Do("security.blocks.never", map[string]any{"net": "192.0.2.0/24", "note": "the office", "on": true}, "", nil)
	var l Blocks
	o.Do("security.blocks.list", struct{}{}, "", &l)
	if l.Total != 0 || len(l.Never) != 2 {
		t.Errorf("an exception releases at once: %+v", l)
	}
	o.Do("security.blocks.watch", map[string]any{"ssh": false, "nova": true}, "", nil)
	b.fails("192.0.3.1", 50)
	b.blocked()
	b.m.watch(context.Background())
	if got := b.blocked(); len(got) != 0 {
		t.Errorf("SSH is not watched: %v", got)
	}
}

func TestChecksAndAlerts(t *testing.T) {
	b := setup(t)
	ctx := context.Background()
	if _, err := b.m.openDoors(ctx); err == nil {
		t.Error("what was never looked at must not count as closed")
	}
	got := map[string]string{}
	for _, c := range b.m.Checks(ctx) {
		if !c.Known {
			got[c.Name] = "unknown"
		}
		for _, f := range c.Findings {
			got[f.Check] = f.Severity
			if f.Section == "" || f.Object.Kind == "" {
				t.Errorf("%+v", f)
			}
		}
	}
	want := map[string]string{"door-open": Critical, "firewall-basis": Medium, "outside": "unknown", "ssh-passwords": High, "ssh-root-key": Low, "ssh-methods": Low,
		// Nobody answers these questions here.
		"accounts": "unknown", "sudo": "unknown", "signins": "unknown", "secrets": "unknown", "updates": "unknown", "weaknesses": "unknown"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("%v\nexpected %v", got, want)
	}
	if l, err := b.m.openDoors(ctx); err != nil || len(l) != 1 || l[0].Object.ID != "5432/tcp" {
		t.Errorf("%+v %v", l, err)
	}
}

// meantPorts says which ports are meant to be open.
type meantPorts []int

func (m meantPorts) Expected(port int) bool { return slices.Contains(m, port) }

func TestPRV08_ConsentAndClosing(t *testing.T) {
	b := setup(t)
	o := b.As("Owner")
	x, ok := core.Use[Closer](b.Kernel, "sec.closer")
	if !ok {
		t.Fatal("nothing closes new ports")
	}
	ctx := t.Context()
	if _, err := x.CloseNew(ctx, 5432, "postgres"); fault.From(err).Code != "SEC-NO-CONSENT" {
		t.Fatal(err)
	}
	o.Refused("security.consent.give", struct{}{}, "", "CONFIRM")
	b.As("Viewer").Confirmed().Refused("security.consent.give", struct{}{}, "new ports", "NO-PERMISSION")
	o.Confirmed().Do("security.consent.give", struct{}{}, "new ports", nil)
	var c Consent
	o.Do("security.consent.get", struct{}{}, "", &c)
	if !c.On || c.By != "Owner" || c.At == "" {
		t.Fatalf("%+v", c)
	}
	// The ways in of people stay, and what nobody reaches needs nothing.
	for _, port := range []int{22, 443, 3000, 4000} {
		if _, err := x.CloseNew(ctx, port, ""); fault.From(err).Code != "SEC-NOT-BY-ITSELF" {
			t.Errorf("%d: %v", port, err)
		}
	}
	a, err := x.CloseNew(ctx, 5432, "postgres")
	if err != nil || a.ID == "" {
		t.Fatal(a, err)
	}
	b.mu.Lock()
	in := b.sets[len(b.sets)-1]
	n := len(b.sets)
	b.mu.Unlock()
	// The safety timer counts here as well.
	if n != 1 || in.Minutes != closeMinutes || len(in.Set) != 1 || in.Set[0].Port != 5432 || in.Set[0].Who != fw.Private {
		t.Fatalf("%d %+v", n, in)
	}
	var found int
	if err := b.DB().QueryRow(`SELECT count(*) FROM audit WHERE action = ? AND phase = 'done' AND object_id = '5432/tcp'`, autoClosed).Scan(&found); err != nil || found != 1 {
		t.Error(found, err)
	}
	var ch Changes
	o.Do("security.changes", struct{}{}, "", &ch)
	if len(ch.Changes) != 1 || ch.Changes[0].State != "waiting" {
		t.Fatalf("%+v", ch)
	}
	o.Do("security.confirm", map[string]any{"id": a.ID}, "", nil)
	o.Do("security.consent.withdraw", struct{}{}, "", nil)
	if _, err := x.CloseNew(ctx, 5432, ""); fault.From(err).Code != "SEC-NO-CONSENT" {
		t.Error(err)
	}
}

// The consent counts only as long as its giver could still give it.
func TestPRV08_ConsentEndsWithTheRight(t *testing.T) {
	b := setup(t)
	o := b.As("Owner")
	o.Confirmed().Do("security.consent.give", struct{}{}, "new ports", nil)
	if _, err := b.Records.Exec(t.Context(), `UPDATE sec_consent SET person = 'Viewer'`); err != nil {
		t.Fatal(err)
	}
	if b.m.Agreed(t.Context()).On {
		t.Fatal("somebody without the right has agreed")
	}
	var left int
	if err := b.DB().QueryRow(`SELECT count(*) FROM sec_consent`).Scan(&left); err != nil || left != 0 {
		t.Error(left, err)
	}
}

func TestPRV08_T03_MeantIsSilent(t *testing.T) {
	b := setup(t)
	var f Firewall
	o := b.As("Owner")
	o.Do("security.firewall.get", struct{}{}, "", &f)
	if l, err := b.m.openDoors(t.Context()); err != nil || len(l) != 1 || f.Shared == nil {
		t.Fatalf("%+v %v", l, err)
	}
	b.Provide("prv", meantPorts{5432})
	b.Provide("prv.shared", func() []Shared { return []Shared{{Port: 3000, Audience: "link", By: "Robin"}} })
	if l, err := b.m.openDoors(t.Context()); err != nil || len(l) != 0 {
		t.Fatalf("%+v %v", l, err)
	}
	o.Do("security.firewall.get", struct{}{}, "", &f)
	if !f.Doors[2].Meant || !f.Doors[2].Danger || len(f.Shared) != 1 || f.Shared[0].Port != 3000 {
		t.Fatalf("%+v", f)
	}
}
