// Package coretest gives module tests a real kernel with temporary records
// and callers with any role. The other parts can be replaced by registries
// that run in the same process behind real sockets and real tickets.
package coretest

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/ticket"
)

// Account is the Linux account of all test people.
const Account = "tester"

type Kit struct {
	*core.Kernel
	T      testing.TB
	Worker *ops.Registry
	Helper *ops.Registry
	Broker *ops.Registry
	ids    *identities
	secrets
}

type identities struct {
	mu     sync.Mutex
	people map[string]*core.Person
	fresh  map[string]bool
	ended  map[string]bool
}

func (i *identities) Authenticate(_ context.Context, token string, _ core.Meta) (*core.Session, *core.Person, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	p, ok := i.people[token]
	if !ok || i.ended[token] {
		return nil, nil, fault.SignedOut()
	}
	s := &core.Session{ID: "session-" + token, PersonID: p.ID}
	if i.fresh[token] {
		s.ConfirmedUntil = time.Now().Add(5 * time.Minute)
	}
	return s, p, nil
}

func (i *identities) Person(_ context.Context, id string) (*core.Person, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if p, ok := i.people[id]; ok {
		return p, nil
	}
	return nil, fault.NotFound()
}

func (i *identities) UseConfirmation(_ context.Context, session string) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	delete(i.fresh, session[len("session-"):])
	return nil
}

// New starts a kernel with the given modules. Fill k.Worker, k.Helper and
// k.Broker with operations before the first call.
func New(t testing.TB, modules ...func(*core.Kernel) error) *Kit {
	t.Helper()
	return NewIn(t, t.TempDir(), modules...)
}

// NewIn uses a given folder, for tests of a restart.
func NewIn(t testing.TB, dir string, modules ...func(*core.Kernel) error) *Kit {
	t.Helper()
	core.SetTesting()
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	socks, err := os.MkdirTemp("/tmp", "nk") // socket paths have to be short
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	// Kept for the search for secrets, see secrets.go.
	said := &output{}
	log := slog.New(slog.NewTextHandler(said, &slog.HandlerOptions{Level: slog.LevelDebug}))
	var wg sync.WaitGroup
	part := func(name, account string) (*ops.Registry, rpc.Dialer) {
		r := ops.New(name)
		p := filepath.Join(socks, name)
		l, err := rpc.Listen(p, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		srv := &rpc.Server{Allow: rpc.AllowUIDs(uint32(os.Getuid())), Handler: r.Handler(ticket.NewVerifier(pub, name, account), log), Log: log}
		wg.Go(func() { _ = srv.Serve(ctx, l) })
		return r, rpc.Unix(p)
	}
	worker, wd := part("worker", Account)
	helper, hd := part("helper", "")
	broker, bd := part("broker", "")
	k, err := core.New(ctx, core.Options{Dirs: paths.Dev(dir), Log: log, Version: "0.0.0-test", Key: key,
		Dials: core.Dials{Worker: func(string) rpc.Dialer { return wd }, Helper: hd, Broker: bd}})
	if err != nil {
		t.Fatal(err)
	}
	ids := &identities{people: map[string]*core.Person{}, fresh: map[string]bool{}, ended: map[string]bool{}}
	k.IDs = ids
	t.Cleanup(func() { _ = k.Close(); cancel(); wg.Wait(); os.RemoveAll(socks) })
	for _, m := range modules {
		if err := m(k); err != nil {
			t.Fatal(err)
		}
	}
	if k.IDs == nil {
		k.IDs = ids
	}
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}
	return &Kit{Kernel: k, T: t, Worker: worker, Helper: helper, Broker: broker, ids: ids, secrets: secrets{said: said}}
}

// Caller is a person with a session.
type Caller struct {
	kit   *Kit
	token string
}

// As returns a caller with one built-in role. The same role is the same
// person.
func (k *Kit) As(role string) Caller {
	k.ids.mu.Lock()
	defer k.ids.mu.Unlock()
	if _, ok := k.ids.people[role]; !ok {
		k.ids.people[role] = &core.Person{ID: role, Name: role, Account: Account, State: "active", Roles: []string{role}}
	}
	return Caller{k, role}
}

// Person returns a caller with exactly these properties, for tests of grants
// (PRM-05). Calling it again with the same ID changes the person at once.
func (k *Kit) Person(p core.Person) Caller {
	if p.State == "" {
		p.State = "active"
	}
	k.ids.mu.Lock()
	k.ids.people[p.ID] = &p
	k.ids.mu.Unlock()
	k.Recheck(context.Background(), p.ID)
	return Caller{k, p.ID}
}

// Confirmed gives the caller a fresh identity check.
func (c Caller) Confirmed() Caller {
	c.kit.ids.mu.Lock()
	defer c.kit.ids.mu.Unlock()
	c.kit.ids.fresh[c.token] = true
	return c
}

// SetRole changes the rights of the person, as an administrator would.
func (c Caller) SetRole(role string) {
	c.kit.ids.mu.Lock()
	p := *c.kit.ids.people[c.token]
	p.Roles = []string{role}
	c.kit.ids.people[c.token] = &p
	c.kit.ids.mu.Unlock()
	c.kit.Recheck(context.Background(), c.token)
}

// SignOut ends the session.
func (c Caller) SignOut() {
	c.kit.ids.mu.Lock()
	c.kit.ids.ended[c.token] = true
	c.kit.ids.mu.Unlock()
	c.kit.EndSession("session-" + c.token)
}

func (c Caller) wish(action string, in any, confirm string) core.Wish {
	b, err := json.Marshal(in)
	if err != nil {
		c.kit.T.Fatal(err)
	}
	return core.Wish{Token: c.token, Action: action, Input: b, Confirm: core.Confirm{Object: confirm}, Meta: core.Meta{IP: netip.MustParseAddr("127.0.0.1")}}
}

// Try sends a wish; confirm is the name typed or confirmed, or "".
func (c Caller) Try(action string, in any, confirm string) (json.RawMessage, error) {
	res, err := c.kit.Do(context.Background(), c.wish(action, in, confirm))
	if err != nil {
		c.kit.fault(action, err)
		return nil, err
	}
	return json.Marshal(res)
}

// Do sends a wish that must succeed and reads the answer into out.
func (c Caller) Do(action string, in any, confirm string, out any) {
	c.kit.T.Helper()
	b, err := c.Try(action, in, confirm)
	if err != nil {
		c.kit.T.Fatalf("%s: %v", action, err)
	}
	if n := nulls(b); len(n) > 0 {
		c.kit.T.Errorf("%s answers null at %s: an empty list has to be [], and what is absent has to be left out; the interface relies on it", action, strings.Join(n, ", "))
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			c.kit.T.Fatal(err)
		}
	}
}

// Refused sends a wish that must be refused with a code.
func (c Caller) Refused(action string, in any, confirm, code string) *fault.Fault {
	c.kit.T.Helper()
	_, err := c.Try(action, in, confirm)
	if err == nil {
		c.kit.T.Fatalf("%s was carried out, expected %s", action, code)
	}
	f := fault.From(err)
	if f.Code != code {
		c.kit.T.Fatalf("%s: got %v, expected %s", action, f, code)
	}
	return f
}

// Stream opens a stream over a real socket. It ends with the test.
func (c Caller) Stream(action string, in any) *rpc.Call {
	c.kit.T.Helper()
	return c.stream(action, in, nil)
}

// StreamAfter continues a stream behind the last number that was seen.
func (c Caller) StreamAfter(action string, in any, after int64) *rpc.Call {
	c.kit.T.Helper()
	return c.stream(action, in, &after)
}

func (c Caller) stream(action string, in any, after *int64) *rpc.Call {
	c.kit.T.Helper()
	dir, err := os.MkdirTemp("/tmp", "nc")
	if err != nil {
		c.kit.T.Fatal(err)
	}
	p := filepath.Join(dir, "s")
	l, err := rpc.Listen(p, 0o600)
	if err != nil {
		c.kit.T.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	srv := &rpc.Server{Allow: rpc.AllowUIDs(uint32(os.Getuid())), Handler: c.kit.Handler(uint32(os.Getuid()))}
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(ctx, l) }()
	w := c.wish(action, in, "")
	w.After = after
	b, _ := json.Marshal(w)
	call, err := rpc.Open(ctx, rpc.Unix(p), rpc.Request{Op: core.OpStream, Params: b})
	if err != nil {
		c.kit.T.Fatal(err)
	}
	c.kit.T.Cleanup(func() { call.Close(); cancel(); <-done; os.RemoveAll(dir) })
	return call
}

// WaitJob waits until a job is over.
func (k *Kit) WaitJob(id string) core.JobInfo {
	k.T.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if i, err := k.Jobs.Get(context.Background(), id); err == nil && i.EndedAt != "" {
			return i
		}
	}
	k.T.Fatal("job did not end")
	return core.JobInfo{}
}

// meant are places where null says something or is the content of somebody else:
// no value before a change, no default, a saved layout, the input of an action,
// the signed list of versions as it was published, a value of a database.
var meant = regexp.MustCompile(`^\.(before|layout|offer)\b|\.default$|\.input\b|\.rows\[\](\[\]|\.[^.]+)$|\.(next|prev)\[\]$|\.(key|old|new|now|values)\.[^.]+$`)

// nulls finds the places of an answer that are null, each kind of place once.
func nulls(raw []byte) (out []string) {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	var walk func(at string, v any)
	walk = func(at string, v any) {
		switch v := v.(type) {
		case nil:
			if at != "" && !meant.MatchString(at) && !slices.Contains(out, at) { // an action without an answer is null as a whole
				out = append(out, at)
			}
		case map[string]any:
			for k, x := range v {
				walk(at+"."+k, x)
			}
		case []any:
			for _, x := range v {
				walk(at+"[]", x)
			}
		}
	}
	walk("", v)
	slices.Sort(out)
	return out
}
