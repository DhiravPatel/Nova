package prm

import (
	"database/sql"
	"io/fs"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nova-desktop/nova/internal/accounts"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/iam"
	"github.com/nova-desktop/nova/internal/ops"
)

const passwd = `root:x:0:0:root:/root:/bin/bash
daemon:x:1:1::/usr/sbin:/usr/sbin/nologin
toor:x:0:0::/root:/bin/bash
nova-core:x:1500:1500::/var/lib/nova:/bin/bash
robin:x:1000:1000:Robin,,,:/home/robin:/bin/bash
kim:x:1001:1001::/home/kim:/bin/bash
builder:x:1002:1002::/home/builder:/usr/sbin/nologin
shadowed:x:1003:1003::/home/a:/bin/bash
twin:x:1003:1003::/home/b:/bin/bash
nobody:x:65534:65534::/:/bin/bash
tester:x:1004:1004::/home/tester:/bin/bash
`

type kit struct {
	*coretest.Kit
	m          *Module
	ahead      atomic.Int64 // how far the clock of the module is set forward
	world      *world
	mu         sync.Mutex // fs, and what the helper was asked for
	fs         fstest.MapFS
	owner, dev string // ids of Dana and Kim
}

func newKit(t *testing.T) *kit {
	t.Helper()
	x := &kit{fs: fstest.MapFS{
		"etc/passwd": {Data: []byte(passwd)},
		"etc/group":  {Data: []byte("sudo:x:27:robin\ndocker:x:110:\nusers:x:100:kim,robin\n")},
		"etc/shells": {Data: []byte("/bin/sh\n/bin/bash\n/usr/sbin/nologin\n")},
	}}
	x.Kit = coretest.New(t, func(k *core.Kernel) error {
		// The sessions come from the test kit; whoever IAM knows has the rights
		// that IAM has stored.
		base := k.IDs
		err := iam.Register(k)
		m, _ := core.Use[*iam.Module](k, "iam")
		k.IDs = both{base, m}
		x.world = newWorld(k)
		return err
	}, dsk.Register, func(k *core.Kernel) (err error) {
		x.m, err = register(k, accounts.Reader{FS: guarded{x}})
		if err == nil {
			x.m.now = func() time.Time { return time.Now().Add(time.Duration(x.ahead.Load())) }
		}
		return err
	})
	ops.Handle(x.Helper, core.OpStartWorker, func(_ *ops.Call, in core.StartWorker) (Started, error) {
		if in.Account == "tester" {
			return Started{FullControl: []string{"sudo-without-password"}}, nil
		}
		return Started{FullControl: []string{}}, nil
	})
	m, _ := core.Use[*iam.Module](x.Kernel, "iam")
	err := x.Tx(t.Context(), func(tx *sql.Tx) (err error) {
		if x.owner, err = m.StoreOwner(tx, iam.NewOwner{Name: "Dana", Login: "dana", Handle: iam.NewHandle(), Account: "robin", Hash: "x", Secret: make([]byte, 20)}); err != nil {
			return err
		}
		x.dev = core.NewID()
		if _, err = tx.Exec(`INSERT INTO iam_identity (id,login,name,state,account,handle,created_at) VALUES (?,'kim','Kim','active','',?,'now')`, x.dev, iam.NewHandle()); err != nil {
			return err
		}
		_, err = m.Give(tx, x.dev, iam.Right{Grant: core.Grant{Role: "Developer", Scope: core.Scope{Kind: core.ScopeEverything}, By: "test"}})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return x
}

func TestPRM02_T01_OnlyAccountsForPeople(t *testing.T) {
	x := newKit(t)
	var list []Account
	x.As("Administrator").Do("prm.accounts.list", struct{}{}, "", &list)
	var names []string
	for _, a := range list {
		names = append(names, a.Name)
	}
	if !slices.Equal(names, []string{"robin", "kim", "tester"}) {
		t.Fatal(names)
	}
	if !slices.Equal(list[0].FullControl, []string{"group:sudo"}) || len(list[1].FullControl) != 0 || list[0].UsedBy != "Dana" {
		t.Fatalf("%+v", list)
	}
	// T08
	x.As("Developer").Refused("prm.accounts.list", struct{}{}, "", "NO-PERMISSION")
	x.As("Developer").Confirmed().Refused("prm.account.link", LinkIn{x.dev, "Kim", "kim"}, "Kim", "NO-PERMISSION")
}

func TestPRM02_Link(t *testing.T) {
	x := newKit(t)
	admin := x.As("Administrator")
	link := func(person, name, account, code string) *fault.Fault {
		t.Helper()
		return admin.Confirmed().Refused("prm.account.link", LinkIn{person, name, account}, name, code)
	}
	// T03 and T07: root, services and names that are no accounts.
	for _, a := range []string{"root", "toor", "daemon", "nova-core", "shadowed", "nobody"} {
		link(x.dev, "Kim", a, "PRM-02-E2")
	}
	for _, a := range []string{"", "builder", "missing", "kim; id", "../kim", "kim\n"} {
		link(x.dev, "Kim", a, "INVALID")
	}
	// T04: with the name of the person who has it, before the rights are judged.
	x.fs["etc/group"].Data = nil
	if f := link(x.dev, "Kim", "robin", "PRM-02-E3"); f.Message != "Dana already uses this account." {
		t.Fatal(f.Message)
	}
	// T02: only the helper saw that this account becomes root without a password.
	link(x.dev, "Kim", "tester", "PRM-02-E1")
	// A name that does not belong to the person means that the picture is old.
	link(x.dev, "Dana", "kim", "NOT-FOUND")
	var out LinkOut
	admin.Confirmed().Do("prm.account.link", LinkIn{x.dev, "Kim", "kim"}, "Kim", &out)
	if out.Account != "kim" || out.Previous != "" {
		t.Fatalf("%+v", out)
	}
	// An Owner may have full control, and the mark stays on the card.
	admin.Confirmed().Do("prm.account.link", LinkIn{x.owner, "Dana", "tester"}, "Dana", &out)
	if out.Previous != "robin" || !slices.Equal(out.FullControl, []string{"sudo-without-password"}) {
		t.Fatalf("%+v", out)
	}
	var people []iam.PersonInfo
	admin.Do("prm.people.list", struct{}{}, "", &people)
	if len(people) != 2 || people[0].Name != "Dana" || !slices.Equal(people[0].FullControl, []string{"sudo-without-password"}) {
		t.Fatalf("%+v", people)
	}
	// T10: the way back.
	admin.Confirmed().Do("prm.account.link", LinkIn{x.owner, "Dana", "robin"}, "Dana", &out)
	if out.Previous != "tester" {
		t.Fatalf("%+v", out)
	}
}

func TestPRM02_TwoLinksAtOnce(t *testing.T) {
	x := newKit(t)
	admin := x.As("Administrator").Confirmed()
	var won atomic.Int32
	var wg sync.WaitGroup
	for range 4 {
		for id, name := range map[string]string{x.dev: "Kim", x.owner: "Dana"} {
			wg.Go(func() {
				if _, err := admin.Try("prm.account.link", LinkIn{id, name, "kim"}, name); err == nil {
					won.Add(1)
				}
			})
		}
	}
	wg.Wait()
	var n int
	if err := x.DB().QueryRow(`SELECT count(*) FROM iam_identity WHERE account = 'kim'`).Scan(&n); err != nil || n != 1 || won.Load() == 0 {
		t.Fatal(n, won.Load(), err)
	}
}

// guarded gives out copies of the files, because the helper of the tests
// writes them in another goroutine.
type guarded struct{ x *kit }

func (g guarded) Open(name string) (fs.File, error) {
	g.x.mu.Lock()
	defer g.x.mu.Unlock()
	if f := g.x.fs[name]; f != nil {
		c := *f
		c.Data = slices.Clone(f.Data)
		return fstest.MapFS{name: &c}.Open(name)
	}
	return g.x.fs.Open(name)
}
