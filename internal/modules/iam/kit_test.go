package iam

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/modules/iam/iamtest"
	"github.com/nova-desktop/nova/internal/rpc"
)

const (
	secretWord = "river candle orbit 77"
	origin     = "http://localhost:8443"
)

// Actions that only exist here, one for each class that matters.
type objectIn struct {
	Name string `json:"name"`
}

func (o objectIn) Object() core.Object { return core.Object{Kind: "thing", ID: o.Name, Name: o.Name} }

// Tests make hundreds of hashes. They use small ones, except where the cost
// itself is checked.
var realPassword, realRecovery = passwordParams, recoveryParams

func init() {
	passwordParams, recoveryParams, tokenParams = params{1 << 10, 1, 1}, params{1 << 10, 1, 1}, params{1 << 10, 1, 1}
}

func realHashes(t testing.TB) {
	small := passwordParams
	passwordParams = realPassword
	t.Cleanup(func() { passwordParams = small })
}

type kit struct {
	*coretest.Kit
	t    testing.TB
	m    *Module
	wall atomic.Int64 // steps of the clock that people can set
	mono atomic.Int64 // passing time on the one that nobody can set
	runs atomic.Int64 // of the critical action
}

func newKit(t testing.TB) *kit { return newKitIn(t, t.TempDir()) }

func newKitIn(t testing.TB, dir string) *kit { return newKitWith(t, dir, nil) }

func newKitWith(t testing.TB, dir string, more func(*core.Kernel)) *kit {
	t.Helper()
	x := &kit{t: t}
	x.Kit = coretest.NewIn(t, dir, func(k *core.Kernel) (err error) {
		if x.m, err = register(k); err != nil {
			return err
		}
		start := time.Now()
		x.m.now = func() time.Time { return time.Now().Add(time.Duration(x.wall.Load())) }
		x.m.tick = func() time.Duration { return time.Since(start) + time.Duration(x.mono.Load()) }
		run := func(*core.Ctx, objectIn) (struct{}, error) { x.runs.Add(1); return struct{}{}, nil }
		for name, risk := range map[string]core.Risk{"tst.change": core.Change, "tst.destroy": core.Destroy, "tst.other": core.Destroy, "tst.critical": core.Critical, "tst.critical2": core.Critical} {
			core.Handle(k, core.Action{Name: name, Feature: "IAM-05", Permission: core.SignedIn, Risk: risk, Fresh: core.Yes}, run)
		}
		if more != nil {
			more(k)
		}
		return nil
	})
	return x
}

// stream opens a stream as the Front Door does.
func (x *kit) stream(w core.Wish) *rpc.Call {
	x.t.Helper()
	dir, err := os.MkdirTemp("/tmp", "nc")
	if err != nil {
		x.t.Fatal(err)
	}
	l, err := rpc.Listen(filepath.Join(dir, "s"), 0o600)
	if err != nil {
		x.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	me := uint32(os.Getuid())
	srv, done := &rpc.Server{Allow: rpc.AllowUIDs(me), Handler: x.Handler(me)}, make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(ctx, l) }()
	b, _ := json.Marshal(w)
	call, err := rpc.Open(ctx, rpc.Unix(filepath.Join(dir, "s")), rpc.Request{Op: core.OpStream, Params: b})
	if err != nil {
		x.t.Fatal(err)
	}
	x.t.Cleanup(func() { call.Close(); cancel(); <-done; os.RemoveAll(dir) })
	return call
}

// pass lets time go by on both clocks.
func (x *kit) pass(d time.Duration) { x.wall.Add(int64(d)); x.mono.Add(int64(d)) }

// set moves only the clock of the system.
func (x *kit) set(d time.Duration) { x.wall.Add(int64(d)) }

// person stores somebody with a password. The first one is the Owner.
func (x *kit) person(login, role string) string {
	x.t.Helper()
	h, err := x.m.hash.make(context.Background(), secretWord)
	if err != nil {
		x.t.Fatal(err)
	}
	id := ""
	err = x.m.k.Tx(context.Background(), func(tx *sql.Tx) (err error) {
		until := time.Time{}
		if role == "Guest" {
			until = time.Now().Add(time.Hour)
		}
		id, err = x.m.storeOwner(tx, NewOwner{Name: strings.ToUpper(login[:1]) + login[1:], Login: login, Handle: NewHandle(), Account: login, Hash: h,
			Grants: []Right{{Grant: core.Grant{Role: role, Scope: core.Scope{Kind: core.ScopeEverything}, Until: until, By: "test"}}}})
		return err
	})
	if err != nil {
		x.t.Fatal(err)
	}
	// Only the tests of the lock screen want it.
	if _, err := x.m.k.Settings.Set(context.Background(), id, id, lockAfter, 0); err != nil {
		x.t.Fatal(err)
	}
	return id
}

func (x *kit) exec(q string, args ...any) error {
	_, err := x.m.k.Records.Exec(context.Background(), q, args...)
	return err
}

func (x *kit) one(q string, args ...any) (s string) {
	x.t.Helper()
	if err := x.m.k.DB().QueryRow(q, args...).Scan(&s); err != nil {
		x.t.Fatalf("%s: %v", q, err)
	}
	return s
}

func (x *kit) password(b *iamtest.Browser, login string) SignInOut {
	x.t.Helper()
	var out SignInOut
	b.Do(x.t, "iam.password.sign-in", PasswordIn{Login: login, Password: secretWord}, &out)
	return out
}

func (x *kit) confirmPassword(b *iamtest.Browser, action string) {
	x.t.Helper()
	b.Do(x.t, "iam.confirm", ConfirmIn{Action: action, Password: secretWord}, nil)
}

// app sets up an authenticator app and returns its secret. The code that was
// used for it is burnt, so time goes on by a minute.
func (x *kit) app(b *iamtest.Browser, confirm func(action string)) string {
	x.t.Helper()
	confirm("iam.app.begin")
	var s AppSetup
	b.Do(x.t, "iam.app.begin", nameIn{"Phone"}, &s)
	b.Do(x.t, "iam.app.finish", appDone{s.ID, iamtest.Code(x.t, s.Secret, x.m.now())}, nil)
	x.pass(time.Minute)
	return s.Secret
}

// key registers a passkey for the signed-in person.
func (x *kit) key(b *iamtest.Browser, confirm func(action string)) *iamtest.Device {
	x.t.Helper()
	confirm("iam.passkey.begin")
	var o struct {
		Flow    string
		Passkey json.RawMessage
	}
	b.Do(x.t, "iam.passkey.begin", nil, &o)
	d, raw := iamtest.Create(x.t, o.Passkey, b.Meta.Origin)
	b.Do(x.t, "iam.passkey.finish", keyDone{Flow: o.Flow, Name: "Laptop", Passkey: raw}, nil)
	return d
}

func (x *kit) challenge(b *iamtest.Browser) json.RawMessage {
	x.t.Helper()
	var o json.RawMessage
	b.Do(x.t, "iam.passkey.challenge", nil, &o)
	return o
}

func (x *kit) byKey(b *iamtest.Browser, d *iamtest.Device) {
	x.t.Helper()
	b.Do(x.t, "iam.passkey.sign-in", PasskeyIn{Passkey: d.Sign(x.t, x.challenge(b), b.Meta.Origin)}, nil)
}

func (x *kit) confirmKey(b *iamtest.Browser, d *iamtest.Device, action string) {
	x.t.Helper()
	var o struct{ Passkey json.RawMessage }
	b.Do(x.t, "iam.confirm.options", ConfirmOptionsIn{action}, &o)
	b.Do(x.t, "iam.confirm", ConfirmIn{Action: action, Passkey: d.Sign(x.t, o.Passkey, b.Meta.Origin)}, nil)
}

// ready is a kit with an Owner "dana" who has a passkey and is signed in.
func ready(t testing.TB) (x *kit, b *iamtest.Browser, d *iamtest.Device) {
	t.Helper()
	x = newKit(t)
	x.person("dana", "Owner")
	b = iamtest.Tunnel(x.Kernel)
	x.password(b, "dana")
	d = x.key(b, func(a string) { x.confirmPassword(b, a) })
	return x, b, d
}
