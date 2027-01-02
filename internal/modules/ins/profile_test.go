package ins

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	entry "github.com/nova-desktop/nova/internal/helper/entrance/api"
	helper "github.com/nova-desktop/nova/internal/helper/ins"
	"github.com/nova-desktop/nova/internal/modules/dom"
	"github.com/nova-desktop/nova/internal/modules/iam"
	"github.com/nova-desktop/nova/internal/modules/iam/iamtest"
	"github.com/nova-desktop/nova/internal/modules/prm"
	dns "github.com/nova-desktop/nova/internal/names"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/seal"
	"github.com/nova-desktop/nova/internal/web/ways"
)

type M = map[string]any

const (
	ours   = "93.184.216.34"
	home   = "198.51.100.7"
	wanted = "nova.example.com"
)

// town stands for everything around the connection.
type town struct {
	mu      sync.Mutex
	ahead   time.Duration
	v4      []string
	good    map[string]bool // by id
	open    map[string][]string
	problem *fault.Fault
	look    dom.OwnLook
	closes  int
	stuck   bool
	cards   []dns.Card
	private []bool
	maker   string
	peers   []netip.Addr
}

func (w *town) do(fn func())         { w.mu.Lock(); defer w.mu.Unlock(); fn() }
func (w *town) now() time.Time       { w.mu.Lock(); defer w.mu.Unlock(); return time.Now().Add(w.ahead) }
func (w *town) pass(d time.Duration) { w.do(func() { w.ahead += d }) }

func (w *town) OwnNames(_ context.Context, l []string) ([]string, error) {
	if strings.ContainsAny(l[0], " *") || !strings.Contains(l[0], ".") {
		return nil, fault.Invalid("name", "no")
	}
	return slices.Clone(l), nil
}
func (w *town) OwnSelf(context.Context) ([]string, []string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.v4), nil, nil
}
func (w *town) OwnLookAt(*core.Ctx, []string, int) (dom.OwnLook, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.look, nil
}
func (w *town) OwnOpen(_ *core.Ctx, l []string, _ int) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	id := "record-" + l[0]
	w.open[id] = slices.Clone(l)
	return id, nil
}
func (w *town) OwnSee(_ context.Context, id string) (dom.Own, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	l, ok := w.open[id]
	o := dom.Own{ID: id, Names: l, Good: w.good[id], Problem: w.problem, Fingerprint: "ab12"}
	return o, ok
}
func (w *town) OwnClose(_ *core.Ctx, id string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stuck {
		return errors.New("the web server is away")
	}
	w.closes++
	delete(w.open, id)
	return nil
}
func (w *town) OwnContact(context.Context, string) error { return nil }

type bed struct {
	*coretest.Kit
	t   *testing.T
	w   *town
	r   *roads
	own *iamtest.Browser // through the tunnel
	key map[*iamtest.Browser]*iamtest.Device
}

func build(t *testing.T) *bed {
	t.Helper()
	w := &town{v4: []string{ours}, good: map[string]bool{}, open: map[string][]string{}}
	w.look.Server, w.look.Alone = "nginx", true
	b := &bed{t: t, w: w}
	reg := func(k *core.Kernel) error {
		if err := Register(k); err != nil {
			return err
		}
		k.Provide("dom", w)
		m, _ := core.Use[*Module](k, "ins")
		b.r = m.roads
		b.r.now = w.now
		b.r.cards = func(context.Context) ([]dns.Card, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			return slices.Clone(w.cards), nil
		}
		b.r.peers = func(int) []netip.Addr { w.mu.Lock(); defer w.mu.Unlock(); return slices.Clone(w.peers) }
		b.r.maker = func() string { w.mu.Lock(); defer w.mu.Unlock(); return w.maker }
		b.r.mesh.socket = filepath.Join(t.TempDir(), "none.sock")
		return nil
	}
	b.Kit = coretest.New(t, iam.Register, reg, prm.Register)
	if err := os.MkdirAll(filepath.Dir(b.Dirs.MasterKey()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b.Dirs.MasterKey(), bytes.Repeat([]byte{7}, seal.KeySize), 0o600); err != nil {
		t.Fatal(err)
	}
	ops.Handle(b.Helper, core.OpStartWorker, func(*ops.Call, core.StartWorker) (prm.Started, error) {
		return prm.Started{FullControl: []string{"sudo"}}, nil
	})
	ops.Handle(b.Helper, helper.OpPrivate, func(_ *ops.Call, in helper.PrivateIn) (struct{}, error) {
		w.do(func() { w.private = append(w.private, in.On) })
		return struct{}{}, nil
	})
	return b
}

func lay(t *testing.T) *bed {
	t.Helper()
	b := build(t)
	b.own = iamtest.Tunnel(b.Kernel)
	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	in, d := withKey(t, b.own, code(t, b.Kit), u.Username)
	b.own.Do(t, "ins.claim.finish", in, nil)
	b.key = map[*iamtest.Browser]*iamtest.Device{b.own: d}
	return b
}

// critical confirms the identity and sends the wish.
func (b *bed) critical(who *iamtest.Browser, action string, in any, word string, out any) {
	b.t.Helper()
	b.prove(who, action)
	who.Do(b.t, action, in, out, word)
}

func (b *bed) prove(who *iamtest.Browser, action string) {
	b.t.Helper()
	var o struct{ Passkey json.RawMessage }
	who.Do(b.t, "iam.confirm.options", iam.ConfirmOptionsIn{Action: action}, &o)
	who.Do(b.t, "iam.confirm", iam.ConfirmIn{Action: action, Passkey: b.key[who].Sign(b.t, o.Passkey, who.Meta.Origin)}, nil)
}

func (b *bed) refused(code, action string, in any, word string) *fault.Fault {
	b.t.Helper()
	b.prove(b.own, action)
	return b.own.Refused(b.t, code, action, in, word)
}

// outside is the same session at the new address. In truth a person signs in
// there; that a cookie of another address does not count is a test of IAM.
func (b *bed) outside(host, ip string) *iamtest.Browser {
	o := iamtest.Internet(b.Kernel, ip)
	o.Meta.Host, o.Meta.Origin = host, "https://"+host
	return o
}

// register gets a session at the new address through the personal link.
func (b *bed) register(host, ip string) *iamtest.Browser {
	b.t.Helper()
	b.prove(b.own, "iam.move.mine")
	var link struct{ URL string }
	b.own.Do(b.t, "iam.move.mine", nil, &link)
	token := link.URL[strings.LastIndex(link.URL, "/")+1:]
	o := b.outside(host, ip)
	var x struct {
		Flow    string
		Passkey json.RawMessage
	}
	o.Do(b.t, "iam.move.begin", M{"token": token}, &x)
	d, raw := iamtest.Create(b.t, x.Passkey, o.Meta.Origin)
	o.Do(b.t, "iam.move.finish", M{"token": token, "flow": x.Flow, "name": "Laptop", "passkey": raw}, nil)
	b.key[o] = d
	return o
}

func (b *bed) get() (out Reach) { b.t.Helper(); b.own.Do(b.t, "ins.reach.get", nil, &out); return out }
func (b *bed) step()            { b.r.step(b.t.Context()) }
func (b *bed) ways(kind string) []ways.Way {
	return b.r.ways(b.t.Context(), kind)
}

// published goes the whole way to a confirmed address.
func (b *bed) published(in M, host string) *iamtest.Browser {
	b.t.Helper()
	word := host
	b.critical(b.own, "ins.reach.begin", in, word, nil)
	b.w.do(func() { b.w.good["record-"+host] = true })
	b.step()
	b.own.Do(b.t, "ins.reach.try", nil, nil)
	o := b.register(host, home)
	o.Do(b.t, "ins.reach.confirm", nil, nil)
	return o
}

func TestINS06_T01_OpenTryConfirm(t *testing.T) {
	b := lay(t)
	var out Reach
	b.critical(b.own, "ins.reach.begin", M{"mode": "domain", "name": "Nova.Example.com"}, wanted, &out)
	if out.Opening == nil || out.Opening.State != preparing || out.Opening.Origin != "https://"+wanted || out.Opening.Port != 443 {
		t.Fatalf("%+v", out.Opening)
	}
	b.own.Refused(t, "INS-NOT-READY", "ins.reach.try", nil)
	// INS-08-E1 and E2 with their facts, while it waits.
	b.w.do(func() {
		b.w.problem = fault.New(409, "DOM-01-E1", "leads to 192.0.2.9", "Correct it.").With("is", []string{"192.0.2.9"}).With("value", ours)
	})
	b.step()
	if p := b.get().Opening.Problem; p == nil || p.Code != "INS-08-E1" || p.Message != "This name points to a different server." || p.Data["value"] != ours || p.Data["is"] == nil {
		t.Fatalf("%+v", p)
	}
	b.w.do(func() {
		b.w.problem = fault.New(409, "DOM-03-E2", "wait", "later").With("again", "2030-01-01T00:00:00Z")
	})
	b.step()
	if p := b.get().Opening.Problem; p.Code != "INS-08-E2" || p.Data["again"] == nil {
		t.Fatalf("%+v", p)
	}
	if len(b.ways(ways.Door)) != 0 {
		t.Fatal("open before the trial")
	}
	b.w.do(func() { b.w.problem = nil; b.w.good["record-"+wanted] = true })
	b.step()
	b.own.Do(t, "ins.reach.try", nil, &out)
	if out.Opening.State != trying || out.Left < 100 || out.Left > 120 {
		t.Fatalf("%+v", out)
	}
	l := b.ways(ways.Door)
	if len(l) != 1 || l[0].Left <= 0 || l[0].Left > 120_000 || l[0].Hosts[0] != wanted || len(l[0].Allow) != 0 {
		t.Fatalf("%+v", l)
	}
	// The old tab proves nothing.
	if f := b.own.Refused(t, "INS-CONFIRM-THERE", "ins.reach.confirm", nil); f.Data["origin"] != "https://"+wanted {
		t.Error(f)
	}
	// Strangers learn neither the version nor anything else that is new.
	var h Hello
	b.outside(wanted, "192.0.2.44").Do(t, "ins.hello", nil, &h)
	if h.Version != "" {
		t.Errorf("%+v", h)
	}
	o := b.register(wanted, home)
	o.Do(t, "ins.hello", nil, &h)
	if h.Version == "" {
		t.Error("the signed-in person does not see the version")
	}
	o.Do(t, "ins.reach.confirm", nil, &out)
	if out.Active == nil || out.Opening != nil || out.Here != out.Active.ID || out.Active.Fingerprint == "" {
		t.Fatalf("%+v", out)
	}
	if l := b.ways(ways.Door); len(l) != 1 || l[0].Left != 0 {
		t.Fatalf("%+v", l)
	}
	o.Do(t, "ins.reach.confirm", nil, nil) // a second press
	// Everybody hears of it, and the tunnel works as before.
	var n struct {
		Notes []struct{ Title, Body string }
	}
	_ = n
	raw, err := b.own.Try("notifications.list", M{})
	if err == nil && !strings.Contains(string(raw), "https://"+wanted) {
		t.Errorf("%s", raw)
	}
	if public, _ := core.Use[func() bool](b.Kernel, "ins.public"); !public() {
		t.Error("not public")
	}
	// Back to the tunnel: not from the address that would be closed, without saying so.
	b.prove(o, "ins.reach.tunnel")
	o.Refused(t, "INS-ON-IT", "ins.reach.tunnel", M{}, "tunnel")
	b.critical(b.own, "ins.reach.tunnel", M{}, "tunnel", &out)
	if out.Active != nil || len(b.ways(ways.Door)) != 0 || len(out.History) != 1 || b.w.closes != 1 {
		t.Fatalf("%+v %d", out, b.w.closes)
	}
	// T10: the history brings it back, with the same trial.
	b.refused("INVALID", "ins.reach.restore", M{"id": out.History[0].ID, "address": "https://other"}, "https://other")
	b.critical(b.own, "ins.reach.restore", M{"id": out.History[0].ID, "address": out.History[0].Origin}, out.History[0].Origin, &out)
	if out.Opening == nil || out.Opening.State != ready {
		t.Fatalf("%+v", out.Opening)
	}
	b.own.Do(t, "ins.reach.stop", nil, nil)
	b.w.pass(historyTime + time.Hour)
	b.step()
	if l := b.get().History; len(l) != 0 {
		t.Errorf("%+v", l)
	}
}

func TestINS06_T02_NobodyConfirms(t *testing.T) {
	b := lay(t)
	first := b.published(M{"mode": "domain", "name": wanted}, wanted)
	_ = first
	const next = "desk.example.com"
	b.w.do(func() { b.w.good["record-"+next] = true })
	b.critical(b.own, "ins.reach.begin", M{"mode": "domain", "name": next, "port": 8443}, next, nil)
	b.own.Do(t, "ins.reach.try", nil, nil)
	if len(b.ways(ways.Door)) != 2 {
		t.Fatal("the new one does not stand beside the old one")
	}
	b.refused("INS-OPENING", "ins.reach.begin", M{"mode": "domain", "name": "third.example.com"}, "third.example.com")
	b.w.do(func() { b.w.stuck = true })
	b.w.pass(trialTime + time.Second)
	// The Front Door gets no list with it any more, before anything else happens.
	if l := b.ways(ways.Door); len(l) != 1 || l[0].Hosts[0] != wanted {
		t.Fatalf("%+v", l)
	}
	b.step()
	out := b.get()
	if out.Opening != nil || out.Active == nil || out.Active.Name != wanted {
		t.Fatalf("%+v", out)
	}
	p := out.History[0].Problem
	if p == nil || p.Code != "INS-06-E1" || p.Message != "Nobody confirmed the new address within two minutes, so the earlier connection was kept." {
		t.Fatalf("%+v", p)
	}
	// T03: no browser came, so the provider's firewall is the likely cause.
	if s, _ := p.Data["cause"].(string); s != "Port 8443 is not reachable from the internet. Your cloud firewall is probably blocking it." {
		t.Error(p.Data)
	}
	if s, _ := p.Data["rule"].(string); !strings.Contains(s, "TCP port 8443 from anywhere") {
		t.Error(p.Data)
	}
	// The web server was away, so it is cleaned up later.
	b.w.do(func() { b.w.stuck = false })
	b.w.pass(cleanPause + time.Second)
	b.step()
	if b.w.open["record-"+next] != nil {
		t.Error("the failed address stays in the web server")
	}
	if m, _ := b.r.m.iam.Moving(t.Context()); m != nil && m.Host == next {
		t.Error("people are still asked to move to it")
	}
}

func TestINS06_ARestartDuringTheTrial(t *testing.T) {
	b := lay(t)
	b.w.do(func() { b.w.good["record-"+wanted] = true })
	b.critical(b.own, "ins.reach.begin", M{"mode": "domain", "name": wanted}, wanted, nil)
	b.own.Do(t, "ins.reach.try", nil, nil)
	b.w.pass(3 * time.Minute)
	b.r.mu.Lock()
	b.r.rows = nil
	b.r.mu.Unlock()
	if err := b.r.load(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(b.ways(ways.Door)) != 0 {
		t.Error("an unconfirmed address is open after the restart")
	}
	b.step()
	if x := b.get(); x.Opening != nil || x.History[0].State != failed {
		t.Errorf("%+v", x)
	}
}

func TestINS06_T04_TheListWithoutYou(t *testing.T) {
	b := lay(t)
	b.w.do(func() { b.w.peers = []netip.Addr{netip.MustParseAddr(home)}; b.w.good["record-"+wanted] = true })
	in := M{"mode": "domain", "name": wanted, "who": "list", "allow": []string{"203.0.113.0/24"}}
	f := b.refused("INS-06-E3", "ins.reach.begin", in, wanted)
	if f.Message != "This list does not include the address you are using now." || f.Data["you"] == nil {
		t.Fatalf("%+v", f)
	}
	in["without"] = true
	b.refused("CONFIRM", "ins.reach.begin", in, wanted)
	b.critical(b.own, "ins.reach.begin", in, "without my address", nil)
	b.own.Do(t, "ins.reach.try", nil, nil)
	if l := b.ways(ways.Door); len(l) != 1 || l[0].Allow[0].String() != "203.0.113.0/24" {
		t.Fatalf("%+v", l)
	}
	o := b.register(wanted, home)
	o.Refused(t, "INS-06-E3", "ins.reach.confirm", nil)
	o.Meta.IP = netip.MustParseAddr("203.0.113.8")
	o.Do(t, "ins.reach.confirm", nil, nil)

	// Other visitors at the same address: both lists count during the trial, and the old one comes back.
	b.critical(b.own, "ins.reach.begin", M{"mode": "domain", "name": wanted, "who": "list", "allow": []string{home}}, wanted, nil)
	b.own.Do(t, "ins.reach.try", nil, nil)
	if l := b.ways(ways.Door); len(l) != 1 || len(l[0].Allow) != 2 || l[0].Left != 0 {
		t.Fatalf("%+v", l)
	}
	closes := b.w.closes
	b.w.pass(trialTime + time.Second)
	b.step()
	if l := b.ways(ways.Door); len(l) != 1 || len(l[0].Allow) != 1 || l[0].Allow[0].String() != "203.0.113.0/24" || b.w.closes != closes {
		t.Fatalf("%+v", l)
	}
}

func TestINS06_T07_UnfittingValues(t *testing.T) {
	b := lay(t)
	for name, in := range map[string]M{
		"mode": {"mode": "telnet"}, "cloud": {"mode": "cloud"}, "tunnel": {"mode": "tunnel"}, "none": {},
		"port": {"mode": "domain", "name": wanted, "port": 70000}, "negative": {"mode": "domain", "name": wanted, "port": -1}, "80": {"mode": "domain", "name": wanted, "port": 80},
		"who": {"mode": "domain", "name": wanted, "who": "friends"}, "empty": {"mode": "domain", "name": wanted, "who": "list"},
		"list": {"mode": "domain", "name": wanted, "who": "list", "allow": []string{"example.com"}}, "all": {"mode": "domain", "name": wanted, "who": "list", "allow": []string{"0.0.0.0/0"}},
		"name": {"mode": "domain", "name": "a b"}, "noname": {"mode": "domain"}, "number as name": {"mode": "domain", "name": ours}, "mail": {"mode": "domain", "name": wanted, "email": "a@b@c"},
		"family": {"mode": "number", "family": "v5"}, "v6": {"mode": "number", "family": "v6"}, "both": {"mode": "number", "family": "both"},
		"proxies": {"mode": "domain", "name": wanted, "proxies": []string{"::/0"}},
		"card":    {"mode": "private", "card": "../x", "source": "own"}, "nocard": {"mode": "private", "card": "wg9", "source": "own"}, "source": {"mode": "private", "card": "wg0", "source": "web"},
		"low": {"mode": "private", "card": "wg0", "source": "own", "port": 443}, "privname": {"mode": "private", "card": "wg0", "source": "own", "name": "localhost"},
		"privnumber": {"mode": "private", "card": "wg0", "source": "own", "name": "10.8.0.01"},
	} {
		if f := b.own.Refused(t, "INVALID", "ins.reach.check", in); f.Message == "" {
			t.Error(name)
		}
	}
	// T08: only who holds server.connection.
	for _, a := range []string{"get", "check", "begin", "try", "confirm", "stop", "close", "tunnel", "restore", "remind"} {
		i := slices.IndexFunc(b.Actions(), func(x core.Action) bool { return x.Name == "ins.reach."+a })
		if i < 0 || b.Actions()[i].Permission != "server.connection" {
			t.Errorf("ins.reach.%s is not behind server.connection", a)
		}
	}
}

func TestINS08_Requirements(t *testing.T) {
	b := lay(t)
	if _, err := b.Records.Exec(t.Context(), `INSERT INTO iam_identity (id,login,name,state,handle,created_at) VALUES ('eli','eli','Eli','active',randomblob(32),?)`, core.Now()); err != nil {
		t.Fatal(err)
	}
	f := b.refused("INS-08-E3", "ins.reach.begin", M{"mode": "domain", "name": wanted}, wanted)
	if fmt.Sprint(f.Data["people"]) != "[Eli]" {
		t.Fatalf("%+v", f)
	}
	var sent struct{ People []string }
	if b.own.Do(t, "ins.reach.remind", nil, &sent); len(sent.People) != 1 {
		t.Error(sent)
	}
}

func TestINS08_E4_ServerShieldName(t *testing.T) {
	b := lay(t)
	in := M{"mode": "domain", "name": wanted}
	old := b.w.look
	b.w.do(func() { b.w.look.Server, b.w.look.Holders = "", []entry.Holder{{Port: 443, Program: "haproxy"}} })
	if f := b.refused("INS-08-E4", "ins.reach.begin", in, wanted); f.Message != "Port 443 is used by another web server." || !strings.Contains(f.Next, "haproxy") {
		t.Error(f)
	}
	b.w.do(func() { b.w.look.Holders = nil })
	b.refused("INS-NO-SERVER", "ins.reach.begin", in, wanted)
	b.w.do(func() { b.w.look = old; b.w.look.DNS.Look.Shield = "Cloudflare" })
	b.refused("INS-SHIELD", "ins.reach.begin", in, wanted)
	in["proxies"] = []string{"173.245.48.0/20"}
	b.w.do(func() { b.w.good["record-"+wanted] = true })
	b.critical(b.own, "ins.reach.begin", in, wanted, nil)
	b.own.Do(t, "ins.reach.try", nil, nil)
	if l := b.ways(ways.Door); len(l[0].Proxies) != 1 {
		t.Errorf("%+v", l)
	}
	b.own.Do(t, "ins.reach.stop", nil, nil)
	b.w.do(func() { b.w.look = old; b.w.look.Used = &dom.Used{By: "address", Target: wanted} })
	b.refused("INS-NAME-USED", "ins.reach.begin", in, wanted)
}

func TestINS09_BareAddressMoves(t *testing.T) {
	b := lay(t)
	b.w.do(func() { b.w.maker = "Amazon EC2" })
	f := b.refused("INS-09-E1", "ins.reach.begin", M{"mode": "number"}, "public")
	if f.Message != "This address will change when the server is stopped." || !strings.Contains(f.Next, "Elastic IP") {
		t.Error(f)
	}
	b.w.do(func() { b.w.look.Alone = false })
	b.refused("INS-PORT-SHARED", "ins.reach.begin", M{"mode": "number", "fixed": true}, "public")
	b.w.do(func() { b.w.good["record-"+ours] = true })
	var out Reach
	b.critical(b.own, "ins.reach.begin", M{"mode": "number", "fixed": true, "port": 9443}, "public", &out)
	if out.Opening.Origin != "https://"+ours+":9443" {
		t.Fatalf("%+v", out.Opening)
	}
	b.own.Do(t, "ins.reach.try", nil, nil)
	// The same number at another port is another place.
	wrongPort := b.outside(ours, home)
	wrongPort.Token = b.own.Token
	b.r.saw(wrongPort.Meta)
	if b.r.opening().Seen {
		t.Error("another port counts")
	}
	x := b.r.opening()
	x.State, x.Until = active, ""
	if err := b.r.save(t.Context(), *x); err != nil {
		t.Fatal(err)
	}
	// The server gets another public address (INS-06-T06). Two looks have to agree.
	const other = "93.184.216.99"
	b.w.do(func() { b.w.v4 = []string{other}; b.w.good["record-"+other] = true })
	b.step()
	if a := b.r.present(); a.Hosts[0] != ours {
		t.Fatal("one look was enough")
	}
	b.w.pass(selfPause + time.Second)
	b.step()
	if a := b.r.present(); a.Hosts[0] != other || a.Origin != "https://"+other+":9443" || a.ID != x.ID {
		t.Fatalf("%+v", a)
	}
	if b.w.open["record-"+ours] != nil {
		t.Error("the old address stays in the web server")
	}
	// An expired certificate closes the way until there is a new one.
	b.w.do(func() { b.w.good["record-"+other] = false })
	if len(b.ways(ways.Door)) != 0 {
		t.Error("open with an expired certificate")
	}
	only, _ := core.Use[func(context.Context) error](b.Kernel, "ins.tunnel-only")
	if err := only(t.Context()); err != nil || b.r.isPublic() {
		t.Error(err)
	}
}

func TestINS10_PrivateNetwork(t *testing.T) {
	b := lay(t)
	wg := dns.Card{Name: "wg0", Up: true, Kind: "wireguard", Addresses: []string{"10.8.0.1"}}
	b.w.do(func() {
		b.w.cards = []dns.Card{wg, {Name: "eth0", Up: true, Internet: true, Kind: "network", Addresses: []string{"10.0.0.4"}}, {Name: "eth1", Up: true, Kind: "network", Addresses: []string{ours}}, {Name: "docker0", Up: true, Kind: "containers", Addresses: []string{"172.17.0.1"}}}
	})
	l := b.get().Nets
	if len(l) != 3 || l[0].Problem != nil || l[1].Problem.Code != "INS-10-E2" || l[2].Problem.Code != "INS-10-E2" {
		t.Fatalf("%+v", l)
	}
	b.refused("INS-10-E2", "ins.reach.begin", M{"mode": "private", "card": "eth1", "source": "own"}, "eth1")
	b.refused("INS-NO-ISSUER", "ins.reach.begin", M{"mode": "private", "card": "wg0", "source": "network"}, "wg0")
	var out Reach
	b.critical(b.own, "ins.reach.begin", M{"mode": "private", "card": "wg0", "source": "own", "name": "nova.office.example"}, "nova.office.example", &out)
	if out.Opening.State != ready || out.Opening.Port != 8443 || out.Authority == nil {
		t.Fatalf("%+v", out)
	}
	b.own.Do(t, "ins.reach.try", nil, nil)
	if len(b.ways(ways.Door)) != 0 {
		t.Error("the part that the internet reaches gets the key")
	}
	w := b.ways(ways.Private)
	if len(w) != 1 || w[0].Card != "wg0" || w[0].Left <= 0 {
		t.Fatalf("%+v", w)
	}
	pair, err := tls.X509KeyPair([]byte(w[0].Chain), []byte(w[0].Key))
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM([]byte(out.Authority.PEM))
	if _, err := pair.Leaf.Verify(x509.VerifyOptions{DNSName: "nova.office.example", Roots: pool}); err != nil {
		t.Error(err)
	}
	// The key never leaves Core for the browser.
	raw, _ := b.own.Try("ins.reach.get", nil)
	if strings.Contains(string(raw), "PRIVATE") {
		t.Error("a key in the answer")
	}
	o := b.register("nova.office.example:8443", "10.8.0.9")
	o.Do(t, "ins.reach.confirm", nil, nil)
	if b.r.isPublic() {
		t.Error("a private way counts as public")
	}
	// E1: the network goes away and comes back.
	b.w.do(func() { b.w.cards[0].Up = false })
	b.step()
	if p := b.get().Active.Problem; p == nil || p.Code != "INS-10-E1" {
		t.Fatalf("%+v", p)
	}
	b.w.pass(downPause + time.Second)
	b.step()
	if !b.r.present().Told {
		t.Error("nobody was told")
	}
	b.w.do(func() { b.w.cards[0].Up = true })
	b.step()
	if a := b.r.present(); a.Problem != nil || a.Told {
		t.Errorf("%+v", a)
	}
	b.critical(b.own, "ins.reach.tunnel", M{}, "tunnel", nil)
	if !slices.Equal(b.w.private, []bool{true, false}) {
		t.Error(b.w.private)
	}

	// A number follows the card, with a new certificate of the same authority (T04).
	b.critical(b.own, "ins.reach.begin", M{"mode": "private", "card": "wg0", "source": "own"}, "wg0", &out)
	x := b.r.opening()
	x.State = active
	if err := b.r.save(t.Context(), *x); err != nil {
		t.Fatal(err)
	}
	b.w.do(func() { b.w.cards[0].Addresses = []string{"10.9.0.1"} })
	b.step()
	a := b.r.present()
	leaf, err := leafOf(a.Chain)
	if err != nil || a.Hosts[0] != "10.9.0.1" || a.Chain == x.Chain {
		t.Fatalf("%+v %v", a, err)
	}
	pool = x509.NewCertPool()
	pool.AppendCertsFromPEM([]byte(out.Authority.PEM))
	if _, err := leaf.Verify(x509.VerifyOptions{DNSName: "10.9.0.1", Roots: pool}); err != nil {
		t.Error(err)
	}
	// The authority cannot sign for the rest of the world.
	for _, h := range []string{"bank.example", "93.184.216.34"} {
		y := &row{Profile: Profile{Plan: Plan{Source: "own"}, Hosts: []string{h}}}
		chain, _, err := b.r.make(b.System(t.Context(), "ins.reach.begin", "INS-06"), y)
		if err != nil {
			t.Fatal(err)
		}
		c, _ := leafOf(chain)
		if _, err := c.Verify(x509.VerifyOptions{DNSName: h, Roots: pool}); err == nil {
			t.Errorf("a certificate for %s is trusted", h)
		}
	}
}

func TestINS10_Tailscale(t *testing.T) {
	// A stand-in: no real network of Tailscale was at hand.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "t.sock")
	if len(sock) > 100 {
		sock = filepath.Join("/tmp", "nv-ins-"+filepath.Base(dir)+".sock")
	}
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	refuse := false
	var bundle string
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		switch {
		case q.URL.Path == "/localapi/v0/status":
			_, _ = w.Write([]byte(`{"BackendState":"Running","CertDomains":["web.tail1.ts.net"],"Self":{"DNSName":"Web.tail1.ts.net."}}`))
		case q.URL.Path == "/localapi/v0/cert/web.tail1.ts.net" && !refuse:
			_, _ = w.Write([]byte(bundle))
		default:
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	s.Listener.Close()
	s.Listener = l
	s.Start()
	defer s.Close()
	m := mesh{socket: sock}
	if n, issues := m.name(t.Context()); n != "web.tail1.ts.net" || !issues {
		t.Fatal(n, issues)
	}
	b := build(t)
	chain, key, err := b.r.make(b.System(t.Context(), "x", "INS-10"), &row{Profile: Profile{Plan: Plan{Source: "self"}, Hosts: []string{"web.tail1.ts.net"}}})
	if err != nil {
		t.Fatal(err)
	}
	bundle = string(key) + chain
	c, k, err := m.pair(t.Context(), "web.tail1.ts.net")
	if err != nil || c != chain || len(k) == 0 {
		t.Fatal(err)
	}
	refuse = true
	if _, _, err := m.pair(t.Context(), "web.tail1.ts.net"); fault.From(err).Code != "INS-NO-ISSUER" {
		t.Error(err)
	}
}

func TestINS06_PeersOfSSH(t *testing.T) {
	const table = `  sl  local_address rem_address   st tx_queue
   0: 0100007F:20FB 00000000:0000 0A 00000000:00000000
   1: 0A00000A:0016 076433C6:D431 01 00000000:00000000
   2: 0A00000A:0016 0100007F:D431 01 00000000:00000000
   3: 0A00000A:01BB 086433C6:D431 01 00000000:00000000
   4: 0000000000000000FFFF00000A00000A:0016 0000000000000000FFFF0000096433C6:D431 01 00000000:00000000
`
	if l := peersIn(strings.NewReader(table), 22); len(l) != 2 || l[0].String() != home || l[1].String() != "198.51.100.9" {
		t.Error(l)
	}
}

func TestCLD03_TheFirewallOfTheProviderIsNamedOnlyIfItIsTheCause(t *testing.T) {
	f := fault.Spec("INS-06-E1").With("cause", "a guess").With("rule", "a rule")
	if x := atProvider(f, "unknown", 443); x.Data["cause"] != "a guess" || x.Data["rule"] != "a rule" {
		t.Error("something is claimed that nobody has seen", x.Data)
	}
	if x := atProvider(f, "nobody", 443); !strings.Contains(x.Data["cause"].(string), "lets nobody in on port 443") || x.Data["rule"] != "a rule" {
		t.Error(x.Data)
	}
	if x := atProvider(f, "everyone", 443); !strings.Contains(x.Data["cause"].(string), "lies elsewhere") || x.Data["rule"] != nil {
		t.Error("it advises a rule that exists already", x.Data)
	}
}
