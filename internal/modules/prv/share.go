package prv

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dom"
	"github.com/nova-desktop/nova/internal/modules/iam"
	"github.com/nova-desktop/nova/internal/preview"
	"github.com/nova-desktop/nova/internal/rpc"
	worker "github.com/nova-desktop/nova/internal/worker/prv"
)

// Shared previews (PRV-03). People outside reach them under one public name of
// their own, which the web server of this server passes to the Front Door, the
// Front Door to the Preview Gate, and the gate asks here. No port is opened.
//
// A link works until its end, or until the program is gone: after ten minutes
// without it, or at once if another program has taken its port. Only digests of
// links and visitors are kept.

const (
	setLongest = "prv.longest-shared-preview" // minutes

	members = "members" // everybody with an account in this NOVA
	link    = "link"    // everybody who has it

	mayUse  = "use"
	mayLook = "look"

	sharesMost   = 20 // PRV-03-T07
	visitorsMost = 25 // browsers for each share; a link that wanders ends there
	shortest     = 15
	usual        = 4 * 60
	goneFor      = 10 * time.Minute   // a restart is no end
	keepEnded    = 7 * 24 * time.Hour // "no trace a week later"
	seenFor      = 45 * time.Second   // somebody looks now
	membersGrant = 30 * time.Second
)

// Reasons of an end.
const (
	whyHand    = "hand"
	whyTime    = "time"
	whyProgram = "program" // it has stopped
	whyOther   = "other"   // another program has the port
	whyRight   = "right"   // whoever shared it may no longer do so
)

type share struct {
	id, digest, password    string
	project, projectName    string
	program, kind           string
	audience, may, path     string
	name                    string // what the application sees: local or outside
	person, byName, account string
	port                    int
	uid                     uint32
	at, until               time.Time
	visits, turned          int
	ended                   time.Time
	why                     string

	// Not stored.
	address  string
	inodes   []uint64
	looked   bool // address and inodes are from this run
	silent   time.Time
	visitors map[string]*visitorT // by digest
}

type visitorT struct {
	person, name, session string
	at, seen              time.Time
}

type memberGrant struct {
	share, person, session string
	until                  time.Time
}

// own is offered by INS: all names under which NOVA itself is reached.
type own interface{ OwnHosts() []string }

type nameState struct {
	Name string `json:"name"`
	ID   string `json:"id"` // of the address in DOM
	By   string `json:"by"`
	At   string `json:"at"`
}

type sharing struct {
	mu     sync.Mutex
	list   map[string]*share
	grants map[string]memberGrant
	name   nameState
	bell   chan struct{} // closed when the name that is served changes
}

// SignIn is offered by IAM.
type signIn interface {
	Live(ctx context.Context, session string) bool
	Digest(ctx context.Context, password string) (string, error)
	Guess(ctx context.Context, what string, ip netip.Addr, stored, password string) (ok bool, failures int, err error)
}

type addresses interface {
	OwnNames(ctx context.Context, l []string) ([]string, error)
	OwnOpen(c *core.Ctx, l []string, port int) (string, error)
	OwnSee(ctx context.Context, id string) (dom.Own, bool)
	OwnClose(c *core.Ctx, id string) error
}

// Share is one shared preview as people see it.
type Share struct {
	ID       string   `json:"id"`
	Port     int      `json:"port"`
	Kind     string   `json:"kind"`
	Project  *Project `json:"project,omitempty"`
	Audience string   `json:"audience"`
	May      string   `json:"may"`
	Password bool     `json:"password"`
	By       string   `json:"by"`
	Mine     bool     `json:"mine"`
	At       string   `json:"at"`
	Until    string   `json:"until"`
	// Visits counts browsers, Turned those that came when it was full.
	Visits int `json:"visits"`
	Most   int `json:"most"`
	Turned int `json:"turned"`
	// Now are those who look at this moment. Guests have no name.
	Now    []string `json:"now"`
	Guests int      `json:"guests"`
	// Silent: the program is not running; the preview ends soon.
	Silent bool   `json:"silent"`
	Ended  string `json:"ended,omitempty"`
	Why    string `json:"why,omitempty"`
}

func (m *Module) shareOut(s *share, person string) Share {
	now := m.now()
	o := Share{ID: s.id, Port: s.port, Kind: s.kind, Audience: s.audience, May: s.may, Password: s.password != "", By: s.byName, Mine: s.person == person, At: core.FormatTime(s.at), Until: core.FormatTime(s.until),
		Visits: s.visits, Most: visitorsMost, Turned: s.turned, Now: []string{}, Silent: !s.silent.IsZero(), Why: s.why}
	if s.project != "" {
		o.Project = &Project{s.project, s.projectName}
	}
	if !s.ended.IsZero() {
		o.Ended = core.FormatTime(s.ended)
	}
	for _, v := range s.visitors {
		switch {
		case now.Sub(v.seen) > seenFor:
		case v.name == "":
			o.Guests++
		case !slices.Contains(o.Now, v.name):
			o.Now = append(o.Now, v.name)
		}
	}
	slices.Sort(o.Now)
	return o
}

func (s *share) object() core.Object {
	n := strconv.Itoa(s.port)
	return core.Object{Kind: "port", ID: n, Name: n, Project: s.project}
}

func shareEnded() error {
	return fault.New(410, preview.CodeShareEnded, "This preview has ended.", "Ask the person who sent you the link.")
}

// ---- The name ------------------------------------------------------------------------

type nameOut struct {
	Name string `json:"name"`
	// State is that of the address in DOM; Ready: visitors can come.
	State   string       `json:"state,omitempty"`
	Problem *fault.Fault `json:"problem,omitempty"`
	Ready   bool         `json:"ready"`
	By      string       `json:"by,omitempty"`
	At      string       `json:"at,omitempty"`
}

func (m *Module) nameNow(ctx context.Context) nameOut {
	m.shares.mu.Lock()
	n := m.shares.name
	m.shares.mu.Unlock()
	out := nameOut{Name: n.Name, By: n.By, At: n.At}
	if m.clashes(n.Name) {
		out.Problem = fault.New(409, "PRV-SHARE-NAME", "NOVA itself is reached at this name, or at one above or below it.", "Choose another name for previews.")
		return out
	}
	d, ok := core.Use[addresses](m.k, "dom")
	if n.ID == "" || !ok {
		return out
	}
	o, ok := d.OwnSee(ctx, n.ID)
	if !ok {
		return out
	}
	out.State, out.Problem, out.Ready = o.State, o.Problem, o.Good && o.State != "off"
	return out
}

type nameIn struct {
	Name string `json:"name"` // empty: take it away
}

func (nameIn) Object() core.Object {
	return core.Object{Kind: "setting", ID: "previews", Name: "previews"}
}

func hostOf(origin string) string {
	u, err := url.Parse(origin)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

func (m *Module) setName(c *core.Ctx, in nameIn) (nameOut, error) {
	d, ok := core.Use[addresses](m.k, "dom")
	if !ok {
		return nameOut{}, fault.Unavailable("The part for addresses")
	}
	m.shares.mu.Lock()
	old := m.shares.name
	m.shares.mu.Unlock()
	next := nameState{}
	if strings.TrimSpace(in.Name) != "" {
		l, err := d.OwnNames(c, []string{in.Name})
		if err != nil {
			return nameOut{}, err
		}
		n := strings.ToLower(l[0])
		if _, err := netip.ParseAddr(n); err == nil {
			return nameOut{}, fault.Invalid("name", "Enter a name of its own such as preview.example.com, not a number.")
		}
		// Foreign code runs under this name. One above or below the name of NOVA
		// could set cookies there.
		if preview.Clash(n, hostOf(c.Meta.Origin)) || m.clashes(n) {
			return nameOut{}, fault.Invalid("name", "Choose a name beside the one of NOVA, not above or below it.")
		}
		next = nameState{Name: n, By: c.Person.Name, At: core.FormatTime(m.now())}
		if next.ID, err = d.OwnOpen(c, []string{n}, 443); err != nil {
			return nameOut{}, err
		}
	}
	err := m.k.Tx(c, func(tx *sql.Tx) error {
		b, _ := json.Marshal(next)
		_, err := tx.Exec(`INSERT INTO prv_state VALUES ('name', ?) ON CONFLICT DO UPDATE SET value = excluded.value`, string(b))
		return err
	})
	if err != nil {
		return nameOut{}, err
	}
	m.shares.mu.Lock()
	m.shares.name = next
	m.ring()
	m.shares.mu.Unlock()
	c.Note("name", next.Name)
	// An address that NOVA itself uses by now stays, or people would be locked out.
	if old.ID != "" && old.ID != next.ID && !m.ofNova(old.Name) {
		if err := d.OwnClose(c, old.ID); err != nil {
			return nameOut{}, err
		}
	}
	return m.nameNow(c), nil
}

// ring needs the lock.
func (m *Module) ring() {
	close(m.shares.bell)
	m.shares.bell = make(chan struct{})
}

// host is the name that is served now. It is empty as soon as NOVA has got a
// name that does not go together with it.
func (m *Module) host() string {
	m.shares.mu.Lock()
	n := m.shares.name.Name
	m.shares.mu.Unlock()
	if m.clashes(n) {
		return ""
	}
	return n
}

func (m *Module) clashes(name string) bool {
	i, ok := core.Use[own](m.k, "ins")
	return ok && slices.ContainsFunc(i.OwnHosts(), func(h string) bool { return preview.Clash(name, h) })
}

func (m *Module) ofNova(name string) bool {
	i, ok := core.Use[own](m.k, "ins")
	return ok && slices.Contains(i.OwnHosts(), name)
}

// ---- Begin and end -------------------------------------------------------------------

type shareLookIn struct {
	Port int `json:"port"`
}

type shareLook struct {
	Name     nameOut     `json:"name"`
	Peek     worker.Peek `json:"peek"`
	Silent   bool        `json:"silent"`
	Longest  int         `json:"longest"`  // minutes
	Usual    int         `json:"usual"`    // minutes
	Left     int         `json:"left"`     // further previews that can be shared
	Visitors int         `json:"visitors"` // most for each
}

func (m *Module) sharable(c *core.Ctx, port int) (permit, error) {
	if port < 1 || port > 65535 {
		return permit{}, fault.Invalid("port", "Enter a port from 1 to 65535.")
	}
	m.mu.Lock()
	off := m.off
	m.mu.Unlock()
	if off != nil {
		return permit{}, off.fault()
	}
	p, err := m.permitted(c, port)
	if err != nil {
		return p, err
	}
	if !m.covered(c.Person, "previews.share", port, p.own || p.silent) {
		return p, fault.Forbidden("previews.share")
	}
	return p, nil
}

func (m *Module) lookShare(c *core.Ctx, in shareLookIn) (out shareLook, err error) {
	p, err := m.sharable(c, in.Port)
	if err != nil {
		return out, err
	}
	out.Name, out.Silent, out.Longest, out.Visitors = m.nameNow(c), p.silent, m.k.Settings.Int(setLongest), visitorsMost
	out.Usual = min(usual, out.Longest)
	m.shares.mu.Lock()
	out.Left = sharesMost - m.running()
	m.shares.mu.Unlock()
	if !p.silent {
		// What cannot be looked at is no reason against sharing.
		if out.Peek, err = core.Call[worker.Peek](c, c.Worker(), "prv.peek", worker.PeekIn{Port: in.Port, Address: p.address}); err != nil {
			m.k.Log.Warn("the start page was not looked at", "err", err)
		}
	}
	return out, nil
}

// running needs the lock.
func (m *Module) running() (n int) {
	for _, s := range m.shares.list {
		if s.ended.IsZero() {
			n++
		}
	}
	return n
}

type shareIn struct {
	Port     int    `json:"port"`
	Audience string `json:"audience,omitempty"` // members (start) or link
	Minutes  int    `json:"minutes,omitempty"`  // start: four hours
	May      string `json:"may,omitempty"`      // use (start) or look
	Password string `json:"password,omitempty"`
	Path     string `json:"path,omitempty"`
	Name     string `json:"name,omitempty"` // like in previews.open
}

func (in shareIn) Object() core.Object {
	n := strconv.Itoa(in.Port)
	return core.Object{Kind: "port", ID: n, Name: n}
}

type shareOut struct {
	Share Share `json:"share"`
	// Link is shown once; nobody can read it again. Empty for members, who find
	// the preview in NOVA.
	Link string `json:"link,omitempty"`
}

func (m *Module) minutes(n int) error {
	if most := m.k.Settings.Int(setLongest); n < shortest || n > most {
		return fault.Invalid("minutes", "Choose an end between 15 minutes and "+spell(most)+".").With("longest", most)
	}
	return nil
}

func spell(minutes int) string {
	switch {
	case minutes%1440 == 0 && minutes >= 2880:
		return strconv.Itoa(minutes/1440) + " days"
	case minutes%60 == 0 && minutes > 60:
		return strconv.Itoa(minutes/60) + " hours"
	}
	return strconv.Itoa(minutes) + " minutes"
}

func (m *Module) share(c *core.Ctx, in shareIn) (out shareOut, err error) {
	if in.Audience == "" {
		in.Audience = members
	}
	if in.May == "" {
		in.May = mayUse
	}
	if in.Minutes == 0 {
		in.Minutes = min(usual, m.k.Settings.Int(setLongest))
	}
	if in.Audience != members && in.Audience != link {
		return out, fault.Invalid("audience", "Choose the members, or everybody with the link.")
	}
	if in.May != mayUse && in.May != mayLook {
		return out, fault.Invalid("may", "Choose only looking or full use.")
	}
	if err := m.minutes(in.Minutes); err != nil {
		return out, err
	}
	o := openIn{Port: in.Port, Path: in.Path, Name: in.Name}
	if err := o.check(); err != nil {
		return out, err
	}
	if strings.HasPrefix(o.Path, preview.SharePrefix) {
		return out, fault.Invalid("path", "This address belongs to NOVA. Choose one of the application.")
	}
	stored := ""
	if in.Password != "" {
		switch n := utf8.RuneCountInString(in.Password); {
		case in.Audience != link:
			return out, fault.Invalid("password", "Members sign in to NOVA, so they need no password.")
		case n < 8 || len(in.Password) > 256:
			return out, fault.Invalid("password", "Use at least 8 characters.")
		case iam.Leaked(in.Password):
			return out, fault.Invalid("password", "This password is on lists of known passwords. Choose another one.")
		}
		s, ok := core.Use[signIn](m.k, "iam")
		if !ok {
			return out, fault.Unavailable("The sign-in")
		}
		if stored, err = s.Digest(c, in.Password); err != nil {
			return out, err
		}
	}
	p, err := m.sharable(c, in.Port)
	if err != nil {
		return out, err
	}
	if p.silent {
		return out, fault.New(409, "PRV-SHARE-SILENT", fmt.Sprintf("Nothing answers on port %d yet.", in.Port), "Start the program first.")
	}
	if n := m.nameNow(c); !n.Ready {
		f := fault.Spec("PRV-03-E1").With("name", n.Name)
		if n.Name == "" {
			f.Next = "Give previews a public name under Previews, Separation. For a lasting address, make a test release."
		} else {
			f.Next = "The name " + n.Name + " is not ready yet. Look at it under Previews, Separation."
		}
		return out, f
	}
	now := m.now()
	token := newToken()
	s := &share{id: core.NewID(), digest: digest(token), password: stored, program: p.program, kind: p.kind, audience: in.Audience, may: in.May, path: o.Path, name: o.Name,
		person: c.Person.ID, byName: c.Person.Name, account: c.Person.Account, port: in.Port, uid: p.uid, at: now, until: now.Add(time.Duration(in.Minutes) * time.Minute),
		address: p.address, inodes: p.inodes, looked: true, visitors: map[string]*visitorT{}}
	if x := m.project(c.Person, in.Port); x != nil {
		s.project, s.projectName = x.ID, x.Name
	}
	m.shares.mu.Lock()
	full := m.running() >= sharesMost
	if !full {
		m.shares.list[s.id] = s // counts already, so that two at once do not pass
	}
	m.shares.mu.Unlock()
	if full {
		return out, fault.New(409, "PRV-SHARES-MANY", "20 previews are shared, and that is the limit.", "End one of them first.")
	}
	if _, err = m.k.Records.Exec(c, `INSERT INTO prv_share VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,0,0,'','')`, s.id, s.port, s.project, s.projectName, s.uid, s.program, s.kind, s.digest, s.password, s.audience, s.may,
		s.path, s.name, s.person, s.byName, s.account, core.FormatTime(s.at), core.FormatTime(s.until)); err != nil {
		m.shares.mu.Lock()
		delete(m.shares.list, s.id)
		m.shares.mu.Unlock()
		return out, err
	}
	until := core.FormatTime(s.until)
	for k, v := range map[string]any{"port": s.port, "audience": s.audience, "until": until, "may": s.may, "password": stored != ""} {
		c.Note(k, v)
	}
	c.EmitFor("preview.shared", s.object(), core.Data{"port": s.port, "audience": s.audience, "until": until})
	m.shares.mu.Lock()
	out.Share = m.shareOut(s, c.Person.ID)
	m.shares.mu.Unlock()
	if s.audience == link {
		out.Link = "https://" + m.host() + preview.SharePrefix + "s#" + token
	}
	return out, nil
}

// theirs finds a share that this person may end or extend.
func (m *Module) theirs(c *core.Ctx, id string) (*share, error) {
	m.shares.mu.Lock()
	defer m.shares.mu.Unlock()
	s := m.shares.list[id]
	if s == nil || s.person != c.Person.ID && !m.k.Everywhere(c.Person, "previews.share") && !(s.project != "" && m.k.MayIn(c.Person, "previews.share", s.project)) {
		return nil, fault.NotFound()
	}
	return s, nil
}

func (m *Module) endShare(ctx context.Context, s *share, why string) error {
	m.shares.mu.Lock()
	if !s.ended.IsZero() {
		m.shares.mu.Unlock()
		return nil
	}
	s.ended, s.why, s.visitors = m.now(), why, map[string]*visitorT{}
	at, visits := s.ended, s.visits
	m.shares.mu.Unlock()
	_, err := m.k.Records.Exec(ctx, `UPDATE prv_share SET ended=?, why=?, digest='', password='' WHERE id=?`, core.FormatTime(at), why, s.id)
	if why != whyHand {
		if e := m.k.Audit.System(ctx, "previews.share.ended", "PRV-03", s.object(), core.Data{"port": s.port, "why": why, "visits": visits, "person": s.person}); e != nil {
			m.k.Log.Error("the end of a shared preview was not recorded", "err", e)
		}
	}
	return err
}

type extendIn struct {
	ID      string `json:"id"`
	Port    int    `json:"port"` // is confirmed
	Minutes int    `json:"minutes"`
}

func (in extendIn) Object() core.Object {
	n := strconv.Itoa(in.Port)
	return core.Object{Kind: "port", ID: n, Name: n}
}

func (m *Module) extend(c *core.Ctx, in extendIn) (out Share, err error) {
	if err := m.minutes(in.Minutes); err != nil {
		return out, err
	}
	s, err := m.theirs(c, in.ID)
	if err != nil {
		return out, err
	}
	m.shares.mu.Lock()
	ok := s.ended.IsZero() && s.port == in.Port
	until := m.now().Add(time.Duration(in.Minutes) * time.Minute)
	if ok {
		s.until = until
		out = m.shareOut(s, c.Person.ID)
	}
	m.shares.mu.Unlock()
	if !ok {
		return out, shareEnded()
	}
	c.Note("until", core.FormatTime(until))
	_, err = m.k.Records.Exec(c, `UPDATE prv_share SET until=? WHERE id=?`, core.FormatTime(until), s.id)
	return out, err
}

func (m *Module) listShares(c *core.Ctx, _ struct{}) (out struct {
	Shares []Share `json:"shares"`
}, err error) {
	out.Shares = []Share{}
	m.shares.mu.Lock()
	defer m.shares.mu.Unlock()
	for _, s := range m.shares.list {
		if s.person == c.Person.ID || m.k.Everywhere(c.Person, "previews.share") || s.project != "" && m.k.MayIn(c.Person, "previews.share", s.project) {
			out.Shares = append(out.Shares, m.shareOut(s, c.Person.ID))
		}
	}
	slices.SortFunc(out.Shares, func(a, b Share) int {
		if (a.Ended == "") != (b.Ended == "") {
			if a.Ended == "" {
				return -1
			}
			return 1
		}
		return strings.Compare(b.At+b.ID, a.At+a.ID)
	})
	return out, nil
}

// Shared gives the Security Center everything that is shared now.
func (m *Module) Shared() []Share {
	m.shares.mu.Lock()
	defer m.shares.mu.Unlock()
	out := []Share{}
	for _, s := range m.shares.list {
		if s.ended.IsZero() {
			out = append(out, m.shareOut(s, ""))
		}
	}
	slices.SortFunc(out, func(a, b Share) int { return a.Port - b.Port })
	return out
}

// ---- Members -------------------------------------------------------------------------

// SharedWith is what a member sees of the preview of somebody else.
type SharedWith struct {
	ID    string `json:"id"`
	Port  int    `json:"port"`
	Kind  string `json:"kind"`
	By    string `json:"by"`
	May   string `json:"may"`
	Until string `json:"until"`
}

func (m *Module) withMe(c *core.Ctx, _ struct{}) (out struct {
	Shares []SharedWith `json:"shares"`
}, err error) {
	out.Shares = []SharedWith{}
	m.shares.mu.Lock()
	defer m.shares.mu.Unlock()
	for _, s := range m.shares.list {
		if s.audience == members && s.ended.IsZero() && s.person != c.Person.ID {
			out.Shares = append(out.Shares, SharedWith{s.id, s.port, s.kind, s.byName, s.may, core.FormatTime(s.until)})
		}
	}
	slices.SortFunc(out.Shares, func(a, b SharedWith) int { return strings.Compare(a.Until+a.ID, b.Until+b.ID) })
	return out, nil
}

func (m *Module) passShare(c *core.Ctx, in idIn) (out struct {
	Address string `json:"address"`
}, err error) {
	host := m.host()
	m.shares.mu.Lock()
	defer m.shares.mu.Unlock()
	s := m.shares.list[in.ID]
	if host == "" || s == nil || !s.ended.IsZero() || s.audience != members {
		return out, shareEnded()
	}
	mine := 0
	now := m.now()
	for d, g := range m.shares.grants {
		if now.After(g.until) {
			delete(m.shares.grants, d)
		} else if g.session == c.Session.ID {
			mine++
		}
	}
	if mine >= 20 {
		return out, fault.New(429, "PRV-SHARE-GRANTS", "This preview was opened many times just now.", "Wait half a minute and try again.")
	}
	t := newToken()
	m.shares.grants[digest(t)] = memberGrant{s.id, c.Person.ID, c.Session.ID, now.Add(membersGrant)}
	c.Target = s.object()
	out.Address = "https://" + host + preview.SharePrefix + "m/" + t
	return out, nil
}

// ---- Visitors ------------------------------------------------------------------------

func (s *share) pass(host, token string) preview.Pass {
	p := preview.Pass{ID: s.id, Token: token, Port: s.port, Address: s.address, Host: host, Where: preview.Share, Name: s.name, Path: s.path, Kind: s.kind, Owner: s.person, Look: s.may == mayLook}
	if !s.silent.IsZero() {
		p.Address = ""
	}
	return p
}

func (m *Module) enterShare(ctx context.Context, in preview.ShareEnterIn) (out preview.Pass, err error) {
	if h := m.host(); h == "" || in.Host != h {
		return out, shareEnded()
	}
	var s *share
	v := &visitorT{at: m.now(), seen: m.now()}
	if in.Grant != "" {
		d := digest(in.Grant)
		m.shares.mu.Lock()
		g, ok := m.shares.grants[d]
		delete(m.shares.grants, d) // gone with the first try
		s = m.shares.list[g.share]
		m.shares.mu.Unlock()
		if !ok || s == nil || m.now().After(g.until) {
			return out, fault.New(401, "PRV-SHARE-GRANT", "This address was used already.", "Open the preview again from NOVA.")
		}
		v.person, v.session = g.person, g.session
		if v.name, ok = m.member(ctx, v); !ok {
			return out, shareEnded()
		}
	} else {
		d := digest(in.Token)
		m.shares.mu.Lock()
		for _, x := range m.shares.list {
			if x.audience == link && x.ended.IsZero() && subtle.ConstantTimeCompare([]byte(x.digest), []byte(d)) == 1 {
				s = x
			}
		}
		m.shares.mu.Unlock()
		if s == nil {
			return out, shareEnded()
		}
		if s.password != "" {
			wrong := fault.New(401, preview.CodeSharePassword, "This password is not right.", "Ask the person who sent you the link.")
			if in.Password == "" {
				return out, wrong
			}
			ip, err := netip.ParseAddr(in.IP)
			i, ok := core.Use[signIn](m.k, "iam")
			if err != nil || !ok {
				return out, fault.Unavailable("The sign-in")
			}
			if ok, _, err := i.Guess(ctx, "share:"+s.id, ip, s.password, in.Password); err != nil {
				return out, err
			} else if !ok {
				return out, wrong
			}
		}
	}
	if err := m.standing(ctx, s); err != nil {
		return out, err
	}
	token := newToken()
	m.shares.mu.Lock()
	if !s.ended.IsZero() {
		m.shares.mu.Unlock()
		return out, shareEnded()
	}
	// The same member in the same session counts once, and so does the same browser.
	again := false
	for _, t := range in.Was {
		if d := digest(t); s.visitors[d] != nil {
			delete(s.visitors, d)
			again = true
		}
	}
	for d, o := range s.visitors {
		if v.session != "" && o.session == v.session {
			delete(s.visitors, d)
			again = true
		}
	}
	full := !again && len(s.visitors) >= visitorsMost
	if full {
		s.turned++
	} else {
		if !again {
			s.visits++
		}
		s.visitors[digest(token)] = v
		out = s.pass(in.Host, token)
	}
	visits, turned := s.visits, s.turned
	m.shares.mu.Unlock()
	if _, err := m.k.Records.Exec(ctx, `UPDATE prv_share SET visits=?, turned=? WHERE id=?`, visits, turned, s.id); err != nil {
		return preview.Pass{}, err
	}
	if full {
		return out, fault.New(403, "PRV-SHARE-FULL", "This preview already has as many visitors as it can take.", "Ask the person who sent you the link. They know that the limit is reached.")
	}
	return out, nil
}

// member tells whether a member may still come in.
func (m *Module) member(ctx context.Context, v *visitorT) (string, bool) {
	p, err := m.k.IDs.Person(ctx, v.person)
	if err != nil || p.State != "active" {
		return "", false
	}
	if i, ok := core.Use[signIn](m.k, "iam"); ok && !i.Live(ctx, v.session) {
		return "", false
	}
	return p.Name, true
}

// standing decides whether a share may go on now, and looks at its port again
// if something has changed there.
func (m *Module) standing(ctx context.Context, s *share) error {
	m.mu.Lock()
	off := m.off
	m.mu.Unlock()
	if off != nil {
		return shareEnded()
	}
	now := m.now()
	m.shares.mu.Lock()
	over, late := !s.ended.IsZero(), now.After(s.until)
	gone := !s.silent.IsZero() && now.Sub(s.silent) > goneFor
	looked, inodes := s.looked, s.inodes
	m.shares.mu.Unlock()
	stop := func(why string) error {
		if err := m.endShare(ctx, s, why); err != nil {
			return err
		}
		return shareEnded()
	}
	switch {
	case over:
		return shareEnded()
	case late:
		return stop(whyTime)
	}
	// The rights of whoever shared it count at every moment.
	who, err := m.k.IDs.Person(ctx, s.person)
	if err != nil || who.State != "active" || who.Account != s.account || !m.covered(who, "previews.share", s.port, true) || !m.covered(who, "previews.open", s.port, true) {
		return stop(whyRight)
	}
	l, err := m.inodes(s.port)
	if err != nil {
		return err
	}
	if looked && slices.Equal(l, inodes) && !gone {
		return nil
	}
	if len(l) == 0 {
		if gone {
			return stop(whyProgram)
		}
		m.shares.mu.Lock()
		if s.silent.IsZero() {
			s.silent = now
		}
		s.inodes, s.looked = nil, true
		m.shares.mu.Unlock()
		return nil
	}
	c, err := m.k.ForPerson(ctx, s.person, "previews.check", "PRV-03")
	if err != nil {
		return stop(whyRight)
	}
	p, err := m.permitted(c, s.port)
	if err != nil {
		if fault.From(err).Status < 500 {
			return stop(whyOther)
		}
		return err
	}
	if !p.silent && (p.uid != s.uid || p.program != s.program) {
		return stop(whyOther)
	}
	m.shares.mu.Lock()
	defer m.shares.mu.Unlock()
	s.inodes, s.looked = p.inodes, true
	if p.silent {
		if s.silent.IsZero() {
			s.silent = now
		}
	} else {
		s.silent, s.address = time.Time{}, p.address
	}
	return nil
}

func (m *Module) checkShare(ctx context.Context, in preview.CheckIn) (out preview.Pass, err error) {
	if h := m.host(); h == "" || in.Host != h {
		return out, ended()
	}
	d := digest(in.Token)
	m.shares.mu.Lock()
	var s *share
	var v *visitorT
	for _, x := range m.shares.list {
		if y := x.visitors[d]; y != nil {
			s, v = x, y
		}
	}
	m.shares.mu.Unlock()
	if s == nil {
		return out, ended()
	}
	if err := m.standing(ctx, s); err != nil {
		return out, err
	}
	if v.person != "" {
		if _, ok := m.member(ctx, v); !ok {
			m.shares.mu.Lock()
			delete(s.visitors, d)
			m.shares.mu.Unlock()
			return out, ended()
		}
	}
	m.shares.mu.Lock()
	defer m.shares.mu.Unlock()
	if !s.ended.IsZero() || s.visitors[d] != v {
		return out, ended()
	}
	v.seen = m.now()
	return s.pass(in.Host, ""), nil
}

// sweepShares ends what is over, also if nobody looks.
func (m *Module) sweepShares(ctx context.Context) {
	now := m.now()
	m.shares.mu.Lock()
	var l []*share
	var old []string
	for id, s := range m.shares.list {
		switch {
		case s.ended.IsZero():
			l = append(l, s)
		case now.Sub(s.ended) > keepEnded:
			old = append(old, id)
			delete(m.shares.list, id)
		}
	}
	m.shares.mu.Unlock()
	for _, s := range l {
		if err := m.standing(ctx, s); err != nil && fault.From(err).Status >= 500 && ctx.Err() == nil {
			m.k.Log.Warn("a shared preview was not checked", "err", err)
		}
	}
	for _, id := range old {
		if _, err := m.k.Records.Exec(ctx, `DELETE FROM prv_share WHERE id=?`, id); err != nil && ctx.Err() == nil {
			m.k.Log.Warn("an old shared preview was not removed", "err", err)
		}
	}
}

func (m *Module) loadShares(ctx context.Context) error {
	var v string
	err := m.k.DB().QueryRowContext(ctx, `SELECT value FROM prv_state WHERE key = 'name'`).Scan(&v)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	m.shares.mu.Lock()
	defer m.shares.mu.Unlock()
	if err == nil {
		if err := json.Unmarshal([]byte(v), &m.shares.name); err != nil {
			return err
		}
	}
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id, port, project, project_name, uid, program, kind, digest, password, audience, may, path, name, person, by_name, account, at, until, visits, turned, ended, why FROM prv_share`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		s := &share{visitors: map[string]*visitorT{}}
		var at, until, ended string
		if err := rows.Scan(&s.id, &s.port, &s.project, &s.projectName, &s.uid, &s.program, &s.kind, &s.digest, &s.password, &s.audience, &s.may, &s.path, &s.name, &s.person, &s.byName, &s.account, &at, &until,
			&s.visits, &s.turned, &ended, &s.why); err != nil {
			return err
		}
		s.at, s.until = core.ParseTime(at), core.ParseTime(until)
		if ended != "" {
			s.ended = core.ParseTime(ended)
		}
		m.shares.list[s.id] = s
	}
	return rows.Err()
}

func (m *Module) registerShares() error {
	m.shares = sharing{list: map[string]*share{}, grants: map[string]memberGrant{}, bell: make(chan struct{})}
	if err := m.k.Setting(core.SettingDef{Key: setLongest, Kind: core.Int, Default: 1440, Min: shortest, Max: 7 * 1440, Unit: "minutes"}); err != nil {
		return err
	}
	view := core.Action{Feature: "PRV-03", Risk: core.View}
	as := func(name string, a core.Action) core.Action { a.Name = name; return a }
	core.Handle(m.k, as("previews.share.look", view), m.lookShare)
	core.Handle(m.k, as("previews.shares", view), m.listShares)
	core.Handle(m.k, core.Action{Name: "previews.share", Feature: "PRV-03", Secret: true}, m.share)
	// Ending has to be quick, and it takes only away.
	core.Handle(m.k, core.Action{Name: "previews.share.end", Feature: "PRV-03", Risk: core.Change, Fresh: core.No}, func(c *core.Ctx, in idIn) (struct{}, error) {
		s, err := m.theirs(c, in.ID)
		if err != nil {
			return struct{}{}, err
		}
		m.shares.mu.Lock()
		c.Target = s.object()
		c.Note("port", s.port)
		c.Note("visits", s.visits)
		m.shares.mu.Unlock()
		return struct{}{}, m.endShare(c, s, whyHand)
	})
	core.Handle(m.k, core.Action{Name: "previews.share.extend", Feature: "PRV-03", Risk: core.Disrupt}, m.extend)
	signed := core.Action{Feature: "PRV-03", Permission: core.SignedIn, Risk: core.View}
	core.Handle(m.k, as("previews.shared", signed), m.withMe)
	signed.Sensitive, signed.Secret = true, true
	core.Handle(m.k, as("previews.share.pass", signed), m.passShare)
	core.Handle(m.k, as("previews.name.get", view), func(c *core.Ctx, _ struct{}) (nameOut, error) { return m.nameNow(c), nil })
	core.Handle(m.k, core.Action{Name: "previews.name.set", Feature: "PRV-04", Timeout: time.Minute}, m.setName)
	core.Internal(m.k, preview.OpShareEnter, m.enterShare)
	core.Internal(m.k, preview.OpShareCheck, m.checkShare)
	core.InternalStream(m.k, preview.OpShareHost, func(ctx context.Context, _ struct{}, s *rpc.Stream) error {
		last := "-" // no name
		for {
			m.shares.mu.Lock()
			bell := m.shares.bell
			m.shares.mu.Unlock()
			if n := m.host(); n != last {
				if err := s.Send(preview.ShareHost{Host: n}); err != nil {
					return err
				}
				last = n
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-bell:
			case <-time.After(5 * time.Second): // NOVA may have got another name
			}
		}
	})
	m.k.OnStart(m.loadShares)
	m.k.Every(5*time.Second, m.sweepShares)
	return nil
}
