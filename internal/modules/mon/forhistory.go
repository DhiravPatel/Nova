package mon

import (
	"context"
	"encoding/json"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/aud"
)

// forHistory is offered as "history.events": the history of a thing (AUD-03)
// shows the events of the time line beside the entries of the audit log.
func (m *Module) forHistory(ctx context.Context, kind string, ids []string, project, from, to string, limit int) ([]aud.Happening, error) {
	q, args := `SELECT at,name,need,object_kind,object_id,object_name,person,detail,project FROM mon_mark WHERE at >= ? AND at < ? AND (object_kind=? AND object_id IN (SELECT value FROM json_each(?))`, []any{from, to, kind}
	b, err := jsonText(ids)
	if err != nil {
		return nil, err
	}
	args = append(args, b)
	if project != "" {
		q += ` OR project=?`
		args = append(args, project)
	}
	rows, err := m.k.Volatile.Read().QueryContext(ctx, q+`) ORDER BY at DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []aud.Happening{}
	for rows.Next() {
		var x aud.Happening
		var o core.Object
		if err := rows.Scan(&x.At, &x.Name, &x.Need, &o.Kind, &o.ID, &o.Name, &x.By, &x.Detail, &o.Project); err != nil {
			return nil, err
		}
		x.Object, x.Text = o, marked[x.Name].text
		out = append(out, x)
	}
	return out, rows.Err()
}

func jsonText(v any) (string, error) { b, err := json.Marshal(v); return string(b), err }
