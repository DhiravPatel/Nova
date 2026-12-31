package dialect

import (
	"context"
	"encoding/json"
	"strings"
)

// pgOwn holds for schemas that do not belong to PostgreSQL itself.
const pgOwn = `n.nspname !~ '^pg_' AND n.nspname <> 'information_schema'`

// pgBrought holds for functions and types that came with an extension, often
// dozens of them. Nobody made them here, so they count as the database's own.
// Its tables stay in view, because people fill them.
func pgBrought(catalogue, id string) string {
	return `EXISTS (SELECT 1 FROM pg_catalog.pg_depend x WHERE x.classid = 'pg_catalog.` + catalogue + `'::regclass AND x.objid = ` + id + ` AND x.deptype = 'e')`
}

// Every change of an object writes its line in the catalogue anew. The numbers
// of those writings, added up, therefore change with the structure; collecting
// statistics does not touch them. Temporary tables of others do not count.
const pgMark = `SELECT (SELECT count(*) || '-' || coalesce(sum(c.xmin::text::bigint), 0) FROM pg_catalog.pg_class c WHERE c.relpersistence <> 't' AND c.relkind <> 't'),
 (SELECT count(*) || '-' || coalesce(sum(p.xmin::text::bigint), 0) FROM pg_catalog.pg_proc p),
 (SELECT count(*) || '-' || coalesce(sum(n.xmin::text::bigint), 0) FROM pg_catalog.pg_namespace n WHERE n.nspname !~ '^pg_(toast_)?temp_')`

// pgMeasured is how many tables are measured in the files. That takes a tenth of
// a millisecond each; for the smaller ones the pages in the catalogue do, which
// the database counts whenever it collects its statistics.
const pgMeasured = "1000"

// pgObjects lists the tables that fit a condition. A size can only be read
// with a lock on the table. exact therefore leaves out tables that somebody
// changes at this moment, else the whole list would wait.
func pgObjects(where string) string {
	size := func(measured, counted string) string {
		return `CASE WHEN c.relkind NOT IN ('r','m') THEN -1 WHEN c.oid IN (SELECT oid FROM exact) THEN pg_catalog.` + measured + `(c.oid) WHEN c.relpages = 0 AND c.reltuples <> 0 THEN -1
 ELSE (` + counted + `coalesce(x.n, 0)) * current_setting('block_size')::bigint END`
	}
	return `WITH exact AS MATERIALIZED (SELECT c.oid FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
 WHERE c.relkind IN ('r','m') AND c.relpersistence <> 't' AND ` + where + `
 AND c.oid NOT IN (SELECT relation FROM pg_catalog.pg_locks WHERE mode = 'AccessExclusiveLock' AND relation IS NOT NULL AND pid <> pg_catalog.pg_backend_pid()) ORDER BY c.relpages DESC LIMIT ` + pgMeasured + `),
 pages AS MATERIALIZED (SELECT i.indrelid, sum(p.relpages)::bigint AS n FROM pg_catalog.pg_index i JOIN pg_catalog.pg_class p ON p.oid = i.indexrelid GROUP BY 1)
SELECT n.nspname, c.relname,
 CASE c.relkind WHEN 'r' THEN 'table' WHEN 'p' THEN 'partitioned' WHEN 'v' THEN 'view' WHEN 'm' THEN 'materialized' WHEN 'f' THEN 'foreign' WHEN 'S' THEN 'sequence' END,
 CASE WHEN c.relkind IN ('v','S') THEN -1 ELSE c.reltuples::bigint END,
 ` + size("pg_total_relation_size", "c.relpages + coalesce((SELECT s.relpages FROM pg_catalog.pg_class s WHERE s.oid = c.reltoastrelid), 0) + ") + `,
 ` + size("pg_indexes_size", "") + `,
 pg_catalog.obj_description(c.oid, 'pg_class'), '', (NOT (` + pgOwn + `))::int,
 (c.relkind = 'S' OR pg_catalog.has_table_privilege(c.oid, 'SELECT, INSERT, UPDATE, DELETE') OR pg_catalog.has_any_column_privilege(c.oid, 'SELECT, INSERT, UPDATE'))::int,
 CASE WHEN c.relispartition THEN (SELECT i.inhparent FROM pg_catalog.pg_inherits i WHERE i.inhrelid = c.oid LIMIT 1) END, c.oid
FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace LEFT JOIN pages x ON x.indrelid = c.oid
WHERE c.relkind IN ('r','p','v','m','f','S') AND c.relpersistence <> 't' AND pg_catalog.has_schema_privilege(n.oid, 'USAGE') AND ` + where
}

var pgFunctions = `SELECT n.nspname, p.proname, 'function', -1, -1, -1, pg_catalog.obj_description(p.oid, 'pg_proc'), pg_catalog.pg_get_function_identity_arguments(p.oid), (NOT (` + pgOwn + `) OR ` + pgBrought("pg_proc", "p.oid") + `)::int, 1, NULL::oid, p.oid
FROM pg_catalog.pg_proc p JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace WHERE pg_catalog.has_schema_privilege(n.oid, 'USAGE')`

var pgTypes = `SELECT n.nspname, t.typname, 'type', -1, -1, -1, pg_catalog.obj_description(t.oid, 'pg_type'), '', (NOT (` + pgOwn + `) OR ` + pgBrought("pg_type", "t.oid") + `)::int, 1, NULL::oid, t.oid
FROM pg_catalog.pg_type t JOIN pg_catalog.pg_namespace n ON n.oid = t.typnamespace LEFT JOIN pg_catalog.pg_class c ON c.oid = t.typrelid
WHERE (t.typtype IN ('e','d','r') OR t.typtype = 'c' AND c.relkind = 'c') AND pg_catalog.has_schema_privilege(n.oid, 'USAGE')`

func (d *lang) pgStructure(ctx context.Context, r Runner, system bool, s *Structure) error {
	own := pgOwn
	if system {
		own = "n.nspname !~ '^pg_(toast|temp)'"
	}
	l, err := ask(ctx, r, `SELECT n.nspname, pg_catalog.has_schema_privilege(n.oid, 'USAGE')::int FROM pg_catalog.pg_namespace n WHERE `+own+` ORDER BY 1`)
	if err != nil {
		return err
	}
	for _, x := range l {
		if yes(x[1]) {
			s.Schemas = append(s.Schemas, x[0])
		} else {
			s.Hidden++
		}
	}
	functions, types := " AND "+own, " AND "+own
	if !system {
		functions += " AND NOT " + pgBrought("pg_proc", "p.oid")
		types += " AND NOT " + pgBrought("pg_type", "t.oid")
	}
	l, err = ask(ctx, r, pgObjects(own)+" UNION ALL "+pgFunctions+functions+" UNION ALL "+pgTypes+types+" ORDER BY 1, 2, 3, 8")
	if err != nil {
		return err
	}
	type sum struct{ rows, bytes, index int64 }
	parts := map[string]*sum{}
	parent := map[string]string{}
	for _, x := range l {
		if x[10] != "" {
			parent[x[11]] = x[10]
		}
	}
	for _, x := range l {
		if x[10] == "" || x[2] == "partitioned" {
			continue
		}
		// Parts can be partitioned again: every one above gets its share.
		for p := parent[x[11]]; p != ""; p = parent[p] {
			if parts[p] == nil {
				parts[p] = &sum{}
			}
			parts[p].rows += max(number(x[3]), 0)
			parts[p].bytes += max(number(x[4]), 0)
			parts[p].index += max(number(x[5]), 0)
		}
	}
	for _, x := range l {
		if !yes(x[9]) {
			s.HiddenObjects++
			continue
		}
		o := Object{Name: Name{x[0], x[1]}, Kind: x[2], Rows: number(x[3]), Bytes: number(x[4]), IndexBytes: number(x[5]), Comment: x[6], Signature: x[7], System: yes(x[8]), Part: x[10] != ""}
		if o.Kind == "partitioned" {
			if p := parts[x[11]]; p != nil {
				o.Rows, o.Bytes, o.IndexBytes = p.rows, p.bytes, p.index
			}
		}
		s.Objects = append(s.Objects, o)
	}
	return nil
}

// actions are the words of the catalogue for what a relation does.
var actions = map[string]string{"a": "nothing", "r": "refuse", "c": "cascade", "n": "null", "d": "default",
	"NO ACTION": "nothing", "RESTRICT": "refuse", "CASCADE": "cascade", "SET NULL": "null", "SET DEFAULT": "default"}

// pgKeys turns numbers of columns into a JSON list of their names.
func pgKeys(table, numbers string) string {
	return `(SELECT json_agg(a.attname ORDER BY k.place) FROM unnest(` + numbers + `) WITH ORDINALITY k(num, place) JOIN pg_catalog.pg_attribute a ON a.attrelid = ` + table + ` AND a.attnum = k.num)`
}

func (d *lang) pgTable(ctx context.Context, r Runner, t *Table) error {
	l, err := ask(ctx, r, pgObjects(`n.nspname = $1::text AND c.relname = $2::text`), t.Schema, t.Name.Name)
	if err != nil {
		return err
	}
	if len(l) == 0 || !yes(l[0][9]) {
		return missing(t.Name)
	}
	x := l[0]
	id := x[11]
	t.Kind, t.Rows, t.Bytes, t.IndexBytes, t.Comment, t.System, t.Part = x[2], number(x[3]), number(x[4]), number(x[5]), x[6], yes(x[8]), x[10] != ""
	view := t.Kind == "view" || t.Kind == "materialized"

	l, err = ask(ctx, r, `SELECT pg_catalog.has_table_privilege(c.oid, 'INSERT')::int, pg_catalog.has_table_privilege(c.oid, 'UPDATE')::int, pg_catalog.has_table_privilege(c.oid, 'DELETE')::int,
 pg_catalog.pg_relation_is_updatable(c.oid, false), CASE WHEN c.relkind IN ('v','m') THEN pg_catalog.pg_get_viewdef(c.oid) END,
 CASE WHEN c.relkind = 'p' THEN (SELECT coalesce(sum(p.reltuples) FILTER (WHERE p.reltuples > 0), 0)::bigint || ' ' || coalesce(sum(pg_catalog.pg_total_relation_size(p.oid)), 0) || ' ' || coalesce(sum(pg_catalog.pg_indexes_size(p.oid)), 0)
  FROM pg_catalog.pg_partition_tree(c.oid) q JOIN pg_catalog.pg_class p ON p.oid = q.relid WHERE q.isleaf) END
FROM pg_catalog.pg_class c WHERE c.oid = $1::oid`, id)
	if err != nil {
		return err
	}
	if t.Rebuild, t.Keep, err = d.pgKeep(ctx, r, t, id); err != nil {
		return err
	}
	if len(l) == 0 {
		return missing(t.Name)
	}
	x = l[0]
	can := number(x[3]) // 8 insert, 4 update, 16 delete
	t.CanInsert, t.CanUpdate, t.CanDelete = yes(x[0]) && can&8 != 0, yes(x[1]) && can&4 != 0, yes(x[2]) && can&16 != 0
	t.Text = x[4]
	if p := strings.Fields(x[5]); len(p) == 3 {
		t.Rows, t.Bytes, t.IndexBytes = number(p[0]), number(p[1]), number(p[2])
	}

	// A domain counts as what it is made of.
	l, err = ask(ctx, r, `SELECT a.attname, pg_catalog.format_type(a.atttypid, a.atttypmod), b.typcategory, b.typname, a.attnotnull::int, pg_catalog.pg_get_expr(ad.adbin, ad.adrelid), a.attidentity, a.attgenerated,
 pg_catalog.col_description(a.attrelid, a.attnum), (SELECT json_agg(e.enumlabel ORDER BY e.enumsortorder) FROM pg_catalog.pg_enum e WHERE e.enumtypid = b.oid),
 CASE WHEN b.typname IN ('varchar','bpchar') AND greatest(a.atttypmod, t.typtypmod) > 4 THEN greatest(a.atttypmod, t.typtypmod) - 4 ELSE 0 END,
 coalesce((SELECT k.place FROM pg_catalog.pg_index i, unnest(i.indkey::int2[]) WITH ORDINALITY k(num, place) WHERE i.indrelid = a.attrelid AND i.indisprimary AND k.num = a.attnum), 0),
 (pg_catalog.pg_get_serial_sequence(pg_catalog.quote_ident($2::text) || '.' || pg_catalog.quote_ident($3::text), a.attname) IS NOT NULL)::int,
 (SELECT pg_catalog.quote_ident(cn.nspname) || '.' || pg_catalog.quote_ident(co.collname) FROM pg_catalog.pg_collation co JOIN pg_catalog.pg_namespace cn ON cn.oid = co.collnamespace WHERE co.oid = a.attcollation AND a.attcollation <> t.typcollation)
FROM pg_catalog.pg_attribute a JOIN pg_catalog.pg_type t ON t.oid = a.atttypid JOIN pg_catalog.pg_type b ON b.oid = CASE WHEN t.typtype = 'd' THEN t.typbasetype ELSE t.oid END
LEFT JOIN pg_catalog.pg_attrdef ad ON ad.adrelid = a.attrelid AND ad.adnum = a.attnum
WHERE a.attrelid = $1::oid AND a.attnum > 0 AND NOT a.attisdropped ORDER BY a.attnum`, id, t.Schema, t.Name.Name)
	if err != nil {
		return err
	}
	for _, x := range l {
		c := Column{Name: x[0], Type: x[1], Class: class(x[2], x[3]), Nullable: !yes(x[4]), Default: x[5], HasDefault: x[5] != "" || x[6] != "", Computed: x[6] == "a" || x[7] != "",
			Counting: x[6] != "" || yes(x[12]), Comment: x[8], Length: int(number(x[10])), Key: int(number(x[11])), Collation: x[13]}
		if x[9] != "" {
			c.Options = names(x[9])
		}
		t.Columns = append(t.Columns, c)
	}

	l, err = ask(ctx, r, `SELECT c.relname, (SELECT json_agg(CASE WHEN k.num = 0 THEN pg_catalog.pg_get_indexdef(i.indexrelid, k.place::int, true) ELSE a.attname::text END ORDER BY k.place)
  FROM unnest(i.indkey::int2[]) WITH ORDINALITY k(num, place) LEFT JOIN pg_catalog.pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.num WHERE k.place <= i.indnkeyatts),
 i.indisunique::int, i.indisprimary::int, am.amname, pg_catalog.pg_get_expr(i.indpred, i.indrelid), pg_catalog.pg_relation_size(c.oid), coalesce(s.idx_scan, -1), (NOT i.indisvalid)::int,
 EXISTS (SELECT 1 FROM pg_catalog.pg_constraint k WHERE k.conindid = i.indexrelid AND k.conrelid = i.indrelid AND k.contype IN ('p','u','x'))::int, pg_catalog.pg_get_indexdef(i.indexrelid)
FROM pg_catalog.pg_index i JOIN pg_catalog.pg_class c ON c.oid = i.indexrelid JOIN pg_catalog.pg_am am ON am.oid = c.relam LEFT JOIN pg_catalog.pg_stat_all_indexes s ON s.indexrelid = c.oid
WHERE i.indrelid = $1::oid ORDER BY i.indisprimary DESC, c.relname`, id)
	if err != nil {
		return err
	}
	for _, x := range l {
		t.Indexes = append(t.Indexes, Index{Name: x[0], Columns: names(x[1]), Unique: yes(x[2]), Primary: yes(x[3]), Kind: x[4], Where: x[5], Bytes: number(x[6]), Uses: number(x[7]), Invalid: yes(x[8]), Rule: yes(x[9]), Text: x[10]})
	}

	// Slow of relations to this table needs the indexes of the others.
	l, err = ask(ctx, r, `SELECT c.contype, c.conname, n.nspname, k.relname, `+pgKeys("c.conrelid", "c.conkey")+`, fn.nspname, f.relname, `+pgKeys("c.confrelid", "c.confkey")+`, c.confdeltype, c.confupdtype, pg_catalog.pg_get_constraintdef(c.oid, true),
 (c.conrelid = $1::oid)::int, (NOT EXISTS (SELECT 1 FROM pg_catalog.pg_index i WHERE i.indrelid = c.conrelid AND i.indisvalid AND i.indpred IS NULL AND i.indnkeyatts >= cardinality(c.conkey)
  AND (i.indkey::int2[])[0:cardinality(c.conkey)-1] <@ c.conkey))::int, (c.confrelid = $1::oid)::int
FROM pg_catalog.pg_constraint c JOIN pg_catalog.pg_class k ON k.oid = c.conrelid JOIN pg_catalog.pg_namespace n ON n.oid = k.relnamespace
LEFT JOIN pg_catalog.pg_class f ON f.oid = c.confrelid LEFT JOIN pg_catalog.pg_namespace fn ON fn.oid = f.relnamespace
WHERE (c.conrelid = $1::oid AND c.contype IN ('c','f') OR c.confrelid = $1::oid AND c.contype = 'f' AND c.conparentid = 0) ORDER BY c.conname, n.nspname, k.relname`, id)
	if err != nil {
		return err
	}
	for _, x := range l {
		if x[0] == "c" {
			// CHECK (…) → the condition alone, as it is typed.
			text, _ := strings.CutPrefix(x[10], "CHECK (")
			text = strings.TrimSuffix(strings.TrimSuffix(text, " NOT VALID"), " NO INHERIT")
			t.Checks = append(t.Checks, Rule{x[1], strings.TrimSuffix(text, ")")})
			continue
		}
		f := Relation{Name: x[1], Table: Name{x[2], x[3]}, Columns: names(x[4]), Target: Name{x[5], x[6]}, TargetColumns: names(x[7]), OnDelete: actions[x[8]], OnUpdate: actions[x[9]], Slow: yes(x[12])}
		if yes(x[11]) {
			t.From = append(t.From, f)
		}
		if yes(x[13]) {
			t.To = append(t.To, f)
		}
	}

	l, err = ask(ctx, r, `SELECT g.tgname, pg_catalog.pg_get_triggerdef(g.oid, true) FROM pg_catalog.pg_trigger g WHERE g.tgrelid = $1::oid AND NOT g.tgisinternal ORDER BY 1`, id)
	if err != nil {
		return err
	}
	for _, x := range l {
		t.Triggers = append(t.Triggers, Rule{x[0], x[1]})
	}

	// Views hang on a table by their rule, and views on views: all of them break.
	l, err = ask(ctx, r, `WITH RECURSIVE u(id) AS (SELECT $1::oid UNION SELECT w.ev_class FROM u JOIN pg_catalog.pg_depend p ON p.refobjid = u.id AND p.refclassid = 'pg_catalog.pg_class'::regclass AND p.classid = 'pg_catalog.pg_rewrite'::regclass
  JOIN pg_catalog.pg_rewrite w ON w.oid = p.objid)
SELECT n.nspname, c.relname FROM u JOIN pg_catalog.pg_class c ON c.oid = u.id JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace WHERE c.oid <> $1::oid ORDER BY 1, 2`, id)
	if err != nil {
		return err
	}
	for _, x := range l {
		t.Users = append(t.Users, Name{x[0], x[1]})
	}
	if view {
		for i := range t.Columns {
			t.Columns[i].Nullable = true
		}
	}
	return nil
}

// pgKeep tells whether a table has nothing that its description leaves out, and
// writes down whose it is and who may use it.
func (d *lang) pgKeep(ctx context.Context, r Runner, t *Table, id string) (bool, []string, error) {
	l, err := ask(ctx, r, `SELECT (c.relkind = 'r' AND c.relpersistence = 'p' AND NOT c.relispartition AND NOT c.relrowsecurity AND NOT c.relforcerowsecurity AND NOT c.relhasrules AND c.reloptions IS NULL AND c.reltablespace = 0 AND c.reloftype = 0
  AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_inherits i WHERE i.inhrelid = c.oid OR i.inhparent = c.oid)
  AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_attribute a WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped AND (a.attgenerated <> '' OR a.attacl IS NOT NULL OR a.attoptions IS NOT NULL))
  AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_constraint k WHERE k.conrelid = c.oid AND (k.contype IN ('x','t') OR k.condeferrable OR NOT k.convalidated))
  AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_index i WHERE i.indrelid = c.oid AND NOT i.indisvalid)
  AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_statistic_ext e WHERE e.stxrelid = c.oid))::int, pg_catalog.pg_get_userbyid(c.relowner),
 (SELECT json_agg(json_build_array(CASE WHEN a.grantee = 0 THEN '' ELSE pg_catalog.pg_get_userbyid(a.grantee) END, a.privilege_type || CASE WHEN a.is_grantable THEN '+' ELSE '' END) ORDER BY a.grantee, a.privilege_type)
  FROM pg_catalog.aclexplode(c.relacl) a WHERE a.grantee <> c.relowner)
FROM pg_catalog.pg_class c WHERE c.oid = $1::oid`, id)
	if err != nil || len(l) == 0 || !yes(l[0][0]) {
		return false, nil, err
	}
	keep := []string{"ALTER TABLE " + d.n(t.Name) + " OWNER TO " + d.q(l[0][1])}
	var given [][2]string
	if l[0][2] != "" {
		if err := json.Unmarshal([]byte(l[0][2]), &given); err != nil {
			return false, nil, err
		}
	}
	for _, g := range given {
		who, end := "PUBLIC", ""
		if g[0] != "" {
			who = d.q(g[0])
		}
		right, more := strings.CutSuffix(g[1], "+")
		if more {
			end = " WITH GRANT OPTION"
		}
		keep = append(keep, "GRANT "+right+" ON TABLE "+d.n(t.Name)+" TO "+who+end)
	}
	return true, keep, nil
}
