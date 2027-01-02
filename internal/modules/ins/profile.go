package ins

import (
	"context"
	"database/sql"
	"encoding/json"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	helper "github.com/nova-desktop/nova/internal/helper/ins"
	"github.com/nova-desktop/nova/internal/modules/dom"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/iam"
	dns "github.com/nova-desktop/nova/internal/names"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/web/ways"
)

// How the browser reaches NOVA (INS-06, 08, 09, 10; docs/decisions/connection.md).
//
// The inner address of the server, where the SSH tunnel ends, is always open
// and nothing here can close it. Every other way is opened beside what there
// is, tried for two minutes, and taken away again unless somebody who may
// change the connection confirms it from the new address itself.

// Modes of the connection.
const (
	tunnel  = "tunnel"
	domain  = "domain"
	number  = "number"
	private = "private"
)

// States of a profile.
const (
	preparing = "preparing" // waits for the records of the domain or the certificate
	ready     = "ready"     // could be tried
	trying    = "trying"    // open for two minutes
	active    = "active"
	kept      = "kept" // an earlier address that stays open beside the active one
	closed    = "closed"
	failed    = "failed"
)

const (
	trialTime   = 2 * time.Minute
	prepareTime = 7 * 24 * time.Hour
	historyTime = 30 * 24 * time.Hour
	selfPause   = 5 * time.Minute
	cleanPause  = time.Minute
	downPause   = 30 * time.Second // before people are told that the network is away
)

// Plan is what a person chooses.
type Plan struct {
	Mode string `json:"mode"`
	Name string `json:"name"` // full name, or empty for a number
	// Family: v4, v6 or both, for a bare address.
	Family string `json:"family,omitempty"`
	Port   int    `json:"port"`
	// Who: anyone, list or private.
	Who     string   `json:"who"`
	Allow   []string `json:"allow"`   // for list: addresses and networks
	Proxies []string `json:"proxies"` // networks of a protective service
	Email   string   `json:"email,omitempty"`
	Card    string   `json:"card,omitempty"`
	// Source of the certificate in a private network: network, own or self.
	Source string `json:"source,omitempty"`
	// Keep leaves the earlier address open beside the new one.
	Keep bool `json:"keep"`
	// Fixed: the person has made sure that the address stays (INS-09-E1).
	Fixed bool `json:"fixed,omitempty"`
}

// Profile is one way with its life.
type Profile struct {
	Plan
	ID     string   `json:"id"`
	State  string   `json:"state"`
	Hosts  []string `json:"hosts"`
	Origin string   `json:"origin"`
	By     string   `json:"by"`
	At     string   `json:"at"`
	// Until is the end of the trial.
	Until    string       `json:"until,omitempty"`
	ActiveAt string       `json:"activeAt,omitempty"`
	EndedAt  string       `json:"endedAt,omitempty"`
	Problem  *fault.Fault `json:"problem,omitempty"`
	// Seen: a browser came to the new address during the trial.
	Seen bool `json:"seen"`
	// Fingerprint and Ends are those of the certificate.
	Fingerprint string `json:"fingerprint,omitempty"`
	Ends        string `json:"ends,omitempty"`
	// Record is the address in the app Domains.
	Record string `json:"record,omitempty"`
	Chain  string `json:"chain,omitempty"` // of a private network; certificates are no secret
}

type row struct {
	Profile
	Person string `json:"person"`
	// Clean: the way is shut, but the web server still has to forget it.
	Clean bool `json:"clean,omitempty"`
	Told  bool `json:"told,omitempty"` // that it is ready, or that the network is away

	key []byte // sealed
}

func (r *row) open() bool   { return r.State == preparing || r.State == ready || r.State == trying }
func (r *row) shown() bool  { return r.State == trying || r.State == active || r.State == kept }
func (r *row) public() bool { return r.Mode == domain || r.Mode == number }

// engine is what the connection needs of the app Domains.
type engine interface {
	OwnNames(ctx context.Context, l []string) ([]string, error)
	OwnSelf(ctx context.Context) (v4, v6 []string, err error)
	OwnLookAt(c *core.Ctx, l []string, port int) (dom.OwnLook, error)
	OwnOpen(c *core.Ctx, l []string, port int) (string, error)
	OwnSee(ctx context.Context, id string) (dom.Own, bool)
	OwnClose(c *core.Ctx, id string) error
	OwnContact(ctx context.Context, mail string) error
}

type roads struct {
	m *Module
	// work is held by whoever changes the connection; mu only for the list.
	work  sync.Mutex
	mu    sync.Mutex
	rows  []*row // newest first
	news  chan struct{}
	now   func() time.Time
	cards func(context.Context) ([]dns.Card, error)
	mesh  mesh
	// peers are the addresses that are connected by SSH at the moment.
	peers func(port int) []netip.Addr
	maker func() string // of the machine

	self   time.Time // last look at the public addresses
	other  string    // a new public address that was seen once
	swept  time.Time
	downAt time.Time
}

func (m *Module) registerProfile() error {
	cl := dns.Client{Dial: rpc.Unix(dns.Socket(m.k.Dirs))}
	r := &roads{m: m, news: make(chan struct{}), now: time.Now, peers: sshPeers, maker: maker, mesh: mesh{socket: tailscaleSocket},
		cards: func(ctx context.Context) ([]dns.Card, error) { l, err := cl.Cards(ctx); return l.Cards, err }}
	m.roads = r
	k := m.k
	act := func(name, feature string, risk core.Risk, fresh core.Tri) core.Action {
		return core.Action{Name: name, Feature: feature, Permission: "server.connection", Risk: risk, Fresh: fresh, Timeout: 2 * time.Minute}
	}
	core.Handle(k, act("ins.reach.get", "INS-06", core.View, core.No), func(c *core.Ctx, _ struct{}) (Reach, error) { return r.get(c) })
	core.Handle(k, act("ins.reach.check", "INS-06", core.View, core.No), func(c *core.Ctx, in Plan) (Findings, error) {
		f, _, err := r.examine(c, in)
		return f, err
	})
	core.Handle(k, act("ins.reach.begin", "INS-06", core.Critical, core.Yes), r.begin)
	core.Handle(k, act("ins.reach.restore", "INS-06", core.Critical, core.Yes), r.restore)
	// These three carry on with what was confirmed with the change, or take it back.
	core.Handle(k, act("ins.reach.try", "INS-06", core.Change, core.No), func(c *core.Ctx, _ struct{}) (Reach, error) { return r.try(c) })
	core.Handle(k, act("ins.reach.confirm", "INS-06", core.Change, core.No), func(c *core.Ctx, _ struct{}) (Reach, error) { return r.confirm(c) })
	core.Handle(k, act("ins.reach.stop", "INS-06", core.Change, core.No), func(c *core.Ctx, _ struct{}) (Reach, error) { return r.stop(c) })
	core.Handle(k, act("ins.reach.close", "INS-06", core.Critical, core.Yes), r.close)
	core.Handle(k, act("ins.reach.tunnel", "INS-06", core.Critical, core.Yes), r.tunnel)
	core.Handle(k, act("ins.reach.remind", "INS-08", core.Change, core.No), r.remind)
	core.InternalStream(k, ways.Op, r.follow)
	k.Provide("ins.public", r.isPublic)
	k.Provide("ins.tunnel-only", func(ctx context.Context) error {
		c := k.System(ctx, "ins.reach.tunnel", "INS-06")
		r.work.Lock()
		defer r.work.Unlock()
		return r.shut(c, nil)
	})
	k.OnStart(func(ctx context.Context) error {
		if err := r.load(ctx); err != nil {
			return err
		}
		k.Every(time.Second, r.step)
		return nil
	})
	return nil
}

// ---- Records

func (r *roads) load(ctx context.Context) error {
	q, err := r.m.k.DB().QueryContext(ctx, `SELECT id, state, data, key, at, ended_at FROM ins_profile ORDER BY at DESC, id`)
	if err != nil {
		return err
	}
	defer q.Close()
	var l []*row
	for q.Next() {
		x := &row{}
		var id, state, data, at, ended string
		if err := q.Scan(&id, &state, &data, &x.key, &at, &ended); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(data), x); err != nil {
			return err
		}
		x.ID, x.State, x.At, x.EndedAt = id, state, at, ended
		l = append(l, x)
	}
	r.mu.Lock()
	r.rows = l
	r.mu.Unlock()
	return q.Err()
}

// save writes rows together, so that there are never two active ones.
// The list in memory changes only after that.
func (r *roads) save(ctx context.Context, l ...row) error {
	// Those that end or step back come first, because one place is for one row.
	rank := map[string]int{closed: 0, failed: 0, kept: 1}
	slices.SortStableFunc(l, func(a, b row) int {
		ra, oka := rank[a.State]
		rb, okb := rank[b.State]
		if !oka {
			ra = 2
		}
		if !okb {
			rb = 2
		}
		return ra - rb
	})
	err := r.m.k.Tx(ctx, func(tx *sql.Tx) error {
		for i := range l {
			x := &l[i]
			b, err := json.Marshal(x)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO ins_profile (id,state,data,key,at,ended_at) VALUES (?,?,?,?,?,?)
			  ON CONFLICT (id) DO UPDATE SET state=excluded.state, data=excluded.data, key=excluded.key, ended_at=excluded.ended_at`, x.ID, x.State, string(b), x.key, x.At, x.EndedAt); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	r.mu.Lock()
	for _, x := range l {
		if i := slices.IndexFunc(r.rows, func(o *row) bool { return o.ID == x.ID }); i >= 0 {
			r.rows[i] = &x
		} else {
			r.rows = append([]*row{&x}, r.rows...)
		}
	}
	close(r.news)
	r.news = make(chan struct{})
	r.mu.Unlock()
	return nil
}

// list returns copies.
func (r *roads) list() []row {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]row, len(r.rows))
	for i, x := range r.rows {
		out[i] = *x
	}
	return out
}

func (r *roads) first(fn func(*row) bool) *row {
	for _, x := range r.list() {
		if fn(&x) {
			return &x
		}
	}
	return nil
}

func (r *roads) present() *row { return r.first(func(x *row) bool { return x.State == active }) }
func (r *roads) opening() *row { return r.first((*row).open) }

func (r *roads) isPublic() bool {
	return r.first(func(x *row) bool { return x.shown() && x.public() }) != nil
}

func (r *roads) engine() (engine, error) {
	e, ok := core.Use[engine](r.m.k, "dom")
	if !ok {
		return nil, fault.Unavailable("The app Domains")
	}
	return e, nil
}

// ---- What the page sees

type Reach struct {
	// Now is the way on which this browser came: tunnel or public.
	Now string `json:"now"`
	// Here is the profile of this address, if it is one.
	Here string `json:"here,omitempty"`
	// You is the address of this browser as NOVA sees it, or those that are
	// connected by SSH if it came through the tunnel.
	You     []string  `json:"you"`
	Active  *Profile  `json:"active"`
	Opening *Profile  `json:"opening"`
	Kept    []Profile `json:"kept"`
	History []Profile `json:"history"`
	// Left are the seconds of the trial.
	Left int            `json:"left,omitempty"`
	V4   []string       `json:"v4"`
	V6   []string       `json:"v6"`
	Nets []Net          `json:"nets"`
	Move *iam.MoveState `json:"move,omitempty"`
	// Authority is the certificate that devices install once.
	Authority *Root `json:"authority,omitempty"`
	// Unfixed names the provider that changes the address when the server stops.
	Unfixed string `json:"unfixed,omitempty"`
}

// Net is a network card that could carry NOVA.
type Net struct {
	dns.Card
	// Problem tells why it cannot be chosen.
	Problem *fault.Fault `json:"problem,omitempty"`
	// Name is what the network calls this server, and Issues whether it also
	// gives a certificate for it.
	Given  string `json:"given,omitempty"`
	Issues bool   `json:"issues"`
}

func (r *roads) get(c *core.Ctx) (out Reach, err error) {
	out = Reach{Now: r.m.iam.Server(c.Meta).Mode, You: []string{}, Kept: []Profile{}, History: []Profile{}, V4: []string{}, V6: []string{}, Nets: []Net{}}
	for _, a := range r.you(c) {
		out.You = append(out.You, a.String())
	}
	for _, x := range r.list() {
		p := x.Profile
		if x.shown() && at(c.Meta, &x) {
			out.Here = x.ID
		}
		switch {
		case x.State == active:
			out.Active = &p
		case x.State == kept:
			out.Kept = append(out.Kept, p)
		case x.open():
			out.Opening = &p
			if x.State == trying {
				out.Left = max(0, int(core.ParseTime(x.Until).Sub(r.now()).Seconds()))
			}
		default:
			out.History = append(out.History, p)
		}
	}
	// What one of the parts cannot tell leaves its choice out of the page.
	if e, err := r.engine(); err == nil {
		if v4, v6, err := e.OwnSelf(c); err == nil {
			out.V4, out.V6 = append(out.V4, v4...), append(out.V6, v6...)
		}
	}
	if out.Nets, err = r.nets(c); err != nil {
		r.m.k.Log.Warn("the network cards are not known", "err", err)
		out.Nets = []Net{}
	}
	if out.Move, err = r.m.iam.Moving(c); err != nil {
		return out, err
	}
	out.Authority, err = r.root(c)
	out.Unfixed = loose(r.maker())
	return out, err
}

// at tells whether a browser came to this way.
func at(m core.Meta, x *row) bool {
	port := 443
	if _, p, err := net.SplitHostPort(m.Host); err == nil {
		port, _ = strconv.Atoi(p)
	}
	return m.Public && m.TLS && port == x.Port && slices.Contains(x.Hosts, iam.HostOf(m))
}

func origin(host string, port int) string {
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != 443 {
		host += ":" + strconv.Itoa(port)
	}
	return (&url.URL{Scheme: "https", Host: host}).String()
}

// saw notes that a browser reached the address that is tried. Strangers can do
// that too, so it only chooses between two explanations.
func (r *roads) saw(m core.Meta) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, x := range r.rows {
		if x.State == trying && at(m, x) {
			x.Seen = true
		}
	}
}

// ---- The list for the Front Door

func (r *roads) ways(ctx context.Context, kind string) (out []ways.Way) {
	out = []ways.Way{}
	e, _ := r.engine()
	for _, x := range r.list() {
		if !x.shown() || (kind == ways.Private) != (x.Mode == private) {
			continue
		}
		w := ways.Way{Kind: kind, Hosts: x.Hosts, Port: x.Port, Allow: nets(x.allowed()), Proxies: nets(x.Proxies)}
		if x.State == trying {
			if w.Left = core.ParseTime(x.Until).Sub(r.now()).Milliseconds(); w.Left <= 0 {
				continue
			}
		}
		if kind == ways.Private {
			w.ID, w.Card, w.Chain = x.Card+":"+strconv.Itoa(x.Port), x.Card, x.Chain
			key, err := r.unseal(x.key, x.ID)
			if err != nil {
				r.m.k.Log.Error("the key of the private address cannot be read", "err", err)
				continue
			}
			w.Key = string(key)
		} else {
			w.ID = x.Record
			if e == nil {
				continue
			}
			// With an expired certificate nobody signs in (INS-09).
			if o, ok := e.OwnSee(ctx, x.Record); !ok || !o.Good {
				continue
			}
		}
		// While other visitors are tried at the same address, both lists count.
		if i := slices.IndexFunc(out, func(o ways.Way) bool { return o.ID == w.ID }); i >= 0 {
			o := &out[i]
			if len(o.Allow) == 0 || len(w.Allow) == 0 {
				o.Allow = []netip.Prefix{}
			} else {
				o.Allow = append(o.Allow, w.Allow...)
			}
			if len(o.Proxies) == 0 {
				o.Proxies = w.Proxies
			}
			o.Left = 0
			continue
		}
		out = append(out, w)
	}
	return out
}

func (r *roads) follow(ctx context.Context, in ways.In, s *rpc.Stream) error {
	if in.Kind != ways.Door && in.Kind != ways.Private {
		return fault.Invalid("kind", "Choose a kind of way.")
	}
	last := ""
	for {
		r.mu.Lock()
		news := r.news
		r.mu.Unlock()
		l := r.ways(ctx, in.Kind)
		plain := slices.Clone(l)
		for i := range plain {
			if plain[i].Left > 0 {
				plain[i].Left = 1
			}
		}
		b, err := json.Marshal(plain)
		if err != nil {
			return err
		}
		if string(b) != last {
			if err := s.Send(ways.List{Ways: l}); err != nil {
				return err
			}
			last = string(b)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-news:
		case <-time.After(5 * time.Second): // a certificate came or expired
		}
	}
}

// ---- The change

type BeginIn struct {
	Plan
	// Without: the list shall not contain the address of the person. Then they
	// type other words, and somebody on the list has to confirm.
	Without bool `json:"without"`
}

// Object is what the person types to confirm.
func (in BeginIn) Object() core.Object {
	o := core.Object{Kind: "connection", ID: in.Mode, Name: strings.ToLower(strings.TrimSpace(in.Name))}
	switch {
	case in.Without:
		o.Name = "without my address"
	case o.Name != "":
	case in.Mode == number:
		o.Name = "public"
	case in.Mode == private && in.Card != "":
		o.Name = in.Card
	default:
		o.Name = "connection"
	}
	return o
}

var errOpening = fault.New(409, "INS-OPENING", "Another address is being opened already.", "Finish or stop that change first.")

func (r *roads) begin(c *core.Ctx, in BeginIn) (Reach, error) {
	r.work.Lock()
	defer r.work.Unlock()
	return r.start(c, in)
}

func (r *roads) start(c *core.Ctx, in BeginIn) (out Reach, err error) {
	if x := r.opening(); x != nil {
		return out, errOpening
	}
	f, x, err := r.examine(c, in.Plan)
	if err != nil {
		return out, err
	}
	old := r.present()
	if old != nil {
		c.Note("old", brief(&old.Profile))
	} else {
		c.Note("old", core.Data{"mode": tunnel})
	}
	c.Note("new", brief(&x.Profile))
	for _, one := range f.Findings {
		if one.State != Stops || one.ID == "list" && in.Without {
			continue
		}
		return out, one.Problem
	}
	x.ID, x.State, x.At, x.By, x.Person = core.NewID(), preparing, core.FormatTime(r.now()), c.Person.Name, c.Person.ID
	if x.public() {
		e, err := r.engine()
		if err != nil {
			return out, err
		}
		if err := e.OwnContact(c, x.Email); err != nil {
			return out, err
		}
		if x.Record, err = e.OwnOpen(c, x.Hosts, x.Port); err != nil {
			return out, err
		}
		if o, ok := e.OwnSee(c, x.Record); ok && o.Good {
			x.State = ready
			x.certificate(o)
		}
	} else {
		if err := r.issue(c, x); err != nil {
			return out, err
		}
		x.State = ready
	}
	if err := r.save(c, *x); err != nil {
		if x.public() && (old == nil || old.Record != x.Record) {
			if e, err := r.engine(); err == nil {
				_ = e.OwnClose(c.With(context.WithoutCancel(c)), x.Record)
			}
		}
		return out, err
	}
	c.Note("fingerprint", x.Fingerprint)
	return r.get(c)
}

func (x *row) certificate(o dom.Own) {
	x.Fingerprint = o.Fingerprint
	if o.Certificate != nil {
		x.Ends = o.Certificate.End
	}
}

// brief is a profile for the record of a change.
func brief(p *Profile) core.Data {
	d := core.Data{"mode": p.Mode, "address": p.Origin, "port": p.Port, "who": p.Who, "allow": append([]string{}, p.Allow...)}
	if p.Mode == private {
		d["card"], d["certificate"], d["hosts"] = p.Card, p.Source, append([]string{}, p.Hosts...)
	}
	if p.Fingerprint != "" {
		d["fingerprint"] = p.Fingerprint
	}
	return d
}

// try opens the new way for two minutes.
func (r *roads) try(c *core.Ctx) (out Reach, err error) {
	r.work.Lock()
	defer r.work.Unlock()
	x := r.opening()
	if x == nil {
		return out, fault.New(409, "INS-NOTHING-OPENS", "No new address is being opened.", "Choose the connection again.")
	}
	if x.State == preparing {
		return out, fault.New(409, "INS-NOT-READY", "The new address is not ready yet.", "Wait until its certificate is there.")
	}
	if x.State == ready {
		if x.Mode == private {
			if _, err := core.Call[struct{}](c, c.Helper(), helper.OpPrivate, helper.PrivateIn{On: true}); err != nil {
				return out, err
			}
		}
		x.State, x.Until = trying, core.FormatTime(r.now().Add(trialTime))
		if err := r.save(c, *x); err != nil {
			return out, err
		}
		if !r.sameHost(x) {
			l := []string{}
			for _, o := range r.list() {
				if o.State == active || o.State == kept {
					l = append(l, o.Hosts...)
				}
			}
			if _, err := r.m.iam.StartMove(c, iam.MoveIn{Origin: x.Origin, Old: l, By: x.By}); err != nil {
				// People can register later as well; the address itself is right.
				r.m.k.Log.Warn("people could not be asked to register at the new address", "err", err)
			}
		}
	}
	return r.get(c)
}

// sameHost: only the port, the visitors or the services in front change, so
// passkeys go on working.
func (r *roads) sameHost(x *row) bool {
	return r.first(func(o *row) bool {
		return o.ID != x.ID && (o.State == active || o.State == kept) && slices.Equal(o.Hosts, x.Hosts)
	}) != nil
}

// confirm makes the new way the one that counts. Only a browser that came over
// it can prove that it works: an open page proves nothing, because existing
// connections often go on after a rule has closed the door for new ones.
func (r *roads) confirm(c *core.Ctx) (out Reach, err error) {
	r.work.Lock()
	defer r.work.Unlock()
	x := r.opening()
	if x == nil || x.State != trying || !r.now().Before(core.ParseTime(x.Until)) {
		if a := r.present(); a != nil && at(c.Meta, a) {
			return r.get(c) // a second press
		}
		return out, fault.Spec("INS-06-E1").WithStatus(409)
	}
	if !at(c.Meta, x) {
		return out, fault.New(409, "INS-CONFIRM-THERE", "This page is not open at the new address.", "Open "+x.Origin+" in a second tab, sign in there and confirm.").With("origin", x.Origin)
	}
	if a := nets(x.allowed()); len(a) > 0 && !within(a, c.Meta.IP) {
		return out, fault.Spec("INS-06-E3").WithStatus(409)
	}
	old := r.present()
	change := []row{}
	x.State, x.Until, x.ActiveAt, x.Seen = active, "", core.FormatTime(r.now()), true
	if x.public() {
		if e, err := r.engine(); err == nil {
			if o, ok := e.OwnSee(c, x.Record); ok {
				x.certificate(o)
			}
		}
	}
	change = append(change, *x)
	if old != nil {
		same := slices.Equal(old.Hosts, x.Hosts)
		old.State = closed
		if !same {
			if x.Keep {
				old.State = kept
			} else if err := r.m.iam.FinishMove(c, old.Hosts, false); err != nil {
				// IAM-16: nobody is locked out, so the earlier address stays open
				// until everybody has registered or the Owner closes it.
				old.State = kept
			}
		}
		if old.State == closed {
			old.EndedAt, old.Clean = core.FormatTime(r.now()), true
		}
		change = append(change, *old)
	}
	if err := r.save(c, change...); err != nil {
		return out, err
	}
	r.clean(c)
	r.changed(c, old, x)
	c.Note("new", brief(&x.Profile))
	r.tellAll(c, x)
	return r.get(c)
}

func (r *roads) changed(c *core.Ctx, old, x *row) {
	d := core.Data{"old": core.Data{"mode": tunnel}, "new": core.Data{"mode": tunnel}}
	o := core.Object{Kind: "connection", Name: "SSH tunnel"}
	if old != nil {
		d["old"] = brief(&old.Profile)
	}
	if x != nil {
		d["new"] = brief(&x.Profile)
		o.ID, o.Name = x.ID, x.Origin
	}
	c.EmitFor("connection.changed", o, d)
	if x != nil && x.public() {
		c.EmitFor("connection.published", o, core.Data{"address": x.Origin, "until": x.Ends})
	}
}

// courier is what the alerts module offers.
type courier interface {
	Personal(ctx context.Context, person, title, note, severity string) ([]string, error)
}

// tell writes to one person, in NOVA and on their own channels.
func (r *roads) tell(ctx context.Context, person string, n dsk.Note, out bool) {
	n.Kind, n.Module = dsk.KindNews, "INS"
	if d, ok := core.Use[*dsk.Desk](r.m.k, "desk"); ok {
		if err := d.Tell(ctx, person, n); err != nil {
			r.m.k.Log.Warn("a message about the connection was not stored", "err", err)
		}
	}
	if a, ok := core.Use[courier](r.m.k, "alerts"); ok && out {
		if _, err := a.Personal(ctx, person, n.Title, n.Body, n.Severity); err != nil {
			r.m.k.Log.Warn("a message about the connection was not sent", "err", err)
		}
	}
}

func (r *roads) everybody(ctx context.Context) []iam.PersonInfo {
	l, err := r.m.iam.People(ctx)
	if err != nil {
		r.m.k.Log.Warn("people are not known", "err", err)
	}
	return slices.DeleteFunc(l, func(p iam.PersonInfo) bool { return p.State != "active" })
}

func (r *roads) tellAll(ctx context.Context, x *row) {
	for _, p := range r.everybody(ctx) {
		r.tell(ctx, p.ID, dsk.Note{Cause: "ins.address", Same: true, Severity: dsk.Info, Title: "NOVA has a new address", Body: "From now on you reach NOVA at " + x.Origin + "."}, true)
	}
}

func (r *roads) tellOwners(ctx context.Context, cause, severity, title, body string) {
	for _, p := range r.everybody(ctx) {
		if slices.Contains(p.Roles, "Owner") {
			r.tell(ctx, p.ID, dsk.Note{Cause: cause, Same: true, Severity: severity, Title: title, Body: body}, true)
		}
	}
}

func (r *roads) settle(ctx context.Context, cause string) {
	if d, ok := core.Use[*dsk.Desk](r.m.k, "desk"); ok {
		_ = d.Settle(ctx, cause, "")
	}
}

func (r *roads) stop(c *core.Ctx) (out Reach, err error) {
	r.work.Lock()
	defer r.work.Unlock()
	x := r.opening()
	if x == nil {
		return r.get(c)
	}
	c.Note("address", x.Origin)
	if err := r.withdraw(c, x, closed, nil); err != nil {
		return out, err
	}
	return r.get(c)
}

// withdraw takes a way back that was never confirmed.
func (r *roads) withdraw(c *core.Ctx, x *row, state string, why *fault.Fault) error {
	tried := x.State == trying
	x.State, x.EndedAt, x.Until, x.Clean = state, core.FormatTime(r.now()), "", true
	if why != nil {
		x.Problem = why
	}
	if err := r.save(c, *x); err != nil {
		return err
	}
	if tried && !r.sameHost(x) {
		if err := r.m.iam.StopMove(c); err != nil {
			r.m.k.Log.Warn("the move of the passkeys could not be stopped", "err", err)
		}
	}
	r.settle(c, "ins.ready")
	r.clean(c)
	return nil
}

// clean lets the web server and the private part forget what is shut. Visitors
// are turned away already, so a failure only means another attempt.
func (r *roads) clean(c *core.Ctx) {
	l := r.list()
	used := func(x *row) bool {
		return slices.ContainsFunc(l, func(o row) bool {
			return o.ID != x.ID && (o.open() || o.shown()) && (x.Mode == private && o.Mode == private || x.Record != "" && x.Record == o.Record)
		})
	}
	for _, x := range l {
		if !x.Clean {
			continue
		}
		var err error
		switch {
		case used(&x):
		case x.Mode == private:
			_, err = core.Call[struct{}](c, c.Helper(), helper.OpPrivate, helper.PrivateIn{})
		case x.Record != "":
			var e engine
			if e, err = r.engine(); err == nil {
				err = e.OwnClose(c, x.Record)
			}
		}
		if err != nil {
			r.m.k.Log.Warn("a closed address could not be taken out yet", "address", x.Origin, "err", err)
			continue
		}
		x.Clean = false
		if err := r.save(c, x); err != nil {
			r.m.k.Log.Warn("the connection could not be stored", "err", err)
		}
	}
}

func (r *roads) byID(id string) *row { return r.first(func(x *row) bool { return x.ID == id }) }

type RestoreIn struct {
	ID string `json:"id"`
	// Address is what stands there, for the confirmation.
	Address string `json:"address"`
}

func (in RestoreIn) Object() core.Object {
	return core.Object{Kind: "connection", ID: in.ID, Name: in.Address}
}

// restore opens an earlier way again, with the same checks and the same trial.
func (r *roads) restore(c *core.Ctx, in RestoreIn) (out Reach, err error) {
	r.work.Lock()
	defer r.work.Unlock()
	x := r.byID(in.ID)
	if x == nil || x.State != closed && x.State != failed {
		return out, fault.NotFound()
	}
	if in.Address != x.Origin {
		return out, fault.Invalid("address", "This is another address.")
	}
	return r.start(c, BeginIn{Plan: x.Plan})
}

type CloseIn struct {
	ID      string `json:"id"`
	Address string `json:"address"`
	// Anyway closes it although people would have no way in any more.
	Anyway bool `json:"anyway"`
}

func (in CloseIn) Object() core.Object { return RestoreIn{in.ID, in.Address}.Object() }

// close ends an earlier address that was kept.
func (r *roads) close(c *core.Ctx, in CloseIn) (out Reach, err error) {
	r.work.Lock()
	defer r.work.Unlock()
	x := r.byID(in.ID)
	if x == nil || x.State != kept {
		return out, fault.NotFound()
	}
	if in.Address != x.Origin {
		return out, fault.Invalid("address", "This is another address.")
	}
	if at(c.Meta, x) {
		return out, onIt("Open NOVA at the new address and close this one there.")
	}
	s, err := r.m.iam.Moving(c)
	if err != nil {
		return out, err
	}
	if s != nil {
		if err := r.m.iam.FinishMove(c, x.Hosts, in.Anyway); err != nil {
			return out, err
		}
	}
	x.State, x.EndedAt, x.Clean = closed, core.FormatTime(r.now()), true
	if err := r.save(c, *x); err != nil {
		return out, err
	}
	r.clean(c)
	return r.get(c)
}

func onIt(next string) *fault.Fault {
	return fault.New(409, "INS-ON-IT", "You are using the address that would be closed.", next)
}

type TunnelIn struct {
	// Sure closes the address although this browser is using it.
	Sure bool `json:"sure"`
}

func (in TunnelIn) Object() core.Object {
	if in.Sure {
		return core.Object{Kind: "connection", ID: tunnel, Name: "close this address"}
	}
	return core.Object{Kind: "connection", ID: tunnel, Name: "tunnel"}
}

// tunnel closes every other way at once.
func (r *roads) tunnel(c *core.Ctx, in TunnelIn) (out Reach, err error) {
	r.work.Lock()
	defer r.work.Unlock()
	if iam.Public(c.Meta) && !in.Sure {
		return out, onIt("Open NOVA through the SSH tunnel first and close the address there.")
	}
	if old := r.present(); old != nil {
		c.Note("old", brief(&old.Profile))
	}
	c.Note("new", core.Data{"mode": tunnel})
	if err := r.shut(c, c.Person); err != nil {
		return out, err
	}
	return r.get(c)
}

// shut closes all ways besides the tunnel. The Front Door hears of it before
// the web server forgets them.
func (r *roads) shut(c *core.Ctx, _ *core.Person) error {
	old := r.present()
	l := []row{}
	for _, x := range r.list() {
		if x.open() || x.shown() {
			x.State, x.EndedAt, x.Until, x.Clean = closed, core.FormatTime(r.now()), "", true
			l = append(l, x)
		}
	}
	if len(l) == 0 {
		return nil
	}
	if err := r.save(c, l...); err != nil {
		return err
	}
	if err := r.m.iam.StopMove(c); err != nil {
		r.m.k.Log.Warn("the move of the passkeys could not be stopped", "err", err)
	}
	r.settle(c, "ins.down")
	r.settle(c, "ins.ready")
	r.clean(c)
	if old != nil {
		r.changed(c, old, nil)
		for _, p := range r.everybody(c) {
			r.tell(c, p.ID, dsk.Note{Cause: "ins.address", Same: true, Severity: dsk.Warning, Title: "NOVA is only reached through the SSH tunnel now", Body: "The address " + old.Origin + " is closed."}, true)
		}
	}
	return nil
}

// remind asks everybody without a strong way to sign in to add one (INS-08-E3).
// The message leads into NOVA and has no power by itself (ALR-R4).
func (r *roads) remind(c *core.Ctx, _ struct{}) (out struct {
	People []string `json:"people"`
}, err error) {
	out.People = []string{}
	for _, p := range r.weak(c) {
		r.tell(c, p.ID, dsk.Note{Cause: "ins.strong", Same: true, Severity: dsk.Warning, Title: "Add a passkey or an authenticator app",
			Body: c.Person.Name + " wants to open NOVA to the internet. Before that, your account needs a passkey or an authenticator app. Open NOVA as usual and add one under Account."}, true)
		out.People = append(out.People, p.Name)
	}
	c.Note("people", out.People)
	return out, nil
}

func (r *roads) weak(ctx context.Context) []iam.PersonInfo {
	return slices.DeleteFunc(r.everybody(ctx), func(p iam.PersonInfo) bool { return p.Strong })
}

// ---- What happens by itself

// step runs every second and does nothing if nothing is open.
func (r *roads) step(ctx context.Context) {
	r.work.Lock()
	defer r.work.Unlock()
	now := r.now()
	c := r.m.k.System(ctx, "ins.reach.begin", "INS-06")
	if x := r.opening(); x != nil {
		switch x.State {
		case trying:
			if until := core.ParseTime(x.Until); !now.Before(until) || until.Sub(now) > trialTime {
				r.unconfirmed(c, x)
			}
		case preparing, ready:
			if now.Sub(core.ParseTime(x.At)) > prepareTime {
				_ = r.withdraw(c, x, failed, fault.New(409, "INS-TOO-LATE", "The address was not ready within seven days.", "Choose the connection again when the domain leads here."))
			} else if x.public() {
				r.prepare(c, x)
			}
		}
	}
	if now.Sub(r.swept) >= cleanPause || now.Before(r.swept) {
		r.swept = now
		r.clean(c)
		r.forget(c)
		r.moved(c)
	}
	if a := r.present(); a != nil {
		switch a.Mode {
		case number:
			if now.Sub(r.self) >= selfPause || now.Before(r.self) {
				r.self = now
				r.renumber(c, a)
			}
		case private:
			r.watch(c, a)
		}
	}
}

func (r *roads) unconfirmed(c *core.Ctx, x *row) {
	f := fault.Spec("INS-06-E1").WithStatus(409).With("seen", x.Seen)
	if !x.Seen && x.public() {
		why := closedPort(x, x.Port)
		f = f.With("cause", why.Message).With("rule", why.Data["rule"])
		if o, ok := core.Use[outerGuard](r.m.k, "cld"); ok {
			f = atProvider(f, o.Reach(c, "tcp", x.Port), x.Port)
		}
	}
	if err := r.withdraw(c, x, failed, f); err != nil {
		r.m.k.Log.Error("the unconfirmed address could not be stored as closed", "err", err)
		return
	}
	_ = c.Record("failed", core.Data{"new": brief(&x.Profile), "error": f.Code})
}

// outerGuard knows the firewall of the provider, if the account is linked
// (CLD-03).
type outerGuard interface {
	Reach(ctx context.Context, proto string, port int) string
}

// atProvider replaces the guess about the firewall of the provider by what it
// really says. Without a link nothing is known and the guess stays.
func atProvider(f *fault.Fault, who string, port int) *fault.Fault {
	switch who {
	case "nobody":
		return f.With("cause", "The firewall of your provider lets nobody in on port "+strconv.Itoa(port)+". You can open it in the app Cloud.")
	case "everyone":
		// The rule is there already, so it would be the wrong advice.
		return f.With("cause", "The firewall of your provider lets port "+strconv.Itoa(port)+" in, so the cause lies elsewhere. Look at the firewall of this server under Security.").With("rule", nil)
	}
	return f
}

// closedPort is INS-06-E2 with the rule that a cloud firewall needs.
func closedPort(x *row, blocked int) *fault.Fault {
	f := *fault.Spec("INS-06-E2").WithStatus(409)
	port := strconv.Itoa(x.Port)
	f.Message = strings.Replace(f.Message, "443", strconv.Itoa(blocked), 1)
	from := "anywhere (0.0.0.0/0 and ::/0)"
	if l := x.allowed(); len(l) > 0 {
		from = strings.Join(l, ", ")
	}
	rule := "Allow incoming TCP port " + port + " from " + from + "."
	rule += " Also allow incoming TCP port 80 from anywhere, which the certificate authority uses."
	f.Next = "Add this rule to the firewall of your provider: " + rule
	return f.With("rule", rule).With("port", blocked)
}

// prepare follows the certificate of a public address.
func (r *roads) prepare(c *core.Ctx, x *row) {
	e, err := r.engine()
	if err != nil {
		return
	}
	o, ok := e.OwnSee(c, x.Record)
	if !ok {
		_ = r.withdraw(c, x, failed, fault.New(409, "INS-GONE", "The new address is no longer in the app Domains.", "Choose the connection again."))
		return
	}
	state, problem := preparing, ofDomain(x, o.Problem)
	if o.Good {
		state, problem = ready, nil
	}
	same := problem == nil && x.Problem == nil || problem != nil && x.Problem != nil && problem.Code == x.Problem.Code && problem.Message == x.Problem.Message && problem.Next == x.Problem.Next
	late := state == ready && !x.Told && r.now().Sub(core.ParseTime(x.At)) > time.Minute
	if state == x.State && same && !late {
		return
	}
	x.State, x.Problem = state, problem
	x.certificate(o)
	if late {
		x.Told = true
		r.tell(c, x.Person, dsk.Note{Cause: "ins.ready", Same: true, Severity: dsk.Info, Title: "The new address of NOVA is ready", Body: "Open the settings under Connection and try " + x.Origin + "."}, true)
	}
	if err := r.save(c, *x); err != nil {
		r.m.k.Log.Warn("the connection could not be stored", "err", err)
	}
}

// ofDomain puts what the app Domains says into the words of the connection.
// The facts stay with it: the expected and the actual address, or the time of
// the next attempt.
func ofDomain(x *row, p *fault.Fault) *fault.Fault {
	if p == nil {
		return nil
	}
	code := map[string]string{"DOM-01-E1": "INS-08-E1", "DOM-03-E2": "INS-08-E2"}[p.Code]
	if p.Data["cause"] == "closed" {
		if x.Mode == domain {
			return closedPort(x, 80).WithDetail(p.Detail)
		}
		code = "INS-09-E3"
	}
	if code == "" {
		return p
	}
	f := fault.Spec(code).WithStatus(409).WithDetail(p.Message)
	f.Next = strings.TrimSpace(p.Message + " " + p.Next)
	for k, v := range p.Data {
		f = f.With(k, v)
	}
	return f
}

// forget removes the history after 30 days.
func (r *roads) forget(c *core.Ctx) {
	before := core.FormatTime(r.now().Add(-historyTime))
	gone := func(x *row) bool { return x.EndedAt != "" && !x.Clean && x.EndedAt < before }
	if r.first(gone) == nil {
		return
	}
	for _, x := range r.list() {
		if gone(&x) {
			if _, err := r.m.k.Records.Exec(c, `DELETE FROM ins_profile WHERE id = ?`, x.ID); err != nil {
				return
			}
		}
	}
	r.mu.Lock()
	r.rows = slices.DeleteFunc(r.rows, gone)
	r.mu.Unlock()
}

// moved ends the move of the passkeys when nobody is missing any more.
func (r *roads) moved(c *core.Ctx) {
	a := r.present()
	if a == nil || r.opening() != nil || r.first(func(x *row) bool { return x.State == kept }) != nil {
		return
	}
	if s, err := r.m.iam.Moving(c); err == nil && s != nil && s.Missing == 0 && slices.Contains(a.Hosts, s.Host) {
		_ = r.m.iam.FinishMove(c, nil, false)
	}
}

// renumber follows the public address of this server (INS-06, INS-09). It was
// opened as a bare address, so the new one takes its place without a trial: at
// the old one nobody answers any more. Two looks in a row have to agree.
func (r *roads) renumber(c *core.Ctx, x *row) {
	e, err := r.engine()
	if err != nil {
		return
	}
	v4, v6, err := e.OwnSelf(c)
	if err != nil || len(v4)+len(v6) == 0 {
		return
	}
	l := slices.Concat(v4, v6)
	if !slices.ContainsFunc(x.Hosts, func(h string) bool { return !slices.Contains(l, h) }) {
		r.other = ""
		return
	}
	hosts := family(x.Family, v4, v6)
	if len(hosts) == 0 {
		return
	}
	if s := strings.Join(hosts, " "); s != r.other {
		r.other = s
		return
	}
	id, err := e.OwnOpen(c, hosts, x.Port)
	if err != nil {
		r.m.k.Log.Warn("the new public address could not be opened", "err", err)
		return
	}
	old := *x
	old.ID, old.State, old.EndedAt, old.Clean = core.NewID(), closed, core.FormatTime(r.now()), true
	x.Hosts, x.Record, x.Origin, x.Fingerprint, x.Ends, r.other = hosts, id, origin(hosts[0], x.Port), "", "", ""
	if err := r.save(c, *x, old); err != nil {
		r.m.k.Log.Error("the new public address could not be stored", "err", err)
		return
	}
	r.clean(c)
	r.changed(c, &old, x)
	_ = c.Record("done", core.Data{"old": brief(&old.Profile), "new": brief(&x.Profile)})
	r.tellOwners(c, "ins.address", dsk.Warning, "The public address of this server has changed", "NOVA was at "+old.Origin+" and is now at "+x.Origin+", as soon as the new certificate is there. The SSH tunnel works as before.")
}
