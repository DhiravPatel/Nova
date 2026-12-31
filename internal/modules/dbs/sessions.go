package dbs

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/dialect"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
)

const (
	// perDatabase connections at most: small databases allow only a few dozen,
	// and the application needs them.
	perDatabase = 5
	// lookers share the sessions with which NOVA itself looks around.
	lookers = 2
	// idleTime closes a session that nobody uses.
	idleTime   = 45 * time.Second
	windowTime = 10 * time.Minute
	openWait   = 10 * time.Second
)

// pool holds the sessions to one database.
type pool struct {
	slots chan struct{} // one for each open session
	looks chan struct{} // one for each look at the same time

	mu   sync.Mutex
	free []*idle // sessions for looking, read-only
	seen seen
	kept [2]*kept // structure, without and with what belongs to the system
}

type idle struct {
	s     *db.Session
	since time.Time
}

// seen is what the sessions have found out about the database.
type seen struct {
	state   string
	failure *fault.Fault
	at      time.Time
	bytes   int64
	load    *Load
}

func (m *Module) pool(id string) *pool {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.pools[id]
	if p == nil {
		p = &pool{slots: make(chan struct{}, perDatabase), looks: make(chan struct{}, lookers), seen: seen{state: "unknown", bytes: -1}}
		m.pools[id] = p
	}
	return p
}

// way is where sessions of this connection live.
func (m *Module) way(c *core.Ctx, x *Connection) db.Open {
	if x.File == "" {
		return m.dial
	}
	return func(ctx context.Context, op string, in any) (*rpc.Call, error) {
		return core.Open(c.With(ctx), c.Worker(), op, in)
	}
}

// dead sessions give their place back by themselves.
func (m *Module) open(c *core.Ctx, x *Connection, readOnly bool) (*db.Session, error) {
	p := m.pool(x.pid())
	select {
	case p.slots <- struct{}{}:
	default:
		p.spare() // a session that nobody uses makes room
		t := time.NewTimer(openWait)
		defer t.Stop()
		select {
		case p.slots <- struct{}{}:
		case <-c.Done():
			return nil, c.Err()
		case <-t.C:
			return nil, fault.New(409, "DBS-CONNECTIONS", "NOVA already uses five connections to this database.", "Close a query window. NOVA takes no more, so that enough are left for your application.")
		}
	}
	back := func() { <-p.slots }
	m.follow(c, x)
	a, err := m.address(c, x)
	if err != nil {
		back()
		return nil, err
	}
	a.ReadOnly = a.ReadOnly || readOnly
	ctx, cancel := context.WithCancel(context.WithoutCancel(c))
	stop := context.AfterFunc(c, cancel) // only while it is being opened
	s, err := db.Connect(ctx, m.way(c, x), a)
	if err == nil && !stop() {
		s.Close()
		err = c.Err()
	}
	if err != nil {
		cancel()
		back()
		if c.Err() != nil {
			return nil, c.Err()
		}
		f := explain(err, x)
		p.note(func(s *seen) { s.state, s.failure, s.at = "failing", fault.From(f), m.now() })
		return nil, f
	}
	context.AfterFunc(closed(s), func() { cancel(); back() })
	p.note(func(s *seen) { s.state, s.failure, s.at = "works", nil, m.now() })
	return s, nil
}

// closed is a context that ends with the session.
func closed(s *db.Session) context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-s.Gone(); cancel() }()
	return ctx
}

func (p *pool) note(fn func(*seen)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	fn(&p.seen)
}

func (p *pool) take() *db.Session {
	p.mu.Lock()
	defer p.mu.Unlock()
	for len(p.free) > 0 {
		i := p.free[len(p.free)-1]
		p.free = p.free[:len(p.free)-1]
		select {
		case <-i.s.Gone():
		default:
			return i.s
		}
	}
	return nil
}

func (p *pool) spare() {
	if s := p.take(); s != nil {
		s.Close()
	}
}

// look lets fn ask questions in a read-only session that others use afterwards.
func (m *Module) look(c *core.Ctx, x *Connection, fn func(ctx context.Context, s *db.Session, d dialect.Dialect) error) error {
	p := m.pool(x.pid())
	select {
	case p.looks <- struct{}{}:
		defer func() { <-p.looks }()
	case <-c.Done():
		return c.Err()
	}
	for again := false; ; again = true {
		s := p.take()
		old := s != nil
		if s == nil {
			var err error
			if s, err = m.open(c, x, true); err != nil {
				return err
			}
		}
		d, err := dialect.For(s.Hello)
		if err == nil {
			err = fn(c, s, d)
		}
		if err != nil && db.Is(err, db.FailConnection) {
			s.Close()
			if old && !again {
				continue // it had ended while nobody looked
			}
			return explain(err, x)
		}
		p.mu.Lock()
		p.free = append(p.free, &idle{s, m.now()})
		p.mu.Unlock()
		return explain(err, x)
	}
}

// change gives fn a session of its own that may change something.
func (m *Module) change(c *core.Ctx, x *Connection, fn func(ctx context.Context, s *db.Session, d dialect.Dialect) error) error {
	if x.Level == LevelRead {
		return readOnly(x)
	}
	s, err := m.open(c, x, false)
	if err != nil {
		return err
	}
	defer s.Close()
	d, err := dialect.For(s.Hello)
	if err != nil {
		return err
	}
	return explain(fn(c, s, d), x)
}

func readOnly(x *Connection) *fault.Fault {
	return fault.New(409, "DBS-READ-ONLY", "This connection only reads, so nothing was changed.", "Someone who may set safety levels can allow changes in its settings.").With("connection", x.ID)
}

// tidy closes what nobody uses.
func (m *Module) tidy(ctx context.Context) {
	now := m.now()
	m.mu.Lock()
	var old []*db.Session
	for _, p := range m.pools {
		p.mu.Lock()
		keep := p.free[:0]
		for _, i := range p.free {
			if now.Sub(i.since) > idleTime {
				old = append(old, i.s)
			} else {
				keep = append(keep, i)
			}
		}
		p.free = keep
		p.mu.Unlock()
	}
	for id, w := range m.wins {
		if w.unused(now) {
			delete(m.wins, id)
			old = append(old, w.s)
		}
	}
	for k, t := range m.bare {
		if now.After(t) {
			delete(m.bare, k)
		}
	}
	m.mu.Unlock()
	for _, s := range old {
		s.Close()
	}
	if err := m.clean(ctx); err != nil && ctx.Err() == nil {
		m.k.Log.Warn("cleaning the records of databases failed", "err", err)
	}
}

// drop closes every session of a connection, for example when it changed.
func (m *Module) drop(id string) {
	m.mu.Lock()
	var old []*db.Session
	for _, id := range []string{id, id + powerful} {
		if p := m.pools[id]; p != nil {
			p.mu.Lock()
			for _, i := range p.free {
				old = append(old, i.s)
			}
			p.free = nil
			p.mu.Unlock()
		}
	}
	for k, w := range m.wins {
		if w.connection == id {
			delete(m.wins, k)
			old = append(old, w.s)
		}
	}
	m.mu.Unlock()
	for _, s := range old {
		s.Close()
	}
}

func (m *Module) closeAll() {
	m.mu.Lock()
	ids := []string{}
	for id := range m.pools {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		m.drop(id)
	}
}

// explain turns what a database said into something for a person. Faults of
// NOVA pass unchanged.
func explain(err error, x *Connection) error {
	if err == nil {
		return nil
	}
	var own *fault.Fault
	if errors.As(err, &own) {
		return own
	}
	f := db.Failed(err)
	if f == nil {
		return err
	}
	new := func(status int, message, next string) *fault.Fault {
		return fault.New(status, "DBS-"+codes[f.Class], message, next)
	}
	var out *fault.Fault
	switch f.Class {
	case db.FailPassword:
		out = fault.Spec("DBS-02-E1").With("field", "password")
	case db.FailAddress:
		out = fault.Spec("DBS-02-E2")
	case db.FailTLS:
		out = fault.Spec("DBS-02-E3")
	case db.FailNoTLS:
		out = new(422, "This database offers no encryption.", "Switch encryption off if the way to it is private, or have it switched on there.")
	case db.FailName:
		out = new(422, "The name “"+x.Host+"” is not known.", "Check the address.")
	case db.FailPort:
		out = new(502, "Nothing answers at this address and port.", "Check that the database runs and that the port is right.")
	case db.FailDatabase:
		out = new(422, "There is no database “"+x.Database+"”.", "Check the name. Large and small letters can matter.")
	case db.FailMany:
		out = new(503, "The database accepts no further connections.", "End connections that nobody needs, or allow more in its settings.")
	case db.FailHostKey:
		out = new(422, "The machine in between has shown another key than the known one.", "Do not continue before you know why. It can be a new installation, or somebody who listens.")
	case db.FailVia:
		out = new(502, "The machine in between cannot be reached.", "Check its address and access data.")
	case db.FailConnection:
		out = new(502, "The connection to the database was lost.", "NOVA connects again by itself. Changes that were not final are taken back.").With("again", true)
	case db.FailTimeout:
		out = fault.Spec("DBS-07-E2")
	case db.FailStopped:
		out = new(499, "The query was stopped.", "Nothing was changed by it.")
	case db.FailExpired:
		out = expired()
	case db.FailOpen:
		out = new(409, "A transaction that you began yourself is still open.", "End it with COMMIT or ROLLBACK, then try again.")
	case db.FailForbidden:
		out = new(422, "NOVA does not connect to this address.", "Addresses that belong to the network of the provider itself are closed, because they give out access to the server.")
	case db.FailLock:
		if x.File != "" {
			out = fault.Spec("DBS-21-E1").With("again", true)
			break
		}
		out = new(409, "Another connection holds what is needed here.", "Try again, or look under “Activity” who it is.").With("again", true)
	case db.FailDeadlock:
		out = new(409, "Two changes were waiting for each other, so the database ended this one.", "Run it again.").With("again", true)
	case db.FailReadOnly:
		out = readOnly(x)
	case db.FailDenied:
		out = new(403, "The account of this connection may not do that.", "Use a connection with more rights, or give the account this right.")
	case db.FailSpace:
		out = new(507, "The database has no space left.", "Make room on its disk.")
	case db.FailDamaged:
		out = fault.Spec("DBS-21-E2")
	case db.FailUnique, db.FailReference, db.FailEmpty, db.FailCheck, db.FailValue:
		out = new(422, "A rule of the database refuses this.", "Read what it says and correct the value.")
	default:
		out = new(422, "The database refuses this statement.", "Read what it says and correct the statement.")
	}
	if f.Message != "" && f.Class != db.FailStopped && f.Class != db.FailExpired {
		d := f.Message
		if f.Detail != "" {
			d += "\n" + f.Detail
		}
		if f.Hint != "" {
			d += "\n" + f.Hint
		}
		out = out.WithDetail(short(d, 2000))
	}
	for k, v := range map[string]string{"code": f.Code, "class": f.Class, "table": f.Table, "column": f.Column, "constraint": f.Constraint} {
		if v != "" {
			out = out.With(k, v)
		}
	}
	return out
}

var codes = map[string]string{db.FailNoTLS: "NO-TLS", db.FailName: "NAME", db.FailPort: "PORT", db.FailDatabase: "NO-DATABASE", db.FailMany: "FULL", db.FailHostKey: "HOST-KEY",
	db.FailVia: "TUNNEL", db.FailConnection: "LOST", db.FailStopped: "STOPPED", db.FailLock: "BUSY", db.FailOpen: "OPEN", db.FailForbidden: "ADDRESS", db.FailDeadlock: "DEADLOCK", db.FailDenied: "DENIED", db.FailSpace: "SPACE",
	db.FailUnique: "RULE", db.FailReference: "RULE", db.FailEmpty: "RULE", db.FailCheck: "RULE", db.FailValue: "RULE", db.FailSyntax: "STATEMENT", db.FailColumn: "STATEMENT",
	db.FailTable: "STATEMENT", db.FailOther: "STATEMENT"}

func expired() *fault.Fault {
	return fault.New(409, "DBS-EXPIRED", "The open change was taken back, because nobody decided within two minutes.", "Run it again if you still want it.")
}

func short(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func raw(v any) json.RawMessage { b, _ := json.Marshal(v); return b }
