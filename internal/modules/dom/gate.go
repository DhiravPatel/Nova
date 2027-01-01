package dom

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"maps"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/catalog"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/iam"
	"github.com/nova-desktop/nova/internal/names"
	"github.com/nova-desktop/nova/internal/preview/gate"
	"github.com/nova-desktop/nova/internal/rpc"
)

// The gate in front of an address (DOM-08). The web server asks the gate for
// each request, and the gate asks here. A visitor of the kind "people" gets a
// session that hangs on the session at NOVA; one of the kind "password" gets one
// by itself. Only digests of tokens are kept.

const (
	passLife     = 30 * time.Second // until the browser arrives with it
	passesMax    = 10_000
	peopleStay   = 30 * 24 * time.Hour // the session at NOVA ends it sooner
	passwordStay = 7 * 24 * time.Hour
	answerFor    = 5000 // ms
	tokensMax    = 50
)

// SignIn is offered by IAM.
type SignIn interface {
	Live(ctx context.Context, session string) bool
	Digest(ctx context.Context, password string) (string, error)
	Guess(ctx context.Context, what string, ip netip.Addr, stored, password string) (ok bool, failures int, err error)
}

type pass struct {
	address, person, session, to string
	until                        time.Time
}

type protectionLookIn struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
}
type ProtectionLook struct {
	OwnSignIn bool       `json:"ownSignIn"`
	SideDoors []SideDoor `json:"sideDoors"`
	Hints     []string   `json:"hints"`
	Home      string     `json:"home"`
	Tunnel    bool       `json:"tunnel"`
	Able      bool       `json:"able"`
}
type protectionIn struct {
	namedIn
	Kind     string   `json:"kind"`
	Password string   `json:"password,omitempty"`
	Roles    []string `json:"roles"`
	People   []string `json:"people"`
	Open     []string `json:"open"`
	PassName bool     `json:"passName"`
}
type Token struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	At       string `json:"at"`
	By       string `json:"by"`
	LastUsed string `json:"lastUsed"`
	Until    string `json:"until"`
}
type tokensOut struct {
	Tokens []Token `json:"tokens"`
}
type tokenIn struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Days int    `json:"days"`
}
type tokenEnd struct {
	ID    string `json:"id"`
	Token string `json:"token"`
}
type passIn struct {
	Site string `json:"site"`
	To   string `json:"to"`
}

func (m *Module) gateActions() {
	core.Handle(m.k, core.Action{Name: "domains.protection.look", Feature: "DOM-08", Risk: core.View}, m.lookProtection)
	core.Handle(m.k, core.Action{Name: "domains.protection.set", Feature: "DOM-08", Timeout: time.Minute}, m.setProtection)
	core.Handle(m.k, core.Action{Name: "domains.protection.tokens", Feature: "DOM-08", Risk: core.View}, func(c *core.Ctx, in idIn) (tokensOut, error) {
		r, err := m.reach(c, in.ID)
		if err != nil {
			return tokensOut{[]Token{}}, err
		}
		l, err := m.tokens(c, r.ID)
		return tokensOut{l}, err
	})
	core.Handle(m.k, core.Action{Name: "domains.protection.token.make", Feature: "DOM-08", Risk: core.Change, Fresh: core.Yes, Secret: true}, m.makeToken)
	core.Handle(m.k, core.Action{Name: "domains.protection.token.end", Feature: "DOM-08", Risk: core.Change}, func(c *core.Ctx, in tokenEnd) (struct{}, error) {
		r, err := m.reach(c, in.ID)
		if err != nil {
			return struct{}{}, err
		}
		res, err := m.k.Records.Exec(c, `DELETE FROM dom_token WHERE id=? AND address=?`, in.Token, r.ID)
		if err != nil {
			return struct{}{}, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return struct{}{}, fault.NotFound()
		}
		c.Note("token", in.Token)
		m.tellGate()
		c.EmitFor("address.protection-changed", r.object(), core.Data{"name": r.name(), "kind": r.Protection.Kind})
		return struct{}{}, nil
	})
	// A look, because it changes nothing at the address, but one that is
	// recorded: who went in is what an audit asks for (DOM-08, step 3).
	core.Handle(m.k, core.Action{Name: "domains.gate.pass", Feature: "DOM-08", Permission: core.SignedIn, Risk: core.View, Sensitive: true, Secret: true}, m.givePass)

	core.Internal(m.k, gate.OpAsk, m.askGate)
	core.Internal(m.k, gate.OpEnter, m.enter)
	core.Internal(m.k, gate.OpLeave, func(ctx context.Context, in gate.LeaveIn) (struct{}, error) {
		_, err := m.k.Records.Exec(ctx, `DELETE FROM dom_session WHERE digest=?`, digest(in.Token))
		return struct{}{}, err
	})
	core.InternalStream(m.k, gate.OpSites, m.sites)
	again := func(context.Context, core.Event) { m.tellGate() }
	m.k.On("person.*", again)
	m.k.On("role.changed", again)
}

func noGate() *fault.Fault {
	return fault.New(409, "DOM-NO-GATE", "This web server cannot ask NOVA before it lets a visitor in.", "Use Caddy or nginx for protected addresses.")
}

func (m *Module) signIn() (SignIn, error) {
	s, ok := core.Use[SignIn](m.k, "iam")
	if !ok {
		return nil, fault.Unavailable("The sign-in")
	}
	return s, nil
}

// ---- protection ----------------------------------------------------------------------

func (m *Module) lookProtection(c *core.Ctx, in protectionLookIn) (ProtectionLook, error) {
	out := ProtectionLook{SideDoors: []SideDoor{}, Hints: []string{}, Home: c.Meta.Origin, Tunnel: !iam.Public(c.Meta)}
	r, err := m.reach(c, in.ID)
	if err != nil {
		return out, err
	}
	e, err := m.entrance(c, false)
	if err != nil {
		return out, err
	}
	out.Able = e != nil && slices.Contains(e.Can, "gate")
	if !out.Able {
		out.Hints = append(out.Hints, "no-gate")
	}
	if !m.certOf(r).good(m.now()) {
		out.Hints = append(out.Hints, "not-encrypted")
	}
	a := m.around()
	m.mu.RLock()
	over := m.ports
	m.mu.RUnlock()
	var l []names.Probe
	for _, q := range r.Routes {
		for _, w := range q.ways() {
			if s := m.see(a, w.Target); s.SideDoor != nil && !slices.Contains(out.SideDoors, *s.SideDoor) {
				out.SideDoors = append(out.SideDoors, *s.SideDoor)
			}
			if w.Target.Kind == app || w.Target.Kind == port || w.Target.Kind == container || w.Target.Kind == release {
				if b := m.resolve(c, a, w.Target, over); b != nowhere && len(l) < 10 {
					l = append(l, names.Probe{Address: b.Address, Port: b.Port, Name: r.name(), Path: "/"})
				}
			}
		}
	}
	ctx, cancel := context.WithTimeout(c, 6*time.Second)
	defer cancel()
	if res, err := m.probe(ctx, l); err == nil {
		out.OwnSignIn = slices.ContainsFunc(res, func(p names.Probed) bool { return p.SignIn })
	}
	if out.OwnSignIn {
		out.Hints = append(out.Hints, "own-sign-in")
	}
	if len(out.SideDoors) > 0 {
		out.Hints = append(out.Hints, "side-door")
	}
	if in.Kind == people && out.Tunnel {
		out.Hints = append(out.Hints, "tunnel")
	}
	return out, nil
}

func (m *Module) setProtection(c *core.Ctx, in protectionIn) (out addressOut, err error) {
	r, err := m.live(c, in.ID, in.Name)
	if err != nil {
		return out, err
	}
	p := protection{Kind: in.Kind, Roles: []string{}, People: []string{}, Open: []string{}}
	fresh := in.Kind != r.Protection.Kind || in.Password != ""
	switch in.Kind {
	case none:
	case password, people:
		if q := m.certOf(r); !q.good(m.now()) || !q.fits(r.Names) {
			f := fault.Spec("DOM-08-E2")
			f.Next = "Wait until the address has its certificate, then switch the protection on."
			return out, f
		}
		if len(in.Open) > entrance.MaxOpen {
			return out, fault.Invalid("open", "These are too many open paths.")
		}
		for _, s := range in.Open {
			if s = strings.TrimSpace(s); s != "" && !slices.Contains(p.Open, s) {
				p.Open = append(p.Open, s)
			}
		}
		p.PassName = in.PassName && in.Kind == people
	default:
		return out, fault.Invalid("kind", "Choose none, password or people.")
	}
	if in.Kind == people {
		for _, x := range in.Roles {
			if !slices.Contains(catalog.Roles, x) {
				return out, fault.Invalid("roles", "There is no role “"+clip(x, 40)+"”.")
			}
			if !slices.Contains(p.Roles, x) {
				p.Roles = append(p.Roles, x)
			}
		}
		if len(in.People) > 500 {
			return out, fault.Invalid("people", "These are too many people. Choose a role instead.")
		}
		for _, x := range in.People {
			if _, err := m.k.IDs.Person(c, x); err != nil {
				return out, fault.Invalid("people", "One of these people no longer exists.")
			}
			if !slices.Contains(p.People, x) {
				p.People = append(p.People, x)
			}
		}
		if len(p.Roles)+len(p.People) == 0 {
			return out, fault.Invalid("roles", "Choose at least one role or one person.")
		}
		if u, err := url.Parse(c.Meta.Origin); err != nil || u.Host == "" {
			return out, fault.Invalid("kind", "NOVA does not know its own address here. Do this in the browser.")
		}
		p.Home, p.Tunnel = c.Meta.Origin, !iam.Public(c.Meta)
	}
	if in.Kind == password {
		s, err := m.signIn()
		if err != nil {
			return out, err
		}
		switch n := utf8.RuneCountInString(in.Password); {
		case n == 0 && r.Protection.Digest != "":
			p.Digest = r.Protection.Digest
		case n < 8 || len(in.Password) > 256:
			return out, fault.Invalid("password", "Use at least 8 characters.")
		case iam.Leaked(in.Password):
			return out, fault.Invalid("password", "This password is on lists of known passwords. Choose another one.")
		default:
			if p.Digest, err = s.Digest(c, in.Password); err != nil {
				return out, err
			}
		}
	}
	if err = m.exchange(c, func(d *draft) error {
		x, err := d.edit(r.ID)
		if err != nil {
			return err
		}
		x.Protection = p
		return nil
	}); err != nil {
		return out, err
	}
	if fresh {
		m.endGate(r.ID)
	}
	c.Note("kind", p.Kind)
	c.Note("roles", p.Roles)
	c.Note("people", p.People)
	c.Note("open", p.Open)
	c.EmitFor("address.protection-changed", r.object(), core.Data{"name": r.name(), "kind": p.Kind})
	out.Address = m.view(c, m.get(r.ID), nil)
	return out, nil
}

// endStays is endGate for an address where nobody signs in any more. Mostly
// nobody did.
func (m *Module) endStays(address string) {
	n := 0
	if m.k.DB().QueryRow(`SELECT count(*) FROM dom_session WHERE address=?`, address).Scan(&n) == nil && n > 0 {
		m.endGate(address)
	}
}

// endGate ends all stays at an address, for example after a new password.
func (m *Module) endGate(address string) {
	if _, err := m.k.Records.Exec(context.Background(), `DELETE FROM dom_session WHERE address=?`, address); err != nil {
		m.k.Log.Error("the stays at an address were not ended", "address", address, "err", err)
	}
	m.gmu.Lock()
	for k, p := range m.passes {
		if p.address == address {
			delete(m.passes, k)
		}
	}
	m.gmu.Unlock()
	m.tellGate()
}

// ---- tokens for programs ----------------------------------------------------------------

func (m *Module) tokens(ctx context.Context, address string) ([]Token, error) {
	out := []Token{}
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id, name, at, by, last_used, until FROM dom_token WHERE address=? ORDER BY at`, address)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var t Token
		if err := rows.Scan(&t.ID, &t.Name, &t.At, &t.By, &t.LastUsed, &t.Until); err != nil {
			return out, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

type madeToken struct {
	Token string `json:"token"`
}

func (m *Module) makeToken(c *core.Ctx, in tokenIn) (madeToken, error) {
	r, err := m.reach(c, in.ID)
	if err != nil {
		return madeToken{}, err
	}
	if r.State == off || r.Protection.Kind == none {
		return madeToken{}, fault.New(409, "DOM-NOT-PROTECTED", "This address has no protection, so a program needs no token.", "Protect the address first.")
	}
	in.Name = strings.TrimSpace(in.Name)
	if n := utf8.RuneCountInString(in.Name); n == 0 || n > 80 || strings.ContainsFunc(in.Name, unicode.IsControl) {
		return madeToken{}, fault.Invalid("name", "Enter a name with at most 80 letters, so that you know later what it is for.")
	}
	if in.Days < 1 || in.Days > 400 {
		return madeToken{}, fault.Invalid("days", "Choose 1 to 400 days.")
	}
	t := newToken()
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT count(*) FROM dom_token WHERE address=?`, r.ID).Scan(&n); err != nil {
			return err
		}
		if n >= tokensMax {
			return fault.New(409, "DOM-TOO-MANY", "This address has 50 tokens, and that is the limit.", "End one that is no longer used.")
		}
		_, err := tx.Exec(`INSERT INTO dom_token VALUES (?,?,?,?,?,?,?,?)`, core.NewID(), r.ID, digest(t), in.Name, core.Now(), c.Person.Name, "", core.FormatTime(m.now().AddDate(0, 0, in.Days)))
		return err
	})
	if err != nil {
		return madeToken{}, err
	}
	c.Note("token", in.Name)
	c.Note("days", in.Days)
	c.EmitFor("address.protection-changed", r.object(), core.Data{"name": r.name(), "kind": r.Protection.Kind})
	return madeToken{t}, nil
}

// ---- passes and stays ---------------------------------------------------------------------

func allowed(p *core.Person, g protection) bool {
	return p != nil && p.State == "active" && g.Kind == people &&
		(slices.Contains(g.People, p.ID) || slices.ContainsFunc(p.Roles, func(r string) bool { return slices.Contains(g.Roles, r) }))
}

func (m *Module) givePass(c *core.Ctx, in passIn) (struct {
	URL string `json:"url"`
}, error) {
	var out struct {
		URL string `json:"url"`
	}
	r := m.get(in.Site)
	if r == nil {
		return out, fault.NotFound()
	}
	if s, ok := m.guarded(nil, r); !ok || s.Kind != people {
		return out, fault.NotFound()
	}
	c.Target = core.Object{Kind: "address", ID: r.ID, Name: r.name()}
	if !m.may(c.Person, r) {
		return out, fault.New(403, "DOM-GATE-CLOSED", "You are signed in to NOVA, but you may not use this application.", "Ask the person who runs this server.")
	}
	t := newToken()
	now := m.now()
	m.gmu.Lock()
	defer m.gmu.Unlock()
	mine := 0
	for k, p := range m.passes {
		if p.until.Before(now) {
			delete(m.passes, k)
		} else if p.session == c.Session.ID {
			mine++
		}
	}
	if mine >= 20 || len(m.passes) >= passesMax {
		return out, fault.New(429, "DOM-GATE-MANY", "Too many sign-ins at once.", "Wait half a minute and try again.")
	}
	m.passes[digest(t)] = pass{r.ID, c.Person.ID, c.Session.ID, onSite(in.To), now.Add(passLife)}
	out.URL = "https://" + r.name() + entrance.GatePath + "in?pass=" + t
	return out, nil
}

// onSite keeps a way back on the same site. A browser reads \ like / and
// leaves out control characters.
func onSite(to string) string {
	if !strings.HasPrefix(to, "/") || strings.HasPrefix(to, "//") || len(to) > 2000 || strings.HasPrefix(to, entrance.GatePath) ||
		strings.ContainsFunc(to, func(r rune) bool { return r <= ' ' || r == '\\' || r == 0x7f }) {
		return "/"
	}
	return to
}

func (m *Module) enter(ctx context.Context, in gate.EnterIn) (gate.Entered, error) {
	no := fault.New(403, "DOM-GATE-REFUSED", "This sign-in is not valid.", "Try it again.")
	r := m.get(in.Site)
	if r == nil || r.State == off {
		return gate.Entered{}, no
	}
	now := m.now()
	person, session, to, stay := "", "", "/", peopleStay
	switch {
	case r.Protection.Kind != password && in.Pass != "": // stays says whether anybody may
		k := digest(in.Pass)
		m.gmu.Lock()
		p, ok := m.passes[k]
		delete(m.passes, k) // used up, whatever comes of it
		m.gmu.Unlock()
		if !ok || p.address != r.ID || p.until.Before(now) || !m.stays(ctx, r, p.person, p.session) {
			return gate.Entered{}, no
		}
		person, session, to = p.person, p.session, p.to
	case r.Protection.Kind == password && in.Password != "":
		s, err := m.signIn()
		if err != nil {
			return gate.Entered{}, err
		}
		ip, err := netip.ParseAddr(in.Address)
		if err != nil {
			return gate.Entered{}, fault.Invalid("address", "The address of the visitor is missing.")
		}
		ok, failures, err := s.Guess(ctx, "gate:"+r.ID, ip, r.Protection.Digest, in.Password)
		if err != nil {
			return gate.Entered{}, err
		}
		if !ok {
			// Not each one, because strangers could fill the log.
			if failures == 5 || failures == 20 || failures > 0 && failures%100 == 0 {
				m.recordGate(ctx, r, core.Data{"kind": password, "result": "refused", "failures": failures, "address": in.Address})
			}
			return gate.Entered{}, no
		}
		stay = passwordStay
	default:
		return gate.Entered{}, no
	}
	t, until := newToken(), core.FormatTime(now.Add(stay))
	if _, err := m.k.Records.Exec(ctx, `INSERT INTO dom_session VALUES (?,?,?,?,?,?)`, digest(t), r.ID, person, session, core.FormatTime(now), until); err != nil {
		return gate.Entered{}, err
	}
	// The session at NOVA, or the password, may have ended in between.
	if x := m.get(r.ID); x == nil || x.Protection.Kind != r.Protection.Kind || x.Protection.Digest != r.Protection.Digest || person != "" && !m.stays(ctx, x, person, session) {
		_, err := m.k.Records.Exec(ctx, `DELETE FROM dom_session WHERE digest=?`, digest(t))
		if err == nil {
			err = no
		}
		return gate.Entered{}, err
	}
	kind := r.Protection.Kind
	if kind == none {
		kind = people // during maintenance
	}
	m.recordGate(ctx, r, core.Data{"kind": kind, "result": "entered", "person": person, "address": in.Address})
	return gate.Entered{Token: t, Until: until, To: to}, nil
}

func (m *Module) recordGate(ctx context.Context, r *record, d core.Data) {
	if err := m.k.Audit.System(ctx, "domains.gate.enter", "DOM-08", r.object(), d); err != nil {
		m.k.Log.Error("a sign-in at an address was not recorded", "err", err)
	}
}

// stays tells whether a person may be there now: the session at NOVA lives,
// and the person or one of the roles is still on the list.
func (m *Module) stays(ctx context.Context, r *record, person, session string) bool {
	s, err := m.signIn()
	if err != nil || !s.Live(ctx, session) {
		return false
	}
	p, err := m.k.IDs.Person(ctx, person)
	return err == nil && m.may(p, r)
}

func (m *Module) askGate(ctx context.Context, in gate.AskIn) (gate.Verdict, error) {
	r := m.get(in.Site)
	if _, ok := m.guarded(nil, r); !ok || in.Token == "" || len(in.Token) > 500 || r.Protection.Kind == none && in.Program {
		return gate.Verdict{}, nil
	}
	now, d := m.now(), digest(in.Token)
	left := func(until string) int64 {
		return max(0, min(answerFor, core.ParseTime(until).Sub(now).Milliseconds()))
	}
	if in.Program {
		var id, name, last, until, have string
		err := m.k.DB().QueryRowContext(ctx, `SELECT id, name, last_used, until, digest FROM dom_token WHERE digest=? AND address=?`, d, r.ID).Scan(&id, &name, &last, &until, &have)
		if nothing(err) {
			return gate.Verdict{}, nil
		}
		if err != nil {
			return gate.Verdict{}, err
		}
		ms := left(until)
		if ms == 0 || subtle.ConstantTimeCompare([]byte(have), []byte(d)) != 1 {
			return gate.Verdict{}, nil
		}
		if last == "" || now.Sub(core.ParseTime(last)) > time.Minute {
			if _, err := m.k.Records.Exec(ctx, `UPDATE dom_token SET last_used=? WHERE id=?`, core.FormatTime(now), id); err != nil {
				return gate.Verdict{}, err
			}
		}
		// The beginning keeps a program from passing as a person.
		return gate.Verdict{Pass: true, Name: "program-" + letters(name), ForMs: ms}, nil
	}
	var person, session, until string
	err := m.k.DB().QueryRowContext(ctx, `SELECT person, session, until FROM dom_session WHERE digest=? AND address=?`, d, r.ID).Scan(&person, &session, &until)
	if nothing(err) {
		return gate.Verdict{}, nil
	}
	if err != nil {
		return gate.Verdict{}, err
	}
	ms := left(until)
	if ms == 0 {
		return gate.Verdict{}, nil
	}
	if r.Protection.Kind == password {
		return gate.Verdict{Pass: person == "", ForMs: ms}, nil
	}
	if person == "" || !m.stays(ctx, r, person, session) {
		return gate.Verdict{}, nil
	}
	v := gate.Verdict{Pass: true, ForMs: ms}
	if r.Protection.PassName {
		p, err := m.k.IDs.Person(ctx, person)
		if err != nil {
			return gate.Verdict{}, err
		}
		// The account is unique and only an administrator changes it. A
		// displayed name could be that of somebody else.
		if v.Name = p.Account; v.Name == "" {
			v.Name = "person-" + p.ID
		}
	}
	return v, nil
}

func letters(s string) string {
	return clip(strings.Trim(strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			return r
		case r >= 'A' && r <= 'Z':
			return r + 'a' - 'A'
		}
		return '-'
	}, s), "-"), 60)
}

// sessionEnded must return at once.
func (m *Module) sessionEnded(session string) {
	m.gmu.Lock()
	for k, p := range m.passes {
		if p.session == session {
			delete(m.passes, k)
		}
	}
	m.gmu.Unlock()
	m.k.Go(func(ctx context.Context) {
		res, err := m.k.Records.Exec(ctx, `DELETE FROM dom_session WHERE session=?`, session)
		if err != nil {
			if ctx.Err() == nil {
				m.k.Log.Error("the stays of a session were not ended", "err", err)
			}
			return
		}
		if n, _ := res.RowsAffected(); n > 0 {
			m.tellGate()
		}
	})
}

func (m *Module) sweepGate(ctx context.Context) {
	now := core.FormatTime(m.now())
	_, err := m.k.Records.Exec(ctx, `DELETE FROM dom_session WHERE until<=?`, now)
	if err == nil {
		_, err = m.k.Records.Exec(ctx, `DELETE FROM dom_token WHERE until<=?`, core.FormatTime(m.now().AddDate(0, 0, -30)))
	}
	if err != nil && ctx.Err() == nil {
		m.k.Log.Warn("old stays were not removed", "err", err)
	}
	m.gmu.Lock()
	for k, p := range m.passes {
		if p.until.Before(m.now()) {
			delete(m.passes, k)
		}
	}
	m.gmu.Unlock()
}

// ---- what the gate has to know -----------------------------------------------------------

func (m *Module) tellGate() {
	m.gmu.Lock()
	defer m.gmu.Unlock()
	for c := range m.ears {
		select {
		case c <- struct{}{}:
		default:
		}
	}
}

// announce tells the gate of addresses that will be protected in a moment,
// so that it knows them when the web server asks for the first time.
func (m *Module) announce(d *draft) {
	soon := map[string]gate.Site{}
	if d != nil {
		for id := range d.changed {
			if s, ok := m.guarded(d, d.all[id]); ok {
				soon[id] = s
			}
		}
	}
	m.gmu.Lock()
	same := len(m.soon) == 0 && len(soon) == 0
	m.soon = soon
	m.gmu.Unlock()
	if !same {
		m.tellGate()
	}
}

func (m *Module) siteList(ctx context.Context) gate.Sites {
	out := gate.Sites{Sites: []gate.Site{}}
	reports := false
	l := m.list()
	m.gmu.Lock()
	soon := m.soon
	m.gmu.Unlock()
	for _, r := range l {
		reports = reports || r.Record && r.State != off
		if _, new := soon[r.ID]; new {
			continue
		}
		if s, ok := m.guarded(nil, r); ok {
			out.Sites = append(out.Sites, s)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(soon)) {
		out.Sites = append(out.Sites, soon[id])
	}
	if reports {
		m.mu.RLock()
		out.Traffic = &gate.Traffic{Port: trafficPort(), Key: m.trafficKey}
		m.mu.RUnlock()
	}
	return out
}

func (m *Module) sites(ctx context.Context, _ struct{}, s *rpc.Stream) error {
	ear := make(chan struct{}, 1)
	m.gmu.Lock()
	m.ears[ear] = struct{}{}
	m.gmu.Unlock()
	defer func() {
		m.gmu.Lock()
		delete(m.ears, ear)
		m.gmu.Unlock()
	}()
	for {
		if err := s.Send(m.siteList(ctx)); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ear:
		}
	}
}
