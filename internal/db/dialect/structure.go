package dialect

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/fault"
)

func (d *lang) Structure(ctx context.Context, r Runner, system bool) (Structure, error) {
	s := Structure{Schemas: []string{}, Objects: []Object{}}
	var err error
	// The mark is read first: a change in between is then noticed later.
	if s.Mark, err = d.Mark(ctx, r); err != nil {
		return s, err
	}
	switch {
	case d.pg():
		err = d.pgStructure(ctx, r, system, &s)
	case d.my():
		err = d.myStructure(ctx, r, system, &s)
	default:
		err = d.liteStructure(ctx, r, system, &s)
	}
	return s, err
}

func (d *lang) Mark(ctx context.Context, r Runner) (string, error) {
	q := pgMark
	switch {
	case d.maria():
		q = mariaMark
	case d.my():
		q = myMark
	case d.lite():
		q = "SELECT schema_version FROM pragma_schema_version"
	}
	l, err := ask(ctx, r, q)
	if err != nil || len(l) == 0 {
		return "", err
	}
	return strings.Join(l[0], "."), nil
}

func (d *lang) Table(ctx context.Context, r Runner, n Name) (Table, error) {
	t := Table{Object: Object{Name: n, Rows: -1, Bytes: -1, IndexBytes: -1}, Columns: []Column{}, Indexes: []Index{}, From: []Relation{}, To: []Relation{},
		Checks: []Rule{}, Triggers: []Rule{}, Unique: []string{}, Users: []Name{}}
	if _, err := d.Named(n); err != nil {
		return t, err
	}
	var err error
	switch {
	case d.pg():
		err = d.pgTable(ctx, r, &t)
	case d.my():
		err = d.myTable(ctx, r, &t)
	default:
		err = d.liteTable(ctx, r, &t)
	}
	if err != nil {
		return t, err
	}
	t.finish()
	return t, nil
}

func missing(n Name) error {
	return fault.New(404, "DBS-NO-TABLE", fmt.Sprintf("There is no table %q here any more.", n.Name), "Refresh the structure.")
}

// finish derives what no catalogue holds.
func (t *Table) finish() {
	if t.Kind == "table" || t.Kind == "partitioned" || t.Kind == "foreign" {
		t.Unique = t.unique()
	}
	for i := range t.From {
		t.From[i].Slow = !slices.ContainsFunc(t.Indexes, func(x Index) bool { return x.leads(t.From[i].Columns) })
	}
	h := fnv.New64a()
	for _, c := range t.Columns {
		fmt.Fprintf(h, "%q %q %v %q %v %v %d|", c.Name, c.Type, c.Nullable, c.Default, c.HasDefault, c.Computed, c.Key)
	}
	for _, x := range t.Indexes {
		if x.Unique {
			fmt.Fprintf(h, "%q %q %q|", x.Name, x.Columns, x.Where)
		}
	}
	t.Mark = fmt.Sprintf("%016x", h.Sum64())
}

func (t *Table) unique() []string {
	full := func(columns []string) bool {
		for _, n := range columns {
			c, err := t.find(n)
			if err != nil || c.Nullable {
				return false
			}
		}
		return len(columns) > 0
	}
	key := []string{}
	for i := 1; i <= len(t.Columns); i++ {
		for _, c := range t.Columns {
			if c.Key == i {
				key = append(key, c.Name)
			}
		}
	}
	if full(key) {
		return key
	}
	// The shortest unique index does best.
	best := []string{}
	for _, x := range t.Indexes {
		if x.Unique && x.Where == "" && !x.Invalid && full(x.Columns) && (len(best) == 0 || len(x.Columns) < len(best)) {
			best = slices.Clone(x.Columns)
		}
	}
	return best
}

// leads tells whether an index begins with these columns, in any order.
func (x Index) leads(columns []string) bool {
	if x.Invalid || x.Where != "" || len(x.Columns) < len(columns) || x.Kind != "btree" && x.Kind != "hash" {
		return false
	}
	for _, c := range x.Columns[:len(columns)] {
		if !slices.Contains(columns, c) {
			return false
		}
	}
	return true
}

// names reads a JSON list, which has no trouble with commas in names.
func names(s string) []string {
	l := []string{}
	if s != "" {
		_ = json.Unmarshal([]byte(s), &l)
	}
	if l == nil {
		l = []string{}
	}
	return l
}

// Standing asks for few facts only, so that it can be asked at every sign-in.
func (d *lang) Standing(ctx context.Context, r Runner) (string, error) {
	const unknown = "unknown"
	switch {
	case d.pg():
		// Reading the catalogue of privileges is quick even with 10,000 tables.
		l, err := ask(ctx, r, `WITH me AS (SELECT oid, rolsuper OR rolcreaterole OR rolcreatedb OR rolreplication AS high FROM pg_catalog.pg_roles WHERE rolname = current_user),
 mine AS (SELECT r.oid FROM pg_catalog.pg_roles r WHERE pg_catalog.pg_has_role(r.oid, 'USAGE') UNION ALL SELECT 0)
SELECT (SELECT high FROM me)::int,
 (pg_catalog.has_database_privilege(current_database(), 'CREATE')
  OR EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = 'pg_write_all_data' AND pg_catalog.pg_has_role(oid, 'USAGE'))
  OR EXISTS (SELECT 1 FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
   WHERE c.relkind IN ('r','p','v','f') AND `+pgOwn+` AND (c.relowner IN (SELECT oid FROM mine)
    OR EXISTS (SELECT 1 FROM pg_catalog.aclexplode(c.relacl) a WHERE a.privilege_type IN ('INSERT','UPDATE','DELETE') AND a.grantee IN (SELECT oid FROM mine)))))::int`)
		if err != nil || len(l) == 0 {
			return unknown, err
		}
		switch {
		case yes(l[0][0]):
			return "admin", nil
		case yes(l[0][1]):
			return "normal", nil
		}
		return "read", nil
	case d.my():
		l, err := ask(ctx, r, "SHOW GRANTS")
		if err != nil {
			return unknown, err
		}
		return myStanding(l), nil
	}
	return "normal", nil // whether the file may be written is known to the worker
}

func class(category, name string) string {
	switch name {
	case "json", "jsonb":
		return db.JSON
	case "bytea":
		return db.Binary
	case "date":
		return db.Date
	case "timestamp", "timestamptz":
		return db.Time
	case "uuid":
		return db.Text
	case "money":
		return db.Other
	}
	if strings.HasPrefix(name, "reg") { // names of objects, stored as numbers
		return db.Other
	}
	switch category {
	case "N":
		return db.Number
	case "S", "E":
		return db.Text
	case "B":
		return db.Bool
	}
	return db.Other
}
