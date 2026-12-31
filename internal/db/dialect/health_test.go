package dialect

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/db"
)

// another is a second connection with the same account.
func (p place) another() place { return enter(p.t, p.open, p.a) }

func (p place) number() int64 {
	q := "SELECT pg_backend_pid()"
	if p.d.my() {
		q = "SELECT CONNECTION_ID()"
	}
	return number(p.run(q).Rows[0][0].Text)
}

func (p place) begin() {
	p.t.Helper()
	if err := p.s.Begin(context.Background(), db.Begin{}); err != nil {
		p.t.Fatal(err)
	}
}

// One holds a row, a second waits for it, a third waits for the second.
func TestDBS14_BlockedChain(t *testing.T) {
	servers(t, func(p place) {
		t, ctx := p.t, context.Background()
		p.run("CREATE TABLE seats (id INT PRIMARY KEY, n INT)")
		p.run("INSERT INTO seats VALUES (1, 1), (2, 2)")
		one, two, three := p.another(), p.another(), p.another()
		ids := []int64{one.number(), two.number(), three.number()}
		one.begin()
		one.run("UPDATE seats SET n = 5 WHERE id = 1")
		over := make(chan error, 2)
		wait := func(x place, sql string) {
			go func() {
				_, err := x.s.All(ctx, db.Query{SQL: sql, TimeoutMs: 30_000})
				over <- err
			}()
		}
		find := func(ready func(l map[int64]Activity) bool) map[int64]Activity {
			t.Helper()
			var m map[int64]Activity
			for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(150 * time.Millisecond) {
				l, err := p.d.Activity(ctx, p.s)
				if err != nil {
					t.Fatal(err)
				}
				m = map[int64]Activity{}
				for _, a := range l {
					if a.BlockedBy == nil {
						t.Fatal("null instead of an empty list")
					}
					m[a.ID] = a
				}
				if ready(m) {
					return m
				}
			}
			select {
			case err := <-over:
				t.Error("a statement is over: ", err)
			default:
			}
			t.Fatalf("not seen: %+v %+v %+v", m[ids[0]], m[ids[1]], m[ids[2]])
			return nil
		}
		// The second needs the whole table, so that later ones queue behind.
		if p.d.maria() {
			mariaChain(p, one, two, three, ids, wait, find)
			for range 2 {
				if err := <-over; err != nil {
					t.Error(err)
				}
			}
			return
		}
		wait(two, "ALTER TABLE seats ADD COLUMN m INT")
		find(func(m map[int64]Activity) bool { return slices.Equal(m[ids[1]].BlockedBy, ids[:1]) })
		wait(three, "SELECT * FROM seats WHERE id = 2")
		m := find(func(m map[int64]Activity) bool {
			return slices.Contains(m[ids[2]].BlockedBy, ids[1]) && len(m[ids[1]].BlockedBy) > 0 && m[ids[0]].State == "open"
		})
		a, b, c := m[ids[0]], m[ids[1]], m[ids[2]]
		if a.State != "open" || a.OpenMs <= 0 || len(a.BlockedBy) != 0 || a.User != p.a.User || a.Database != p.a.Database || a.Address != "127.0.0.1" || a.Port == 0 {
			t.Errorf("%+v", a)
		}
		if b.State != "running" || b.Kind != "alter" || !strings.HasSuffix(b.WaitsFor, ".seats") || !strings.Contains(b.Text, "ADD COLUMN") {
			t.Errorf("%+v", b)
		}
		if c.State != "running" || c.Kind != "select" || !strings.HasSuffix(c.WaitsFor, ".seats") {
			t.Errorf("%+v", c)
		}
		h, err := p.d.Health(ctx, p.s)
		if err != nil || h.OpenIdle < 1 || h.OldestOpenSec < 0 || h.Active < 2 || p.d.pg() && h.Waiting < 2 {
			t.Errorf("%+v %v", h, err)
		}
		// The one that holds everybody up is sent away.
		p.send(must[Statement](t)(p.d.End(ids[0], true)))
		for range 2 {
			if err := <-over; err != nil {
				t.Error(err)
			}
		}
		if x := p.run("SELECT n FROM seats WHERE id = 1").Rows[0][0].Text; x != "1" {
			t.Error("the open step was kept:", x)
		}
	})
}

// Two rows changed by two connections, and a single query that is stopped.
func TestDBS14_RowsAndStopping(t *testing.T) {
	servers(t, func(p place) {
		t, ctx := p.t, context.Background()
		p.run("CREATE TABLE seats (id INT PRIMARY KEY, n INT)")
		p.run("INSERT INTO seats VALUES (1, 1), (2, 2)")
		one, two := p.another(), p.another()
		a, b := one.number(), two.number()
		one.begin()
		one.run("UPDATE seats SET n = 5 WHERE id = 1")
		over := make(chan error, 1)
		go func() {
			_, err := two.s.All(ctx, db.Query{SQL: "UPDATE seats SET n = 6 WHERE id = 1", TimeoutMs: 30_000})
			over <- err
		}()
		for end := time.Now().Add(15 * time.Second); ; time.Sleep(150 * time.Millisecond) {
			l := must[[]Activity](t)(p.d.Activity(ctx, p.s))
			if slices.ContainsFunc(l, func(x Activity) bool {
				return x.ID == b && slices.Equal(x.BlockedBy, []int64{a}) && x.Kind == "update" && (p.d.pg() || strings.HasSuffix(x.WaitsFor, ".seats"))
			}) {
				break
			}
			if time.Now().After(end) {
				t.Fatalf("not seen: %+v", l)
			}
		}
		p.send(must[Statement](t)(p.d.End(b, false)))
		if err := <-over; !db.Is(err, db.FailStopped) {
			t.Error(err)
		}
		two.run("SELECT 1") // the connection itself lives
	})
	for _, id := range []int64{0, -4} {
		d := &lang{kind: db.MySQL}
		if _, err := d.End(id, true); err == nil {
			t.Error("connection", id)
		}
	}
}

// Bytes in a query of somebody else must not hide everybody.
func TestDBS14_BytesInQueries(t *testing.T) {
	servers(t, func(p place) {
		t, ctx := p.t, context.Background()
		p.run("CREATE TABLE a (b " + map[bool]string{true: "bytea", false: "blob"}[p.d.pg()] + ")")
		p.run("INSERT INTO a VALUES ('x')")
		sql := "UPDATE a SET b = ? WHERE SLEEP(20) = 0"
		if p.d.pg() {
			sql = "UPDATE a SET b = $1 WHERE pg_sleep(20) IS NOT NULL"
		}
		two := p.another()
		id := two.number()
		two.begin()
		over := make(chan error, 1)
		go func() {
			_, err := two.s.All(ctx, db.Query{SQL: sql, Args: []db.Cell{db.Bytes([]byte{0xff, '\n', 0, 0xfe})}, TimeoutMs: 30_000})
			over <- err
		}()
		for end := time.Now().Add(15 * time.Second); ; time.Sleep(150 * time.Millisecond) {
			l := must[[]Activity](t)(p.d.Activity(ctx, p.s))
			if slices.ContainsFunc(l, func(x Activity) bool {
				return x.ID == id && x.State == "running" && x.Kind == "update" && x.OpenMs > 300
			}) {
				break
			}
			if time.Now().After(end) {
				t.Fatalf("not seen: %+v", l)
			}
		}
		if h := must[Health](t)(p.d.Health(ctx, p.s)); h.OldestOpenSec < 0 || h.OpenIdle < 0 || h.Active < 1 {
			t.Errorf("%+v", h)
		}
		p.send(must[Statement](t)(p.d.End(id, true)))
		<-over
	})
}

func TestDBS14_Health(t *testing.T) {
	everywhere(t, func(p place) {
		t, ctx := p.t, context.Background()
		kind := "id TINYINT AUTO_INCREMENT PRIMARY KEY"
		if p.d.pg() {
			kind = "id smallserial PRIMARY KEY"
		} else if p.d.lite() {
			kind = "id INTEGER PRIMARY KEY"
		}
		p.run("CREATE TABLE few (" + kind + ", n INT)")
		switch {
		case p.d.pg():
			p.run("SELECT setval('few_id_seq', 30000)")
			p.run("CREATE TABLE worn (n INT) WITH (autovacuum_enabled = false)")
			p.run("INSERT INTO worn SELECT generate_series(1, 4000)")
			p.run("UPDATE worn SET n = n + 1 WHERE n > 1000")
		case p.d.my():
			// The server of the tests records 500 kinds of statements, not more.
			p.run("TRUNCATE performance_schema.events_statements_summary_by_digest")
			p.run("INSERT INTO few VALUES (120, 1)")
			p.run("ANALYZE TABLE few")
		}
		var h Health
		for end := time.Now().Add(15 * time.Second); ; time.Sleep(100 * time.Millisecond) {
			h = must[Health](t)(p.d.Health(ctx, p.s))
			if !p.d.pg() || h.DeadTable != nil || time.Now().After(end) {
				break // PostgreSQL writes its counters a little later
			}
		}
		if h.Bytes <= 0 || h.Counters == nil || h.Followers == nil || h.Follows || h.DelaySec != -1 {
			t.Errorf("%+v", h)
		}
		slow, err := p.d.SlowQueries(ctx, p.s, 5)
		if slow == nil {
			t.Error("null instead of an empty list")
		}
		if p.d.lite() || p.d.pg() {
			if code(err) != "DBS-15-E1" || h.SlowKnown {
				t.Error(err, h.SlowKnown)
			}
		}
		if p.d.lite() {
			return
		}
		if h.Connections < 1 || h.ConnectionsMax < h.Connections || h.Hit < 0 || h.Hit > 1 || h.Commits < 0 || h.Rollbacks < 0 || h.Deadlocks < 0 || h.LongestSec < 0 {
			t.Errorf("%+v", h)
		}
		if at, err := time.Parse(time.RFC3339, h.StartedAt); err != nil || time.Since(at) < 0 || time.Since(at) > time.Hour {
			t.Error(h.StartedAt, err)
		}
		if c := h.Counters[0]; c.What != "column" || !strings.HasSuffix(c.Name, ".few.id") || c.Used < 0.9 || c.Used > 1 {
			t.Errorf("%+v", h.Counters)
		}
		if p.d.pg() {
			if h.DeadTable == nil || *h.DeadTable != (Name{"public", "worn"}) || h.Dead < 0.4 || h.Dead > 0.5 {
				t.Errorf("%+v %v", h.DeadTable, h.Dead)
			}
			return
		}
		if err != nil || !h.SlowKnown || len(slow) == 0 || slow[0].Calls < 1 || slow[0].TotalMs <= 0 || strings.Contains(slow[0].Text, "120") {
			t.Errorf("%+v %v", slow, err)
		}
	})
}

// mariaChain: MariaDB lists only who waits for rows. Whoever waits for a whole
// table is seen to wait, but not for whom.
func mariaChain(p, one, two, three place, ids []int64, wait func(place, string), find func(func(map[int64]Activity) bool) map[int64]Activity) {
	t := p.t
	wait(two, "UPDATE seats SET n = 6 WHERE id = 1")
	m := find(func(m map[int64]Activity) bool { return slices.Equal(m[ids[1]].BlockedBy, ids[:1]) })
	if a, b := m[ids[0]], m[ids[1]]; a.State != "open" || a.OpenMs <= 0 || b.State != "running" || b.Kind != "update" || !strings.HasSuffix(b.WaitsFor, ".seats") {
		t.Errorf("%+v %+v", a, b)
	}
	wait(three, "ALTER TABLE seats ADD COLUMN m INT")
	m = find(func(m map[int64]Activity) bool { return m[ids[2]].Kind == "alter" })
	if c := m[ids[2]]; c.State != "running" || len(c.BlockedBy) != 0 {
		t.Errorf("%+v", c)
	}
	p.send(must[Statement](t)(p.d.End(ids[0], true)))
}
