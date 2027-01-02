package prj

import (
	"context"
	"database/sql"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/core"
)

// Where is offered as "prj.where": it tells to which project a path belongs,
// which decides who may use it (PRM-05).
type Where struct{ m *Module }

// Of returns the nearest project around a path.
func (s Where) Of(path string) (core.Object, bool) {
	s.m.mu.RLock()
	defer s.m.mu.RUnlock()
	var best *Project
	for _, p := range s.m.all {
		if d := string(p.Dir); d != "" && (path == d || strings.HasPrefix(path, strings.TrimSuffix(d, "/")+"/")) && (best == nil || len(d) > len(best.Dir)) {
			best = p
		}
	}
	if best == nil {
		return core.Object{}, false
	}
	return best.object(), true
}

// Folder is the folder of a project.
func (s Where) Folder(project string) string {
	if p := s.m.get(project); p != nil {
		return string(p.Dir)
	}
	return ""
}

// Account is the Linux account that a project belongs to.
func (s Where) Account(project string) string {
	if p := s.m.get(project); p != nil {
		return p.Account
	}
	return ""
}

// Below returns the folders of projects that lie below a path: whoever
// changes the whole folder changes them too.
func (s Where) Below(path string) map[string]core.Object {
	s.m.mu.RLock()
	defer s.m.mu.RUnlock()
	out := map[string]core.Object{}
	for _, p := range s.m.all {
		if d := string(p.Dir); d != path && strings.HasPrefix(d, strings.TrimSuffix(path, "/")+"/") {
			out[d] = p.object()
		}
	}
	return out
}

// Mine lists what a person saw before rights had a scope: the projects that
// they made, and those of their Linux account. It reads the records, because
// the update asks before this module has started.
func (s Where) Mine(ctx context.Context, tx *sql.Tx, person, account string) ([]core.Object, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, name FROM prj_projects WHERE person = ?1 OR (?2 <> '' AND account = ?2) ORDER BY created_at, id`, person, account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.Object{}
	for rows.Next() {
		o := core.Object{Kind: "project"}
		if err := rows.Scan(&o.ID, &o.Name); err != nil {
			return nil, err
		}
		o.Project = o.ID
		out = append(out, o)
	}
	return out, rows.Err()
}

// All are all projects, for choosing one.
func (s Where) All() []core.Object {
	out := []core.Object{}
	for _, p := range s.m.list(func(*Project) bool { return true }) {
		out = append(out, p.object())
	}
	slices.SortFunc(out, func(a, b core.Object) int { return strings.Compare(a.Name+a.ID, b.Name+b.ID) })
	return out
}
