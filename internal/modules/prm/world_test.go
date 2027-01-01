package prm

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/iam"
)

// both takes the sessions from the test kit and the people from IAM.
type both struct {
	core.Identities
	m *iam.Module
}

func (b both) Authenticate(ctx context.Context, token string, meta core.Meta) (*core.Session, *core.Person, error) {
	s, p, err := b.Identities.Authenticate(ctx, token, meta)
	if err != nil {
		return nil, nil, err
	}
	if x, err := b.m.PersonIn(ctx, p.ID, s.ID); err == nil {
		p = x
	}
	return s, p, nil
}

func (b both) Person(ctx context.Context, id string) (*core.Person, error) {
	if p, err := b.m.Person(ctx, id); err == nil {
		return p, nil
	}
	return b.Identities.Person(ctx, id)
}

func (b both) PersonIn(ctx context.Context, id, session string) (*core.Person, error) {
	if p, err := b.m.PersonIn(ctx, id, session); err == nil {
		return p, nil
	}
	return b.Identities.Person(ctx, id)
}

// world has two projects with a few things in them.
type world struct {
	mu     sync.Mutex
	k      *core.Kernel
	list   []core.Object
	things []core.Object
	owner  map[string]string // project: person who answers for it
	mine   map[string][]string
}

func newWorld(k *core.Kernel) *world {
	project := func(id, name string) core.Object {
		return core.Object{Kind: "project", ID: id, Name: name, Project: id}
	}
	w := &world{k: k, list: []core.Object{project("a", "shop"), project("b", "blog")}, owner: map[string]string{}, mine: map[string][]string{},
		things: []core.Object{{Kind: "database", ID: "db-a", Name: "orders", Project: "a"}, {Kind: "database", ID: "db-b", Name: "posts", Project: "b"},
			{Kind: "secret", ID: "s-a", Name: "KEY_A", Project: "a"}, {Kind: "secret", ID: "s-b", Name: "KEY_B", Project: "b"}}}
	k.Provide("prj.where", w)
	k.Locate("project", func(_ context.Context, _ *core.Person, o core.Object) ([]core.Object, bool) {
		return w.find("project", o.ID)
	})
	for _, kind := range []string{"database", "secret"} {
		k.Locate(kind, func(_ context.Context, _ *core.Person, o core.Object) ([]core.Object, bool) {
			return w.find(kind, o.ID)
		})
		k.Lists(kind, func(context.Context) (out []core.Object) {
			for _, o := range w.things {
				if o.Kind == kind {
					out = append(out, o)
				}
			}
			return out
		})
	}
	k.Works(core.Work{Kind: "project", Read: func(context.Context) error { return nil },
		Of: func(_ context.Context, person string) (out []core.Object, _ error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			for _, p := range w.list {
				if w.owner[p.ID] == person {
					out = append(out, p)
				}
			}
			return out, nil
		},
		Give: func(_ *sql.Tx, from, to string) error {
			w.mu.Lock()
			defer w.mu.Unlock()
			for id, p := range w.owner {
				if p == from {
					w.owner[id] = to
				}
			}
			return nil
		}})
	return w
}

func (w *world) find(kind, id string) ([]core.Object, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, l := range [][]core.Object{w.list, w.things} {
		for _, o := range l {
			if o.Kind == kind && o.ID == id {
				return []core.Object{o}, true
			}
		}
	}
	return nil, false
}

func (w *world) drop(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []core.Object
	for _, o := range w.list {
		if o.ID != id {
			out = append(out, o)
		}
	}
	w.list = out
}

func (w *world) All() []core.Object { w.mu.Lock(); defer w.mu.Unlock(); return w.list }

func (w *world) Folder(project string) string { return "/srv/" + project }

func (w *world) Of(path string) (core.Object, bool) {
	for _, p := range w.All() {
		if strings.HasPrefix(path+"/", w.Folder(p.ID)+"/") {
			return p, true
		}
	}
	return core.Object{}, false
}

func (w *world) Below(string) map[string]core.Object { return nil }

func (w *world) Mine(_ context.Context, _ *sql.Tx, person, _ string) (out []core.Object, _ error) {
	for _, p := range w.list {
		for _, id := range w.mine[person] {
			if p.ID == id {
				out = append(out, p)
			}
		}
	}
	return out, nil
}

// in is a signed-in person of IAM.
func (x *kit) in(id, name string) coretest.Caller {
	return x.Person(core.Person{ID: id, Name: name, State: "active", Account: coretest.Account})
}

func (x *kit) dana() coretest.Caller { return x.in(x.owner, "Dana") }
func (x *kit) kim() coretest.Caller  { return x.in(x.dev, "Kim") }

// add stores one more person with exactly these grants. strong ones have a
// password and an app.
func (x *kit) add(name string, strong bool, grants ...core.Grant) string {
	x.T.Helper()
	id := core.NewID()
	err := x.Tx(context.Background(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO iam_identity (id,login,name,state,account,handle,created_at) VALUES (?,?,?,'active','',?,'now')`, id, strings.ToLower(name), name, iam.NewHandle()); err != nil {
			return err
		}
		if strong {
			if _, err := tx.Exec(`INSERT INTO iam_password (person,hash,changed_at) VALUES (?,'x','now')`, id); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO iam_totp (id,person,name,secret,active,created_at) VALUES (?,?,'App',x'00',1,'now')`, core.NewID(), id); err != nil {
				return err
			}
		}
		for _, g := range grants {
			if g.By == "" {
				g.By = "test"
			}
			if _, err := x.m.iam.Give(tx, id, iam.Right{Grant: g}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		x.T.Fatal(err)
	}
	return id
}

func role(name string, s core.Scope) core.Grant { return core.Grant{Role: name, Scope: s} }

var (
	everything = core.Scope{Kind: core.ScopeEverything}
	shop       = core.Scope{Kind: core.ScopeProject, ID: "a"}
	blog       = core.Scope{Kind: core.ScopeProject, ID: "b"}
)

func (x *kit) forward(d time.Duration) { x.ahead.Add(int64(d)) }

// text reads one value from the records.
func (x *kit) text(q string, args ...any) string {
	x.T.Helper()
	var s sql.NullString
	if err := x.DB().QueryRow(q, args...).Scan(&s); err != nil {
		x.T.Fatal(q, err)
	}
	return s.String
}

// record finds the last audit entry of an action.
func (x *kit) record(action, phase string) string {
	x.T.Helper()
	l, err := x.Audit.Query(context.Background(), `WHERE action = ? AND phase = ? ORDER BY seq DESC LIMIT 1`, action, phase)
	if err != nil {
		x.T.Fatal(err)
	}
	if len(l) == 0 {
		return ""
	}
	return string(l[0].Detail)
}

// notes are the messages of a person.
func (x *kit) notes(id string) string {
	x.T.Helper()
	rows, err := x.Volatile.Read().Query(`SELECT title || ' | ' || body FROM dsk_note WHERE person = ? ORDER BY at`, id)
	if err != nil {
		x.T.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			x.T.Fatal(err)
		}
		out = append(out, s)
	}
	return strings.Join(out, "\n")
}

// hears waits for a message that is made from an event, which takes a moment.
func (x *kit) hears(id, text string) {
	x.T.Helper()
	for end := time.Now().Add(5 * time.Second); !strings.Contains(x.notes(id), text); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			x.T.Errorf("no message %q in %q", text, x.notes(id))
			return
		}
	}
}

// stranger is a browser without a session, on a computer with a tunnel.
type stranger struct{ x *kit }

func (x *kit) nobody() stranger { return stranger{x} }

func (s stranger) Try(action string, in any) (json.RawMessage, error) {
	b, _ := json.Marshal(in)
	res, err := s.x.Kernel.Do(context.Background(), core.Wish{Action: action, Input: b, Meta: core.Meta{IP: netip.MustParseAddr("127.0.0.1"), Host: "localhost", Origin: "http://localhost:7070"}})
	if err != nil {
		return nil, err
	}
	return json.Marshal(res)
}

func (s stranger) Do(action string, in, out any) {
	s.x.T.Helper()
	b, err := s.Try(action, in)
	if err != nil {
		s.x.T.Fatalf("%s: %v", action, err)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			s.x.T.Fatal(err)
		}
	}
}

func (s stranger) Refused(action string, in any, code string) *fault.Fault {
	s.x.T.Helper()
	_, err := s.Try(action, in)
	f := fault.From(err)
	if err == nil || f.Code != code {
		s.x.T.Fatalf("%s: got %v, expected %s", action, err, code)
	}
	return f
}
