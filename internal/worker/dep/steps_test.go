package dep

import (
	"slices"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/release"
)

func TestDEP11_T04_DangersInSQL(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		sql, dangers, what string
		unread             bool
	}{
		{`CREATE TABLE a (id int PRIMARY KEY, b text NOT NULL); CREATE INDEX i ON a (b);`, "", "", false},
		{`ALTER TABLE "public"."Order" DROP COLUMN "Total";`, "drop-column", "Order.Total", false},
		{"alter table `orders` drop `total`, add `x` int", "drop-column", "orders.total", false},
		{`ALTER TABLE orders DROP CONSTRAINT x`, "", "", false},
		{`DROP TABLE IF EXISTS a, b CASCADE;`, "drop-table", "a", false},
		{`ALTER TABLE a RENAME COLUMN b TO c`, "rename", "a.b", false},
		{`ALTER TABLE a RENAME TO c`, "rename", "a", false},
		{`ALTER TABLE a CHANGE b c int`, "rename", "a.b", false},
		{`ALTER TABLE a ALTER COLUMN b TYPE bigint USING b::bigint`, "type", "a.b", false},
		{`ALTER TABLE a ALTER COLUMN b SET DATA TYPE text`, "type", "a.b", false},
		{`ALTER TABLE a MODIFY b varchar(10)`, "type", "a.b", false},
		{`ALTER TABLE a ALTER b SET NOT NULL`, "not-null", "a.b", false},
		{`ALTER TABLE a ADD COLUMN b int NOT NULL`, "not-null", "a.b", false},
		{`ALTER TABLE a ADD COLUMN b int NOT NULL DEFAULT 0`, "", "", false},
		{`ALTER TABLE a ADD b int`, "", "", false},
		{`CREATE INDEX i ON a (b)`, "lock-table", "a", false},
		{`CREATE UNIQUE INDEX CONCURRENTLY i ON a (b)`, "", "", false},
		{`DELETE FROM a`, "delete", "a", false},
		{`DELETE FROM a WHERE id = 1`, "", "", false},
		{`TRUNCATE a`, "delete", "a", false},
		// What only looks like a step.
		{"-- DROP TABLE a;\n/* DROP TABLE b; /* deeper */ DROP TABLE c; */ INSERT INTO x VALUES ('DROP TABLE a;', 'it''s; DROP TABLE b')", "", "", false},
		{`COMMENT ON TABLE a IS 'drop table b'`, "", "", false},
		// What is hidden from a careless look.
		{"/*!40000 DROP TABLE a */;", "drop-table", "a", false},
		{"INSERT INTO a VALUES (E'\\'; '); DROP TABLE a;", "drop-table", "a", false},
		{"DROP\n--x\nTABLE/**/a", "drop-table", "a", false},
		{`WITH x AS (SELECT 1) DELETE FROM a`, "delete", "a", false},
		// What cannot be judged is said to be so.
		{`DO $$ BEGIN DROP TABLE a; END $$;`, "", "", true},
		{`SELECT remove_everything()`, "", "", true},
		{`CALL x()`, "", "", true},
		{`INSERT INTO a VALUES ('open`, "", "", true},
		{`INSERT INTO a VALUES ('x\'); DROP TABLE a; -- ')`, "drop-table", "a", true},
		{`/* open DROP TABLE a`, "", "", true},
		{`this is not SQL`, "", "", true},
		{`CREATE TABLE "new_a" (id int); INSERT INTO "new_a" SELECT * FROM "a"; DROP TABLE "a"; ALTER TABLE "new_a" RENAME TO "a";`, "type", "a", true},
		{strings.Repeat("(", 100000), "", "", true},
	} {
		d, what, unread := readSQL(c.sql)
		if strings.Join(d, ",") != c.dangers || what != c.what || unread != c.unread {
			t.Errorf("%.90s\n  %v %q %v", c.sql, d, what, unread)
		}
	}
}

func FuzzSQL(f *testing.F) {
	f.Add("ALTER TABLE a ADD (b int, c")
	f.Add("DROP TABLE '$$ /* E'\\")
	f.Add("alter table a. alter")
	f.Fuzz(func(t *testing.T, s string) { readSQL(s); readDockerfile(s) })
}

func steps(t *testing.T, was, is map[string]string) release.Changes {
	t.Helper()
	m := module(t)
	was["x"], is["x"] = "", ""
	store(t, m, 1, "", folder(), files(was))
	store(t, m, 2, rel(1), folder(), files(is))
	c, err := m.Steps(bg, release.StepsIn{App: app, Release: rel(2), Former: rel(1), Plan: folder()})
	ok(t, err)
	return c
}

func TestDEP11_NewAndGoneStepsOfTheTools(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		tool, old, new, gone, text, danger string
		more                               map[string]string
		unread                             bool
	}{
		{"prisma", "prisma/migrations/1_a/migration.sql", "prisma/migrations/2_b/migration.sql", "prisma/migrations/3_c/migration.sql", `ALTER TABLE "a" DROP COLUMN "b"`, "drop-column", nil, false},
		{"django", "shop/migrations/0001_initial.py", "shop/migrations/0002_b.py", "shop/migrations/0003_c.py", "    operations = [migrations.RemoveField(model_name='order', name='total')]", "drop-column", map[string]string{"manage.py": "django"}, true},
		{"alembic", "alembic/versions/1.py", "alembic/versions/2.py", "alembic/versions/3.py", "down_revision = '1'\ndef upgrade():\n    op.drop_table('a')\ndef downgrade():\n    op.drop_column('x', 'y')\n", "drop-table", map[string]string{"alembic.ini": ""}, true},
		{"knex", "migrations/20240101_a.js", "migrations/20240102_b.js", "migrations/20240103_c.js", "exports.up = k => k.schema.dropTable('a')\nexports.down = k => k.schema.renameTable('a')", "drop-table", map[string]string{"knexfile.js": ""}, true},
		{"sql", "db/migrations/001_a.sql", "db/migrations/002_b.up.sql", "db/migrations/003_c.sql", "DROP TABLE a;\n-- +goose Down\nDELETE FROM b;", "drop-table", map[string]string{"db/migrations/002_b.down.sql": "TRUNCATE x"}, false},
	} {
		was, is := map[string]string{c.old: c.text, c.gone: c.text, "node_modules/x/migrations/001_x.sql": ""}, map[string]string{c.old: c.text, c.new: c.text}
		for n, x := range c.more {
			was[n], is[n] = x, x
		}
		g := steps(t, was, is)
		if g.Tool != c.tool || len(g.New) != 1 || len(g.Gone) != 1 {
			t.Errorf("%s: %+v", c.tool, g)
			continue
		}
		if x := g.New[0]; x.File != c.new || !slices.Equal(x.Dangers, []string{c.danger}) || x.Unread != c.unread || g.Gone[0].File != c.gone {
			t.Errorf("%s: %+v", c.tool, g)
		}
	}
	if g := steps(t, map[string]string{}, map[string]string{"seed.sql": "DROP TABLE a"}); g.Tool != "" || g.New == nil || g.Gone == nil {
		t.Errorf("%+v", g)
	}
	m := module(t)
	if c, err := m.Steps(bg, release.StepsIn{App: app, Release: rel(1), Plan: release.Plan{Style: release.Container, Method: release.File, Port: 80}}); err != nil || c.Tool != "" {
		t.Error(c, err)
	}
	if _, err := m.Steps(bg, release.StepsIn{App: app, Release: rel(1), Plan: folder()}); code(err) != "DEP-GONE" {
		t.Error(err)
	}
}
