package dbtest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/db"
)

func TestServers(t *testing.T) {
	for _, c := range []struct {
		name string
		s    *server
		get  func(testing.TB) db.Address
	}{{"postgres", postgres, Postgres}, {"mysql", mysql, MySQL}} {
		t.Run(c.name, func(t *testing.T) {
			a, b := c.get(t), c.get(t)
			if a.Database == b.Database || a.Port != b.Port || a.Port == 5432 || a.Port == 3306 {
				t.Fatal(a.Database, b.Database, a.Port, b.Port)
			}
			if !strings.HasPrefix(c.s.dir, "/tmp/nvdb-") || !strings.Contains(Authority(t, a), "CERTIFICATE") {
				t.Fatal(c.s.dir)
			}
			if err := c.s.exec(context.Background(), c.s, "CREATE DATABASE "+a.Database); err == nil {
				t.Fatal("the database was not there")
			}
			// The statistics are really gathered: the condition refuses zero.
			if a.Kind == db.MySQL && !strings.HasSuffix(c.s.program, "mariadbd") {
				for i, x := range []string{"metadata_locks", "events_statements_summary_by_digest"} {
					if err := c.s.exec(context.Background(), c.s, fmt.Sprintf("CREATE TABLE %s.x%d (n INT CHECK (n > 0)) AS SELECT COUNT(*) AS n FROM performance_schema.%s", a.Database, i, x)); err != nil {
						t.Fatal(x, err)
					}
				}
			}
			t.Log(c.s.program)
		})
	}
}

func TestSQLiteAndPart(t *testing.T) {
	a := SQLite(t)
	if b, err := os.ReadFile(a.File); err != nil || !strings.HasPrefix(string(b), "SQLite format 3\x00") {
		t.Fatal(len(b), err)
	}
	refuse := func(context.Context, db.Address) (db.Engine, error) {
		return nil, &db.Failure{Class: db.FailPassword}
	}
	open := Part(t, refuse, func(context.Context, db.Address) db.Test { return db.Test{HostKey: "x"} })
	if _, err := db.Connect(context.Background(), open, a); !db.Is(err, db.FailPassword) {
		t.Fatal(err)
	}
	if r, err := db.Try(context.Background(), open, a); err != nil || r.HostKey != "x" {
		t.Fatal(r, errors.Unwrap(err))
	}
}
