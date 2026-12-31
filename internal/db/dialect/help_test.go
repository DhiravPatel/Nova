package dialect

import (
	"context"
	"testing"

	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/dbtest"
	"github.com/nova-desktop/nova/internal/db/lite"
	"github.com/nova-desktop/nova/internal/db/wire"
)

type place struct {
	t    testing.TB
	a    db.Address
	s    *db.Session
	d    *lang
	open db.Opener
}

func (p place) run(sql string, args ...db.Cell) db.Result {
	p.t.Helper()
	r, err := p.s.All(context.Background(), db.Query{SQL: sql, Args: args, TimeoutMs: 30_000})
	if err != nil {
		p.t.Fatalf("%s: %v", sql, err)
	}
	return r
}

func (p place) table(name string) Table {
	p.t.Helper()
	n := Name{Name: name}
	switch {
	case p.d.pg():
		n.Schema = "public"
	case p.d.my():
		n.Schema = p.s.Hello.Database
	}
	t, err := p.d.Table(context.Background(), p.s, n)
	if err != nil {
		p.t.Fatalf("table %s: %v", name, err)
	}
	return t
}

func (p place) perform(t *Table, n Name, l ...Edit) []Step {
	p.t.Helper()
	steps, err := p.d.Edits(t, n, l)
	if err != nil {
		p.t.Fatalf("plan: %v", err)
	}
	if i, err := Perform(context.Background(), p.s, steps, nil); err != nil {
		p.t.Fatalf("step %d: %v\n%+v", i, err, steps)
	}
	return steps
}

func enter(t testing.TB, open db.Opener, a db.Address) place {
	t.Helper()
	s := dbtest.Run(t, open, a)
	x, err := For(s.Hello)
	if err != nil {
		t.Fatal(err)
	}
	return place{t, a, s, x.(*lang), open}
}

// everywhere runs a test on every database that this computer has.
func everywhere(t *testing.T, f func(p place)) {
	t.Parallel()
	each(t, f)
}

func each(t *testing.T, f func(p place)) {
	t.Run("postgresql", func(t *testing.T) { t.Parallel(); f(enter(t, wire.Open, dbtest.Postgres(t))) })
	t.Run("mysql", func(t *testing.T) { t.Parallel(); f(enter(t, wire.Open, dbtest.MySQL(t))) })
	t.Run("sqlite", func(t *testing.T) { t.Parallel(); f(enter(t, lite.Open, dbtest.SQLite(t))) })
}

func str(s string) db.Cell { return db.String(s) }
