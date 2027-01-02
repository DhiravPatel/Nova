package cld

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	"github.com/nova-desktop/nova/internal/helper/sec/fw"
	"github.com/nova-desktop/nova/internal/modules/cld/cloud"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
	"github.com/nova-desktop/nova/internal/modules/sec"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
)

const me = "i-0123456789abcdef0"

// bench is the module with a sender and a Security Center that only remember.
type bench struct {
	*coretest.Kit
	m *Module

	mu      sync.Mutex
	clock   time.Time
	hard    Hardware
	self    cloud.Self
	silent  bool
	wall    cloud.Wall
	refuse  error
	asked   []string
	access  cloud.Access
	in      sec.Inside
	blind   bool
	came    bool
	kept    map[string]string
	console []string
	events  []core.Event
}

// do changes what the stand-in answers while the product may be asking it.
func (b *bench) do(change func()) { b.mu.Lock(); defer b.mu.Unlock(); change() }

func (b *bench) InsideOf(*core.Ctx) (sec.Inside, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.blind {
		return sec.Inside{}, fault.Unavailable("The helper")
	}
	return b.in, nil
}
func (b *bench) CameIn(*core.Ctx, time.Time) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.came, nil
}
func (b *bench) ConsoleAccounts(*core.Ctx) ([]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.console, nil
}
func (b *bench) now() time.Time       { b.mu.Lock(); defer b.mu.Unlock(); return b.clock }
func (b *bench) pass(d time.Duration) { b.mu.Lock(); defer b.mu.Unlock(); b.clock = b.clock.Add(d) }
func (b *bench) Kept(_ context.Context, id string) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if v, ok := b.kept[id]; ok {
		return v, nil
	}
	return "", fault.NotFound()
}
func (b *bench) Drop(_ context.Context, id string) error {
	b.do(func() { delete(b.kept, id) })
	return nil
}
func (b *bench) Keep(_ context.Context, _, id, _, _, value string) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if id == "" {
		id = fmt.Sprintf("s%d", len(b.kept)+1)
	}
	b.kept[id] = value
	return id, nil
}

// shown is a copy: the answer is written out after the lock is given back.
func (b *bench) shown() cloud.Wall {
	w := b.wall
	w.Groups = slices.Clone(w.Groups)
	return w
}

func (b *bench) mark() {
	b.wall.Mark = strings.Join(sayRules(b.wall.Groups[0].Rules), ";") + b.wall.Groups[0].ID
}

func (b *bench) sender(_ context.Context, _ rpc.Peer, r rpc.Request, _ *rpc.Stream) (any, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.asked = append(b.asked, r.Op)
	if r.Op == cloud.OpSelf {
		if b.silent {
			return nil, fault.Spec("CLD-01-E1").WithStatus(503)
		}
		return b.self, nil
	}
	if b.refuse != nil {
		return nil, b.refuse
	}
	switch r.Op {
	case cloud.OpWall, cloud.OpNewer:
		if err := ops.Decode(r.Params, &b.access); err != nil {
			return nil, err
		}
		if r.Op == cloud.OpNewer {
			return cloud.None{}, nil
		}
		return b.shown(), nil
	case cloud.OpChange:
		var in cloud.ChangeIn
		if err := ops.Decode(r.Params, &in); err != nil {
			return nil, err
		}
		if in.Mark != b.wall.Mark {
			return nil, fault.New(409, "CLD-CHANGED", "changed", "")
		}
		b.wall.Groups = slices.Clone(b.wall.Groups)
		b.wall.Groups[0].Rules = in.Rules
		b.mark()
		return b.shown(), nil
	case cloud.OpOwn:
		b.wall.Groups = []cloud.Group{{ID: "sg-own", Name: "nova-own", Rules: b.wall.Groups[0].Rules}}
		b.mark()
		return b.shown(), nil
	}
	return nil, errors.New("unknown " + r.Op)
}

func rule(port int, from ...string) cloud.Rule {
	r := cloud.Rule{Proto: "tcp", From: port, To: port, Sources: []netip.Prefix{}, Others: []string{}}
	for _, f := range from {
		r.Sources = append(r.Sources, netip.MustParsePrefix(f))
	}
	return r
}

func setup(t *testing.T) *bench {
	t.Helper()
	b := &bench{clock: time.Now(), kept: map[string]string{}, hard: Hardware{Vendor: "Amazon EC2", Product: "t3.micro"},
		self: cloud.Self{Provider: cloud.AWS, ID: me, Kind: "t3.micro", Region: "ap-south-1", Public: []netip.Addr{netip.MustParseAddr("203.0.113.9")}, Private: []netip.Addr{}, Groups: []string{"web"}, Scopes: []string{}, Secrets: []string{}, Older: "no", RoleKnown: true, StartupKnown: true},
		wall: cloud.Wall{Groups: []cloud.Group{{ID: "sg-1", Name: "web", Rules: []cloud.Rule{rule(22, "198.51.100.0/24")}}}, Layers: []string{}, Unseen: []string{}}}
	b.mark()
	open, shut := fw.Reach{Who: fw.Everyone, V4: "open", V6: "open"}, fw.Reach{Who: fw.Nobody, V4: "closed", V6: "closed"}
	d := func(port int, program string, r fw.Reach) sec.Door {
		x := sec.Door{}
		x.Proto, x.Port, x.Program, x.Listens, x.Reach, x.Kind = "tcp", port, program, true, r, ports.KindOf(program, port)
		return x
	}
	b.in = sec.Inside{Doors: []sec.Door{d(22, "sshd", open), d(80, "caddy", open), d(5432, "postgres", shut)}, Rest: "no", SSH: []int{22}, Web: []int{443}, Peers: []netip.Addr{netip.MustParseAddr("198.51.100.7")}, Mine: []netip.Addr{}}
	socks, err := os.MkdirTemp("/tmp", "nk")
	if err != nil {
		t.Fatal(err)
	}
	l, err := rpc.Listen(filepath.Join(socks, "s"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	b.Kit = coretest.New(t, func(k *core.Kernel) error {
		k.Provide("sec", b)
		var err error
		b.m, err = register(k)
		b.m.now, b.m.hard, b.m.dial = b.now, func() Hardware { b.mu.Lock(); defer b.mu.Unlock(); return b.hard }, rpc.Unix(filepath.Join(socks, "s"))
		b.m.walls = func() (inside, bool) { return b, true }
		b.m.store = func() (secrets, bool) { return b, true }
		k.On("*", func(_ context.Context, e core.Event) {
			b.mu.Lock()
			defer b.mu.Unlock()
			b.events = append(b.events, e)
		})
		return err
	})
	ctx, cancel := context.WithCancel(context.Background())
	srv := &rpc.Server{Allow: rpc.AllowUIDs(uint32(os.Getuid())), Handler: b.sender, Log: b.Log}
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(ctx, l) }()
	t.Cleanup(func() { cancel(); <-done; os.RemoveAll(socks) })
	return b
}

// token is a secret access key that the kit looks for afterwards.
func (b *bench) token() string {
	v := "wJalrXUtnFEMI/K7MDENG+" + core.NewID()
	b.PlantValue("token", v)
	return v
}

func (b *bench) link() {
	b.T.Helper()
	b.m.ask(b.T.Context())
	b.As("Owner").Confirmed().Do("cloud.link.set", LinkIn{Provider: cloud.AWS, Key: "AKIAIOSFODNN7EXAMPLE", Secret: b.token()}, "Amazon Web Services", nil)
}

func (b *bench) change(in DoorIn) (Past, error) {
	r, err := b.As("Owner").Confirmed().Try("cloud.firewall.set", in, in.Object().Name)
	var p Past
	if err == nil {
		err = json.Unmarshal(r, &p)
	}
	return p, err
}

func (b *bench) rules() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return sayRules(b.wall.Groups[0].Rules)
}

func (b *bench) page() (o Outer) {
	b.T.Helper()
	b.As("Owner").Do("cloud.firewall.get", empty{}, "", &o)
	return
}

func TestCLD01_T05_ACrypticNameBecomesASentence(t *testing.T) {
	b := setup(t)
	var x Machine
	b.As("Viewer").Do("cloud.get", empty{}, "", &x)
	if x.Self != nil || x.Problem == nil || x.Problem.Code != "CLD-01-E1" {
		t.Fatalf("before the first answer: %+v", x)
	}
	x = Machine{}
	b.As("Viewer").Do("cloud.again", empty{}, "", &x)
	if x.Place != "Mumbai" || x.Size == nil || x.Size.Memory != 1 || !x.Burst || x.Problem != nil {
		t.Fatalf("%+v", x)
	}
	// The service falls silent: the old answer stays, with the problem beside it.
	b.do(func() { b.silent = true })
	x = Machine{}
	b.As("Viewer").Do("cloud.again", empty{}, "", &x)
	if x.Self == nil || x.Problem == nil {
		t.Fatalf("%+v", x)
	}
	// Switched off means that nobody asks and nothing is claimed.
	n := len(b.asked)
	if _, err := b.Settings.Set(t.Context(), "", "", setAsk, false); err != nil {
		t.Fatal(err)
	}
	x = Machine{}
	b.As("Viewer").Do("cloud.again", empty{}, "", &x)
	if len(b.asked) != n || x.Asked || x.Self != nil {
		t.Fatalf("%+v %v", x, b.asked[n:])
	}
	if _, ok := b.m.Facts(); ok {
		t.Fatal("facts although it is switched off")
	}
}

func TestCLD01_T06_AnUnknownMachineIsNotGuessed(t *testing.T) {
	b := setup(t)
	for h, want := range map[Hardware]string{
		{Vendor: "QEMU"}: "", {Vendor: "Microsoft Corporation", Product: "Virtual Machine"}: "", {Vendor: "Microsoft Corporation", Tag: azureTag}: cloud.Azure,
		{Vendor: "Hetzner", Product: "vServer"}: cloud.Hetzner, {Vendor: "DigitalOcean", Product: "Droplet"}: cloud.Ocean, {Vendor: "Google", Product: "Google Compute Engine"}: cloud.Google, {Vendor: "Xen", Bios: "4.11.amazon"}: cloud.AWS,
	} {
		if got := providerOf(h); got != want {
			t.Errorf("%+v = %q", h, got)
		}
	}
	b.do(func() { b.hard = Hardware{Vendor: "QEMU"} })
	var x Machine
	b.As("Viewer").Do("cloud.again", empty{}, "", &x)
	if x.Provider != "" || x.Asked || x.Problem != nil || len(b.asked) != 0 {
		t.Fatalf("%+v %v", x, b.asked)
	}
	if kindOf(cloud.AWS, "z9.mega") != nil || kindOf(cloud.AWS, "m5.2xlarge").Memory != 32 {
		t.Error("kinds")
	}
}

func TestCLD03_T08_AccessLiesInSecretsOnly(t *testing.T) {
	b := setup(t)
	b.link()
	var o linkedOut
	b.As("Owner").Do("cloud.link.get", empty{}, "", &o)
	if o.Link == nil || o.Link.Server != me || !strings.Contains(o.Rights, "instance/"+me) || len(b.kept) != 1 {
		t.Fatalf("%+v", o)
	}
	if b.access.Region != "ap-south-1" || b.access.Secret == "" {
		t.Fatalf("the sender got %+v", b.access)
	}
	b.page()
	b.do(func() { b.refuse = fault.New(403, "CLD-DENIED", "denied", "") })
	_, _ = b.As("Owner").Confirmed().Try("cloud.link.set", LinkIn{Provider: cloud.AWS, Key: "AKIAIOSFODNN7EXAMPLE", Secret: b.token()}, "Amazon Web Services")
	if len(b.kept) != 1 || strings.Contains(b.kept["s1"], "null") {
		t.Fatal("an access that does not work was kept")
	}
	b.NoLeaks()
	b.do(func() { b.refuse = nil })
	b.As("Owner").Confirmed().Do("cloud.link.remove", empty{}, "", nil)
	if len(b.kept) != 0 {
		t.Fatal("the secret stayed")
	}
	if x := b.page(); x.Linked || x.Wall != nil || slices.ContainsFunc(x.Doors, func(d Door) bool { return d.Outer != unknown || d.Clash != "" }) {
		t.Fatalf("%+v", x)
	}
	// Another server or provider than this one is refused.
	for _, in := range []LinkIn{{Provider: cloud.Hetzner, Token: "0123456789abcdef0123"}, {Provider: cloud.AWS, Key: "AKIAIOSFODNN7EXAMPLE", Secret: "0123456789abcdef0123", Server: "i-ffffffffffffffff0"}} {
		if _, err := b.As("Owner").Confirmed().Try("cloud.link.set", in, names[in.Provider]); err == nil {
			t.Errorf("accepted %s %s", in.Provider, in.Server)
		}
	}
	// A provider that is missing or unknown is an error, not a question.
	for provider, code := range map[string]string{"": "INVALID", "elsewhere": "INVALID"} {
		_, err := b.As("Owner").Confirmed().Try("cloud.link.set", LinkIn{Provider: provider, Token: b.token()}, provider)
		if fault.From(err).Code != code {
			t.Errorf("%q: %v", provider, err)
		}
	}
	if len(b.kept) != 0 {
		t.Error("something was kept")
	}
	b.NoLeaks()
}

func TestCLD03_T09_BothGuardsInTheOrderOfTheWay(t *testing.T) {
	b := setup(t)
	b.link()
	o := b.page()
	find := func(p int) Door {
		i := slices.IndexFunc(o.Doors, func(d Door) bool { return d.Port == p })
		if i < 0 {
			t.Fatalf("no door %d in %+v", p, o.Doors)
		}
		return o.Doors[i]
	}
	if d := find(80); d.Outer != nobody || d.Inner != everyone || d.Clash != "inner" {
		t.Errorf("%+v", d)
	}
	if d := find(22); d.Outer != list || !slices.Equal(d.From, []string{"198.51.100.0/24"}) || d.Clash != "" {
		t.Errorf("%+v", d)
	}
	if d := find(5432); d.Outer != nobody || d.Inner != nobody || d.Clash != "" {
		t.Errorf("%+v", d)
	}
	// Without an answer nothing is claimed.
	b.pass(time.Hour)
	b.do(func() { b.refuse = fault.New(502, "CLD-SILENT", "silent", "") })
	if o = b.page(); o.Problem == nil || o.Wall != nil || find(80).Outer != unknown || find(80).Clash != "" {
		t.Fatalf("%+v", o)
	}
	if got := b.m.Reach(t.Context(), "tcp", 80); got != unknown {
		t.Fatal(got)
	}
	b.do(func() { b.refuse, b.blind = nil, true })
	if o = b.page(); o.InnerProblem == nil || find(22).Inner != unknown {
		t.Fatalf("%+v", o)
	}
}

func TestCLD03_T10_OpenADoorAndGoBack(t *testing.T) {
	b := setup(t)
	b.link()
	p, err := b.change(DoorIn{Proto: "tcp", Port: 80, Who: everyone, Reason: "website"})
	if err != nil || p.State != "done" || len(p.Before) != 1 || len(p.After) != 2 {
		t.Fatalf("%+v %v", p, err)
	}
	if got := b.m.Reach(t.Context(), "tcp", 80); got != everyone {
		t.Fatal(got)
	}
	told := func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return slices.ContainsFunc(b.events, func(e core.Event) bool { return e.Name == "cloud.firewall-changed" })
	}
	for i := 0; i < 100 && !told(); i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if !told() {
		t.Error("no event")
	}
	b.As("Owner").Confirmed().Do("cloud.firewall.back", idIn{ID: p.ID, Door: "80/tcp"}, "80/tcp", nil)
	if l := b.rules(); len(l) != 1 {
		t.Fatalf("%v", l)
	}
}

func TestCLD03_E1_ASharedGroupIsNamed(t *testing.T) {
	b := setup(t)
	b.do(func() { b.wall.Groups[0].Machines = 2 })
	b.link()
	in := DoorIn{Proto: "tcp", Port: 80, Who: everyone}
	_, err := b.change(in)
	if f := fault.From(err); f.Code != "CLD-03-E1" || !strings.Contains(f.Message, "2 other machines") {
		t.Fatalf("%v", err)
	}
	if len(b.rules()) != 1 {
		t.Fatal("it was changed all the same")
	}
	in.Shared = true
	if _, err := b.change(in); err != nil {
		t.Fatal(err)
	}
	b.As("Owner").Confirmed().Do("cloud.firewall.own", ownIn{Group: "sg-1", Name: "web"}, "web", nil)
	if o := b.page(); o.Wall.Groups[0].ID != "sg-own" || len(o.Shared) != 0 {
		t.Fatalf("%+v", o.Wall)
	}
}

func TestCLD03_T11_NobodyIsShutOut(t *testing.T) {
	b := setup(t)
	b.link()
	_, err := b.change(DoorIn{Proto: "tcp", Port: 22, Who: nobody})
	if fault.From(err).Code != "CLD-LOCKED-OUT" || len(b.rules()) != 1 {
		t.Fatalf("%v", err)
	}
	// Without the inner side NOVA cannot tell, so nothing happens.
	b.do(func() { b.blind = true })
	if _, err := b.change(DoorIn{Proto: "tcp", Port: 80, Who: everyone}); err == nil {
		t.Fatal("changed blindly")
	}
	b.do(func() { b.blind = false })
	p, err := b.change(DoorIn{Proto: "tcp", Port: 22, Who: nobody, Except: true})
	if err != nil || p.State != "waiting" || !slices.Equal(b.rules(), []string{"22/tcp from 198.51.100.7/32"}) {
		t.Fatalf("%+v %v %v", p, err, b.rules())
	}
	// A second change has to wait, and nobody confirms without a proof.
	if _, err := b.change(DoorIn{Proto: "tcp", Port: 80, Who: everyone}); fault.From(err).Code != "CLD-WAITING" {
		t.Fatalf("%v", err)
	}
	b.As("Owner").Refused("cloud.firewall.confirm", idIn{ID: p.ID, Door: p.Door}, "", "CLD-NOT-PROVEN")
	b.do(func() { b.came = true })
	b.As("Owner").Do("cloud.firewall.confirm", idIn{ID: p.ID, Door: p.Door}, "", nil)
	b.pass(time.Hour)
	b.m.expire(t.Context())
	if got := b.rules(); got[0] != "22/tcp from 198.51.100.7/32" {
		t.Fatalf("a confirmed change returned: %v", got)
	}
}

func TestCLD03_T12_WithoutConfirmationItReturns(t *testing.T) {
	b := setup(t)
	b.link()
	if _, err := b.change(DoorIn{Proto: "tcp", Port: 22, Who: list, From: []netip.Prefix{netip.MustParsePrefix("198.51.100.7/32")}}); err != nil {
		t.Fatal(err)
	}
	// Somebody opens another door at the provider meanwhile; that stays.
	b.do(func() { b.wall.Groups[0].Rules = append(b.wall.Groups[0].Rules, rule(8080, "0.0.0.0/0")) })
	b.do(b.mark)
	b.m.expire(t.Context())
	if b.rules()[0] != "22/tcp from 198.51.100.7/32" {
		t.Fatal("it returned too early")
	}
	b.pass(waitFor + time.Second)
	b.do(func() { b.refuse = fault.New(502, "CLD-SILENT", "silent", "") })
	b.m.expire(t.Context())
	if o := b.page(); o.Past[0].State != "waiting" || o.Past[0].Trouble == "" {
		t.Fatalf("a failed return was hidden: %+v", o.Past[0])
	}
	b.do(func() { b.refuse = nil })
	b.pass(2 * time.Minute)
	b.m.expire(t.Context())
	l := b.rules()
	slices.Sort(l)
	if !slices.Equal(l, []string{"22/tcp from 198.51.100.0/24", "8080/tcp from 0.0.0.0/0"}) {
		t.Fatalf("%v", l)
	}
	if o := b.page(); o.Past[0].State != "returned" || o.Past[0].Trouble != "" {
		t.Fatalf("%+v", o.Past[0])
	}
}

func TestCLD03_T13_ADoorForATimeCloses(t *testing.T) {
	b := setup(t)
	b.link()
	end := b.now().Add(time.Hour)
	if _, err := b.change(DoorIn{Proto: "tcp", Port: 8080, Who: everyone, Until: &end}); err != nil {
		t.Fatal(err)
	}
	b.pass(59 * time.Minute)
	b.m.expire(t.Context())
	if len(b.rules()) != 2 {
		t.Fatal("closed too early")
	}
	b.pass(2 * time.Minute)
	b.m.expire(t.Context())
	if len(b.rules()) != 1 || b.page().Past[0].State != "ended" {
		t.Fatalf("%v", b.rules())
	}
}

func TestCLD03_T14_RightsAndWrongValues(t *testing.T) {
	b := setup(t)
	in := DoorIn{Proto: "tcp", Port: 80, Who: everyone}
	b.As("Owner").Confirmed().Refused("cloud.firewall.set", in, "80/tcp", "CLD-NOT-LINKED")
	b.link()
	for _, r := range []string{"Viewer", "Developer", "Operator"} {
		if _, err := b.As(r).Confirmed().Try("cloud.firewall.set", in, "80/tcp"); err == nil {
			t.Errorf("%s changed the outer firewall", r)
		}
		if _, err := b.As(r).Confirmed().Try("cloud.link.set", LinkIn{Provider: cloud.AWS}, "Amazon Web Services"); err == nil {
			t.Errorf("%s linked the account", r)
		}
	}
	if _, err := b.As("Administrator").Try("cloud.firewall.set", in, "80/tcp"); err == nil {
		t.Error("without a fresh identity")
	}
	if _, err := b.As("Administrator").Confirmed().Try("cloud.firewall.set", in, ""); err == nil {
		t.Error("without the name")
	}
	soon := b.now().Add(time.Second)
	for _, x := range []DoorIn{{Proto: "sctp", Port: 80, Who: everyone}, {Proto: "tcp", Port: 0, Who: everyone}, {Proto: "tcp", Port: 80, Who: "friends"}, {Proto: "tcp", Port: 80, Who: list},
		{Proto: "tcp", Port: 80, Who: list, From: []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0")}}, {Proto: "tcp", Port: 80, Who: everyone, Until: &soon}, {Proto: "tcp", Port: 80, Who: everyone, Reason: "a\nb"}, {Proto: "tcp", Port: 80, Who: everyone, Group: "sg-other"}} {
		if _, err := b.change(x); err == nil {
			t.Errorf("accepted %+v", x)
		}
	}
	if len(b.rules()) != 1 {
		t.Fatal("something was changed")
	}
}

func TestCLD10_T01_TheWayInWithoutANetwork(t *testing.T) {
	b := setup(t)
	b.m.ask(t.Context())
	var r Rescue
	b.As("Viewer").Do("cloud.rescue.get", rescueIn{}, "", &r)
	if r.Problem == nil || r.Problem.Code != "CLD-10-E1" || r.Ways[0].Ready != "no" || !r.Due || r.ID != me || r.Place != "Mumbai" {
		t.Fatalf("%+v", r)
	}
	b.do(func() { b.console = []string{"robin"} })
	r = Rescue{}
	b.As("Viewer").Do("cloud.rescue.get", rescueIn{}, "", &r)
	// The switch at the provider cannot be seen from here.
	if r.Problem != nil || r.Ways[0].Ready != "unknown" || r.Ways[2].Ready != "yes" {
		t.Fatalf("%+v", r)
	}
	b.As("Owner").Do("cloud.rescue.get", rescueIn{Way: "hetzner"}, "", &r)
	if len(r.Accounts) != 1 || r.Ways[0].ID != "hetzner-console" {
		t.Fatalf("%+v", r)
	}
	b.As("Owner").Do("cloud.rescue.tried", triedIn{Worked: true}, "", nil)
	b.pass(100 * 24 * time.Hour)
	r = Rescue{}
	b.As("Owner").Do("cloud.rescue.get", rescueIn{}, "", &r)
	if r.Due || r.Tried == nil || !r.Tried.Worked {
		t.Fatalf("%+v", r)
	}
	b.pass(100 * 24 * time.Hour)
	b.As("Owner").Do("cloud.rescue.get", rescueIn{}, "", &r)
	if !r.Due {
		t.Fatal("half a year later nobody is asked")
	}
	if _, err := b.As("Owner").Try("cloud.rescue.get", rescueIn{Way: "../evil"}, ""); err == nil {
		t.Fatal("an unknown provider was accepted")
	}
}
