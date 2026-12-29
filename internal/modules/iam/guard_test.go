package iam

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/iam/iamtest"
)

func wrongOnce(b *iamtest.Browser, login string) *fault.Fault {
	_, err := b.Try("iam.password.sign-in", PasswordIn{Login: login, Password: "wrong wrong wrong"})
	return fault.From(err)
}

func TestIAM09_T01_GuessingIsSlowAndTheOwnerGetsIn(t *testing.T) {
	x, owner, d := ready(t)
	secret := x.app(owner, func(a string) { x.confirmKey(owner, d, a) })
	home := iamtest.Internet(x.Kernel, "203.0.113.5")
	out := x.password(home, "dana")
	home.Do(t, "iam.second-factor", SecondIn{Ticket: out.Ticket, Kind: "app", Code: iamtest.Code(t, secret, x.m.now())}, nil)
	x.pass(time.Minute)
	// An attacker with a new address for every attempt (T05): after ten free
	// attempts one every thirty seconds at most.
	tried := 0
	for i := range 200 {
		b := iamtest.Internet(x.Kernel, fmt.Sprintf("198.51.%d.%d", 100+i/200, i%200+1))
		if wrongOnce(b, "dana").Code == "IAM-02-E1" {
			tried++
		}
		x.pass(5 * time.Second)
	}
	if tried > freeAccount+200*5/30+4 {
		t.Fatalf("%d guesses in %d seconds", tried, 200*5)
	}
	// Meanwhile the real person signs in from a known browser, by passkey and
	// through the tunnel, without any wait.
	again := iamtest.Internet(x.Kernel, "192.0.2.99")
	again.Meta.Device = home.Meta.Device
	if out := x.password(again, "dana"); out.Need != "second-factor" {
		t.Fatalf("%+v", out)
	}
	x.byKey(iamtest.Tunnel(x.Kernel), d)
	x.password(iamtest.Tunnel(x.Kernel), "dana")
}

func TestIAM09_Pauses(t *testing.T) {
	x := newKit(t)
	x.person("dana", "Owner")
	b := iamtest.Internet(x.Kernel, "198.51.100.1")
	for range free {
		if f := wrongOnce(b, "dana"); f.Code != "IAM-02-E1" {
			t.Fatalf("%+v", f)
		}
	}
	last := int64(0)
	for range 6 {
		f := wrongOnce(b, "dana")
		ms, _ := f.Data["retryAfterMs"].(int64)
		if f.Code != "IAM-WAIT" || ms <= last {
			t.Fatalf("%+v after %d ms", f, last)
		}
		last = ms
		// Asking during the pause does not lengthen it, and the clock of the
		// system cannot shorten it.
		x.set(24 * time.Hour)
		if f := wrongOnce(b, "dana"); f.Code != "IAM-WAIT" {
			t.Fatalf("%+v", f)
		}
		x.set(-24 * time.Hour)
		x.mono.Add((ms + 1) * int64(time.Millisecond))
		if f := wrongOnce(b, "dana"); f.Code != "IAM-02-E1" {
			t.Fatalf("%+v", f)
		}
	}
	if last < 50_000 {
		t.Fatalf("the pause grew only to %d ms", last)
	}
}

func TestIAM09_ManyAtTheSameMoment(t *testing.T) {
	x := newKit(t)
	x.person("dana", "Owner")
	var checked atomic.Int32
	var wg sync.WaitGroup
	for range 60 {
		wg.Go(func() {
			if wrongOnce(iamtest.Internet(x.Kernel, "198.51.100.1"), "dana").Code == "IAM-02-E1" {
				checked.Add(1)
			}
		})
	}
	wg.Wait()
	if checked.Load() > free {
		t.Fatalf("%d passwords were checked together", checked.Load())
	}
}

func TestIAM09_T02_ANetworkIsBlocked(t *testing.T) {
	x, owner, d := ready(t)
	var last *fault.Fault
	for i := range 200 {
		b := iamtest.Internet(x.Kernel, "198.51.100.66")
		if last = wrongOnce(b, fmt.Sprintf("name%d", i)); last.Code == "IAM-09-E1" {
			break
		}
	}
	if last.Code != "IAM-09-E1" || last.Message != "Too many attempts came from your network. Try again in 60 minutes or use the SSH tunnel." {
		t.Fatalf("%+v", last)
	}
	// T08: refused before any slow work.
	at := time.Now()
	for range 50 {
		wrongOnce(iamtest.Internet(x.Kernel, "198.51.100.66"), "dana")
	}
	t.Logf("a blocked attempt takes %v", time.Since(at)/50)
	x.byKey(iamtest.Tunnel(x.Kernel), d) // the tunnel is never blocked
	if f := iamtest.Tunnel(x.Kernel).Refused(t, "IAM-SECOND-FACTOR", "iam.password.sign-in", PasswordIn{Login: "dana", Password: secretWord}); !strings.Contains(f.Message, "passkey") {
		t.Fatalf("%+v", f)
	}
	if wrongOnce(iamtest.Internet(x.Kernel, "198.51.100.67"), "dana").Code != "IAM-02-E1" {
		t.Fatal("the neighbour is blocked as well")
	}
	x.set(-20 * 24 * time.Hour) // a clock that goes back makes no block of weeks
	if f := wrongOnce(iamtest.Internet(x.Kernel, "198.51.100.66"), "dana"); f.Data["retryAfterMs"].(int64) > 3_700_000 {
		t.Fatalf("%+v", f.Data)
	}
	x.set(20 * 24 * time.Hour)
	var list []Block
	owner.Do(t, "iam.blocks.list", nil, &list)
	if len(list) != 1 || list[0].Network != "198.51.100.66/32" {
		t.Fatalf("%+v", list)
	}
	x.person("alex", "Administrator")
	admin := iamtest.Tunnel(x.Kernel)
	x.password(admin, "alex")
	admin.Refused(t, "NO-PERMISSION", "iam.blocks.list", nil) // T07
	x.confirmKey(owner, d, "iam.blocks.remove")
	owner.Do(t, "iam.blocks.remove", networkIn{list[0].Network}, nil, list[0].Network)
	if wrongOnce(iamtest.Internet(x.Kernel, "198.51.100.66"), "zed").Code != "IAM-02-E1" {
		t.Fatal("still blocked")
	}
}

func TestIAM09_T03_ExceptionsAreNotTooWide(t *testing.T) {
	for s, ok := range map[string]bool{
		"203.0.113.0/24": true, "10.0.0.0/8, 192.168.0.0/16": true, "2001:db8::/32": true, "198.51.100.7": true, "": true,
		"0.0.0.0/0": false, "0.0.0.0/1 128.0.0.0/1": false, "::/0": false, "8.0.0.0/8": false, "2000::/3": false, "10.0.0.0/7": false, "abc": false,
	} {
		if _, err := parseNetworks(s); (err == nil) != ok {
			t.Errorf("%q: %v", s, err)
		}
	}
}

func testGuard() (*guard, *time.Duration) {
	now := new(time.Duration)
	return newGuard(func() time.Duration { return *now }, func() pace { return paces["normal"] }), now
}

func TestIAM09_T04_ManyPeopleBehindOneAddress(t *testing.T) {
	g, now := testGuard()
	office := netip.MustParsePrefix("203.0.113.9/32")
	for i := range 20 {
		a, _ := g.begin(who{login: fmt.Sprint("p", i), person: fmt.Sprint("p", i), net: office, public: true})
		a.succeeded()
	}
	blocked := func(net netip.Prefix) (n int) {
		for i := range 2000 {
			*now += time.Hour / 2
			a, _ := g.begin(who{login: fmt.Sprint("q", i%7), net: net, public: true})
			if a != nil && a.failed().block {
				return i + 1
			}
		}
		return -1
	}
	busy, other := blocked(office), blocked(netip.MustParsePrefix("198.51.100.9/32"))
	if other != netFailures || busy >= 0 && busy < 10*netFailures {
		t.Fatalf("office blocked after %d, a stranger after %d", busy, other)
	}
}

func TestIAM09_T08_MemoryIsFixed(t *testing.T) {
	g, _ := testGuard()
	for i := range 100_000 {
		g.begin(who{login: fmt.Sprint("random", i), net: netip.PrefixFrom(netip.AddrFrom4([4]byte{100, byte(i >> 16), byte(i >> 8), byte(i)}), 32), public: true})
	}
	if len(g.exact) != 0 {
		t.Fatalf("%d entries of strangers", len(g.exact))
	}
}

func TestIAM09_ADeviceIsForgottenAfterTenMistakes(t *testing.T) {
	x := newKit(t)
	x.person("dana", "Owner")
	b := iamtest.Tunnel(x.Kernel)
	x.password(b, "dana")
	mark := b.Meta.Device
	thief := iamtest.Internet(x.Kernel, "198.51.100.1")
	thief.Meta.Device = mark
	n := 0
	for range 200 {
		if wrongOnce(thief, "dana").Code == "IAM-02-E1" {
			if n++; x.m.deviceOf(t.Context(), mark, x.one(`SELECT id FROM iam_identity`)) == "" {
				break
			}
		}
		x.mono.Add(int64(time.Minute))
	}
	if n != maxDeviceBad {
		t.Fatalf("forgotten after %d", n)
	}
}

func TestPublicAndSafe(t *testing.T) {
	m := func(ip, host string, tls bool) core.Meta {
		return core.Meta{IP: netip.MustParseAddr(ip), Host: host, TLS: tls}
	}
	for _, c := range []struct {
		meta         core.Meta
		public, safe bool
	}{
		{m("127.0.0.1", "localhost:8443", false), false, true},
		{m("::1", "[::1]:8443", false), false, true},
		{m("::ffff:127.0.0.1", "127.0.0.1", false), false, true},
		{m("127.0.0.1", "nova.example.com", false), true, false}, // a local proxy in front
		{m("127.0.0.1", "localhost.evil.example", false), true, false},
		{m("203.0.113.1", "localhost", false), true, false},
		{m("203.0.113.1", "nova.example.com", true), true, true},
		{core.Meta{Host: "localhost"}, true, false},
	} {
		if Public(c.meta) != c.public || Safe(c.meta) != c.safe {
			t.Errorf("%+v: public %v, safe %v", c.meta, Public(c.meta), Safe(c.meta))
		}
	}
}

// Leaving before the answer arrives neither saves an attempt nor loses a
// session half way.
func TestIAM09_LeavingEarlyIsCounted(t *testing.T) {
	x := newKit(t)
	x.person("dana", "Owner")
	gone, leave := context.WithCancel(t.Context())
	leave()
	b := iamtest.Internet(x.Kernel, "198.51.100.9")
	b.Ctx = gone
	for range free {
		if f := wrongOnce(b, "dana"); f.Code != "IAM-02-E1" {
			t.Fatalf("%+v", f)
		}
	}
	if f := wrongOnce(b, "dana"); f.Code != "IAM-WAIT" {
		t.Fatalf("%+v", f)
	}
	home := iamtest.Tunnel(x.Kernel)
	home.Ctx = gone
	x.pass(time.Hour)
	x.password(home, "dana")
	home.Ctx = nil
	home.Do(t, "me.get", nil, nil)
}
