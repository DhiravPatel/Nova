package dbs

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/ticket"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

type bed struct {
	testing.TB
	dir  string
	open db.Open
}

func newBed(t testing.TB) *bed {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pub, key, _ := ed25519.GenerateKey(nil)
	issuer := ticket.NewIssuer(key)
	r := ops.New("worker")
	Register(r)
	socks, err := os.MkdirTemp("/tmp", "ndbs")
	if err != nil {
		t.Fatal(err)
	}
	sock := socks + "/s"
	l, err := rpc.Listen(sock, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	srv := &rpc.Server{Allow: rpc.AllowUIDs(uint32(os.Getuid())), Handler: r.Handler(ticket.NewVerifier(pub, "worker", "me"), slog.New(slog.DiscardHandler))}
	go func() { defer close(done); _ = srv.Serve(ctx, l) }()
	t.Cleanup(func() { cancel(); <-done; os.RemoveAll(socks) })
	return &bed{t, dir, func(ctx context.Context, op string, in any) (*rpc.Call, error) {
		p, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		tk, err := issuer.Issue(ticket.Claims{Audience: "worker", Op: op, Account: "me"}, p)
		if err != nil {
			return nil, err
		}
		return rpc.Open(ctx, rpc.Unix(sock), rpc.Request{Op: op, Ticket: tk, Params: p})
	}}
}

func call[Out any](b *bed, op string, in any) (out Out, err error) {
	b.Helper()
	c, err := b.open(context.Background(), op, in)
	if err != nil {
		return out, err
	}
	defer c.Close()
	r, err := c.Result()
	if err != nil {
		return out, err
	}
	return out, json.Unmarshal(r, &out)
}

func good[Out any](b *bed, op string, in any) Out {
	b.Helper()
	out, err := call[Out](b, op, in)
	if err != nil {
		b.Fatalf("%s: %v", op, err)
	}
	return out
}

func bad(b *bed, code, op string, in any) {
	b.Helper()
	_, err := call[json.RawMessage](b, op, in)
	var f *fault.Fault
	if !errors.As(err, &f) || f.Code != code {
		b.Errorf("%s %+v: %v instead of %s", op, in, err, code)
	}
}

func (b *bed) path(n string) safefs.Name { return safefs.Name(filepath.Join(b.dir, n)) }

// make creates a database, and keeps it open if the name of the program is kept.
func (b *bed) make(n string, statements ...string) *sql.DB {
	b.Helper()
	p := string(b.path(n))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		b.Fatal(err)
	}
	d, err := sql.Open("sqlite", p)
	if err != nil {
		b.Fatal(err)
	}
	d.SetMaxOpenConns(1)
	b.Cleanup(func() { d.Close() })
	for _, s := range append(statements, "CREATE TABLE IF NOT EXISTS t(a)", "INSERT INTO t VALUES(1)") {
		if _, err := d.Exec(s); err != nil {
			b.Fatalf("%s: %v", s, err)
		}
	}
	return d
}

func (b *bed) put(n string, content []byte) {
	b.Helper()
	p := string(b.path(n))
	if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, content, 0o600)); err != nil {
		b.Fatal(err)
	}
}

func (b *bed) get(n string) []byte {
	b.Helper()
	x, err := os.ReadFile(string(b.path(n)))
	if err != nil {
		b.Fatal(err)
	}
	return x
}

func (b *bed) names() (l []string) {
	d, _ := os.ReadDir(b.dir)
	for _, e := range d {
		l = append(l, e.Name())
	}
	return l
}

func TestDBS21_T01_Session(t *testing.T) {
	b := newBed(t)
	b.make("a.db").Close()
	a := db.Address{Kind: db.SQLite, File: string(b.path("a.db")), ReadOnly: true}
	r, err := db.Try(context.Background(), b.open, a)
	if err != nil || r.Failure != nil || r.Hello == nil {
		t.Fatalf("%+v, %v", r, err)
	}
	s, err := db.Connect(context.Background(), b.open, a)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if x, err := s.All(context.Background(), db.Query{SQL: "SELECT a FROM t"}); err != nil || len(x.Rows) != 1 {
		t.Errorf("%+v, %v", x, err)
	}
	for _, a := range []db.Address{{Kind: db.Postgres, Host: "127.0.0.1", Port: 5432}, {Kind: db.SQLite, File: a.File, Host: "x"}, {Kind: db.SQLite, File: "a.db"}, {Kind: db.SQLite, File: "/a/../b"}, {Kind: db.SQLite}} {
		if _, err := db.Connect(context.Background(), b.open, a); err == nil {
			t.Errorf("%+v was opened", a)
		}
		if _, err := db.Try(context.Background(), b.open, a); err == nil {
			t.Errorf("%+v was tested", a)
		}
	}
}

func TestDBS21_Look(t *testing.T) {
	b := newBed(t)
	see := func(n string) FileLook {
		t.Helper()
		was := b.names()
		l := good[FileLook](b, OpFileLook, FileIn{b.path(n)})
		if now := b.names(); !slices.Equal(was, now) {
			t.Errorf("%s: looking left %v", n, now)
		}
		return l
	}
	b.make("plain.db").Close()
	l := see("plain.db")
	if l.Journal != "rollback" || l.Pages*l.PageSize != l.Size || l.Pages == 0 || !strings.HasPrefix(l.Version, "3.") || l.Owner == "" || !l.Writable ||
		l.Damaged || l.NotADatabase || l.Busy || l.CompanionsMissing || l.Network || len(l.Companions) != 0 || l.Path != b.path("plain.db") {
		t.Errorf("%+v", l)
	}
	if err := os.Symlink("plain.db", string(b.path("link"))); err != nil {
		t.Fatal(err)
	}
	if l := see("link"); l.Path != b.path("plain.db") {
		t.Errorf("%+v", l)
	}

	// T04: with the application, after it, and copied without the companions
	d := b.make("log.db", "PRAGMA journal_mode=WAL")
	if l := see("log.db"); l.Journal != "wal" || !slices.Equal(l.Companions, []string{"-wal", "-shm"}) || l.CompanionsMissing || l.Damaged {
		t.Errorf("%+v", l)
	}
	b.put("alone.db", b.get("log.db"))
	if l := see("alone.db"); !l.CompanionsMissing {
		t.Errorf("%+v", l)
	}
	b.put("crashed.db", b.get("log.db"))
	b.put("crashed.db-wal", b.get("log.db-wal"))
	if l := see("crashed.db"); l.CompanionsMissing || !slices.Equal(l.Companions, []string{"-wal"}) {
		t.Errorf("%+v", l)
	}
	d.Close()

	// T03
	b.make("big.db", "CREATE TABLE x AS WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 5000) SELECT i FROM n").Close()
	x := b.get("big.db")
	b.put("cut.db", x[:len(x)/2])
	broken := slices.Clone(x)
	copy(broken[100:], strings.Repeat("\xee", 3000))
	b.put("broken.db", broken)
	for _, n := range []string{"cut.db", "broken.db"} {
		if l := see(n); !l.Damaged {
			t.Errorf("%s: %+v", n, l)
		}
	}
	noise := make([]byte, 8192)
	_, _ = rand.Read(noise)
	b.put("secret.db", noise)
	if l := see("secret.db"); !l.NotADatabase || !l.Encrypted {
		t.Errorf("%+v", l)
	}
	b.put("text.db", []byte(strings.Repeat("just a text ", 1024)))
	if l := see("text.db"); !l.NotADatabase || l.Encrypted {
		t.Errorf("%+v", l)
	}
	b.put("empty.db", nil)
	if l := see("empty.db"); l.NotADatabase || l.Damaged {
		t.Errorf("%+v", l)
	}

	// T02
	h := b.make("held.db")
	if _, err := h.Exec("BEGIN EXCLUSIVE"); err != nil {
		t.Fatal(err)
	}
	if l := see("held.db"); !l.Busy || l.Damaged {
		t.Errorf("%+v", l)
	}
	bad(b, "FIL-GONE", OpFileLook, FileIn{b.path("nothing")})
	bad(b, "INVALID", OpFileLook, FileIn{"relative"})
	bad(b, "DBS-21-E2", OpFileCopy, FileTo{b.path("text.db"), b.path("x")})
	bad(b, "DBS-21-E1", OpFileCopy, FileTo{b.path("held.db"), b.path("x")})
	if _, err := os.Stat(string(b.path("x"))); err == nil {
		t.Error("an unfinished copy is left")
	}
	for _, n := range b.names() {
		if strings.HasPrefix(n, safefs.TempPrefix) {
			t.Errorf("%s is left", n)
		}
	}
}

func TestDBS21_CopyAndRescue(t *testing.T) {
	b := newBed(t)
	d := b.make("a.db", "PRAGMA journal_mode=WAL")
	if err := os.Chmod(string(b.path("a.db")), 0o640); err != nil {
		t.Fatal(err)
	}
	m := good[FileMade](b, OpFileCopy, FileTo{b.path("a.db"), b.path("copy.db")})
	i, err := os.Stat(string(b.path("copy.db")))
	if err != nil || m.Path != b.path("copy.db") || m.Size != i.Size() || i.Mode() != 0o640 {
		t.Errorf("%+v, %v, %v", m, i.Mode(), err)
	}
	if c := good[FileCheck](b, OpFileCheck, FileIn{b.path("copy.db")}); !c.OK || c.Lines == nil || len(c.Lines) != 0 {
		t.Errorf("%+v", c)
	}
	if _, err := d.Exec("INSERT INTO t VALUES(2)"); err != nil {
		t.Error(err)
	}

	// Nothing that exists is replaced, and a link leads nowhere.
	b.put("precious", []byte("precious"))
	if err := errors.Join(os.Symlink("precious", string(b.path("link"))), os.Symlink("made", string(b.path("loose")))); err != nil {
		t.Fatal(err)
	}
	b.put("stale.db-wal", []byte("x"))
	for _, op := range []string{OpFileCopy, OpFileRescue} {
		for _, n := range []string{"precious", "link", "loose", "a.db", "stale.db"} {
			bad(b, "FIL-NAME-TAKEN", op, FileTo{b.path("a.db"), b.path(n)})
		}
		bad(b, "FIL-GONE", op, FileTo{b.path("a.db"), b.path("no/folder.db")})
		bad(b, "INVALID", op, FileTo{b.path("a.db"), "../x"})
	}
	if string(b.get("precious")) != "precious" {
		t.Error("a file was changed")
	}
	if _, err := os.Lstat(string(b.path("made"))); err == nil {
		t.Error("a link was followed")
	}

	b.make("big.db", "CREATE TABLE x(a)", "INSERT INTO x WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 5000) SELECT 'row ' || i FROM n").Close()
	x := b.get("big.db")
	copy(x[8*4096:], strings.Repeat("\xee", 4096))
	b.put("big.db", x)
	if c := good[FileCheck](b, OpFileCheck, FileIn{b.path("big.db")}); c.OK || len(c.Lines) == 0 {
		t.Errorf("%+v", c)
	}
	r := good[FileRescued](b, OpFileRescue, FileTo{b.path("big.db"), b.path("saved.db")})
	if len(r.Tables) != 2 || r.Tables[0].Name != "x" || r.Tables[0].Rows < 4000 || r.Tables[0].Rows > 4990 || r.Tables[0].Lost == 0 || r.Tables[1] != (RescuedTable{"t", 1, 0}) || len(r.Left) != 0 {
		t.Errorf("%+v", r)
	}
	if c := good[FileCheck](b, OpFileCheck, FileIn{b.path("saved.db")}); !c.OK {
		t.Errorf("%+v", c)
	}
	if string(b.get("big.db")) != string(x) {
		t.Error("the damaged file was changed")
	}
	for _, n := range b.names() {
		if strings.HasPrefix(n, safefs.TempPrefix) {
			t.Errorf("%s is left", n)
		}
	}
}

func TestDBS21_Find(t *testing.T) {
	b := newBed(t)
	for _, n := range []string{"shop/data/app.sqlite", "shop/store", "shop/Backups/app.sqlite", "shop/app-backup-2024.db", "shop/node_modules/x/x.db", "shop/.git/x.db", "other/x.db", "outside/x.db"} {
		b.make(n).Close()
	}
	b.put("shop/not.db", []byte(strings.Repeat("x", 4096)))
	if err := os.Symlink("../outside", string(b.path("shop/link"))); err != nil {
		t.Fatal(err)
	}
	f := good[Found](b, OpFilesFind, FindIn{[]safefs.Name{b.path("shop"), b.path("other"), b.path("shop/data"), b.path("gone")}})
	var got []string
	for _, x := range f.Files {
		n := strings.TrimPrefix(string(x.Path), b.dir+"/")
		if x.Copy {
			n += " copy"
		}
		got = append(got, n)
	}
	want := []string{"other/x.db", "shop/Backups/app.sqlite copy", "shop/app-backup-2024.db copy", "shop/data/app.sqlite", "shop/store"}
	if !slices.Equal(got, want) || f.Cut {
		t.Errorf("%q, %v", got, f.Cut)
	}
	if f, err := find(context.Background(), FindIn{[]safefs.Name{b.path("shop")}}, time.Nanosecond); err != nil || !f.Cut {
		t.Errorf("%+v, %v", f, err)
	}
	bad(b, "INVALID", OpFilesFind, FindIn{})
	bad(b, "INVALID", OpFilesFind, FindIn{[]safefs.Name{"shop"}})
}
