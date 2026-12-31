// Package dbtest gives tests private database servers. They live in a folder
// of their own below /tmp, listen only on a free port of 127.0.0.1 and never
// touch a server that already runs on the computer.
//
// Each test binary starts at most one server of a kind; each test gets a new
// database in it. A small guard process holds the server and ends it together
// with the test binary, however that one ends.
package dbtest

import (
	"context"
	"database/sql"
	"net"
	"os"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Postgres is a new, empty database on a private PostgreSQL. The account may
// do everything. Further things of the server: see Stranger and Authority.
func Postgres(t testing.TB) db.Address { t.Helper(); return postgres.database(t) }

// MySQL is the same on a private MySQL or MariaDB.
func MySQL(t testing.TB) db.Address { t.Helper(); return mysql.database(t) }

// SQLite is a new, empty database file.
func SQLite(t testing.TB) db.Address {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := db.Address{Kind: db.SQLite, File: filepath.Join(dir, "test.sqlite")}
	d, err := sql.Open("sqlite", a.File)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	// Without a first change the file would stay empty.
	if _, err := d.Exec("CREATE TABLE x(a); DROP TABLE x"); err != nil {
		t.Fatal(err)
	}
	return a
}

// Part answers databases.session and databases.test on a socket inside this
// process, like the part `nova data`. test may be nil.
func Part(t testing.TB, open db.Opener, test func(context.Context, db.Address) db.Test) db.Open {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "nvdb-s-")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "s")
	l, err := net.Listen("unix", path)
	if err != nil {
		os.RemoveAll(dir)
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	srv := &rpc.Server{Allow: func(rpc.Peer) bool { return true }, Handler: func(ctx context.Context, _ rpc.Peer, r rpc.Request, s *rpc.Stream) (any, error) {
		var a db.Address
		if err := ops.Decode(r.Params, &a); err != nil {
			return nil, err
		}
		switch {
		case r.Op == db.OpSession:
			return nil, db.ServeSession(ctx, open, a, s)
		case r.Op == db.OpTest && test != nil:
			return test(ctx, a), nil
		}
		return nil, fault.NotFound()
	}}
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(ctx, l) }()
	t.Cleanup(func() { cancel(); <-done; os.RemoveAll(dir) })
	return db.Through(rpc.Unix(path))
}

// Run opens a session as Core would, and closes it with the test.
func Run(t testing.TB, open db.Opener, a db.Address) *db.Session {
	t.Helper()
	s, err := db.Connect(context.Background(), Part(t, open, nil), a)
	if err != nil {
		t.Fatalf("no session: %v", err)
	}
	t.Cleanup(s.Close)
	return s
}
