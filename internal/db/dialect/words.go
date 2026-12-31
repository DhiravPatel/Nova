package dialect

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
)

const wordsMax = 200_000

func (d *lang) Words(ctx context.Context, r Runner) (map[Name][]string, error) {
	// One line for each table: numbers and names, because MySQL gives no order.
	q := `SELECT n.nspname, c.relname, json_agg(json_build_array(a.attnum, a.attname)) FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace JOIN pg_catalog.pg_attribute a ON a.attrelid = c.oid
WHERE c.relkind IN ('r','p','v','m','f') AND c.relpersistence <> 't' AND a.attnum > 0 AND NOT a.attisdropped AND ` + pgOwn + ` AND pg_catalog.has_schema_privilege(n.oid, 'USAGE')
 AND (pg_catalog.has_table_privilege(c.oid, 'SELECT, INSERT, UPDATE, DELETE') OR pg_catalog.has_any_column_privilege(c.oid, 'SELECT, INSERT, UPDATE')) GROUP BY 1, 2 ORDER BY 1, 2`
	switch {
	case d.my():
		q = `SELECT TABLE_SCHEMA, TABLE_NAME, JSON_ARRAYAGG(JSON_ARRAY(ORDINAL_POSITION, COLUMN_NAME)) FROM information_schema.COLUMNS WHERE TABLE_SCHEMA NOT IN ` + mySystem + ` GROUP BY 1, 2 ORDER BY 1, 2`
	case d.lite():
		q = `SELECT '', m.name, json_group_array(json_array(c.cid, c.name)) FROM sqlite_master m JOIN pragma_table_info(m.name) c WHERE m.type IN ('table','view') AND m.name NOT LIKE 'sqlite!_%' ESCAPE '!' GROUP BY 2 ORDER BY 2`
	}
	l, err := ask(ctx, r, q)
	if err != nil {
		return nil, err
	}
	out := make(map[Name][]string, len(l))
	n := 0
	for _, x := range l {
		var pairs [][2]any
		if err := json.Unmarshal([]byte(x[2]), &pairs); err != nil {
			return nil, err
		}
		if n += len(pairs); n > wordsMax {
			break
		}
		slices.SortFunc(pairs, func(a, b [2]any) int {
			i, _ := a[0].(float64)
			j, _ := b[0].(float64)
			return cmp.Compare(i, j)
		})
		words := make([]string, len(pairs))
		for i, p := range pairs {
			words[i], _ = p[1].(string)
		}
		out[Name{x[0], x[1]}] = words
	}
	return out, nil
}
