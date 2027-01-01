package dbs

import "context"

// Mention is a connection as other modules name it.
type Mention struct{ ID, Name string }

// OfProject lists the saved connections of a project. The caller decides who
// may read them; files that one person opened are not among them.
func (m *Module) OfProject(ctx context.Context, project string) []Mention {
	out := []Mention{}
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id, name FROM dbs_connections WHERE project=? AND removed_at='' ORDER BY name`, project)
	if err != nil {
		m.k.Log.Warn("connections of a project were not read", "err", err)
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var x Mention
		if err := rows.Scan(&x.ID, &x.Name); err != nil {
			return out
		}
		out = append(out, x)
	}
	if err := rows.Err(); err != nil {
		m.k.Log.Warn("connections of a project were not read", "err", err)
	}
	return out
}
